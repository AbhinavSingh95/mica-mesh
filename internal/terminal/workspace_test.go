package terminal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbhinavSingh95/mica-mesh/internal/app"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/discovery"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
)

func TestAgentWorkspaceEntryDoesNotCheckAssets(t *testing.T) {
	e := testEffects()
	e.check = func(context.Context, Options) (Options, bool, error) {
		t.Error("entry checked assets")
		return Options{}, false, nil
	}
	e.profile = func(context.Context, Options) (setup.HardwareProfile, string, error) {
		t.Error("entry collected hardware")
		return setup.HardwareProfile{}, "", nil
	}
	h := startSession(t, Options{Role: config.RoleWorker, Config: config.Default(), Network: app.Local}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
}
func TestAgentSetupFinishesStopped(t *testing.T) {
	e := testEffects()
	e.start = func(context.Context, config.Config, config.Role, app.Options) (*roleHandle, error) {
		t.Error("setup started runtime")
		return nil, errors.New("unexpected start")
	}
	h := startSession(t, Options{Role: config.RoleWorker, Config: config.Default(), Network: app.Local}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: prepareModel})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && s.modelPrepared })
}

func TestAgentProfileFailureKeepsSavedRecord(t *testing.T) {
	e := testEffects()
	saved := setup.HardwareProfile{Schema: 1, CapturedAt: time.Now(), OS: "saved"}
	e.loadProfile = func(context.Context, Options) (setup.HardwareProfile, string, error) { return saved, "/saved", nil }
	e.profile = func(context.Context, Options) (setup.HardwareProfile, string, error) {
		return setup.HardwareProfile{}, "", errors.New("permission denied")
	}
	h := startSession(t, Options{Role: config.RoleWorker, Config: config.Default(), Network: app.Local}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: profileMachine})
	s := h.await(t, func(s sessionSnapshot) bool { return s.phase == failed })
	if s.profile.OS != "saved" || s.profilePath != "/saved" {
		t.Fatal("failed refresh replaced saved profile")
	}
}
func TestAgentStartMissingFilesDoesNotPrepare(t *testing.T) {
	e := testEffects()
	e.check = func(ctx context.Context, o Options) (Options, bool, error) { return o, true, nil }
	e.prepare = func(context.Context, Options, func(setup.Progress) error) (config.Config, error) {
		t.Error("start prepared files")
		return config.Config{}, nil
	}
	h := startSession(t, Options{Role: config.RoleWorker, Config: config.Default(), Network: app.Local}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: startAgent})
	// Missing files return to the workspace with the next step, not a failure.
	h.await(t, func(s sessionSnapshot) bool {
		return s.phase == idle && !s.operationBusy && !s.modelPrepared && strings.Contains(s.notice, "/setup")
	})
}
func TestAgentProfileRejectsCompetingActionsAndCancelJoins(t *testing.T) {
	e := testEffects()
	entered := make(chan struct{})
	joined := make(chan struct{})
	release := make(chan struct{})
	e.profile = func(ctx context.Context, o Options) (setup.HardwareProfile, string, error) {
		close(entered)
		<-ctx.Done()
		close(joined)
		<-release
		return setup.HardwareProfile{}, "", ctx.Err()
	}
	var checks atomic.Int32
	e.check = func(ctx context.Context, o Options) (Options, bool, error) { checks.Add(1); return o, false, nil }
	h := startSession(t, Options{Role: config.RoleWorker, Config: config.Default(), Network: app.Local}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: profileMachine})
	awaitSignal(t, entered)
	h.act(action{kind: startAgent})
	h.await(t, func(s sessionSnapshot) bool { return s.notice != "" })
	h.act(action{kind: cancelOperation})
	select {
	case <-joined:
	case <-time.After(time.Second):
		t.Fatal("not canceled")
	}
	if h.box.snapshot().phase == idle {
		t.Fatal("idle before operation joined")
	}
	close(release)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	if checks.Load() != 0 {
		t.Fatal("competing start replaced profile")
	}
}
func TestAgentCanceledStartupClosesLateHandle(t *testing.T) {
	e := testEffects()
	entered := make(chan struct{})
	canceled := make(chan struct{})
	release := make(chan struct{})
	closed := make(chan struct{})
	waited := make(chan struct{})
	e.start = func(ctx context.Context, c config.Config, r config.Role, o app.Options) (*roleHandle, error) {
		close(entered)
		<-ctx.Done()
		close(canceled)
		<-release
		return &roleHandle{close: func() error { close(closed); return nil }, wait: func() error { close(waited); return nil }}, nil
	}
	h := startSession(t, Options{Role: config.RoleWorker, Config: config.Default(), Network: app.Local}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: startAgent})
	awaitSignal(t, entered)
	h.act(action{kind: cancelOperation})
	awaitSignal(t, canceled)
	close(release)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	select {
	case <-closed:
	default:
		t.Fatal("late handle not closed")
	}
	select {
	case <-waited:
	default:
		t.Fatal("late handle not reaped")
	}
}
func TestAgentSetupRetryNeverStartsRuntime(t *testing.T) {
	e := testEffects()
	var checks atomic.Int32
	e.check = func(ctx context.Context, o Options) (Options, bool, error) {
		if checks.Add(1) == 1 {
			return o, false, errors.New("missing package")
		}
		return o, false, nil
	}
	e.start = func(context.Context, config.Config, config.Role, app.Options) (*roleHandle, error) {
		t.Error("setup retry started runtime")
		return nil, errors.New("unexpected start")
	}
	h := startSession(t, Options{Role: config.RoleWorker, Config: config.Default(), Network: app.Local}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: prepareModel})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == failed })
	h.act(action{kind: retry})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && s.modelPrepared && !s.operationBusy })
}
func TestAgentPortAndStopKeepWorkspace(t *testing.T) {
	h := startSession(t, Options{Role: config.RoleWorker, Config: config.Default(), Network: app.Local}, testEffects())
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: changePort, value: "8099"})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && s.cfg.RuntimePort == 8099 })
	h.act(action{kind: startAgent})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == running })
	h.act(action{kind: stopAgent})
	s := h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	if s.role != config.RoleWorker || s.cfg.RuntimePort != 8099 {
		t.Fatal("stop lost workspace")
	}
}

