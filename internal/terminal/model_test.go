package terminal

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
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
	if text := m.View().Content; !strings.Contains(text, "Unavailable") || strings.Contains(text, "1 ready") || strings.Contains(text, "Enter Send") {
		t.Fatalf("mismatched Agent invited a prompt: %s", text)
	}
}
func TestControllerShowsLiveAgentsAndNeverSubmitsInference(t *testing.T) {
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
	large.State = meshv1.WorkerState_WORKER_STATE_BUSY
	update(small, large)
	m.Update(tea.PasteMsg{Content: "private prompt"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	v := m.View()
	for _, want := range []string{models[0].Name, models[1].Name, "1 ready", "1 busy", "mica-mesh connect", "A Agents", "U Usage", "L Logs"} {
		if !strings.Contains(v.Content, want) {
			t.Errorf("missing %q on dashboard: %s", want, v.Content)
		}
	}
	if len(m.controls.actions) != 0 || v.Cursor != nil || strings.Contains(v.Content, "prompt") {
		t.Fatal("dashboard accepted a prompt")
	}
	update(small)
	if strings.Contains(m.View().Content, models[1].Name) {
		t.Fatal("dashboard kept a disconnected Agent")
	}
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	for key, panel := range map[string]panelKind{"a": agentsPanel, "u": usagePanel, "l": logsPanel} {
		typeKeys(m, key)
		if m.panelKind != panel || !strings.Contains(m.View().Content, "Esc Back") {
			t.Errorf("%s: %s", key, m.View().Content)
		}
		m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	}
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
