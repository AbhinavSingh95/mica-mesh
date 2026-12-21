package terminal

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/discovery"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
)

func TestRolePickerShowsOnlyControllerAndAgent(t *testing.T) {
	text := newScreen(Options{Config: config.Default()}).View().Content
	for _, want := range []string{"Mica Mesh", "Controller", "Agent", "development"} {
		if !strings.Contains(text, want) {
			t.Errorf("picker missing %q: %s", want, text)
		}
	}
	for _, bad := range []string{"Try on this Mac", "Demo", "combined"} {
		if strings.Contains(text, bad) {
			t.Errorf("extra role %q", bad)
		}
	}
}
func TestDirectRoleSkipsPicker(t *testing.T) {
	for _, role := range []config.Role{config.RoleController, config.RoleWorker} {
		text := newScreen(Options{Config: config.Default(), Role: role}).View().Content
		want := "Checking"
		if role == config.RoleWorker {
			want = "Agent workspace"
		}
		if strings.Contains(text, "Choose a role") || !strings.Contains(text, want) {
			t.Errorf("direct role did not open its screen: %s", text)
		}
	}
}
func TestAgentHasNoInferencePrompt(t *testing.T) {
	text := newScreen(Options{Config: config.Default(), Role: config.RoleWorker}).View().Content
	if strings.Contains(text, "Enter a prompt") || strings.Contains(text, "Each prompt") {
		t.Fatal(text)
	}
	if !strings.Contains(text, "Agent") {
		t.Fatal("missing Agent screen")
	}
}
func TestControllerWaitsForEligibleAgent(t *testing.T) {
	m := newScreen(Options{Config: config.Default(), Role: config.RoleController})
	if v := m.View(); !strings.Contains(v.Content, "Checking") || v.Cursor != nil || strings.Contains(v.Content, "Enter Send") {
		t.Fatalf("prompt shown during startup: %s", v.Content)
	}
	m = readyScreen()
	m.state.status.Workers[0].Model.Id = "other"
	if text := m.View().Content; !strings.Contains(text, "Waiting for an Agent") || strings.Contains(text, "1 ready") || strings.Contains(text, "Enter Send") {
		t.Fatalf("mismatched Agent invited a prompt: %s", text)
	}
}
func TestControllerUsesAgentModelsWithoutRetargetingDrafts(t *testing.T) {
	m := readyScreen()
	m.mailbox = newMailbox()
	m.state.cfg.AgentModels = true
	m.state.apiBaseURL = "http://127.0.0.1:8081/v1"
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	update := func(workers ...*meshv1.WorkerInfo) {
		state := m.state
		state.status = &meshv1.GetClusterStatusResponse{Workers: workers}
		m.mailbox.publish(state)
		m.Update(observationMsg{})
	}
	update()
	update(&meshv1.WorkerInfo{State: meshv1.WorkerState_WORKER_STATE_UNAVAILABLE})
	if text := m.View().Content; !strings.Contains(text, "Waiting for Agents") || strings.Contains(text, "Enter Send") {
		t.Fatalf("an expired Agent kept the prompt open: %s", text)
	}
	m.activateCommand("api")
	if text := m.View().Content; !strings.Contains(text, m.state.apiBaseURL) || strings.Contains(text, "Model ID") || strings.Contains(text, "API key") {
		t.Fatalf("empty API showed unused settings: %s", text)
	}
	models := config.ReleaseModels()
	small, large := idleWorker(), idleWorker()
	small.Model.Id, large.Model.Id = models[0].ID, models[1].ID
	large.WorkerId = "other"
	update(large)
	if text := m.View().Content; !strings.Contains(text, large.Model.Id) || strings.Contains(text, small.Model.Id) {
		t.Fatalf("wrong model listed: %s", text)
	}
	update(small, large)
	if text := m.View().Content; !strings.Contains(text, small.Model.Id) || !strings.Contains(text, large.Model.Id) {
		t.Fatalf("missing model: %s", text)
	}
	m.openPanel(homePanel)
	if text := m.View().Content; !strings.Contains(text, models[1].Name) || !strings.Contains(text, "Tab Switch model") || !m.canSubmit() {
		t.Fatalf("unexpected test target: %s", text)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if !strings.Contains(m.View().Content, models[0].Name) {
		t.Fatal("Tab did not change the test model")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	typeKeys(m, "Hello")
	large.State = meshv1.WorkerState_WORKER_STATE_BUSY
	update(small, large)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if text := m.View().Content; !strings.Contains(text, models[1].Name+" · Busy") || !strings.Contains(text, "Wait for this model") {
		t.Errorf("one Agent is ready, but it serves a different model: %s", text)
	}
	update(small)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if text := m.View().Content; !strings.Contains(text, models[1].Name+" · Unavailable") || !strings.Contains(text, "Tab Switch model") {
		t.Errorf("lost the draft's model or the way to switch: %s", text)
	}
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	if v := m.View(); v.Cursor == nil || !strings.Contains(v.Content, "Unavailable") || !strings.Contains(v.Content, "Tab") {
		t.Errorf("compact prompt lost its status or shortcut: %s", v.Content)
	}
	if len(m.controls.actions) != 0 || m.canSubmit() {
		t.Fatal("the draft followed a different model")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	requireAction(t, m, action{kind: submit, value: "Hello", model: small.Model.Id})
}

func idleWorker() *meshv1.WorkerInfo {
	return &meshv1.WorkerInfo{WorkerId: "selected", State: meshv1.WorkerState_WORKER_STATE_READY, Model: &meshv1.ModelDescriptor{Id: "model"}, Capacity: 1, Report: &meshv1.WorkerReport{RuntimeState: meshv1.RuntimeState_RUNTIME_STATE_READY}}
}
func TestReadyComesFromControllerStatus(t *testing.T) {
	if !eligible(idleWorker(), "model") {
		t.Fatal("ready status rejected")
	}
	for _, change := range []func(*meshv1.WorkerInfo){func(w *meshv1.WorkerInfo) { w.State = 99 }, func(w *meshv1.WorkerInfo) { w.Report = nil }, func(w *meshv1.WorkerInfo) { w.Report.Active = true }, func(w *meshv1.WorkerInfo) { v := ""; w.ReservedRequestId = &v }, func(w *meshv1.WorkerInfo) { v := ""; w.Report.ActiveRequestId = &v }, func(w *meshv1.WorkerInfo) { w.Model.Id = "other" }, func(w *meshv1.WorkerInfo) { w.HeartbeatAgeMilliseconds = 10000 }} {
		w := idleWorker()
		change(w)
		if eligible(w, "model") {
			t.Fatalf("unavailable status enabled input: %v", w)
		}
	}
}
func TestDifferentIdleWorkerDoesNotConfirmCleanup(t *testing.T) {
	now := time.Now()
	w := idleWorker()
	if confirmsCleanup(w, "other", now, now.Add(time.Second)) {
		t.Fatal("different Agent proved cleanup")
	}
	if confirmsCleanup(w, "", now, now.Add(time.Second)) {
		t.Fatal("missing Started proved cleanup")
	}
}
func TestCleanupFreshnessUsesCallStartAndRoundedAge(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name    string
		age     uint64
		elapsed time.Duration
		want    bool
	}{{"fresh", 999, time.Second, true}, {"rounded stale", 1000, time.Second, false}, {"old call", 0, -time.Second, false}, {"same instant", 0, 0, false}, {"overflow", math.MaxUint64, time.Second, false}} {
		t.Run(tc.name, func(t *testing.T) {
			w := idleWorker()
			w.HeartbeatAgeMilliseconds = tc.age
			if got := confirmsCleanup(w, "selected", now, now.Add(tc.elapsed)); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestControllerEditorHasVisibleCursor(t *testing.T) {
	m := newScreen(Options{Config: config.Default(), Role: config.RoleController})
	m.state.phase = running
	m.state.now = time.Now()
	m.state.statusAt = m.state.now
	w := idleWorker()
	w.Model.Id = m.state.cfg.Model
	m.state.status = &meshv1.GetClusterStatusResponse{Workers: []*meshv1.WorkerInfo{w}}
	m.prompt.SetValue("hello")
	if m.View().Cursor == nil {
		t.Fatal("focused prompt has no terminal cursor")
	}
}
func TestStatusRefreshPreservesPickedRole(t *testing.T) {
	m := newScreen(Options{})
	m.mailbox = newMailbox()
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.mailbox.publish(m.state)
	m.Update(observationMsg{})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	requireAction(t, m, action{kind: chooseRole, role: config.RoleWorker})
}

func TestDiscoveryRefreshPreservesSelectedController(t *testing.T) {
	m := newScreen(Options{Role: config.RoleWorker})
	m.state.phase = running
	m.mailbox = newMailbox()
	m.state.candidates = []discovery.Candidate{{InstanceID: "b", Address: "10.0.0.2:50051"}, {InstanceID: "c", Address: "10.0.0.3:50051"}}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	// Another Controller appears ahead of the selected instance, which now
	// advertises a different address.
	next := m.state
	next.candidates = []discovery.Candidate{{InstanceID: "a", Address: "10.0.0.1:50051"}, m.state.candidates[0], {InstanceID: "c", Address: "10.0.0.4:50051"}}
	m.mailbox.publish(next)
	m.Update(observationMsg{})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	requireAction(t, m, action{kind: chooseController, value: "10.0.0.4:50051"})
}
func TestCompletionCannotOvertakeAcceptedText(t *testing.T) {
	m := newScreen(Options{Role: config.RoleController})
	m.mailbox = newMailbox()
	q := newTextQueue(m.mailbox.wake)
	if err := q.put(context.Background(), "first\x1b]52;blocked"); err != nil {
		t.Fatal(err)
	}
	m.mailbox.publish(sessionSnapshot{role: config.RoleController, request: requestView{id: "one", prompt: "prompt", text: q}})
	m.Update(observationMsg{})
	if err := q.put(context.Background(), "payload\a last"); err != nil {
		t.Fatal(err)
	}
	m.mailbox.publish(sessionSnapshot{role: config.RoleController, request: requestView{id: "one", text: q, joined: true, finish: "stop"}})
	m.Update(observationMsg{})
	r := m.records[0]
	if !r.done || r.response != "first last" {
		t.Fatalf("terminal state passed pending text or control: %+v", r)
	}
}
func TestOversizedPromptHasVisibleRejection(t *testing.T) {
	m := newScreen(Options{Role: config.RoleController, Config: config.Default()})
	m.editing = true
	m.prompt.SetValue(strings.Repeat("a", 16384))
	m.Update(tea.PasteMsg{Content: "x"})
	if len(m.prompt.Value()) != 16384 || !strings.Contains(m.notice, "Input rejected") {
		t.Fatal("excess edit silently changed input")
	}
}

func TestControllerLayoutKeepsPromptAndControls(t *testing.T) {
	for _, size := range [][2]int{{40, 12}, {52, 18}, {80, 24}} {
		m := newScreen(Options{Config: config.Default(), Role: config.RoleController})
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m.state.phase = running
		m.state.now = time.Now()
		m.state.statusAt = m.state.now
		w := idleWorker()
		w.Model.Id = m.state.cfg.Model
		m.state.status = &meshv1.GetClusterStatusResponse{Workers: []*meshv1.WorkerInfo{w}}
		m.records = []record{{id: "one", prompt: "request", response: strings.Repeat("answer\n", 30), done: true}}
		m.state.apiBaseURL = "http://127.0.0.1:8081/v1"
		v := m.View()
		want := []string{"Each prompt is a new request.", "Enter a prompt", "Enter Send", "Ctrl-C Exit"}
		if size[0] >= 80 {
			want = append(want, m.state.apiBaseURL, "/api", "/agents", "Qwen2.5 0.5B")
		}
		for _, text := range want {
			if !strings.Contains(v.Content, text) {
				t.Errorf("%dx%d hid %q:\n%s", size[0], size[1], text, v.Content)
			}
		}
		if v.Cursor == nil {
			t.Errorf("%dx%d hid editable cursor", size[0], size[1])
		}
		if lipgloss.Height(v.Content) > size[1] || lipgloss.Width(v.Content) > size[0] {
			t.Errorf("view escaped %dx%d: %dx%d", size[0], size[1], lipgloss.Width(v.Content), lipgloss.Height(v.Content))
		}
	}
}
func TestAgentCompactRetainsStateAndControls(t *testing.T) {
	m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker})
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	m.state.phase = running
	m.state.agent.Report = &meshv1.WorkerReport{RuntimeState: meshv1.RuntimeState_RUNTIME_STATE_READY}
	text := m.View().Content
	for _, want := range []string{"Runtime  Ready", "Waiting for Controller", "Ctrl-C", "/ Commands"} {
		if !strings.Contains(text, want) {
			t.Errorf("compact Agent lost %q:\n%s", want, text)
		}
	}
}
func TestCleanupNoticeSurvivesNewResponseAndCompactView(t *testing.T) {
	m := readyScreen()
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	m.forgottenCleanup = true
	m.records = []record{{id: "new", prompt: "new request", response: strings.Repeat("latest\n", 50)}}
	if !strings.Contains(m.View().Content, "Cleanup unconfirmed") {
		t.Fatal("old uncertainty hidden behind new output")
	}
}
func TestPageKeysScrollRetainedResponse(t *testing.T) {
	m := readyScreen()
	m.records = []record{{id: "one", response: "FIRST LINE\n" + strings.Repeat("middle\n", 30) + "LAST LINE"}}
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
	if m.scroll == 0 {
		t.Fatal("retained response cannot be inspected")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	if m.scroll != 0 {
		t.Fatal("cannot return to newest text")
	}
}

func TestPromptCancelUsesRequestControl(t *testing.T) {
	m := newScreen(Options{Role: config.RoleController})
	m.state.request = requestView{id: "pending"}
	m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	select {
	case <-m.controls.cancelRequest:
	default:
		t.Fatal("pending request cancellation can become idle exit")
	}
	select {
	case <-m.controls.interrupt:
		t.Fatal("request cancel reached idle-role exit channel")
	default:
	}
}

func TestAcceptedEditClearsRejectionNotice(t *testing.T) {
	m := newScreen(Options{})
	m.editing = true
	m.rejectEdit()
	m.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	if strings.Contains(m.notice, "Input rejected") {
		t.Fatal("accepted input still shows old rejection")
	}
}

func TestQueuedPromptSurvivesStatusChangeBeforeAdmission(t *testing.T) {
	const draft = "keep my draft"
	now := time.Now()
	o := Options{Config: config.Default(), Role: config.RoleController}
	o.Config.AgentModels = true
	m := newScreen(o)
	m.mailbox = newMailbox()
	e := testEffects()
	e.now = func() time.Time { return now }
	s := newSession(o, e, m.controls, m.mailbox)
	s.roleCtx = t.Context()
	s.client = &controllerConnection{generate: func(context.Context, *meshv1.InferenceRequest, func(*meshv1.InferenceEvent) error) error { return nil }}
	s.state.phase = running
	w := idleWorker()
	w.Model.Id = o.Config.Model
	s.state.statusAt = now
	s.state.status = &meshv1.GetClusterStatusResponse{Workers: []*meshv1.WorkerInfo{w}}
	s.publish()
	m.Update(observationMsg{})
	m.prompt.SetValue(draft)

	enter := func(model string) {
		t.Helper()
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		requireAction(t, m, action{kind: submit, value: draft, model: model})
		// A queued status observation must not unlock editing or double submit.
		s.publish()
		m.Update(observationMsg{})
		m.Update(tea.PasteMsg{Content: "hidden"})
		if !m.requestBusy() || m.prompt.Value() != draft {
			t.Fatalf("pending draft lost or unlocked: %q busy=%v", m.prompt.Value(), m.requestBusy())
		}
	}
	checkDraft := func(hint string) {
		t.Helper()
		m.Update(observationMsg{})
		if m.prompt.Value() != draft || m.requestBusy() || len(m.records) != 0 || !strings.Contains(m.notice, hint) {
			t.Fatalf("expected unsent draft with %q: %s", hint, m.View().Content)
		}
	}

	enter(w.Model.Id)
	now = now.Add(3 * time.Second)
	s.submit(draft, w.Model.Id)
	checkDraft("current Agent status")
	s.state.statusAt = now
	s.publish()
	m.Update(observationMsg{})
	if m.notice != "" || !m.canSubmit() {
		t.Fatal("status recovery left a stale warning")
	}

	// Recovery can reach the mailbox before the screen sees the rejection.
	enter(w.Model.Id)
	now = now.Add(3 * time.Second)
	s.submit(draft, w.Model.Id)
	s.state.statusAt = now
	s.publish()
	checkDraft("Press Enter to retry")

	enter(w.Model.Id)
	other := idleWorker()
	other.WorkerId, other.Model.Id = "second", config.ReleaseModels()[1].ID
	s.state.status = &meshv1.GetClusterStatusResponse{Workers: []*meshv1.WorkerInfo{other}}
	s.submit(draft, w.Model.Id)
	checkDraft("Wait for this model")
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if !m.canSubmit() || m.notice != "" || m.state.notice != "" {
		t.Fatalf("stale warning after switching models: %s", m.View().Content)
	}

	enter(other.Model.Id)
	s.submit(draft, other.Model.Id)
	m.Update(observationMsg{})
	if m.prompt.Value() != "" || len(m.records) != 1 || m.records[0].prompt != draft {
		t.Fatal("accepted draft did not move into transcript")
	}
	defer s.request.cancel()
	select {
	case <-s.request.done:
	case <-time.After(3 * time.Second):
		t.Fatal("request did not finish")
	}
}

func TestCompletionSummary(t *testing.T) {
	for _, tc := range []struct {
		r    record
		want string
	}{
		{record{first: 200 * time.Millisecond, total: 1200 * time.Millisecond, outputTokens: 51, finish: "length"}, "Complete · First text 200 ms · Total 1.2 s · 51 tokens · 50 tok/s · Stopped at the token limit"},
		{record{first: 40 * time.Millisecond, total: 90 * time.Millisecond, finish: "stop"}, "Complete · First text 40 ms · Total 90 ms"},
		{record{total: 3 * time.Second, outputTokens: 1, finish: "stop"}, "Complete · Total 3.0 s · 1 token"},
	} {
		if got := completion(tc.r); got != tc.want {
			t.Errorf("completion(%+v) = %q, want %q", tc.r, got, tc.want)
		}
	}
}