func TestAgentLANConfirmationOnlyFollowsExplicitStart(t *testing.T) {
	e := testEffects()
	var interfaces atomic.Int32
	original := e.interfaces
	e.interfaces = func() ([]discovery.InterfaceAddress, error) { interfaces.Add(1); return original() }
	h := startSession(t, Options{Role: config.RoleWorker, Config: config.Default()}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: prepareModel})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && s.modelPrepared && !s.operationBusy })
	if interfaces.Load() != 0 {
		t.Fatal("setup inspected LAN")
	}
	h.act(action{kind: startAgent})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == choosingNetwork })
	if interfaces.Load() != 1 {
		t.Fatal("start did not request LAN confirmation")
	}
}
func TestAgentProfileDoesNotNeedPackage(t *testing.T) {
	e := testEffects()
	e.check = func(context.Context, Options) (Options, bool, error) {
		t.Error("profile checked package")
		return Options{}, false, errors.New("missing package")
	}
	e.profile = func(context.Context, Options) (setup.HardwareProfile, string, error) {
		return setup.HardwareProfile{Schema: 1, OS: "darwin"}, "/saved", nil
	}
	h := startSession(t, Options{Role: config.RoleWorker, Config: config.Default()}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: profileMachine})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && s.profilePath == "/saved" && !s.operationBusy })
}

func TestAgentCancelFailureKeepsWorkspaceAndSavedProfile(t *testing.T) {
	e := testEffects()
	entered := make(chan struct{})
	e.loadProfile = func(context.Context, Options) (setup.HardwareProfile, string, error) {
		return setup.HardwareProfile{Schema: 1, OS: "saved"}, "/saved", nil
	}
	e.profile = func(ctx context.Context, o Options) (setup.HardwareProfile, string, error) {
		close(entered)
		<-ctx.Done()
		return setup.HardwareProfile{}, "", errors.New("collector cleanup failed")
	}
	h := startSession(t, Options{Role: config.RoleWorker, Config: config.Default(), Network: app.Local}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: profileMachine})
	awaitSignal(t, entered)
	notifyModel(h.controls.interrupt)
	s := h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	if s.role != config.RoleWorker || s.profile.OS != "saved" || s.profilePath != "/saved" {
		t.Fatal("cancel discarded workspace")
	}
	h.act(action{kind: changePort, value: "8098"})
	h.await(t, func(s sessionSnapshot) bool { return s.cfg.RuntimePort == 8098 })
}

