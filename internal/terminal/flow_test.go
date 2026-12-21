package terminal

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/AbhinavSingh95/mica-mesh/internal/app"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/discovery"
	"github.com/AbhinavSingh95/mica-mesh/internal/doctor"
	"github.com/AbhinavSingh95/mica-mesh/internal/hardware"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
)

func testEffects() sessionEffects {
	return sessionEffects{
		now:      time.Now,
		pressure: func() hardware.Pressure { return hardware.PressureUnknown },
		loadProfile: func(context.Context, Options) (setup.HardwareProfile, string, error) {
			return setup.HardwareProfile{}, "", nil
		},
		profile: func(context.Context, Options) (setup.HardwareProfile, string, error) {
			return setup.HardwareProfile{}, "", nil
		},
		check: func(ctx context.Context, o Options) (Options, bool, error) { return o, false, nil },
		prepare: func(ctx context.Context, o Options, p func(setup.Progress) error) (config.Config, error) {
			return o.Config, nil
		},
		start: func(ctx context.Context, c config.Config, r config.Role, o app.Options) (*roleHandle, error) {
			child, cancel := context.WithCancel(ctx)
			return &roleHandle{endpoint: "127.0.0.1:1", dialAddress: "127.0.0.1:1", snapshot: func() (app.AgentStatus, bool) {
				return app.AgentStatus{Report: &meshv1.WorkerReport{RuntimeState: meshv1.RuntimeState_RUNTIME_STATE_READY}}, true
			}, wait: func() error { <-child.Done(); return nil }, close: func() error { cancel(); return nil }}, nil
		},
		connect: func(string) (*controllerConnection, error) {
			return &controllerConnection{status: func(context.Context) (*meshv1.GetClusterStatusResponse, error) {
				return &meshv1.GetClusterStatusResponse{}, nil
			}, generate: func(ctx context.Context, r *meshv1.InferenceRequest, f func(*meshv1.InferenceEvent) error) error {
				return nil
			}, close: func() error { return nil }}, nil
		},
		interfaces: func() ([]discovery.InterfaceAddress, error) {
			return []discovery.InterfaceAddress{{Name: "en0", IPv4: "192.168.1.2"}}, nil
		},
		candidates: func(context.Context) ([]discovery.Candidate, error) { return nil, nil },
		diagnose: func(context.Context, config.Config, setup.Layout, doctor.Role, doctor.Options) (doctor.Report, error) {
			return doctor.Report{}, nil
		},
	}
}

type sessionHarness struct {
	s        *session
	box      *sessionMailbox
	controls controls
	ticks    chan time.Time
	done     chan error
	cancel   context.CancelFunc
}

func startSession(t *testing.T, o Options, e sessionEffects) *sessionHarness {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	h := &sessionHarness{box: newMailbox(), controls: newControls(), ticks: make(chan time.Time), done: make(chan error, 1), cancel: cancel}
	h.s = newSession(o, e, h.controls, h.box)
	go func() { h.done <- h.s.run(ctx, h.ticks) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-h.done:
		case <-time.After(3 * time.Second):
			t.Error("session did not join")
		}
	})
	return h
}
func (h *sessionHarness) await(t *testing.T, p func(sessionSnapshot) bool) sessionSnapshot {
	t.Helper()
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for {
		s := h.box.snapshot()
		if p(s) {
			return s
		}
		select {
		case <-h.box.wake:
		case <-timer.C:
			t.Fatalf("missing state; last %+v", s)
		}
	}
}
func (h *sessionHarness) act(a action) { h.controls.actions <- a }

func TestRemoteChoiceChecksOnlySavedAccess(t *testing.T) {
	dir := t.TempDir()
	e := testEffects()
	e.interfaces = func() ([]discovery.InterfaceAddress, error) {
		t.Error("remote choice enumerated LAN interfaces")
		return nil, nil
	}
	e.start = func(context.Context, config.Config, config.Role, app.Options) (*roleHandle, error) {
		return nil, errors.New("unexpected start")
	}
	h := startSession(t, Options{Role: config.RoleWorker, Config: config.Default(), Layout: setup.Layout{DataRoot: dir}}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.role == config.RoleWorker && !s.operationBusy })
	h.act(action{kind: prepareModel})
	h.await(t, func(s sessionSnapshot) bool { return s.modelPrepared })
	h.act(action{kind: setConnection, network: app.Remote})
	s := h.await(t, func(s sessionSnapshot) bool { return s.network == app.Remote && !s.operationBusy })
	if !s.needsEnrolment() || !s.modelPrepared || s.phase != idle {
		t.Fatal("remote choice must preserve prepared files and wait for an invitation")
	}
	h.act(action{kind: startAgent})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && strings.Contains(s.notice, "/enrol") })
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("unexpected credential files: %v, %v", files, err)
	}
	h.act(action{kind: returnToPicker})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == picking && s.network == app.LAN })
}

