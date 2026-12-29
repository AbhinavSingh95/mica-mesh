package terminal

import (
	"fmt"
	"image/color"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/AbhinavSingh95/mica-mesh/internal/app"
	"github.com/AbhinavSingh95/mica-mesh/internal/background"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/discovery"
	"github.com/AbhinavSingh95/mica-mesh/internal/hardware"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"github.com/charmbracelet/x/ansi"
)

func TestNarrowControllerShowsCopyableAgentCommand(t *testing.T) {
	m := readyScreen()
	m.state.status.Workers = nil
	m.state.endpoint = "192.0.2.17:50051"
	m.state.cfg.Model = config.ReleaseModels()[1].ID
	for _, width := range []int{40, 60, 80} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 12})
		m.activateCommand("agents")
		text := ansi.Strip(m.View().Content)
		var lines []string
		for _, line := range strings.Split(text, "\n") {
			lines = append(lines, strings.TrimSpace(line))
		}
		command := strings.ReplaceAll(strings.Join(lines, "\n"), "\\\n", "")
		if !strings.Contains(command, "mica-mesh agent --controller-address 192.0.2.17:50051 --model "+m.state.cfg.Model) || !strings.Contains(text, "/start") || strings.Contains(text, "Enter a prompt") {
			t.Fatalf("width %d broke the Agent instructions: %s", width, text)
		}
	}
}

func TestControllerReviewKeepsSelectionAndNetworkWarningVisible(t *testing.T) {
	for _, size := range [][2]int{{40, 12}, {60, 24}, {80, 24}, {350, 84}} {
		m := newScreen(Options{Config: config.Default(), Role: config.RoleController, GuidedSetup: true})
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m.state.step = connectionStep
		typeKeys(m, "r")
		if text := ansi.Strip(m.View().Content); !strings.Contains(text, "› This device only") || strings.Contains(text, "Remote") || len(m.controls.actions) != 0 {
			t.Fatalf("unexpected Controller connection choices: %s", text)
		}
		m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		requireAction(t, m, action{kind: setConnection, network: app.LAN})
		m.state.step, m.state.phase = reviewStep, choosingNetwork
		m.state.interfaces = []discovery.InterfaceAddress{{Name: "en0", IPv4: "192.0.2.1"}, {Name: "en1", IPv4: "192.0.2.2"}}
		m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		m.Update(tea.KeyPressMsg{Code: tea.KeyF1})
		m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		text := ansi.Strip(m.View().Content)
		for _, want := range []string{"trusted lan", "› 192.0.2.2", "l start on lan", "esc back"} {
			if !strings.Contains(strings.ToLower(text), want) {
				t.Errorf("%v: missing %q on LAN review: %s", size, want, text)
			}
		}
		typeKeys(m, "l")
		requireAction(t, m, action{kind: chooseInterface, value: "192.0.2.2"})
	}
}

func TestRoleAndAgentActionsStayTogether(t *testing.T) {
	for _, size := range []tea.WindowSizeMsg{
		{Width: 40, Height: 12}, {Width: 60, Height: 24}, {Width: 80, Height: 24},
		{Width: 210, Height: 84}, {Width: 350, Height: 84},
	} {
		m := newScreen(Options{Config: config.Default()})
		m.Update(size)
		// Read the first terminal-sized block. A control at the far edge of a
		// desktop window is easy to miss even if it exists in the full output.
		firstBlock := func() string {
			lines := strings.Split(ansi.Strip(m.View().Content), "\n")
			lines = lines[:min(20, len(lines))]
			for i, line := range lines {
				lines[i] = ansi.Truncate(line, 80, "")
			}
			return strings.Join(lines, "\n")
		}
		picker := firstBlock()
		for _, want := range []string{"Controller", "Agent", "Enter Open"} {
			if !strings.Contains(picker, want) {
				t.Errorf("%v: missing %q:\n%s", size, want, picker)
			}
		}
		if strings.Contains(picker, "press R") || strings.Contains(picker, "Remote?") {
			t.Errorf("picker offers an Agent-only shortcut:\n%s", picker)
		}
		m.state.role, m.state.phase = config.RoleWorker, idle
		for _, step := range []struct {
			step setupStep
			want []string
		}{
			{modelStep, []string{"Choose a model", "1 of 3", "Qwen2.5 0.5B", "491.4 MB", "Qwen2.5 1.5B", "1.12 GB", "Qwen2.5 Coder 7B", "4.68 GB", "Fit unknown", "P Save profile", "Enter Continue", "Esc Back"}},
			{connectionStep, []string{"Where is the Controller?", "2 of 3", "This device only", "Private LAN or remote", "Open LAN", "[R]", "Enter Continue", "Esc Back"}},
			{reviewStep, []string{"Review setup", "3 of 3", "Stopped", "Qwen2.5 0.5B", "Local network", "Start serving", "Esc Back"}},
		} {
			m.state.step = step.step
			m.state.modelPrepared = step.step == reviewStep
			text := firstBlock()
			for _, hint := range step.want {
				if !strings.Contains(text, hint) {
					t.Errorf("%v: missing %q:\n%s", size, hint, text)
				}
			}
		}
		m.state.network = app.Remote
		m.state.enrolment.info.Address = "mesh.example.org:5443"
		m.state.phase, m.state.modelPrepared = awaitingConsent, false
		m.state.download = setup.ModelDownload(setup.Layout{})
		review := firstBlock()
		for _, want := range []string{"491.4 MB", "Y Prepare model", "D File details", "Esc Back"} {
			if !strings.Contains(review, want) {
				t.Errorf("%v: missing %q:\n%s", size, want, review)
			}
		}
		if strings.Contains(review, "[A]") || strings.Contains(review, "Check files") || strings.Contains(review, "Start serving") {
			t.Errorf("%v: conflicting review actions:\n%s", size, review)
		}
		m.state.phase = idle
		m.state.step = connectionStep
		typeKeys(m, "R")
		requireAction(t, m, action{kind: setConnection, network: app.Remote})
	}
}

func TestModelPickerShowsFileState(t *testing.T) {
	models := config.ReleaseModels()
	for _, guided := range []bool{true, false} {
		m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker, GuidedSetup: guided})
		m.state.modelFiles = map[string]bool{models[0].ID: true, models[1].ID: false}
		if !guided {
			m.activateCommand("model")
		}
		for _, width := range []int{40, 80} {
			m.Update(tea.WindowSizeMsg{Width: width, Height: 24})
			text := ansi.Strip(m.View().Content)
			download := "Download 1.12 GB"
			if width == 40 {
				download = "↓ 1.12 GB"
			}
			for i, want := range []string{"Downloaded", download, "Check file"} {
				_, row, ok := strings.Cut(text, models[i].Name)
				row, _, _ = strings.Cut(row, "\n")
				if !ok || !strings.Contains(row, want) {
					t.Errorf("missing %q for %s:\n%s", want, models[i].Name, text)
				}
			}
		}
	}
}