func TestMissingPackageDoesNotSuggestModelSetup(t *testing.T) {
	e := testEffects()
	e.check = checkAgentFiles
	o := Options{Role: config.RoleWorker, Config: config.Default(), Network: app.Local,
		Layout: setup.Layout{ReleaseRoot: t.TempDir(), DataRoot: t.TempDir()}}
	for _, request := range []action{{kind: prepareModel}, {kind: startAgent}} {
		h := startSession(t, o, e)
		h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
		h.act(request)
		s := h.await(t, func(s sessionSnapshot) bool { return s.phase == failed && !s.operationBusy })
		if !strings.Contains(s.notice, "macOS package") || strings.Contains(s.notice, "setup") || s.modelPrepared {
			t.Fatalf("wrong recovery for a missing package: %s", s.notice)
		}
	}
}

func TestAgentFileCheckPreservesExplicitDataRoot(t *testing.T) {
	root := t.TempDir()
	o := Options{Role: config.RoleWorker, Config: config.Default(), Layout: setup.Layout{DataRoot: root}}
	got, _, err := checkAgentFiles(context.Background(), o)
	if err == nil {
		t.Fatal("missing package was accepted")
	}
	if got.Layout.DataRoot != root {
		t.Fatalf("data root changed to %q", got.Layout.DataRoot)
	}
	if got.Layout.ReleaseRoot == "" {
		t.Fatal("missing release root was not resolved")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatal("file check created files")
	}
}
func TestAgentMissingProfileRetainsStoragePath(t *testing.T) {
	e := testEffects()
	root := t.TempDir()
	path := filepath.Join(root, setup.HardwareProfileFilename)
	e.loadProfile = func(context.Context, Options) (setup.HardwareProfile, string, error) {
		return setup.HardwareProfile{}, path, os.ErrNotExist
	}
	h := startSession(t, Options{Role: config.RoleWorker, Config: config.Default(), Layout: setup.Layout{DataRoot: root}}, e)
	s := h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	if s.profilePath != path || s.profileNotice != "" {
		t.Fatal("missing profile lost storage path or became a failure")
	}
}

func TestAgentRecoveryCommandsAfterProcessExitUseLiveContext(t *testing.T) {
	for _, tc := range []struct {
		name   string
		action actionKind
	}{
		{"profile", profileMachine}, {"setup", prepareModel}, {"start", startAgent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := testEffects()
			exited := make(chan struct{})
			var starts atomic.Int32
			var waits atomic.Int32
			e.check = func(ctx context.Context, o Options) (Options, bool, error) { return o, false, ctx.Err() }
			e.profile = func(ctx context.Context, o Options) (setup.HardwareProfile, string, error) {
				return setup.HardwareProfile{Schema: 1, OS: "recovered"}, "/recovered", ctx.Err()
			}
			start := e.start
			e.start = func(ctx context.Context, c config.Config, r config.Role, o app.Options) (*roleHandle, error) {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if starts.Add(1) == 1 {
					return &roleHandle{endpoint: "local", snapshot: func() (app.AgentStatus, bool) { return app.AgentStatus{}, true }, wait: func() error { waits.Add(1); <-exited; return errors.New("unexpected runtime exit") }, close: func() error { return nil }}, nil
				}
				return start(ctx, c, r, o)
			}
			h := startSession(t, Options{Role: config.RoleWorker, Config: config.Default(), Network: app.Local}, e)
			h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
			h.act(action{kind: startAgent})
			h.await(t, func(s sessionSnapshot) bool { return s.phase == running })
			close(exited)
			failed := h.await(t, func(s sessionSnapshot) bool { return s.phase == failed && !s.operationBusy })
			if failed.notice == "" {
				t.Fatal("unexpected exit lost its failure notice")
			}
			if waits.Load() != 1 {
				t.Fatal("exited process had more than one waiter")
			}
			h.act(action{kind: tc.action})
			h.await(t, func(s sessionSnapshot) bool {
				switch tc.action {
				case profileMachine:
					return s.phase == idle && s.profilePath == "/recovered"
				case prepareModel:
					return s.phase == idle && s.modelPrepared
				default:
					return s.phase == running
				}
			})
		})
	}
}

