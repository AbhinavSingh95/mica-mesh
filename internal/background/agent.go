// Package background manages one opt-in macOS Agent for the current user.
package background

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/AbhinavSingh95/mica-mesh/internal/app"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"golang.org/x/sys/unix"
)

// Settings pins the owner's choices. Resolve the package and credential again
// at each launch. Never copy secrets or executable paths from the Agent config.
type Settings struct {
	Model                           string
	Network                         app.NetworkMode
	ControllerAddress, WorkerListen string
	ContextTokens, RuntimePort      int
	MainsOnly, PauseOnUse, Login    bool
}

// NewSettings captures only managed model and serving choices.
func NewSettings(cfg config.Config, mode app.NetworkMode, login bool) Settings {
	return Settings{Model: cfg.Model, Network: mode, Login: login,
		ControllerAddress: cfg.ControllerAddress, WorkerListen: cfg.WorkerListen,
		ContextTokens: cfg.ContextTokens, RuntimePort: cfg.RuntimePort, MainsOnly: cfg.MainsOnly, PauseOnUse: cfg.PauseOnUse}
}

// Status contains no prompts, request IDs or credentials. Only a live reply
// can report capacity, even after an unclean exit or a machine restart.
type Status struct {
	Settings
	Paused bool
	Live
}

// Live is the read-only reply on the private status socket.
type Live struct {
	Controller, WorkerID   string
	Connected, Ready, Busy bool
	Reason, Problem        string
	Tokens                 int
	Finished, Succeeded    uint64
	LastResult             string
	LastEnd                time.Time
	LastDuration           time.Duration
}

// State distinguishes model readiness from Controller connectivity.
func (s Status) State() string {
	switch {
	case !s.Ready && s.Problem != "" && !s.Busy:
		return "Unavailable"
	case s.Busy:
		return "Busy"
	case !s.Paused && s.Reason == app.OwnerPause:
		return "Resuming"
	case s.Paused || s.Reason != "":
		return "Paused"
	case !s.Ready:
		return "Starting"
	case !s.Connected:
		return "Waiting"
	default:
		return "Serving"
	}
}

// Config reconstructs the stopped workspace without checking or preparing files.
func (s Settings) Config() (config.Config, error) {
	cfg := config.Default()
	entry, ok := config.LookupModel(s.Model)
	if !ok {
		return cfg, errors.New("choose a managed model for background use")
	}
	if s.Network == app.Local {
		cfg.LocalDefaults(config.RoleWorker)
		cfg.ControllerAddress, cfg.WorkerListen = s.ControllerAddress, s.WorkerListen
	} else if s.Network != app.Remote {
		return cfg, errors.New("use a local or remote Controller for background serving")
	}
	cfg.Model, cfg.ModelDescriptor = entry.ID, entry.Model
	cfg.RuntimePort, cfg.ContextTokens = s.RuntimePort, s.ContextTokens
	cfg.MainsOnly, cfg.PauseOnUse = s.MainsOnly, s.PauseOnUse
	return cfg, nil
}

// Serve runs in the launchd job. The socket only supplies snapshots. All
// owner changes go through the private job directory.
func Serve(ctx context.Context) (err error) {
	dir, root, err := (setup.Layout{}).BackgroundDirectory(false)
	if err != nil {
		return err
	}
	defer root.Close()
	lock, err := openSettings(dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("another background Agent owns this setup: %w", err)
	}
	if err := remove(filepath.Join(dir, "issue")); err != nil {
		return err
	}
	defer func() {
		if err != nil && ctx.Err() == nil {
			err = errors.Join(err, writeNew(filepath.Join(dir, "issue"), []byte(err.Error())))
		}
	}()
	var settings Settings
	if err := json.NewDecoder(io.LimitReader(lock, 4096)).Decode(&settings); err != nil {
		return err
	}
	cfg, err := settings.Config()
	if err != nil {
		return err
	}
	layout, err := (setup.Layout{}).Resolve(true)
	if err != nil {
		return err
	}
	cfg, _, err = setup.ResolveManaged(ctx, cfg, config.AssetFields{}, layout)
	if err != nil {
		return err
	}
	options := app.Options{Network: settings.Network, Paused: func() bool { return paused(dir) }}
	if settings.Network == app.Remote {
		options.RemoteDir = layout.DataRoot
	}
	path := filepath.Join(dir, "live")
	if err := remove(path); err != nil {
		return err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	defer listener.Close()
	p, err := app.Start(ctx, cfg, config.RoleWorker, options)
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		done <- errors.Join(p.Wait(), listener.Close())
	}()
	for {
		conn, err := listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return <-done
			}
			return errors.Join(err, p.Close(), <-done)
		}
		// A slow or closed monitor must never block inference or shutdown.
		if conn.SetWriteDeadline(time.Now().Add(time.Second)) == nil {
			a, _ := p.AgentStatus()
			_ = json.NewEncoder(conn).Encode(snapshot(a))
		}
		_ = conn.Close()
	}
}

func snapshot(a app.AgentStatus) Live {
	r := a.Report
	status := Live{
		Controller: a.Membership.ControllerAddress, Connected: a.Membership.Registered,
		Ready: r.GetRuntimeState() == meshv1.RuntimeState_RUNTIME_STATE_READY,
		Busy:  r.GetActive(), Reason: r.GetPauseReason(), Problem: a.Membership.Problem,
		Tokens: a.ContextTokens, WorkerID: a.WorkerID,
		Finished: a.Requests.Finished, Succeeded: a.Requests.Succeeded,
	}
	if a.Requests.Finished > 0 {
		status.LastResult = a.Requests.LastResult.String()
		status.LastEnd = a.Requests.LastEnd
		status.LastDuration = a.Requests.LastDuration
	}
	if !status.Ready && r.GetLastError() != "" {
		status.Problem = r.GetLastError()
	}
	return status
}

func paused(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, "paused"))
	return !errors.Is(err, os.ErrNotExist) // Fail closed if owner state is unreadable.
}