func TestModelPreviewUsesOnlySavedInventory(t *testing.T) {
	cfg := config.Default()
	cfg.ContextTokens = 2048 // The fixed size must not carry over to Coder.
	m := newScreen(Options{Config: cfg, Role: config.RoleWorker, GuidedSetup: true})
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	typeKeys(m, "90")
	check := func(want string) {
		t.Helper()
		text := ansi.Strip(m.View().Content)
		for _, part := range []string{"› Qwen2.5 Coder 7B", "←/→ Context", "Auto", want, "Enter Continue"} {
			if !strings.Contains(text, part) {
				t.Fatalf("missing %q:\n%s", part, text)
			}
		}
		if m.state.cfg.Model != config.Default().Model || len(m.controls.actions) != 0 {
			t.Fatal("preview changed the model or started an operation")
		}
	}
	check("Fit unknown")
	ram, unified := uint64(8<<30), true
	m.state.profile.OS = "darwin"
	m.state.profile.MetalBudgetBytes = 5 << 30
	m.state.profile.Hardware = &meshv1.HardwareInfo{Architecture: "arm64", RamBytes: &ram, UnifiedMemory: &unified}
	check("Memory may be tight")
	ram = 24 << 30
	m.state.profile.MetalBudgetBytes = 18 << 30
	check("All models likely fit")
	typeKeys(m, "p")
	requireAction(t, m, action{kind: profileMachine})
	m.state.phase, m.state.operationBusy = profiling, true
	if text := ansi.Strip(m.View().Content); !strings.Contains(text, "› Qwen2.5 Coder 7B") || !strings.Contains(text, "Saving hardware profile") || strings.Contains(text, "Enter Continue") {
		t.Fatalf("lost the highlighted model while profiling:\n%s", text)
	}
	m.state.phase, m.state.operationBusy = idle, false
	check("All models likely fit")
	typeKeys(m, "3")
	requireAction(t, m, action{kind: selectModel, value: "qwen2.5-coder-7b-instruct-q4_k_m"})
	m.state.step = noGuide
	typeKeys(m, "m")
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if text := ansi.Strip(m.View().Content); !strings.Contains(text, "All models likely fit") || !strings.Contains(text, "~32768 tokens") {
		t.Fatalf("model panel hides preview:\n%s", text)
	}
}

func TestContextSelectionAppliesOnlyOnEnter(t *testing.T) {
	cfg := config.Default()
	coder := config.ReleaseModels()[2]
	cfg.Model, cfg.ModelDescriptor = coder.ID, coder.Model
	m := newScreen(Options{Config: cfg, Role: config.RoleWorker, GuidedSetup: true})
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	if text := ansi.Strip(m.View().Content); !strings.Contains(text, "32768 tokens") || m.state.cfg.ContextTokens != 0 || len(m.controls.actions) != 0 {
		t.Fatalf("context preview changed settings or is missing:\n%s", text)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	requireAction(t, m, action{kind: selectModel, value: coder.ID, contextTokens: 16384})
}

func TestAppSetupShowsOnlyApplicationEndpoint(t *testing.T) {
	m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker, Network: app.Remote})
	typeKeys(m, "a")
	if !strings.Contains(m.View().Content, "/enrol") {
		t.Fatal("missing invitation guidance")
	}
	info := &m.state.enrolment.info
	info.Address = "mesh.example.org:5443"
	if text := ansi.Strip(m.View().Content); !strings.Contains(text, "Ask the owner") || strings.Contains(text, "https://") {
		t.Fatalf("older credentials require the owner to supply the HTTPS address: %s", text)
	}
	info.APIBaseURL = "https://mesh.example.org:9443/v1"
	m.state.phase = running
	m.state.agent.Requests.LastID = "last-request-id"
	text := ansi.Strip(m.View().Content)
	for _, want := range []string{"API details", "Base URL", info.APIBaseURL + "/chat/completions", m.state.cfg.Model, "API key", "Ask the Controller owner.", m.state.agent.Requests.LastID} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	if strings.Count(text, info.APIBaseURL) != 2 || strings.Contains(text, ":5443") || strings.Contains(text, ":8080") || len(m.controls.actions) != 0 {
		t.Fatal("app setup exposed another service or started an operation")
	}

	m = readyScreen()
	m.state.apiBaseURL = "http://127.0.0.1:12345/v1"
	typeKeys(m, "/api")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	text = ansi.Strip(m.View().Content)
	if !strings.Contains(text, m.state.apiBaseURL) || !strings.Contains(text, m.state.cfg.Model) || strings.Contains(text, "key") {
		t.Fatalf("missing local app settings:\n%s", text)
	}
}

func TestAPIShortcutsFollowLiveModels(t *testing.T) {
	m := readyScreen()
	m.state.cfg.AgentModels = true
	base := "http://127.0.0.1:8081/v1"
	m.state.apiBaseURL = base
	coder := idleWorker()
	coder.Model.Id = config.ReleaseModels()[2].ID
	coder.Model.ContextTokens = 32768
	m.state.status.Workers[0].Model.ContextTokens = 2048
	coder.State = meshv1.WorkerState_WORKER_STATE_BUSY
	m.state.status.Workers = append(m.state.status.Workers, coder)
	m.activateCommand("api")
	text := ansi.Strip(m.View().Content)
	for _, want := range []string{"[B] Copy", "[C] Copy", "2048 tokens", "32768 tokens", "128 KiB input", "[2] Copy", "16 KiB input", "512 output tokens"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q:\n%s", want, text)
		}
	}
	for key, want := range map[rune]string{'b': base, 'C': base + "/chat/completions", '1': m.state.cfg.Model, '2': coder.Model.Id} {
		_, cmd := m.Update(tea.KeyPressMsg{Code: key, Text: string(key)})
		if cmd == nil || fmt.Sprint(cmd()) != want {
			t.Errorf("copy %c did not target %q", key, want)
		}
	}
	m.state.status.Workers = nil
	if _, cmd := m.Update(tea.KeyPressMsg{Code: '1', Text: "1"}); cmd != nil {
		t.Fatal("inactive model was still copyable")
	}
	if text := ansi.Strip(m.View().Content); !strings.Contains(text, "Waiting for Agents") || strings.Contains(text, "[1] Copy") {
		t.Fatal(text)
	}
	if len(m.controls.actions) != 0 {
		t.Fatal("copying settings changed serving state")
	}
}