func TestAgentStopClearsControllerChoicesAndPendingObservations(t *testing.T) {
	e := testEffects()
	candidate := discovery.Candidate{InstanceID: "one", Hostname: "Mac One", Address: "192.168.1.3:50051"}
	e.candidates = func(context.Context) ([]discovery.Candidate, error) { return []discovery.Candidate{candidate}, nil }
	start := e.start
	e.start = func(ctx context.Context, c config.Config, r config.Role, o app.Options) (*roleHandle, error) {
		if _, err := o.ResolveController(ctx, ""); err != nil {
			return nil, err
		}
		return start(ctx, c, r, o)
	}
	o := Options{Role: config.RoleWorker, Config: config.Default()}
	o.Config.RuntimeBinary = "/runtime"
	o.Config.ModelPath = "/model"
	h := startSession(t, o, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: startAgent})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == choosingNetwork })
	h.act(action{kind: acceptNetwork})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == running && len(s.candidates) == 1 })
	h.act(action{kind: chooseController, value: candidate.Address})
	h.await(t, func(s sessionSnapshot) bool {
		return s.notice == "Controller selected. Connecting now."
	})
	h.act(action{kind: stopAgent})
	stopped := h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	if len(stopped.candidates) != 0 {
		t.Fatal("stopped workspace retained Controller choices")
	}
	h.s.observations.mu.Lock()
	pending := len(h.s.observations.candidates)
	h.s.observations.mu.Unlock()
	if pending != 0 {
		t.Fatal("pending observation can restore stopped Controller choices")
	}
	h.s.choiceMu.Lock()
	choice := h.s.choice
	h.s.choiceMu.Unlock()
	if choice != "" {
		t.Fatal("stop retained queued Controller choice")
	}
}

func TestAgentAssetRecheckClearsPriorPreparedState(t *testing.T) {
	for _, tc := range []struct {
		name      string
		operation actionKind
	}{{"setup", prepareModel}, {"start", startAgent}} {
		t.Run(tc.name, func(t *testing.T) {
			e := testEffects()
			var checks atomic.Int32
			e.check = func(ctx context.Context, o Options) (Options, bool, error) {
				if checks.Add(1) > 1 {
					return o, false, errors.New("model digest changed")
				}
				return o, false, nil
			}
			h := startSession(t, Options{Role: config.RoleWorker, Config: config.Default(), Network: app.Local}, e)
			h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
			h.act(action{kind: prepareModel})
			h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && s.modelPrepared && !s.operationBusy })
			h.act(action{kind: tc.operation})
			failed := h.await(t, func(s sessionSnapshot) bool { return s.phase == failed && !s.operationBusy })
			if failed.modelPrepared {
				t.Fatal("failed asset recheck still reports prepared files")
			}
		})
	}
}

func TestAgentChecksManualFilesBeforeOfferingPreparation(t *testing.T) {
	root := t.TempDir()
	runtimePath := filepath.Join(root, "server")
	modelPath := filepath.Join(root, "model")
	unreadable := filepath.Join(root, "unreadable")
	for path, mode := range map[string]os.FileMode{runtimePath: 0700, modelPath: 0600, unreadable: 0000} {
		if err := os.WriteFile(path, []byte("fixture"), mode); err != nil {
			t.Fatal(err)
		}
	}
	missing := filepath.Join(root, "missing")
	for _, tc := range []struct{ name, runtime, model, flag string }{
		{"missing runtime", missing, modelPath, "--runtime-binary"},
		{"non-executable runtime", modelPath, modelPath, "--runtime-binary"},
		{"runtime directory", root, modelPath, "--runtime-binary"},
		{"missing model", runtimePath, missing, "--model-path"},
		{"model directory", runtimePath, root, "--model-path"},
		{"unreadable model", runtimePath, unreadable, "--model-path"},
		{"bad runtime with managed model", missing, "", "--runtime-binary"},
		{"bad model with managed runtime", "", missing, "--model-path"},
		{"valid manual files", runtimePath, modelPath, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Default()
			cfg.RuntimeBinary, cfg.ModelPath = tc.runtime, tc.model
			assets := config.AssetFields{RuntimeBinary: tc.runtime != "", ModelPath: tc.model != ""}
			checked, consent, err := checkAgentFiles(context.Background(), Options{Role: config.RoleWorker, Config: cfg, Assets: assets})
			if consent {
				t.Fatal("offered download for manual file")
			}
			if tc.flag == "" {
				if err != nil || checked.Config != cfg {
					t.Fatalf("valid files changed: %+v, %v", checked.Config, err)
				}
				return
			}
			path := tc.runtime
			if tc.flag == "--model-path" {
				path = tc.model
			}
			if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), tc.flag) {
				t.Fatalf("wanted file and correction flag, got %v", err)
			}
		})
	}
}