func TestAgentGuideKeepsChoicesSeparateFromStartup(t *testing.T) {
	e := testEffects()
	var checks, profiles, interfaces, starts atomic.Int32
	e.profile = func(context.Context, Options) (setup.HardwareProfile, string, error) {
		if profiles.Add(1) == 1 {
			return setup.HardwareProfile{}, "", errors.New("permission denied")
		}
		return setup.HardwareProfile{CapturedAt: time.Now()}, "/saved", nil
	}
	e.check = func(_ context.Context, o Options) (Options, bool, error) {
		checks.Add(1)
		return o, false, nil
	}
	e.interfaces = func() ([]discovery.InterfaceAddress, error) {
		interfaces.Add(1)
		return []discovery.InterfaceAddress{{Name: "en0", IPv4: "192.0.2.2"}}, nil
	}
	start := e.start
	e.start = func(ctx context.Context, c config.Config, r config.Role, o app.Options) (*roleHandle, error) {
		starts.Add(1)
		return start(ctx, c, r, o)
	}
	cfg := config.Default()
	cfg.ControllerAddress = "192.0.2.1:50051"
	h := startSession(t, Options{Config: cfg, Layout: setup.Layout{DataRoot: t.TempDir()}}, e)
	h.act(action{kind: chooseRole, role: config.RoleWorker})
	h.await(t, func(s sessionSnapshot) bool { return s.step == modelStep && !s.operationBusy })
	if profiles.Load() != 0 {
		t.Fatal("opening the picker collected a profile")
	}
	h.act(action{kind: profileMachine})
	h.await(t, func(s sessionSnapshot) bool {
		return s.step == modelStep && s.phase == idle && strings.Contains(s.notice, "permission denied")
	})
	h.act(action{kind: profileMachine})
	h.await(t, func(s sessionSnapshot) bool {
		return s.step == modelStep && s.phase == idle && s.profilePath == "/saved" && s.cfg.Model == cfg.Model
	})
	model := config.ReleaseModels()[2]
	h.act(action{kind: selectModel, value: model.ID})
	h.await(t, func(s sessionSnapshot) bool { return s.step == connectionStep })
	if checks.Load() != 0 {
		t.Fatal("checked files before the Agent chose a connection")
	}
	h.act(action{kind: setConnection, network: app.Local})
	h.await(t, func(s sessionSnapshot) bool {
		return s.step == reviewStep && s.network == app.Local && s.modelPrepared && s.phase == idle
	})
	if checks.Load() != 1 || interfaces.Load()+starts.Load() != 0 {
		t.Fatal("review should only check local files")
	}
	for _, mode := range []app.NetworkMode{app.Remote, app.LAN} {
		h.act(action{kind: backStep})
		h.await(t, func(s sessionSnapshot) bool { return s.step == connectionStep })
		h.act(action{kind: setConnection, network: mode})
		s := h.await(t, func(s sessionSnapshot) bool { return s.step == reviewStep && s.phase == idle })
		if s.network != mode || s.cfg.ModelDescriptor != model.Model || !s.modelPrepared || s.needsEnrolment() != (mode == app.Remote) {
			t.Fatalf("changing connection lost the model or carried over access: %+v", s)
		}
		if mode == app.LAN && (s.cfg.ControllerAddress != cfg.ControllerAddress || s.cfg.WorkerListen != cfg.WorkerListen) {
			t.Fatal("temporary loopback settings replaced the LAN settings")
		}
	}
	if checks.Load() != 1 || interfaces.Load()+starts.Load() != 0 {
		t.Fatal("changing connection rechecked files or started networking")
	}
	h.act(action{kind: startAgent})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == choosingNetwork })
	if starts.Load() != 0 {
		t.Fatal("Agent opened LAN access before confirmation")
	}
	h.act(action{kind: acceptNetwork})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == running })
	h.act(action{kind: stopAgent})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && s.modelPrepared && s.step == noGuide })
}

func TestControllerSkipsModelSetup(t *testing.T) {
	e := testEffects()
	e.check = func(context.Context, Options) (Options, bool, error) {
		t.Error("Controller checked model")
		return Options{}, false, errors.New("not installed")
	}
	h := startSession(t, Options{Config: config.Default(), Role: config.RoleController, Network: app.Local}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == running })
}

func TestDiagnosisAfterFailedStartupStillReportsPortConflict(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	cfg := config.Default()
	cfg.ControllerListen = listener.Addr().String()
	cfg.WorkerListen = "127.0.0.1:0"
	e := testEffects()
	e.start = func(context.Context, config.Config, config.Role, app.Options) (*roleHandle, error) {
		return nil, errors.New("role failed to start")
	}
	e.diagnose = doctor.Run
	h := startSession(t, Options{Config: cfg, Role: config.RoleController, Network: app.Local}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == failed })
	h.act(action{kind: diagnose})
	h.await(t, func(s sessionSnapshot) bool {
		return strings.Contains(s.diagnosis, "controller port · failed") && strings.Contains(s.diagnosis, "--controller-listen")
	})
}

func TestRemoteDiagnosisChecksOnlyRuntimePort(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	cfg := config.Default()
	cfg.WorkerListen = listener.Addr().String()
	cfg.RuntimePort = listener.Addr().(*net.TCPAddr).Port
	e := testEffects()
	e.diagnose = doctor.Run
	layout := setup.Layout{ReleaseRoot: t.TempDir(), DataRoot: t.TempDir()}
	h := startSession(t, Options{Config: cfg, Role: config.RoleWorker, Network: app.Remote, Layout: layout, RemoteDir: layout.DataRoot}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: diagnose})
	s := h.await(t, func(s sessionSnapshot) bool { return strings.Contains(s.diagnosis, "configuration ·") })
	if strings.Contains(s.diagnosis, "Agent port · failed") || !strings.Contains(s.diagnosis, "runtime port · failed") {
		t.Errorf("wrong remote port checks: %s", s.diagnosis)
	}
	if !strings.Contains(s.diagnosis, "Agent credential · failed") || !strings.Contains(s.diagnosis, "/enrol") {
		t.Errorf("no recovery for missing enrolment: %s", s.diagnosis)
	}
}