func TestCompactAPISettings(t *testing.T) {
	m := readyScreen()
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	m.state.apiBaseURL = "http://127.0.0.1:8081/v1"
	m.activateCommand("api")
	text := ansi.Strip(m.View().Content)
	for _, want := range []string{"[B] Copy", "[1] Copy", "PgUp/PgDn", "Esc Back"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q:\n%s", want, text)
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	if text := ansi.Strip(m.View().Content); !strings.Contains(text, "[C] Copy") {
		t.Fatal(text)
	}
	typeKeys(m, "c")
	if text := ansi.Strip(m.View().Content); !strings.Contains(text, "Copy requested") || !strings.Contains(text, "Esc Back") {
		t.Fatal(text)
	}
}

func TestReviewPanelsReturnWithoutApprovingSetup(t *testing.T) {
	m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker, Network: app.Remote})
	m.state.step, m.state.phase = reviewStep, awaitingConsent
	m.state.download = setup.ModelDownload(setup.Layout{})
	m.state.enrolment.info.Address = "mesh.example.org:5443"
	m.state.enrolment.info.APIBaseURL = "https://mesh.example.org:8443/v1"
	m.Update(tea.WindowSizeMsg{Width: 350, Height: 84})
	for _, panel := range []struct{ key, content string }{
		{"d", m.state.download.URL}, {"A", m.state.enrolment.info.APIBaseURL + "/chat/completions"},
	} {
		typeKeys(m, panel.key)
		text := ansi.Strip(m.View().Content)
		if !strings.Contains(text, panel.content) || !strings.Contains(text, "Esc Back") || strings.Contains(text, "Y Prepare") {
			t.Fatalf("missing details or misleading controls: %s", text)
		}
		if strings.Contains(text, "PgUp") || strings.Count(strings.SplitN(text, "Esc Back", 2)[0], "\n") > 23 {
			t.Fatalf("controls detached from settings in a tall terminal: %s", text)
		}
		typeKeys(m, "y")
		m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		if !strings.Contains(ansi.Strip(m.View().Content), "Y Prepare model") || len(m.controls.actions) != 0 {
			t.Fatal("viewing details changed the pending choice")
		}
	}
	typeKeys(m, "y")
	requireAction(t, m, action{kind: consent})
}

func TestStoppedAgentShowsContextOverride(t *testing.T) {
	cfg := config.Default()
	coder := config.ReleaseModels()[2]
	cfg.Model, cfg.ModelDescriptor, cfg.ContextTokens = coder.ID, coder.Model, 32768
	m := newScreen(Options{Config: cfg, Role: config.RoleWorker, Network: app.Remote})
	for _, test := range []struct {
		width, height int
		want          string
	}{{80, 24, "32768 tokens"}, {40, 12, "32K"}} {
		m.Update(tea.WindowSizeMsg{Width: test.width, Height: test.height})
		text := ansi.Strip(m.View().Content)
		if !strings.Contains(text, test.want) || !strings.Contains(text, "[M] Model") || !strings.Contains(text, "[S] Start") {
			t.Fatalf("stopped Agent hides selection or action:\n%s", text)
		}
	}
}

func TestLiveAgentExplainsAutomaticContext(t *testing.T) {
	cfg := config.Default()
	coder := config.ReleaseModels()[2]
	cfg.Model, cfg.ModelDescriptor = coder.ID, coder.Model
	m := newScreen(Options{Config: cfg, Role: config.RoleWorker, Network: app.Remote})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.state.phase = running
	m.state.agent.Membership.Registered = true
	m.state.agent.ContextTokens = 8192
	m.state.agent.StartPressure = hardware.PressureWarning
	if text := ansi.Strip(m.View().Content); !strings.Contains(text, "8192 tokens") || !strings.Contains(text, "memory pressure at startup") {
		t.Fatalf("unexpected automatic context:\n%s", text)
	}
	m.state.cfg.ContextTokens = 8192
	if text := ansi.Strip(m.View().Content); strings.Contains(text, "Auto used") {
		t.Fatalf("explicit context shown as automatic:\n%s", text)
	}
}

