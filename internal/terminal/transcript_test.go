package terminal

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"github.com/charmbracelet/x/ansi"
)

func TestAnswerRowsKeepModelTextExact(t *testing.T) {
	m := readyScreen()
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	answer := "# Title\nSome **bold** and `code` text.\n- item one\n  1. nested item\n```go\nfmt.Println(\"hi\")\n```\nAn **unclosed marker"
	for _, live := range []bool{false, true} {
		rows := m.answerRows(answer, live)
		var got []string
		for i, row := range rows {
			text := ansi.Strip(row)
			gutter := "  "
			if i == 0 {
				gutter = "● "
			}
			if !strings.HasPrefix(text, gutter) {
				t.Fatalf("row %d lost its gutter: %q", i, text)
			}
			got = append(got, strings.TrimPrefix(text, gutter))
		}
		want := answer
		if live {
			want += "▍"
		}
		if strings.Join(got, "\n") != want {
			t.Errorf("live=%v changed model text:\n%s", live, strings.Join(got, "\n"))
		}
	}
}

func TestLongAnswerRowsWrapUnderTheirListMarker(t *testing.T) {
	m := readyScreen()
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 24})
	rows := m.answerRows("- "+strings.Repeat("word ", 12), false)
	if len(rows) < 2 {
		t.Fatalf("long item did not wrap: %q", rows)
	}
	for _, row := range rows[1:] {
		if text := ansi.Strip(row); !strings.HasPrefix(text, "    ") || strings.HasPrefix(text, "     ") {
			t.Errorf("wrapped row is not aligned after the marker: %q", text)
		}
	}
	for _, row := range rows {
		if w := ansi.StringWidth(row); w > m.contentWidth() {
			t.Errorf("row is %d cells, wider than %d: %q", w, m.contentWidth(), ansi.Strip(row))
		}
	}
}

func TestOutcomeNamesTheAgentAfterTheResult(t *testing.T) {
	m := readyScreen()
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	for _, tc := range []struct {
		r    record
		want string
	}{
		{record{done: true, worker: "Atlas-1", total: time.Second, finish: "stop"}, "✓ Complete · Agent Atlas-1 · Total 1.0 s"},
		{record{done: true, failure: "no Agent is ready"}, "✗ Failed: no Agent is ready · Send a new prompt to retry."},
		{record{done: true, worker: "Wren-2", cleanup: cleanupConfirmed}, "⊘ Canceled · Agent Wren-2 · cleanup confirmed"},
		{record{done: true, worker: "Wren-2", cleanup: cleanupUnconfirmed}, "! Canceled · Agent Wren-2 · cleanup unconfirmed"},
		{record{done: true, worker: "Wren-2", timedOut: true, cleanup: cleanupConfirmed}, "⊘ Timed out · Agent Wren-2 · cleanup confirmed · Try a shorter prompt."},
	} {
		if got := strings.TrimSpace(ansi.Strip(strings.Join(m.outcomeRows(tc.r, false), "\n"))); got != tc.want {
			t.Errorf("outcome = %q, want %q", got, tc.want)
		}
	}
	if rows := m.outcomeRows(record{worker: "Atlas-1"}, true); rows != nil {
		t.Errorf("a live answer has an outcome row: %q", rows)
	}
}

func TestCompactTimeoutKeepsTheReasonAndPartialAnswer(t *testing.T) {
	m := readyScreen()
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	m.records = []record{{id: "r", worker: "Atlas-1", response: "first line\nlast line", done: true, timedOut: true, cleanup: cleanupUnconfirmed}}
	text := ansi.Strip(m.View().Content)
	if !strings.Contains(text, "Timed out") || !strings.Contains(text, "Cleanup unconfirmed") {
		t.Errorf("compact view hides the interruption:\n%s", text)
	}
	for range 5 {
		m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
		text += "\n" + ansi.Strip(m.View().Content)
	}
	if !strings.Contains(text, "first line") || !strings.Contains(text, "last line") {
		t.Errorf("could not read the partial answer:\n%s", text)
	}
}

func TestLiveStatusShowsAgentTimesAndCancelKey(t *testing.T) {
	m := readyScreen()
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	now := m.state.now
	m.state.request = requestView{id: "r", started: now.Add(-2 * time.Second), firstText: now.Add(-1500 * time.Millisecond)}
	m.records = []record{{id: "r", prompt: "check", response: "partial", worker: "Atlas-1"}}
	text := ansi.Strip(m.View().Content)
	for _, want := range []string{"Generating · Agent Atlas-1 · 2.0 s · first text 500 ms · Esc to cancel", "● partial▍", "› check"} {
		if !strings.Contains(text, want) {
			t.Errorf("live view missing %q:\n%s", want, text)
		}
	}
}