func TestRemoteAgentRequiresEnrolmentBeforeStartup(t *testing.T) {
	e := testEffects()
	e.check = func(context.Context, Options) (Options, bool, error) {
		t.Error("checked model files before enrolment")
		return Options{}, false, errors.New("unexpected setup")
	}
	dir := t.TempDir()
	h := startSession(t, Options{Config: config.Default(), Role: config.RoleWorker, Network: app.Remote, Layout: setup.Layout{DataRoot: dir}, RemoteDir: dir}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy && s.needsEnrolment() })
	h.act(action{kind: startAgent})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && strings.Contains(s.notice, "/enrol") })
	h.act(action{kind: enrolAgent, value: "https://example.org#PRIVATE_TOKEN"})
	s := h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && strings.Contains(s.notice, "Enrolment failed") })
	if strings.Contains(s.notice, "PRIVATE_TOKEN") || !s.needsEnrolment() {
		t.Fatal("an invalid invitation path exposed its contents or changed enrolment")
	}
}

func TestInvitationPath(t *testing.T) {
	t.Setenv("HOME", "/Users/test")
	for _, input := range []string{"~/Mesh Files/invite", " '/Users/test/Mesh Files/invite' ", "\"/Users/test/Mesh Files/invite\"", "/Users/test/Mesh\\ Files/invite "} {
		if got := invitationPath(input); got != "/Users/test/Mesh Files/invite" {
			t.Errorf("invitationPath(%q) = %q", input, got)
		}
	}
	if got := invitationPath("$HOME/$(whoami)"); got != "$HOME/$(whoami)" {
		t.Error("expanded shell syntax in invitation path")
	}
}

func TestLocalDiagnosisAcceptsEphemeralListeners(t *testing.T) {
	for _, role := range []config.Role{config.RoleController, config.RoleWorker} {
		cfg := config.Default()
		cfg.ControllerListen, cfg.WorkerListen = "127.0.0.1:0", "127.0.0.1:0"
		if role == config.RoleWorker {
			cfg.ControllerAddress = "127.0.0.1:50051"
		}
		e := testEffects()
		e.diagnose = doctor.Run
		h := startSession(t, Options{Config: cfg, Role: role, Network: app.Local}, e)
		if role == config.RoleWorker {
			h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
			h.act(action{kind: startAgent})
		}
		h.await(t, func(s sessionSnapshot) bool { return s.phase == running })
		h.act(action{kind: diagnose})
		s := h.await(t, func(s sessionSnapshot) bool { return strings.Contains(s.diagnosis, "configuration ·") })
		if !strings.Contains(s.diagnosis, "configuration · passed") {
			t.Errorf("role %d rejected valid local configuration: %s", role, s.diagnosis)
		}
	}
}
func TestAgentConsentPrecedesEffects(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	layout := setup.Layout{DataRoot: filepath.Join(root, "managed")}
	model := setup.ModelDownload(layout)
	e := testEffects()
	e.check = func(ctx context.Context, o Options) (Options, bool, error) { return o, true, nil }
	e.prepare = func(ctx context.Context, o Options, p func(setup.Progress) error) (config.Config, error) {
		if err := os.MkdirAll(filepath.Dir(model.Path), 0700); err != nil {
			return o.Config, err
		}
		file, err := os.OpenFile(model.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return o.Config, err
		}
		return o.Config, errors.Join(file.Truncate(model.SizeBytes), file.Close())
	}
	h := startSession(t, Options{Config: config.Default(), Role: config.RoleWorker, Network: app.Local, Layout: layout}, e)
	before := h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	if local, known := before.modelFiles[model.ID]; !known || local {
		t.Fatal("picker did not show the missing download")
	}
	h.act(action{kind: prepareModel})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == awaitingConsent })
	if _, err := os.Stat(layout.DataRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no managed directory before consent, got %v", err)
	}
	h.act(action{kind: consent})
	after := h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && s.modelPrepared })
	if !after.modelFiles[model.ID] || before.modelFiles[model.ID] {
		t.Fatal("setup did not publish a new snapshot with the downloaded file")
	}
}

func TestStartupProbeStaysLocalAndResetsOnModelChange(t *testing.T) {
	e := testEffects()
	e.check = func(_ context.Context, o Options) (Options, bool, error) {
		o.Config.RuntimeBinary, o.Config.ModelPath = "/package/runtime", "/managed/model.gguf"
		return o, false, nil
	}
	e.start = func(context.Context, config.Config, config.Role, app.Options) (*roleHandle, error) {
		t.Error("startup test started a serving Agent")
		return nil, errors.New("unexpected start")
	}
	e.diagnose = func(_ context.Context, cfg config.Config, _ setup.Layout, role doctor.Role, options doctor.Options) (doctor.Report, error) {
		if options.Mode != doctor.Probe || !options.Local || !options.OutboundOnly || role != doctor.Agent || cfg.Model != config.Default().Model {
			t.Errorf("unexpected probe: %s %s %+v", cfg.Model, role, options)
		}
		if cfg.RuntimeBinary != "/package/runtime" || cfg.ModelPath != "/managed/model.gguf" {
			t.Error("probe did not use the verified files")
		}
		return doctor.Report{StartupVerified: true}, nil
	}
	h := startSession(t, Options{Role: config.RoleWorker, Config: config.Default(), Network: app.Local}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: prepareModel})
	h.await(t, func(s sessionSnapshot) bool { return s.modelPrepared && !s.startupVerified })
	h.act(action{kind: testStartup})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && s.startupVerified })
	model := config.ReleaseModels()[1]
	h.act(action{kind: selectModel, value: model.ID})
	s := h.await(t, func(s sessionSnapshot) bool { return s.cfg.Model == model.ID })
	if s.startupVerified || s.modelPrepared {
		t.Fatal("new model inherited setup or startup verification")
	}
}