func TestRemoteWorkspaceAndRequestDetails(t *testing.T) {
	cfg := config.Default()
	cfg.ControllerAddress = "lan.example.org:50051"
	m := newScreen(Options{Config: cfg, Role: config.RoleWorker, Network: app.Remote})
	m.state.enrolment.problem = "No saved credential. Ask the owner for an invitation file."
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	if text := ansi.Strip(m.View().Content); !strings.Contains(text, "[Enter] Join a Controller") || strings.Contains(text, "[S] Start") {
		t.Fatalf("remote first step: %s", text)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.editing || m.input != enrolAgent || len(m.controls.actions) != 0 {
		t.Fatal("Enter should open the invitation editor without starting work")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.state.enrolment.problem = ""
	info := &m.state.enrolment.info
	info.Address, info.ExpiresAt = "mesh.example.org:5443", time.Now().AddDate(1, 0, 0)
	if text := ansi.Strip(m.View().Content); strings.Contains(text, "[A]") || !strings.Contains(text, info.Address) || strings.Contains(text, "[R] Use a remote Controller") {
		t.Fatalf("saved remote workspace has the wrong connection controls:\n%s", text)
	}
	if text := ansi.Strip(m.statusView()); !strings.Contains(text, info.Address) || strings.Contains(text, "lan.example.org") || !strings.Contains(text, "Ask the owner") {
		t.Fatalf("existing credential with unknown HTTPS port: %s", text)
	}
	m.state.phase = running
	m.state.statusAt = m.state.now
	m.state.agent.Report = &meshv1.WorkerReport{RuntimeState: meshv1.RuntimeState_RUNTIME_STATE_READY}
	m.state.agent.Membership.Registered = true
	if text := ansi.Strip(m.View().Content); !strings.Contains(text, "[A] API details") {
		t.Fatalf("older enrolment lost the API shortcut: %s", text)
	}
	info.APIBaseURL = "https://mesh.example.org:9443/v1"
	r := &m.state.agent.Requests
	r.Succeeded, r.Finished, r.LastDuration, r.LastEnd = 1, 2, 230*time.Millisecond, m.state.now
	r.LastID = "00000000-0000-4000-8000-000000000001"
	for _, size := range []tea.WindowSizeMsg{{Width: 40, Height: 12}, {Width: 60, Height: 24}, {Width: 80, Height: 24}} {
		m.Update(size)
		text := ansi.Strip(m.View().Content)
		if strings.Contains(text, ":5443") || m.roomy() && !strings.Contains(text, "mica-mesh connect") {
			t.Fatalf("unexpected app handoff:\n%s", text)
		}
		for _, want := range []string{"1 of 2 successful", "230 ms", "[A] API details", "/ Commands", "Ctrl-C Exit"} {
			if !strings.Contains(text, want) {
				t.Fatalf("%v: running Agent missing %q: %s", size, want, text)
			}
		}
	}
	typeKeys(m, "A")
	if text := ansi.Strip(m.View().Content); !strings.Contains(text, info.APIBaseURL) || !strings.Contains(text, cfg.Model) {
		t.Fatalf("shortcut did not show the app settings: %s", text)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if !strings.Contains(ansi.Strip(m.View().Content), "Serving") || len(m.controls.actions) != 0 {
		t.Fatal("inspecting API details interrupted the serving Agent")
	}
	m.activateCommand("status")
	text := ansi.Strip(m.View().Content)
	for _, want := range []string{info.Address, info.APIBaseURL, cfg.Model, r.LastID, "Credential expiry"} {
		if !strings.Contains(text, want) {
			t.Errorf("remote status missing %q: %s", want, text)
		}
	}
	if strings.Contains(text, "Agent listen") || strings.Contains(text, "lan.example.org") {
		t.Errorf("LAN configuration leaked into remote status: %s", text)
	}
}

func TestAgentWorkspaceShowsStorageAndCompactNextAction(t *testing.T) {
	m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker})
	m.state.profilePath = filepath.Join("/private/owned-data", setup.HardwareProfileFilename)
	if text := ansi.Strip(m.statusView()); !strings.Contains(text, "Managed directory") || !strings.Contains(text, "/private/owned-data") {
		t.Fatalf("status does not identify owned storage: %s", text)
	}
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	text := ansi.Strip(m.View().Content)
	for _, want := range []string{"[Enter] Prepare files", "[M] Model", "Stopped", "/ Commands"} {
		if !strings.Contains(text, want) {
			t.Errorf("compact workspace hides %q: %s", want, text)
		}
	}
}

func TestProfileAndModelDetailsKeepUnknownsAndEscapeExternalText(t *testing.T) {
	m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker})
	m.state.profile = setup.HardwareProfile{Schema: 1, OS: "darwin", CapturedAt: time.Unix(1, 0), Hardware: &meshv1.HardwareInfo{Hostname: "host\x1b[2J", Architecture: "arm64"}}
	m.state.profilePath = "/owned/profile.json"
	profile := ansi.Strip(m.profileView())
	for _, want := range []string{"Unknown", "arm64", "/owned/profile.json", "inventory", "/setup"} {
		if !strings.Contains(profile, want) {
			t.Errorf("profile missing %q: %s", want, profile)
		}
	}
	if strings.Contains(m.profileView(), "\x1b[2J") {
		t.Fatal("profile retained terminal control bytes")
	}
	model := ansi.Strip(m.modelView())
	if !strings.Contains(model, "Not checked") || strings.Contains(model, "Runtime  Ready") {
		t.Fatalf("model details imply unverified readiness: %s", model)
	}
	m.state.modelPrepared = true
	if !strings.Contains(ansi.Strip(m.modelView()), "readiness is checked at /start") {
		t.Fatal("model details do not distinguish files from runtime readiness")
	}
}

func TestRoleChromeAdaptsColorWithoutChangingMeaning(t *testing.T) {
	for _, role := range []config.Role{0, config.RoleController, config.RoleWorker} {
		m := newScreen(Options{Config: config.Default(), Role: role})
		m.Update(tea.BackgroundColorMsg{Color: color.Black})
		dark := m.View().Content
		m.Update(tea.BackgroundColorMsg{Color: color.White})
		light := m.View().Content
		colored := regexp.MustCompile(`\x1b\[[0-9;]*38[;:]`)
		if !colored.MatchString(dark) || !colored.MatchString(light) || dark == light {
			t.Errorf("role %v has no adaptive color", role)
		}
		if ansi.Strip(dark) != ansi.Strip(light) {
			t.Errorf("role %v changed meaning with background", role)
		}
	}
}

func TestControllerDistinguishesAgentsOnTheSameHost(t *testing.T) {
	m := readyScreen()
	a, b := idleWorker(), idleWorker()
	for _, w := range []*meshv1.WorkerInfo{a, b} {
		w.Model.Id = m.state.cfg.Model
		w.Hardware = &meshv1.HardwareInfo{Hostname: "Mac.lan"}
	}
	a.Endpoint, b.Endpoint = "127.0.0.1:50052", "127.0.0.1:50057"
	m.state.status.Workers = []*meshv1.WorkerInfo{a, b}
	m.activateCommand("agents")
	text := ansi.Strip(m.View().Content)
	for _, want := range []string{a.Endpoint, b.Endpoint, "2 ready"} {
		if !strings.Contains(text, want) {
			t.Errorf("Agent identity or capacity missing %q:\n%s", want, text)
		}
	}
}

func TestAgentShowsDistinctRuntimeAndMembershipEndpoints(t *testing.T) {
	m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker})
	m.state.phase = running
	m.state.statusAt = m.state.now
	m.activateCommand("status")
	m.state.cfg.RuntimePort = 8081
	m.state.agent.Endpoint = "127.0.0.1:50057"
	m.state.agent.Membership.ControllerAddress = "127.0.0.1:50051"
	m.state.agent.Membership.Registered = true
	m.state.agent.Report = &meshv1.WorkerReport{RuntimeState: meshv1.RuntimeState_RUNTIME_STATE_READY}
	text := ansi.Strip(m.View().Content)
	for _, want := range []string{"127.0.0.1:50057", "127.0.0.1:8081", "127.0.0.1:50051", "Connected"} {
		if !strings.Contains(text, want) {
			t.Errorf("Agent endpoint/state missing %q:\n%s", want, text)
		}
	}
}

