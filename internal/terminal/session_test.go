package terminal

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/AbhinavSingh95/mica-mesh/internal/controller"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
)

func TestStatusCapacityExpires(t *testing.T) {
	now := time.Now()
	if !capacityFresh(now, now.Add(2999*time.Millisecond)) || capacityFresh(now, now.Add(3*time.Second)) {
		t.Fatal("status expiry boundary")
	}
}
func TestTinyViewKeepsCancelAndExit(t *testing.T) {
	m := newScreen(Options{})
	m.Update(tea.WindowSizeMsg{Width: 30, Height: 8})
	if !strings.Contains(m.View().Content, "Resize") {
		t.Fatal("no resize recovery")
	}
	m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	select {
	case <-m.controls.interrupt:
	default:
		t.Fatal("tiny view lost cancellation")
	}
}

func awaitSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("effect barrier timed out")
	}
}
func TestPollStartsAtMostOncePerSecondAndKeepsOneOwner(t *testing.T) {
	base := time.Now()
	now := base
	e := testEffects()
	e.now = func() time.Time { return now }
	s := newSession(Options{}, e, newControls(), newMailbox())
	s.state.phase = running
	s.roleCtx = context.Background()
	gate := make(chan struct{})
	calls := make(chan time.Time, 4)
	s.process = &roleHandle{requests: func() controller.RequestCounts { return controller.RequestCounts{} }}
	s.client = &controllerConnection{status: func(ctx context.Context) (*meshv1.GetClusterStatusResponse, error) {
		deadline, _ := ctx.Deadline()
		calls <- deadline
		<-gate
		return nil, errors.New("offline")
	}}
	s.startPoll()
	deadline := <-calls
	if !deadline.Equal(base.Add(2 * time.Second)) {
		t.Fatal("wrong status budget")
	}
	now = base.Add(2 * time.Second)
	s.startPoll()
	select {
	case <-calls:
		t.Fatal("overlapping status calls")
	default:
	}
	close(gate)
	<-s.poll
	s.poll = nil
	now = base.Add(500 * time.Millisecond)
	s.startPoll()
	if s.poll != nil {
		t.Fatal("early second poll")
	}
	now = base.Add(2 * time.Second)
	s.startPoll()
	<-calls
	<-s.poll
}