func TestStartupProbeRechecksPreparedFiles(t *testing.T) {
	e := testEffects()
	var missing atomic.Bool
	e.check = func(_ context.Context, o Options) (Options, bool, error) {
		return o, missing.Load(), nil
	}
	e.diagnose = func(context.Context, config.Config, setup.Layout, doctor.Role, doctor.Options) (doctor.Report, error) {
		t.Error("started a probe with a missing model")
		return doctor.Report{}, nil
	}
	h := startSession(t, Options{Role: config.RoleWorker, Config: config.Default(), Network: app.Local}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: prepareModel})
	h.await(t, func(s sessionSnapshot) bool { return s.modelPrepared })
	missing.Store(true)
	h.act(action{kind: testStartup})
	h.await(t, func(s sessionSnapshot) bool {
		return s.phase == idle && !s.modelPrepared && !s.startupVerified && strings.Contains(s.notice, "/setup")
	})
}

func TestStartupProbeReportsFailureAndJoinsOnCancel(t *testing.T) {
	e := testEffects()
	started, stopped := make(chan struct{}), make(chan struct{})
	attempt := 0
	e.diagnose = func(ctx context.Context, _ config.Config, _ setup.Layout, _ doctor.Role, _ doctor.Options) (doctor.Report, error) {
		attempt++
		if attempt == 1 {
			return doctor.Report{Checks: []doctor.Check{{State: doctor.Failed, Name: "runtime port", Action: "Choose a free port"}}}, nil
		}
		close(started)
		<-ctx.Done()
		close(stopped)
		return doctor.Report{}, ctx.Err()
	}
	h := startSession(t, Options{Role: config.RoleWorker, Config: config.Default(), Network: app.Local}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: prepareModel})
	h.await(t, func(s sessionSnapshot) bool { return s.modelPrepared })
	h.act(action{kind: testStartup})
	h.await(t, func(s sessionSnapshot) bool {
		return s.phase == idle && !s.startupVerified && strings.Contains(s.notice, "Choose a free port")
	})
	h.act(action{kind: testStartup})
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("probe did not start")
	}
	h.act(action{kind: cancelOperation})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy && !s.startupVerified })
	select {
	case <-stopped:
	default:
		t.Fatal("returned to the workspace before probe cleanup")
	}
}

func TestSetupFailureKeepsRecoveryAction(t *testing.T) {
	e := testEffects()
	e.check = func(ctx context.Context, o Options) (Options, bool, error) {
		return o, false, errors.New("bundle missing")
	}
	h := startSession(t, Options{Config: config.Default(), Role: config.RoleWorker, Network: app.Local}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: prepareModel})
	s := h.await(t, func(s sessionSnapshot) bool { return s.phase == failed })
	if s.notice == "" {
		t.Fatal("no recovery notice")
	}
	h.act(action{kind: returnToPicker})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == picking })
}
func TestReturnToPickerStopsOnlyOwnedRole(t *testing.T) {
	e := testEffects()
	closed := make(chan struct{})
	joined := make(chan struct{})
	e.start = func(ctx context.Context, c config.Config, r config.Role, o app.Options) (*roleHandle, error) {
		return &roleHandle{endpoint: "local", wait: func() error { <-joined; return nil }, close: func() error { close(closed); <-joined; return nil }}, nil
	}
	h := startSession(t, Options{Config: config.Default(), Role: config.RoleController, Network: app.Local}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == running })
	h.act(action{kind: returnToPicker})
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("role not closed")
	}
	if h.box.snapshot().phase == picking {
		t.Fatal("picker before join")
	}
	close(joined)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == picking })
}
func TestAmbiguousLANInterfaceOffersNamedChoices(t *testing.T) {
	e := testEffects()
	e.interfaces = func() ([]discovery.InterfaceAddress, error) {
		return []discovery.InterfaceAddress{{Name: "en0", IPv4: "192.168.1.2"}, {Name: "en1", IPv4: "10.1.0.2"}}, nil
	}
	h := startSession(t, Options{Config: config.Default(), Role: config.RoleController}, e)
	s := h.await(t, func(s sessionSnapshot) bool { return s.phase == choosingNetwork })
	if len(s.interfaces) != 2 || s.interfaces[1].Name != "en1" {
		t.Fatal("choices lost")
	}
}