func TestDownloadProgressReportsMeasuredBytes(t *testing.T) {
	m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker})
	m.state.phase = preparing
	m.state.progress = setup.Progress{Phase: setup.Downloading, CompletedBytes: 25000000, TotalBytes: 100000000}
	text := ansi.Strip(m.View().Content)
	for _, want := range []string{"25%", "25.0", "100.0", "MB"} {
		if !strings.Contains(text, want) {
			t.Errorf("measured progress missing %q:\n%s", want, text)
		}
	}
	m.state.progress.CompletedBytes = 99999999
	if strings.Contains(ansi.Strip(m.View().Content), "100%") {
		t.Fatal("incomplete download displayed 100 percent")
	}
	// Verification is separate work: downloaded bytes must not imply readiness.
	m.state.progress.Phase = setup.Verifying
	text = ansi.Strip(m.View().Content)
	if !strings.Contains(text, "Verifying") || strings.Contains(text, "Runtime  Ready") {
		t.Fatalf("verification presented as readiness:\n%s", text)
	}
}

func TestActivityChangesOnlyWhileWorkIsPending(t *testing.T) {
	m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker})
	m.state.phase = checking
	m.state.now = time.Unix(100, 0)
	before := m.View().Content
	m.state.now = m.state.now.Add(250 * time.Millisecond)
	if before == m.View().Content {
		t.Error("pending startup has no activity feedback")
	}
	m.state.phase = running
	m.state.agent.Membership.Registered = true
	m.state.agent.Report = &meshv1.WorkerReport{RuntimeState: meshv1.RuntimeState_RUNTIME_STATE_READY}
	before = m.View().Content
	m.state.now = m.state.now.Add(250 * time.Millisecond)
	if before != m.View().Content {
		t.Error("idle ready screen animates without work")
	}
}

func TestStyledEditorCursorTracksUnicodeAndResize(t *testing.T) {
	for _, size := range [][2]int{{40, 12}, {52, 18}, {80, 24}, {110, 32}, {240, 60}} {
		m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker})
		m.editing = true
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m.prompt.SetValue("hello 世界")
		v := m.View()
		if v.Cursor == nil {
			t.Fatalf("%v has no cursor", size)
		}
		lines := strings.Split(ansi.Strip(v.Content), "\n")
		if v.Cursor.Y < 0 || v.Cursor.Y >= len(lines) {
			t.Fatalf("%v cursor outside frame: %+v", size, v.Cursor)
		}
		line := lines[v.Cursor.Y]
		index := strings.Index(line, "hello 世界")
		if index < 0 || v.Cursor.X != lipgloss.Width(line[:index]+"hello 世界") {
			t.Errorf("%v cursor does not follow visible text: %+v line=%q", size, v.Cursor, line)
		}
		if lipgloss.Width(v.Content) > size[0] || lipgloss.Height(v.Content) > size[1] {
			t.Errorf("%v frame overflow", size)
		}
	}
}

func readyScreen() *screen {
	m := newScreen(Options{Config: config.Default(), Role: config.RoleController})
	m.state.phase = running
	m.state.statusAt = m.state.now
	w := idleWorker()
	w.Model.Id = m.state.cfg.Model
	m.state.status = &meshv1.GetClusterStatusResponse{Workers: []*meshv1.WorkerInfo{w}}
	return m
}

func TestDiagnosisKeepsCurrentHealthAndExpiresOldStatus(t *testing.T) {
	for _, role := range []config.Role{config.RoleController, config.RoleWorker} {
		m := readyScreen()
		m.state.role = role
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		m.state.agent.Report = &meshv1.WorkerReport{RuntimeState: meshv1.RuntimeState_RUNTIME_STATE_READY}
		m.panelKind = diagnosisPanel
		m.state.diagnosis = "configuration · passed"
		if text := ansi.Strip(m.View().Content); !strings.Contains(text, "Ready") || !strings.Contains(text, "configuration · passed") {
			t.Fatalf("diagnosis lost health or checks: %s", text)
		}
		if role == config.RoleWorker {
			m.state.agent.Report = &meshv1.WorkerReport{RuntimeState: meshv1.RuntimeState_RUNTIME_STATE_UNHEALTHY, LastError: "runtime health check failed"}
			if text := ansi.Strip(m.View().Content); !strings.Contains(text, "Runtime  Failed") || !strings.Contains(text, "runtime health check failed") || strings.Contains(text, "Ready") {
				t.Fatalf("diagnosis hid a runtime failure: %s", text)
			}
			m.state.agent.Report = &meshv1.WorkerReport{RuntimeState: meshv1.RuntimeState_RUNTIME_STATE_READY}
		}
		m.state.now = m.state.now.Add(3 * time.Second)
		if text := ansi.Strip(m.View().Content); !strings.Contains(text, "Unavailable") || strings.Contains(text, "Ready") {
			t.Fatalf("diagnosis kept stale readiness: %s", text)
		}
		m.state.statusAt = m.state.now
		m.state.phase = failed
		m.state.notice = "listen: address already in use; choose another port"
		if text := ansi.Strip(m.View().Content); !strings.Contains(text, "Failed") || !strings.Contains(text, "address already in use") || strings.Contains(text, "Ready") {
			t.Fatalf("diagnosis hid a startup failure: %s", text)
		}
	}
}

func TestRolePanelsFitSmallAndLargeTerminals(t *testing.T) {
	for _, size := range [][2]int{{40, 12}, {52, 18}, {60, 24}, {80, 24}, {110, 32}, {240, 60}} {
		for _, role := range []config.Role{config.RoleController, config.RoleWorker} {
			for _, panel := range []string{"roles", "network", "consent", "download", "help", "diagnosis", "edit", "running", "failed"} {
				t.Run(fmt.Sprintf("%v/%v/%s", size, role, panel), func(t *testing.T) {
					m := newScreen(Options{Config: config.Default(), Role: role})
					m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
					m.state.phase = running
					switch panel {
					case "roles":
						m.state.phase = picking
					case "network":
						m.state.phase = choosingNetwork
						m.state.interfaces = []discovery.InterfaceAddress{{Name: "en0", IPv4: "192.168.1.20"}}
					case "consent":
						m.state.phase = awaitingConsent
						m.state.download = setup.Download{ID: "model", URL: "https://example.com/" + strings.Repeat("model/", 30), Path: "/model.gguf", SizeBytes: 100000000}
					case "download":
						m.state.phase = preparing
						m.state.progress = setup.Progress{Phase: setup.Downloading, CompletedBytes: 25000000, TotalBytes: 100000000}
					case "help":
						m.panelKind = helpPanel
					case "diagnosis":
						m.panelKind = diagnosisPanel
						m.diagnostics = strings.Repeat("Diagnostic information\n", 40)
					case "edit":
						m.editing = true
						m.prompt.SetValue("127.0.0.1:50051")
					case "failed":
						m.state.phase = failed
						m.state.notice = strings.Repeat("Failure details ", 30) + "F5 Retry"
					}
					v := m.View()
					if lipgloss.Width(v.Content) > size[0] || lipgloss.Height(v.Content) > size[1] {
						t.Fatalf("frame overflow: %dx%d\n%s", lipgloss.Width(v.Content), lipgloss.Height(v.Content), v.Content)
					}
					text := ansi.Strip(v.Content)
					if !strings.Contains(text, "Ctrl-C") && !strings.Contains(text, "Back") && !strings.Contains(text, "F3 Roles") {
						t.Fatalf("exit or back action hidden:\n%s", text)
					}
					if panel == "download" && role == config.RoleWorker && !strings.Contains(text, "25%") {
						t.Fatalf("download progress hidden:\n%s", text)
					}
				})
			}
		}
	}
}