func TestEscCancelsOnlyARunningRequest(t *testing.T) {
	esc := tea.KeyPressMsg{Code: tea.KeyEscape}
	m := readyScreen()
	m.Update(esc)
	select {
	case <-m.controls.cancelRequest:
		t.Fatal("Esc canceled with no request running")
	case <-m.controls.interrupt:
		t.Fatal("Esc interrupted an idle Controller")
	default:
	}
	m.state.request = requestView{id: "r"}
	m.Update(esc)
	select {
	case <-m.controls.cancelRequest:
	default:
		t.Fatal("Esc did not cancel the running request")
	}
}

func TestUpAndDownRecallEarlierPromptsAndKeepTheDraft(t *testing.T) {
	m := readyScreen()
	m.records = []record{{id: "1", prompt: "first", done: true}, {id: "2", prompt: "second", done: true}}
	m.Update(tea.PasteMsg{Content: "draft"})
	up, down := tea.KeyPressMsg{Code: tea.KeyUp}, tea.KeyPressMsg{Code: tea.KeyDown}
	for i, step := range []struct {
		key  tea.KeyPressMsg
		want string
	}{{up, "second"}, {up, "first"}, {up, "first"}, {down, "second"}, {down, "draft"}, {down, "draft"}} {
		m.Update(step.key)
		if got := m.prompt.Value(); got != step.want {
			t.Fatalf("step %d: prompt = %q, want %q", i, got, step.want)
		}
	}
	select {
	case a := <-m.controls.actions:
		t.Fatalf("recall sent %+v", a)
	default:
	}
}

func TestShiftEnterAddsALine(t *testing.T) {
	m := readyScreen()
	m.Update(tea.PasteMsg{Content: "a"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift})
	if got := m.prompt.Value(); got != "a\n" {
		t.Fatalf("prompt = %q, want a new line", got)
	}
	select {
	case a := <-m.controls.actions:
		t.Fatalf("Shift-Enter sent %+v", a)
	default:
	}
	if text := ansi.Strip(m.View().Content); !strings.Contains(text, "Ctrl-J New line") {
		t.Fatalf("footer names Shift-Enter before the terminal reports it:\n%s", text)
	}
	m.Update(tea.KeyboardEnhancementsMsg{Flags: ansi.KittyDisambiguateEscapeCodes})
	if text := ansi.Strip(m.View().Content); !strings.Contains(text, "Shift-Enter New line") {
		t.Fatalf("footer does not name Shift-Enter:\n%s", text)
	}
}

func TestMotionRunsOnlyWhileWorkIsVisible(t *testing.T) {
	m := readyScreen()
	if m.motion() != nil {
		t.Fatal("an idle Controller scheduled animation")
	}
	m.state.request = requestView{id: "r"}
	if m.motion() == nil {
		t.Fatal("a running request has no animation")
	}
	if m.motion() != nil {
		t.Fatal("a second tick was scheduled while one is pending")
	}
	if _, cmd := m.Update(motionMsg(time.Now())); cmd == nil {
		t.Fatal("animation stopped while the request runs")
	}
	m.state.request = requestView{}
	if _, cmd := m.Update(motionMsg(time.Now())); cmd != nil {
		t.Fatal("animation continued after the request ended")
	}
}

func TestWindowTitleNamesTheRole(t *testing.T) {
	if got := readyScreen().View().WindowTitle; got != "Mica Mesh · Controller" {
		t.Fatalf("title = %q", got)
	}
	m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker})
	if got := m.View().WindowTitle; got != "Mica Mesh · Agent" {
		t.Fatalf("title = %q", got)
	}
}

func TestAgentCardSumsUpServingState(t *testing.T) {
	m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.state.phase = running
	m.state.agent.WorkerID = "00000000-0000-0000-0000-000000000001"
	m.state.agent.Membership.ControllerAddress = "127.0.0.1:50051"
	m.state.agent.Report = &meshv1.WorkerReport{RuntimeState: meshv1.RuntimeState_RUNTIME_STATE_READY}
	for _, tc := range []struct {
		registered, active bool
		want               []string
	}{
		{true, false, []string{"● Serving", "Runtime  Ready", "Connected · 127.0.0.1:50051", "Qwen2.5 0.5B"}},
		{false, false, []string{"● Waiting", "Connecting · 127.0.0.1:50051"}},
		{true, true, []string{"● Busy"}},
	} {
		m.state.agent.Membership.Registered, m.state.agent.Report.Active = tc.registered, tc.active
		text := ansi.Strip(m.View().Content)
		for _, want := range tc.want {
			if !strings.Contains(text, want) {
				t.Errorf("registered=%v active=%v: missing %q:\n%s", tc.registered, tc.active, want, text)
			}
		}
	}
}