func TestNoControllerKeepsRuntimeReadyAndOffersAddressEntry(t *testing.T) {
	h := startSession(t, Options{Config: config.Default(), Role: config.RoleWorker, Network: app.Local}, testEffects())
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: startAgent})
	s := h.await(t, func(s sessionSnapshot) bool { return s.agent.Report != nil })
	m := newScreen(Options{})
	m.state = s
	text := m.View().Content
	if !strings.Contains(text, "Runtime  Ready") || !strings.Contains(text, "Waiting for Controller") || !strings.Contains(text, "/ Commands") {
		t.Fatal(text)
	}
}
func TestMultipleControllersRequireSelection(t *testing.T) {
	e := testEffects()
	choices := []discovery.Candidate{{InstanceID: "one", Hostname: "Mac One", Address: "192.168.1.3:50051"}, {InstanceID: "two", Hostname: "Mac Two", Address: "192.168.1.4:50051"}}
	e.candidates = func(context.Context) ([]discovery.Candidate, error) { return choices, nil }
	resolver := make(chan func(context.Context, string) (string, error), 1)
	e.start = func(ctx context.Context, c config.Config, r config.Role, o app.Options) (*roleHandle, error) {
		resolver <- o.ResolveController
		return testEffects().start(ctx, c, r, o)
	}
	o := Options{Config: config.Default(), Role: config.RoleWorker}
	o.Config.RuntimeBinary = "/runtime"
	o.Config.ModelPath = "/model"
	h := startSession(t, o, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: startAgent})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == choosingNetwork })
	h.act(action{kind: acceptNetwork})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == running })
	resolve := <-resolver
	if _, err := resolve(context.Background(), ""); err == nil {
		t.Fatal("ambiguous candidates connected automatically")
	}
	h.await(t, func(s sessionSnapshot) bool { return len(s.candidates) == 2 })
	h.act(action{kind: chooseController, value: choices[1].Address})
	h.await(t, func(s sessionSnapshot) bool { return strings.Contains(s.notice, "selected") })
	got, err := resolve(context.Background(), "")
	if err != nil || got != choices[1].Address {
		t.Fatalf("choice ignored: %s %v", got, err)
	}
}
func TestSetupCancelJoinsBeforeWorkspace(t *testing.T) {
	e := testEffects()
	e.check = func(ctx context.Context, o Options) (Options, bool, error) { return o, true, nil }
	cleaning := make(chan struct{})
	release := make(chan struct{})
	e.prepare = func(ctx context.Context, o Options, _ func(setup.Progress) error) (config.Config, error) {
		<-ctx.Done()
		close(cleaning)
		<-release
		return o.Config, ctx.Err()
	}
	h := startSession(t, Options{Config: config.Default(), Role: config.RoleWorker, Network: app.Local}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: prepareModel})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == awaitingConsent })
	h.act(action{kind: consent})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == preparing })
	notifyModel(h.controls.interrupt)
	select {
	case <-cleaning:
	case <-time.After(time.Second):
		t.Fatal("setup not canceled")
	}
	if h.box.snapshot().phase == picking {
		t.Fatal("workspace overtook setup cleanup")
	}
	close(release)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle })
}
func TestOccupiedRuntimePortOffersPortChoice(t *testing.T) {
	e := testEffects()
	e.start = func(ctx context.Context, c config.Config, r config.Role, o app.Options) (*roleHandle, error) {
		p, err := testEffects().start(ctx, c, r, o)
		p.snapshot = func() (app.AgentStatus, bool) {
			return app.AgentStatus{Report: &meshv1.WorkerReport{RuntimeState: meshv1.RuntimeState_RUNTIME_STATE_UNHEALTHY, LastError: "runtime port is occupied"}}, true
		}
		return p, err
	}
	h := startSession(t, Options{Config: config.Default(), Role: config.RoleWorker, Network: app.Local}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: startAgent})
	s := h.await(t, func(s sessionSnapshot) bool { return s.agent.Report != nil })
	m := newScreen(Options{})
	m.state = s
	if !strings.Contains(m.View().Content, "/stop, then /port") {
		t.Fatal("no runtime port recovery")
	}
}
func TestStatusFailureClearsCapacity(t *testing.T) {
	s := newSession(Options{}, testEffects(), newControls(), newMailbox())
	s.state.status = &meshv1.GetClusterStatusResponse{Workers: []*meshv1.WorkerInfo{idleWorker()}}
	s.applyPoll(pollResult{started: time.Now(), err: errors.New("unreachable")})
	if s.state.status != nil {
		t.Fatal("kept stale ready capacity after failure")
	}
}
func TestCleanupCannotBeConfirmedAfterBudget(t *testing.T) {
	now := time.Now()
	e := testEffects()
	e.now = func() time.Time { return now.Add(11 * time.Second) }
	s := newSession(Options{}, e, newControls(), newMailbox())
	s.request = &requestOwner{view: requestView{id: "req", workerID: "selected", canceled: now, cleanup: cleanupChecking}}
	s.applyPoll(pollResult{started: now.Add(9 * time.Second), status: &meshv1.GetClusterStatusResponse{Workers: []*meshv1.WorkerInfo{idleWorker()}}})
	if s.request.snapshot().cleanup != cleanupUnconfirmed {
		t.Fatal("late response confirmed expired observation")
	}
}
func TestMissingStartedAndUnreachableStatusKeepCleanupUnconfirmed(t *testing.T) {
	now := time.Now()
	for _, unreachable := range []bool{false, true} {
		e := testEffects()
		e.now = func() time.Time { return now.Add(time.Second) }
		s := newSession(Options{}, e, newControls(), newMailbox())
		s.request = &requestOwner{view: requestView{id: "req", canceled: now, cleanup: cleanupChecking}}
		p := pollResult{started: now.Add(time.Second), status: &meshv1.GetClusterStatusResponse{Workers: []*meshv1.WorkerInfo{idleWorker()}}}
		if unreachable {
			p.err = errors.New("unreachable")
		}
		s.applyPoll(p)
		if s.request.snapshot().cleanup != cleanupChecking {
			t.Fatal("unproved cleanup changed state")
		}
		s.effects.now = func() time.Time { return now.Add(10 * time.Second) }
		s.observeCleanup()
		if s.request.snapshot().cleanup != cleanupUnconfirmed {
			t.Fatal("timeout erased uncertainty")
		}
	}
}