func TestEditorCursorFollowsWrappedAndMultilineText(t *testing.T) {
	for _, value := range []string{strings.Repeat("世界", 50) + "END", "first line\nsecond line\nEND"} {
		m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker})
		m.editing = true
		m.Update(tea.PasteMsg{Content: value})
		for _, size := range [][2]int{{80, 24}, {40, 12}, {110, 32}, {240, 60}} {
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			v := m.View()
			if v.Cursor == nil {
				t.Fatalf("%v has no cursor", size)
			}
			lines := strings.Split(ansi.Strip(v.Content), "\n")
			line := lines[v.Cursor.Y]
			index := strings.Index(line, "END")
			if index < 0 || v.Cursor.X != lipgloss.Width(line[:index]+"END") {
				t.Fatalf("%v cursor left visible insertion point: %+v line=%q editor=%+v\n%s\nEditor:\n%s", size, v.Cursor, line, m.prompt.Cursor(), v.Content, m.prompt.View())
			}
		}
	}
}

func TestComposerGrowsWithInputAndKeepsOnePromptMarker(t *testing.T) {
	m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker})
	m.editing = true
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	if m.prompt.Height() != 1 {
		t.Fatalf("empty composer uses %d rows, want one", m.prompt.Height())
	}
	m.Update(tea.PasteMsg{Content: "first line\nsecond line\nthird line"})
	if m.prompt.Height() != 3 || strings.Count(ansi.Strip(m.prompt.View()), "›") != 1 {
		t.Fatalf("composer did not grow cleanly: %s", m.prompt.View())
	}
	// A viewport limit must not become a hidden input limit.
	m.prompt.SelectAll()
	for _, value := range []string{strings.Repeat("line\n", 30) + "END", strings.Repeat("\n", promptLimit)} {
		m.prompt.SelectAll()
		m.Update(tea.PasteMsg{Content: value})
		if m.prompt.Value() != value || m.prompt.Height() > 5 {
			t.Fatalf("composer paste: got %d bytes, want %d; height %d", len(m.prompt.Value()), len(value), m.prompt.Height())
		}
	}
	m.prompt.SelectAll()
	m.Update(tea.PasteMsg{Content: "short"})
	if m.prompt.Height() != 1 {
		t.Fatal("editor did not shrink")
	}
	m.Update(tea.WindowSizeMsg{Width: 8, Height: 8})
	m.prompt.SelectAll()
	m.Update(tea.PasteMsg{Content: strings.Repeat("x", promptLimit/2)})
	m.Update(tea.PasteMsg{Content: strings.Repeat("\n", promptLimit/2)})
	if len(m.prompt.Value()) != promptLimit {
		t.Fatal("resize changed the accepted prompt budget")
	}
}

func TestWideLayoutUsesAvailableWidth(t *testing.T) {
	for _, width := range []int{160, 240} {
		m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker})
		m.editing = true
		m.Update(tea.WindowSizeMsg{Width: width, Height: 40})
		m.Update(tea.PasteMsg{Content: "hello 世界"})
		v := m.View()
		lines := strings.Split(ansi.Strip(v.Content), "\n")
		foundDivider := false
		for _, line := range lines {
			if strings.HasPrefix(strings.TrimSpace(line), "──") {
				foundDivider = true
				if len([]rune(strings.TrimSpace(line))) != width-4 || strings.Index(line, "─") != 2 {
					t.Fatalf("layout does not use available width with fixed margins: %q", line)
				}
			}
		}
		if !foundDivider {
			t.Fatal("layout lost its divider")
		}
		if v.Cursor == nil {
			t.Fatal("wide layout lost its cursor")
		}
		line := lines[v.Cursor.Y]
		index := strings.Index(line, "hello 世界")
		if index < 0 || v.Cursor.X != lipgloss.Width(line[:index]+"hello 世界") {
			t.Fatal("layout moved the cursor away from the input")
		}
	}
}

func TestControlsStayOnOneLineWhenTheyFit(t *testing.T) {
	for _, width := range []int{80, 120, 240} {
		for _, command := range []string{"logs", "status", "doctor", "agents", "help", "menu", "roles"} {
			t.Run(fmt.Sprintf("%d/%s", width, command), func(t *testing.T) {
				m := readyScreen()
				m.Update(tea.WindowSizeMsg{Width: width, Height: 32})
				controls := []string{"PgUp/PgDn Scroll", "/ Commands", "Esc Back", "Ctrl-C"}
				switch command {
				case "agents":
					m.activateCommand(command)
					controls = []string{"Esc Back", "/ Commands", "Ctrl-C"}
				case "menu":
					m.menu = true
					controls = []string{"↑/↓ Select", "Tab Complete", "Enter Open", "Esc Back"}
				case "roles":
					m.state.phase = picking
					controls = []string{"↑/↓ Select", "Enter Open", "F1 Help", "Ctrl-C"}
				default:
					m.activateCommand(command)
					if command == "logs" {
						controls = append(controls, "End Live")
					}
				}
				text := ansi.Strip(m.View().Content)
				for _, line := range strings.Split(text, "\n") {
					if !strings.Contains(line, controls[0]) {
						continue
					}
					for _, control := range controls {
						if !strings.Contains(line, control) {
							t.Fatalf("control %q moved off the footer line: %s", control, text)
						}
					}
					return
				}
				t.Fatalf("footer controls missing: %s", text)
			})
		}
	}
}

