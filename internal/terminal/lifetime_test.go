package terminal

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbhinavSingh95/mica-mesh/internal/app"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
)

func TestGuidedPreparationProgressAndResultStayOwned(t *testing.T) {
	e := testEffects()
	e.check = func(ctx context.Context, o Options) (Options, bool, error) {
		return o, o.Config.ModelPath != "/prepared/model", nil
	}
	release := make(chan struct{})
	var once atomic.Bool
	t.Cleanup(func() {
		if once.CompareAndSwap(false, true) {
			close(release)
		}
	})
	var prepared, started atomic.Int32
	e.prepare = func(ctx context.Context, o Options, report func(setup.Progress) error) (config.Config, error) {
		prepared.Add(1)
		if err := report(setup.Progress{Phase: setup.Downloading, CompletedBytes: 4, TotalBytes: 8}); err != nil {
			return o.Config, err
		}
		select {
		case <-release:
		case <-ctx.Done():
			return o.Config, ctx.Err()
		}
		if err := report(setup.Progress{Phase: setup.Complete, CompletedBytes: 8, TotalBytes: 8}); err != nil {
			return o.Config, err
		}
		o.Config.RuntimeBinary, o.Config.ModelPath = "/prepared/runtime", "/prepared/model"
		return o.Config, nil
	}
	e.start = func(ctx context.Context, cfg config.Config, role config.Role, options app.Options) (*roleHandle, error) {
		if cfg.RuntimeBinary != "/prepared/runtime" || cfg.ModelPath != "/prepared/model" {
			t.Error("role did not consume preparation result")
		}
		started.Add(1)
		return testEffects().start(ctx, cfg, role, options)
	}
	h := startSession(t, Options{Config: config.Default(), Role: config.RoleWorker, Network: app.Local}, e)
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && !s.operationBusy })
	h.act(action{kind: prepareModel})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == awaitingConsent })
	if prepared.Load() != 0 || started.Load() != 0 {
		t.Fatal("effect began before consent")
	}
	h.act(action{kind: consent})
	s := h.await(t, func(s sessionSnapshot) bool { return s.progress.CompletedBytes == 4 })
	if s.phase != preparing || started.Load() != 0 {
		t.Fatal("progress claimed completed preparation")
	}
	if once.CompareAndSwap(false, true) {
		close(release)
	}
	h.await(t, func(s sessionSnapshot) bool { return s.phase == idle && s.modelPrepared })
	if started.Load() != 0 {
		t.Fatal("preparation started runtime")
	}
	h.act(action{kind: startAgent})
	h.await(t, func(s sessionSnapshot) bool { return s.phase == running && s.agent.Report != nil })
	if prepared.Load() != 1 || started.Load() != 1 {
		t.Fatal("preparation or startup was replayed")
	}
}

func TestUnknownAgentMetadataShowsUnavailable(t *testing.T) {
	m := newScreen(Options{Role: config.RoleController, Config: config.Default()})
	m.state.phase = running
	m.state.now = time.Now()
	m.state.statusAt = m.state.now
	w := idleWorker()
	w.WorkerId = "unknown-agent"
	w.State = 999
	w.Report.RuntimeState = 999
	w.Model.Id = m.state.cfg.Model
	m.state.status = &meshv1.GetClusterStatusResponse{Workers: []*meshv1.WorkerInfo{nil, w}}
	if strings.Contains(m.View().Content, "1 ready") {
		t.Fatal("unknown Agent counted as ready")
	}
	m.activateCommand("agents")
	text := m.View().Content
	if !strings.Contains(text, "unknown-agent") || !strings.Contains(text, "Unavailable") {
		t.Fatal("unknown metadata has no readable fallback")
	}
}