func TestLocalAgentAddressChangeGivesRestartAction(t *testing.T) {
	o := Options{Config: config.Default(), Role: config.RoleWorker, Network: app.Local}
	o.Config.ControllerAddress = "127.0.0.1:50101"
	h := startSession(t, o, testEffects())
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: startAgent})
	s := h.await(t, func(s sessionSnapshot) bool { return s.agent.Report != nil })
	m := newScreen(o)
	m.state = s
	m.Update(tea.KeyPressMsg{Code: tea.KeyF4})
	if m.editing {
		t.Fatal("local address offered ineffective live edit")
	}
	text := m.View().Content
	if !strings.Contains(text, "127.0.0.1:50101") || !strings.Contains(text, "--controller-address") {
		t.Fatalf("local target/restart action absent:\n%s", text)
	}
}

func TestCancelPendingSubmissionCannotExitRole(t *testing.T) {
	e := testEffects()
	e.connect = func(string) (*controllerConnection, error) {
		return &controllerConnection{close: func() error { return nil }, status: func(context.Context) (*meshv1.GetClusterStatusResponse, error) {
			w := idleWorker()
			w.Model.Id = config.Default().Model
			return &meshv1.GetClusterStatusResponse{Workers: []*meshv1.WorkerInfo{w}}, nil
		}, generate: func(ctx context.Context, r *meshv1.InferenceRequest, f func(*meshv1.InferenceEvent) error) error {
			<-ctx.Done()
			return ctx.Err()
		}}, nil
	}
	h := startSession(t, Options{Role: config.RoleController, Config: config.Default(), Network: app.Local}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.status != nil })
	h.act(action{kind: submit, value: "prompt"})
	notifyModel(h.controls.cancelRequest)
	s := h.await(t, func(s sessionSnapshot) bool { return s.request.joined })
	if s.phase != running || s.request.cleanup != cleanupChecking {
		t.Fatalf("cancel closed role or dropped request: %+v", s)
	}
}
func TestRequestDeadlineObservesCleanup(t *testing.T) {
	e := testEffects()
	e.connect = func(string) (*controllerConnection, error) {
		return &controllerConnection{close: func() error { return nil }, status: func(context.Context) (*meshv1.GetClusterStatusResponse, error) {
			w := idleWorker()
			w.Model.Id = config.Default().Model
			return &meshv1.GetClusterStatusResponse{Workers: []*meshv1.WorkerInfo{w}}, nil
		}, generate: func(ctx context.Context, r *meshv1.InferenceRequest, f func(*meshv1.InferenceEvent) error) error {
			<-ctx.Done()
			return ctx.Err()
		}}, nil
	}
	cfg := config.Default()
	cfg.Timeout = 20 * time.Millisecond
	h := startSession(t, Options{Role: config.RoleController, Config: cfg, Network: app.Local}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.status != nil })
	h.act(action{kind: submit, value: "prompt"})
	s := h.await(t, func(s sessionSnapshot) bool { return s.request.joined })
	if s.request.cleanup != cleanupChecking {
		t.Fatal("deadline did not retain cleanup uncertainty")
	}
	m := readyScreen()
	m.state = s
	m.consume()
	if text := m.View().Content; !strings.Contains(text, "Timed out") || strings.Contains(text, "Cancel request") {
		t.Errorf("deadline still offers cancellation or hides the timeout:\n%s", text)
	}
	m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m.activateCommand("cancel")
	if len(m.controls.cancelRequest) != 0 || len(m.controls.interrupt) != 0 {
		t.Error("Ctrl-C or /cancel tried to cancel a finished request or stop the Controller")
	}
	s.request.cleanup = cleanupUnconfirmed
	m.mailbox = newMailbox()
	m.mailbox.publish(s)
	m.Update(observationMsg{})
	text := m.View().Content
	if !strings.Contains(text, "Timed out") || !strings.Contains(text, "cleanup unconfirmed") || strings.Contains(text, "Canceled") || strings.Contains(text, "Cleanup is in progress") {
		t.Errorf("lost the timeout or kept stale cleanup advice:\n%s", text)
	}
}

func TestRecoveredStatusClearsUnavailableNotice(t *testing.T) {
	s := newSession(Options{}, testEffects(), newControls(), newMailbox())
	s.applyPoll(pollResult{started: time.Now(), err: errors.New("offline")})
	s.applyPoll(pollResult{started: time.Now(), status: &meshv1.GetClusterStatusResponse{}})
	if strings.Contains(s.state.notice, "unavailable") {
		t.Fatal("recovered status still reports failure")
	}
}

func TestControllerStatusShowsAgentEndpointAndDialsLocalClient(t *testing.T) {
	e := testEffects()
	start := e.start
	e.start = func(ctx context.Context, cfg config.Config, role config.Role, options app.Options) (*roleHandle, error) {
		p, err := start(ctx, cfg, role, options)
		p.endpoint, p.dialAddress = "192.0.2.17:55055", "127.0.0.1:55055"
		return p, err
	}
	connect := e.connect
	e.connect = func(address string) (*controllerConnection, error) {
		if address != "127.0.0.1:55055" {
			t.Errorf("local client dialed %q", address)
		}
		return connect(address)
	}
	h := startSession(t, Options{Config: config.Default(), Role: config.RoleController}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == choosingNetwork })
	h.act(action{kind: acceptNetwork})
	state := h.await(t, func(s sessionSnapshot) bool { return s.phase == running })
	m := newScreen(Options{Config: state.cfg, Role: state.role})
	m.state = state
	if text := m.statusView(); !strings.Contains(text, "192.0.2.17:55055") || strings.Contains(text, "127.0.0.1:55055") {
		t.Errorf("status does not give the Agent's endpoint: %s", text)
	}
}