func TestAgentStatusGroupsOperationalDetails(t *testing.T) {
	m := readyScreen()
	m.state.role = config.RoleWorker
	m.state.agent.Hostname = "studio-mac"
	m.state.agent.WorkerID = "test-agent"
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	m.activateCommand("status")
	text := ansi.Strip(m.View().Content)
	for _, want := range []string{"IDENTITY", "MODEL", "CONNECTIONS", "studio-mac", "test-agent", "Runtime address", "Controller address"} {
		if !strings.Contains(text, want) {
			t.Fatalf("status lost group or detail %q: %s", want, text)
		}
	}
}

func TestAgentWorkspaceHomeExplainsNextStep(t *testing.T) {
	m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker})
	m.state.phase = idle
	text := ansi.Strip(m.View().Content)
	for _, want := range []string{"Agent workspace", "Stopped", "[Enter] Prepare files", "[M] Change model", "Profile", "Optional", "/ Commands"} {
		if !strings.Contains(text, want) {
			t.Errorf("workspace missing %q:\n%s", want, text)
		}
	}
	for _, detail := range []string{"Waiting for Controller", "Runtime address", "/power", "/activity", "/profile"} {
		if strings.Contains(text, detail) {
			t.Errorf("unexpected %q on the stopped Agent home:\n%s", detail, text)
		}
	}
}

func TestWaitingAgentShowsControllerCommandForItsNetwork(t *testing.T) {
	for _, tc := range []struct {
		mode          app.NetworkMode
		address, want string
	}{{app.Local, "", "mica-mesh controller --local"}, {app.LAN, "", "mica-mesh controller"}, {app.LAN, "10.0.0.8:55000", "10.0.0.8:55000"}} {
		m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker, Network: tc.mode})
		m.state.phase = running
		m.state.cfg.ControllerAddress = tc.address
		m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
		text := ansi.Strip(m.View().Content)
		if !strings.Contains(text, tc.want) || tc.mode == app.LAN && strings.Contains(text, "--local") {
			t.Errorf("waiting Agent lost its connection instructions:\n%s", text)
		}
	}
}

func TestAgentShowsSelectedControllerOnCompactScreen(t *testing.T) {
	m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker})
	m.state.phase = running
	m.state.agent.WorkerID = "00000000-0000-0000-0000-000000000001"
	m.state.candidates = []discovery.Candidate{
		{InstanceID: "11111111-1111-1111-1111-111111111111", Hostname: "first-mac", Address: "10.0.0.1:50051"},
		{InstanceID: "22222222-2222-2222-2222-222222222222", Hostname: "second-mac", Address: "10.0.0.2:50051"},
	}
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if text := ansi.Strip(m.View().Content); !strings.Contains(text, "› second-mac") {
		t.Fatalf("the selected Controller is off screen:\n%s", text)
	}
}

func TestAgentWithDiscoveredControllerDoesNotSuggestStartingAnother(t *testing.T) {
	m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker})
	m.state.phase = running
	m.state.candidates = []discovery.Candidate{{Hostname: "controller", Address: "10.0.0.1:50051"}}
	m.state.agent.Membership.ControllerAddress = "10.0.0.1:50051"
	if text := ansi.Strip(m.View().Content); strings.Contains(text, "mica-mesh controller") || !strings.Contains(text, "Connecting") {
		t.Fatalf("unexpected startup instructions while connecting:\n%s", text)
	}
}

func TestModelPreparationFinishesWithoutAnnouncingStartup(t *testing.T) {
	m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker})
	m.state.phase = preparing
	m.state.progress.Phase = setup.Complete
	text := ansi.Strip(m.View().Content)
	if !strings.Contains(text, "Files verified") || strings.Contains(text, "Starting runtime") {
		t.Fatalf("completed setup misreports startup:\n%s", text)
	}
}

func TestWorkspaceBrandingIsQuietAndResponsive(t *testing.T) {
	m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker})
	m.state.phase = idle
	if text := ansi.Strip(m.View().Content); !strings.Contains(text, "o───o") || strings.Count(strings.ToLower(text), "mica mesh") != 1 {
		t.Fatalf("expected a single product name and mesh mark:\n%s", text)
	}
	m.activateCommand("logs")
	if strings.Contains(ansi.Strip(m.View().Content), "o───o") {
		t.Fatal("mesh mark crowds the log view")
	}
	m.openPanel(homePanel)
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	v := m.View()
	if strings.Contains(ansi.Strip(v.Content), "o───o") || !strings.Contains(ansi.Strip(v.Content), "/ Commands") || lipgloss.Height(v.Content) > 12 {
		t.Fatalf("compact workspace lost controls or kept decorative rows:\n%s", ansi.Strip(v.Content))
	}
}

func TestAgentsShowIndividualContextLimits(t *testing.T) {
	m := readyScreen()
	m.state.cfg.AgentModels = true
	m.state.apiBaseURL = "http://127.0.0.1:8081/v1"
	id := config.ReleaseModels()[2].ID
	small, large := idleWorker(), idleWorker()
	small.WorkerId, small.Model.Id, small.Model.ContextTokens = "small", id, 8192
	large.WorkerId, large.Model.Id, large.Model.ContextTokens = "large", id, 32768
	large.State = meshv1.WorkerState_WORKER_STATE_BUSY
	m.state.status.Workers = []*meshv1.WorkerInfo{small, large}
	if text := ansi.Strip(m.apiView()); strings.Count(text, id) != 1 || !strings.Contains(text, "32768 tokens") {
		t.Fatalf("API should list the widest verified window once: %s", text)
	}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.activateCommand("agents")
	text := ansi.Strip(m.View().Content)
	ready, busy, ok := strings.Cut(text, agentName(large.WorkerId))
	if !ok || !strings.Contains(ready, "8192 tokens · 16 KiB input") || !strings.Contains(busy, "32768 tokens · 128 KiB input") {
		t.Fatalf("cannot tell which Agent accepts the larger input: %s", text)
	}
}