func TestAgentFileCheckRejectsExplicitEmptyModel(t *testing.T) {
	o := Options{Config: config.Default(), Role: config.RoleWorker, Assets: config.AssetFields{ModelPath: true}}
	if _, consent, err := checkAgentFiles(context.Background(), o); err == nil || consent {
		t.Fatal("empty explicit path offered download")
	}
}

// A stopped Agent has no connection to restart. /controller saves the address,
// and /start uses it.
func TestStoppedAgentSavesControllerAddressForStart(t *testing.T) {
	e := testEffects()
	addresses := make(chan string, 1)
	start := e.start
	e.start = func(ctx context.Context, c config.Config, r config.Role, o app.Options) (*roleHandle, error) {
		addresses <- c.ControllerAddress
		return start(ctx, c, r, o)
	}
	o := Options{Role: config.RoleWorker, Config: config.Default()}
	o.Config.RuntimeBinary = "/runtime"
	o.Config.ModelPath = "/model"
	h := startSession(t, o, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: changeAddress, value: "192.168.1.3:50051"})
	h.await(t, func(s sessionSnapshot) bool {
		return s.phase == idle && s.notice == "Controller address saved. Use /start to connect."
	})
	h.act(action{kind: startAgent})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == choosingNetwork })
	h.act(action{kind: acceptNetwork})
	select {
	case got := <-addresses:
		if got != "192.168.1.3:50051" {
			t.Fatalf("start address=%q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("start did not use the saved address")
	}
}

// A blocked LAN browse appeared only in /logs. The Agent screen names the cause
// and the manual route, and a typed address connects without waiting a retry.
func TestBlockedDiscoveryShowsRecoveryAndAddressConnectsAtOnce(t *testing.T) {
	e := testEffects()
	e.candidates = func(context.Context) ([]discovery.Candidate, error) {
		return nil, fmt.Errorf("browse controllers: %w", discovery.ErrLocalNetworkDenied)
	}
	reconnected := make(chan struct{}, 1)
	start := e.start
	e.start = func(ctx context.Context, c config.Config, r config.Role, o app.Options) (*roleHandle, error) {
		_, _ = o.ResolveController(ctx, "") // Fails; membership would retry later.
		h, err := start(ctx, c, r, o)
		if h != nil {
			h.reconnect = func() { reconnected <- struct{}{} }
		}
		return h, err
	}
	o := Options{Role: config.RoleWorker, Config: config.Default()}
	o.Config.RuntimeBinary = "/runtime"
	o.Config.ModelPath = "/model"
	h := startSession(t, o, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: startAgent})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == choosingNetwork })
	h.act(action{kind: acceptNetwork})
	blocked := h.await(t, func(s sessionSnapshot) bool { return s.phase == running && s.discoveryProblem != "" })
	if !strings.Contains(blocked.discoveryProblem, "Local Network") || !strings.Contains(blocked.discoveryProblem, "/controller") {
		t.Fatalf("discovery problem=%q", blocked.discoveryProblem)
	}
	h.act(action{kind: changeAddress, value: "192.168.1.3:50051"})
	h.await(t, func(s sessionSnapshot) bool {
		return s.discoveryProblem == "" && s.notice == "Controller selected. Connecting now."
	})
	select {
	case <-reconnected:
	case <-time.After(2 * time.Second):
		t.Fatal("address selection did not end the retry delay")
	}
}