func TestGuidedDiagnosisTimeoutGivesRetryAction(t *testing.T) {
	e := testEffects()
	e.diagnose = func(context.Context, config.Config, setup.Layout, doctor.Role, doctor.Options) (doctor.Report, error) {
		return doctor.Report{}, context.DeadlineExceeded
	}
	h := startSession(t, Options{Role: config.RoleWorker, Config: config.Default(), Network: app.Local}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: diagnose})
	s := h.await(t, func(s sessionSnapshot) bool {
		return s.diagnosis != "" && !strings.HasPrefix(s.diagnosis, "Checking") && !s.operationBusy
	})
	if !strings.Contains(s.diagnosis, "timed out") || !strings.Contains(s.diagnosis, "/doctor") {
		t.Errorf("no recovery after interrupted checks: %s", s.diagnosis)
	}
}

func TestPickerCanStartEitherRoleOffline(t *testing.T) {
	for _, role := range []config.Role{config.RoleController, config.RoleWorker} {
		t.Run(fmt.Sprint(role), func(t *testing.T) {
			e := testEffects()
			e.interfaces = func() ([]discovery.InterfaceAddress, error) {
				t.Error("local setup enumerated LAN interfaces")
				return nil, errors.New("Wi-Fi is off")
			}
			start := e.start
			e.start = func(ctx context.Context, cfg config.Config, r config.Role, opts app.Options) (*roleHandle, error) {
				if opts.Network != app.Local || r != role || cfg.ControllerListen != "127.0.0.1:50051" || cfg.WorkerListen != "127.0.0.1:50052" || cfg.AdvertiseAddress != "" {
					t.Errorf("local network choice started %v with %+v on %v", r, cfg, opts.Network)
				}
				if role == config.RoleWorker && cfg.ControllerAddress != "127.0.0.1:50051" {
					t.Errorf("Agent still targets %q", cfg.ControllerAddress)
				}
				return start(ctx, cfg, r, opts)
			}
			cfg := config.Default()
			cfg.ControllerAddress = "192.0.2.2:54000"
			h := startSession(t, Options{Config: cfg}, e)
			h.act(action{kind: chooseRole, role: role})
			if role == config.RoleWorker {
				h.await(t, func(s sessionSnapshot) bool { return s.step == modelStep && !s.operationBusy })
				h.act(action{kind: selectModel, value: cfg.Model})
			}
			h.await(t, func(s sessionSnapshot) bool { return s.step == connectionStep })
			h.act(action{kind: setConnection, network: app.Local})
			if role == config.RoleWorker {
				h.await(t, func(s sessionSnapshot) bool { return s.step == reviewStep && s.modelPrepared && s.phase == idle })
				h.act(action{kind: startAgent})
			}
			h.await(t, func(s sessionSnapshot) bool { return s.phase == running && s.network == app.Local })
			h.act(action{kind: returnToPicker})
			reset := h.await(t, func(s sessionSnapshot) bool { return s.phase == picking })
			if reset.network != app.LAN || reset.cfg.ControllerAddress != cfg.ControllerAddress {
				t.Fatal("the temporary local choice overwrote the next role's configuration")
			}
		})
	}
}

func TestOfflineControllerCanSwitchToLoopback(t *testing.T) {
	e := testEffects()
	e.interfaces = func() ([]discovery.InterfaceAddress, error) { return nil, errors.New("Wi-Fi is off") }
	cfg := config.Default()
	cfg.Model = "custom"
	h := startSession(t, Options{Config: cfg, Role: config.RoleController, GuidedSetup: true}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.step == connectionStep })
	h.act(action{kind: setConnection, network: app.LAN})
	m := newScreen(Options{})
	m.state = h.await(t, func(s sessionSnapshot) bool { return s.phase == choosingNetwork })
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	if text := m.View().Content; !strings.Contains(text, "Wi-Fi is off") || !strings.Contains(text, "M Start locally") || strings.Contains(text, "Start on LAN") {
		t.Fatalf("missing offline recovery: %s", text)
	}
	typeKeys(m, "m")
	requireAction(t, m, action{kind: useLocalNetwork})
	h.act(action{kind: useLocalNetwork})
	s := h.await(t, func(s sessionSnapshot) bool { return s.phase == running })
	if s.cfg.Model != cfg.Model || s.network != app.Local || s.cfg.ControllerListen != "127.0.0.1:50051" {
		t.Fatalf("lost custom model or loopback: %+v", s.cfg)
	}
}

func TestControllerLANReviewPreservesSettings(t *testing.T) {
	cfg := config.Default()
	cfg.ControllerListen = "0.0.0.0:55055"
	cfg.HTTPListen = "127.0.0.1:9000"
	model := config.ReleaseModels()[1]
	cfg.Model, cfg.ModelDescriptor = model.ID, model.Model
	e := testEffects()
	e.interfaces = func() ([]discovery.InterfaceAddress, error) {
		return []discovery.InterfaceAddress{{Name: "en0", IPv4: "192.0.2.1"}, {Name: "en1", IPv4: "192.0.2.2"}}, nil
	}
	e.check = func(context.Context, Options) (Options, bool, error) {
		t.Error("Controller checked Agent files")
		return Options{}, false, errors.New("unexpected check")
	}
	h := startSession(t, Options{Config: cfg, Role: config.RoleController, GuidedSetup: true}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.step == connectionStep })
	h.act(action{kind: setConnection, network: app.LAN})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == choosingNetwork })
	h.act(action{kind: backStep})
	h.await(t, func(s sessionSnapshot) bool { return s.step == connectionStep && len(s.interfaces) == 0 })
	h.act(action{kind: setConnection, network: app.LAN})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == choosingNetwork })
	h.act(action{kind: chooseInterface, value: "192.0.2.2"})
	s := h.await(t, func(s sessionSnapshot) bool { return s.phase == running })
	if s.network != app.LAN || s.cfg.ControllerListen != cfg.ControllerListen || s.cfg.HTTPListen != cfg.HTTPListen || s.cfg.AdvertiseAddress != "192.0.2.2" || s.cfg.Model != model.ID || s.cfg.ModelDescriptor != model.Model {
		t.Fatalf("Controller did not start with the reviewed settings: %+v", s.cfg)
	}
}