func TestAgentsShowEffectiveStateReasonAndNextAction(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		state                 meshv1.WorkerState
		runtime               meshv1.RuntimeState
		reason, label, action string
	}{
		{"reverse probe", meshv1.WorkerState_WORKER_STATE_UNHEALTHY, meshv1.RuntimeState_RUNTIME_STATE_READY, "Health probe failed. Check inbound TCP on the Agent Mac.", "Unhealthy", "inbound TCP"},
		{"wrong identity", meshv1.WorkerState_WORKER_STATE_UNHEALTHY, meshv1.RuntimeState_RUNTIME_STATE_READY, "Health probe identity mismatch. Check the Agent ID.", "Unhealthy", "Agent ID"},
		{"loading", meshv1.WorkerState_WORKER_STATE_STARTING, meshv1.RuntimeState_RUNTIME_STATE_STARTING, "", "Starting", "model"},
		{"reserved", meshv1.WorkerState_WORKER_STATE_BUSY, meshv1.RuntimeState_RUNTIME_STATE_READY, "", "Busy", "request"},
		{"expired", meshv1.WorkerState_WORKER_STATE_UNAVAILABLE, meshv1.RuntimeState_RUNTIME_STATE_READY, "", "Expired", "reconnect"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := readyScreen()
			w := m.state.status.Workers[0]
			w.Endpoint = "192.0.2.3:50052"
			w.State, w.Report.RuntimeState, w.LastError = tc.state, tc.runtime, tc.reason
			text := ansi.Strip(m.agentsView())
			if strings.Contains(text, "inbound TCP") != (tc.name == "reverse probe") {
				t.Errorf("wrong inbound TCP guidance: %s", text)
			}
			for _, want := range []string{w.Endpoint, tc.reason, tc.label, tc.action} {
				if !strings.Contains(text, want) {
					t.Errorf("Agent details omit %q: %s", want, text)
				}
			}
		})
	}
}

func TestMotionRunsOnlyWhileWorkIsVisible(t *testing.T) {
	m := readyScreen()
	if m.motion() != nil {
		t.Fatal("an idle Controller scheduled animation")
	}
	m.state.phase = starting
	if m.motion() == nil {
		t.Fatal("startup has no animation")
	}
	if m.motion() != nil {
		t.Fatal("a second tick was scheduled while one is pending")
	}
	if _, cmd := m.Update(motionMsg(time.Now())); cmd == nil {
		t.Fatal("animation stopped during startup")
	}
	m.state.phase = running
	if _, cmd := m.Update(motionMsg(time.Now())); cmd != nil {
		t.Fatal("animation continued after startup")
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

func TestBackgroundActivityShowsOnlyLiveResults(t *testing.T) {
	m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker, Network: app.Local})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	bg := &background.Status{Settings: background.NewSettings(m.state.cfg, app.Local, false), Live: background.Live{
		WorkerID: "background-agent", Ready: true, Connected: true, Tokens: 2048, Finished: 2,
	}}
	m.state.background = bg
	view := func() string { return ansi.Strip(m.View().Content) }
	if v := view(); strings.Contains(v, "Successful") || strings.Contains(v, "Last result") {
		t.Fatal("invented an outcome from a legacy count")
	}
	bg.Succeeded, bg.LastResult = 1, "Canceled"
	bg.LastEnd = time.Date(2026, 12, 28, 11, 7, 15, 0, time.Local)
	bg.LastDuration = 340 * time.Millisecond
	for _, want := range []string{agentName(bg.WorkerID), "Requests finished 2", "Successful 1", "Canceled · 340 ms · 11:07:15"} {
		if v := strings.Join(strings.Fields(view()), " "); !strings.Contains(v, want) {
			t.Fatalf("missing %q in %s", want, v)
		}
	}
	m.state.backgroundIssue = "Unable to check the Agent."
	if v := view(); !strings.Contains(v, "Check status") || strings.Contains(v, "Connected") || strings.Contains(v, "Canceled") {
		t.Fatal(v)
	}
}

func TestBackgroundReviewAndControls(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS only")
	}
	for _, size := range [][2]int{{40, 12}, {60, 24}, {80, 24}, {350, 84}} {
		m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker, Network: app.Remote})
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m.state.step = reviewStep
		m.state.enrolment.info.Address = "192.0.2.17:5443"
		see := func(labels ...string) {
			t.Helper()
			text := ansi.Strip(m.View().Content)
			for _, label := range labels {
				if !strings.Contains(text, label) {
					t.Errorf("%v missing %q: %s", size, label, text)
				}
			}
		}
		typeKeys(m, "b")
		if m.panelKind != homePanel {
			t.Fatal("unprepared Agent offered background")
		}
		m.state.modelPrepared = true
		see("B Background", "S Start")
		m.state.notice = "Model files are prepared."
		typeKeys(m, "b")
		see("Start at login", "Off", "Enter Start", "Esc Back", "192.0.2.17:5443")
		if strings.Contains(ansi.Strip(m.View().Content), m.state.notice) {
			t.Fatal("setup notice leaked into start review")
		}
		typeKeys(m, "l")
		see("On", "sign in")
		m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		typeKeys(m, "b")
		see("Off")
		if len(m.controls.actions) != 0 {
			t.Fatal("review changed the Agent")
		}
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		requireAction(t, m, action{kind: controlBackground, value: "background"})
		m.openPanel(homePanel)
		m.state.background = &background.Status{Settings: background.NewSettings(m.state.cfg, app.Remote, true), Live: background.Live{Ready: true, Connected: true}}
		see("Serving", "P Pause", "S Stop", "Ctrl-C Close")
		typeKeys(m, "p")
		requireAction(t, m, action{kind: controlBackground, value: "pause"})
		m.state.background.Paused = true
		see("Paused", "P Resume")
		typeKeys(m, "p")
		requireAction(t, m, action{kind: controlBackground, value: "resume"})
		typeKeys(m, "s")
		see("Y Stop", "Esc Back", "login will turn off")
		m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		if len(m.controls.actions) != 0 {
			t.Fatal("stop did not require confirmation")
		}
		typeKeys(m, "sy")
		requireAction(t, m, action{kind: controlBackground, value: "stop"})
	}
}

func TestPairedAgentDirectsAppsToTheController(t *testing.T) {
	m := newScreen(Options{Config: config.Default(), Role: config.RoleWorker, Network: app.Remote})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.state.phase = running
	m.state.enrolment.info.PrivateLAN = true
	m.state.enrolment.info.Address = "192.168.1.5:5443"
	m.state.agent.Membership.Registered = true
	text := ansi.Strip(m.View().Content)
	if !strings.Contains(text, "On the Controller device") || !strings.Contains(text, "[P] Privacy") || strings.Contains(text, "API details") {
		t.Fatal(text)
	}
	typeKeys(m, "p")
	if text := ansi.Strip(m.View().Content); !strings.Contains(text, "Both devices verify") || !strings.Contains(text, "serving Agent") {
		t.Fatal(text)
	}
	m.activateCommand("status")
	if text := ansi.Strip(m.View().Content); strings.Contains(text, "HTTPS base URL") {
		t.Fatal(text)
	}
}