// The card describes a runtime. File checks, setup, and failed steps leave no
// runtime running, so the Agent stays in its stopped workspace for them.
func TestAgentShowsTheCardOnlyForARuntime(t *testing.T) {
	const failure = "Model setup failed: check prepared model: too many levels of symbolic links; move it aside, then run mica-mesh setup"
	for _, tc := range []struct {
		phase flow
		want  []string
	}{
		{checking, []string{"Checking local files", "/cancel Cancel"}},
		{preparing, []string{"Downloading · 25%", "/cancel Cancel"}},
		{failed, []string{"✗ " + failure, "Use /retry, /doctor, or /roles.", "/retry · /doctor · /roles"}},
		{starting, []string{"● Starting", "Runtime  Starting"}},
	} {
		m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker})
		m.Update(tea.WindowSizeMsg{Width: 180, Height: 40})
		m.state.phase = tc.phase
		m.state.operationBusy = tc.phase != failed
		m.state.progress = setup.Progress{Phase: setup.Downloading, CompletedBytes: 25, TotalBytes: 100}
		if tc.phase == failed {
			m.state.notice = failure + "\nUse /retry, /doctor, or /roles."
		}
		text := ansi.Strip(m.View().Content)
		for _, want := range tc.want {
			if !strings.Contains(text, want) {
				t.Errorf("%v: missing %q:\n%s", tc.phase, want, text)
			}
		}
		if tc.phase == starting {
			continue
		}
		stopped := false
		for _, line := range strings.Split(text, "\n") {
			stopped = stopped || strings.Join(strings.Fields(line), " ") == "Runtime Stopped"
		}
		if !strings.Contains(text, "Agent workspace") || !stopped {
			t.Errorf("%v: left the stopped workspace:\n%s", tc.phase, text)
		}
		for _, reject := range []string{"Waiting for Controller", "Runtime  Failed", "● "} {
			if strings.Contains(text, reject) {
				t.Errorf("%v: shows runtime card text %q:\n%s", tc.phase, reject, text)
			}
		}
		if strings.Count(text, "Model setup failed") > 1 {
			t.Errorf("%v: repeats the failure:\n%s", tc.phase, text)
		}
	}
}

func TestDiagnosisMarksEachCheck(t *testing.T) {
	m := readyScreen()
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.panelKind = diagnosisPanel
	m.state.diagnosis = "configuration · passed\nConfiguration is valid.\n\nruntime port · failed\nPort 8080 is in use.\nUse --runtime-port.\nAgent files · not checked\nThis role needs no model.\n\nDiagnosis timed out. Use /doctor to retry."
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	text := strings.Join(lines, "\n")
	for _, want := range []string{"✓ configuration · passed\n    Configuration is valid.\n", "✗ runtime port · failed\n    Port 8080 is in use.\n    Use --runtime-port.\n", "– Agent files · not checked\n", "\n  Diagnosis timed out. Use /doctor to retry."} {
		if !strings.Contains(text, want) {
			t.Errorf("diagnosis missing %q:\n%s", want, text)
		}
	}
}

func TestPagingReachesTheOldestRequestAndReturns(t *testing.T) {
	m := readyScreen()
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 24})
	for i := range 6 {
		m.records = append(m.records, record{id: string(rune('a' + i)), prompt: "prompt " + string(rune('A'+i)), response: "line\nend", done: true, total: time.Second})
	}
	visible := func() string { return ansi.Strip(m.View().Content) }
	if text := visible(); !strings.Contains(text, "› prompt F") || strings.Contains(text, "› prompt A") {
		t.Fatalf("the newest request is not at the bottom:\n%s", text)
	}
	for range 20 {
		m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
	}
	if text := visible(); !strings.Contains(text, "› prompt A") {
		t.Fatalf("Page Up did not reach the oldest request:\n%s", text)
	}
	for range 40 {
		m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	}
	if text := visible(); !strings.Contains(text, "› prompt F") {
		t.Fatalf("Page Down did not return to the newest request:\n%s", text)
	}
}

func TestLiveCursorNeverWidensARow(t *testing.T) {
	m := readyScreen()
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 24})
	full := strings.Repeat("x", m.contentWidth()-2) // Fills the row after the gutter.
	for _, answer := range []string{full, full + "\n" + full, "short"} {
		for _, row := range m.answerRows(answer, true) {
			if w := ansi.StringWidth(row); w > m.contentWidth() {
				t.Fatalf("row is %d cells, wider than %d: %q", w, m.contentWidth(), ansi.Strip(row))
			}
		}
	}
}