func TestPeerCommandMatchesSelectedReleaseModel(t *testing.T) {
	for _, role := range []config.Role{config.RoleWorker, config.RoleController} {
		m := newScreen(Options{Config: config.Default(), Role: role, Network: app.Local})
		m.state.endpoint = "127.0.0.1:50051"
		m.state.cfg.Model = config.ReleaseModels()[1].ID
		if got := m.peerCommand(); strings.HasSuffix(got, " --model "+m.state.cfg.Model) != (role == config.RoleController) {
			t.Errorf("peer command uses the wrong model: %s", got)
		}
		m.state.cfg.Model = "custom model"
		if strings.Contains(m.peerCommand(), "--model") {
			t.Fatal("copyable command included an unvalidated model")
		}
	}
}

func TestEmptyControllerShowsActualAgentCommand(t *testing.T) {
	for _, tc := range []struct {
		network        app.NetworkMode
		endpoint, want string
	}{
		{app.Local, "127.0.0.1:50051", "mica-mesh agent --local"},
		{app.Local, "127.0.0.1:51003", "mica-mesh agent --local --controller-address 127.0.0.1:51003"},
		{app.LAN, "192.0.2.9:51003", "mica-mesh agent --controller-address 192.0.2.9:51003"},
	} {
		m := newScreen(Options{Config: config.Default(), Role: config.RoleController, Network: tc.network})
		m.state.phase, m.state.endpoint = running, tc.endpoint
		m.state.statusAt, m.state.now = time.Now(), time.Now()
		m.state.status = &meshv1.GetClusterStatusResponse{}
		m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
		if text := m.View().Content; !strings.Contains(text, "Waiting for Agents") || strings.Contains(text, "mica-mesh agent") || strings.Contains(text, "Qwen") {
			t.Fatalf("unexpected waiting screen: %s", text)
		}
		m.activateCommand("agents")
		if text := m.View().Content; !strings.Contains(text, tc.want) || !strings.Contains(text, "/setup") {
			t.Errorf("waiting Controller lacks exact handoff %q: %s", tc.want, text)
		}
		m.openPanel(homePanel)
		m.ctrlC()
		if !strings.Contains(m.View().Content, "Press Ctrl-C again to exit") {
			t.Fatal("waiting Controller hid exit confirmation")
		}
		m.state.statusError = true
		m.activateCommand("agents")
		if strings.Contains(m.View().Content, tc.want) {
			t.Fatal("stale status suggested adding an Agent")
		}
	}
}

func TestNetworkScreenRequiresDeliberateLANChoice(t *testing.T) {
	for _, role := range []config.Role{config.RoleWorker, config.RoleController} {
		m := newScreen(Options{Config: config.Default(), Role: role})
		m.state.phase, m.state.step = choosingNetwork, reviewStep
		m.state.interfaces = []discovery.InterfaceAddress{{Name: "en0", IPv4: "192.0.2.5"}}
		m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
		if text := m.View().Content; !strings.Contains(text, "L Start on LAN") || strings.Contains(text, "N Start") {
			t.Fatalf("network keys are not labeled L for LAN only: %s", text)
		}
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		select {
		case <-m.controls.actions:
			t.Fatal("repeated Enter after selecting a role or /start authorized LAN access")
		default:
		}
		// N means No or Back on other screens, so it must never open LAN access.
		for _, key := range []string{"n", "N"} {
			m.Update(tea.KeyPressMsg{Code: rune(key[0]), Text: key})
			select {
			case a := <-m.controls.actions:
				t.Fatalf("%s sent %v on the network screen", key, a.kind)
			default:
			}
		}
		m.Update(tea.KeyPressMsg{Code: 'l', Text: "l"})
		select {
		case a := <-m.controls.actions:
			if a.kind != acceptNetwork {
				t.Fatalf("LAN choice sent %v", a.kind)
			}
		default:
			t.Fatal("explicit LAN choice was ignored")
		}
	}
}

func TestEmptyControllerKeepsUnconfirmedCleanupAfterClear(t *testing.T) {
	m := newScreen(Options{Role: config.RoleController, Network: app.Local})
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	m.state.phase, m.state.endpoint = running, "127.0.0.1:50051"
	m.state.statusAt, m.state.now = time.Now(), time.Now()
	m.state.status = &meshv1.GetClusterStatusResponse{}
	m.records = []record{{id: "canceled", done: true, cleanup: cleanupUnconfirmed}}
	m.activateCommand("clear")
	if len(m.records) != 0 || !strings.Contains(m.View().Content, "Cleanup unconfirmed") {
		t.Fatal("empty Controller lost the cleanup warning after /clear")
	}
	m.activateCommand("help")
	if text := m.View().Content; !strings.Contains(text, "Cleanup unconfirmed") || !strings.Contains(text, "/agents") {
		t.Errorf("help does not explain the warning and next step:\n%s", text)
	}
}
