package terminal

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"time"

	"github.com/AbhinavSingh95/mica-mesh/internal/app"
	"github.com/AbhinavSingh95/mica-mesh/internal/background"
	"github.com/AbhinavSingh95/mica-mesh/internal/client"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/controller"
	"github.com/AbhinavSingh95/mica-mesh/internal/discovery"
	"github.com/AbhinavSingh95/mica-mesh/internal/doctor"
	"github.com/AbhinavSingh95/mica-mesh/internal/hardware"
	"github.com/AbhinavSingh95/mica-mesh/internal/remote"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
)

// roleHandle holds only the owned effects the session uses. Production adapts
// app.Process; tests can hold startup and shutdown without launching a runtime.
type roleHandle struct {
	pairing               *remote.Authority
	endpoint, dialAddress string
	apiBaseURL            string // Empty for Agent.
	advertiseErr          error  // Why Agents cannot discover this Controller.
	snapshot              func() (app.AgentStatus, bool)
	requests              func() controller.RequestCounts
	reconnect             func() // Ends an Agent's retry delay; nil when not supported.
	wait, close           func() error
}
type controllerConnection struct {
	status func(context.Context) (*meshv1.GetClusterStatusResponse, error)
	close  func() error
}
type sessionEffects struct {
	background  func(context.Context, string, background.Settings) (*background.Status, error)
	loadProfile func(context.Context, Options) (setup.HardwareProfile, string, error)
	profile     func(context.Context, Options) (setup.HardwareProfile, string, error)
	pressure    func() hardware.Pressure
	check       func(context.Context, Options) (Options, bool, error)
	prepare     func(context.Context, Options, func(setup.Progress) error) (config.Config, error)
	start       func(context.Context, config.Config, config.Role, app.Options) (*roleHandle, error)
	connect     func(string) (*controllerConnection, error)
	interfaces  func() ([]discovery.InterfaceAddress, error)
	candidates  func(context.Context) ([]discovery.Candidate, error)
	diagnose    func(context.Context, config.Config, setup.Layout, doctor.Role, doctor.Options) (doctor.Report, error)
	now         func() time.Time
}

func productionEffects() sessionEffects {
	return sessionEffects{
		background: background.Manage,
		check:      checkAgentFiles, prepare: prepareAgentFiles,
		loadProfile: loadAgentProfile, profile: collectAgentProfile, pressure: hardware.CurrentPressure,
		start: func(ctx context.Context, cfg config.Config, role config.Role, o app.Options) (*roleHandle, error) {
			p, err := app.Start(ctx, cfg, role, o)
			if err != nil {
				return nil, err
			}
			return &roleHandle{
				pairing: p.Pairing(), endpoint: p.AdvertisedControllerAddress(), dialAddress: p.ControllerAddress(),
				apiBaseURL: p.APIBaseURL(), advertiseErr: p.AdvertiseError(),
				snapshot: p.AgentStatus, requests: p.ControllerRequests,
				reconnect: p.Reconnect, wait: p.Wait, close: p.Close,
			}, nil
		},
		connect: func(address string) (*controllerConnection, error) {
			c, err := client.New(address)
			if err != nil {
				return nil, err
			}
			return &controllerConnection{status: c.Status, close: c.Close}, nil
		},
		interfaces: discovery.InterfaceAddresses, candidates: discovery.Candidates, diagnose: doctor.Run, now: time.Now,
	}
}
func validateRole(o Options) error {
	if o.Network == app.Local {
		return config.ValidateLocal(o.Config, o.Role)
	}
	return config.Validate(o.Config, o.Role)
}

func (e sessionEffects) testStartup(ctx context.Context, o Options) error {
	report, err := e.diagnose(ctx, o.Config, o.Layout, doctor.Agent, doctor.Options{
		Mode: doctor.Probe, Local: o.Network == app.Local, OutboundOnly: true,
	})
	if err != nil {
		return err
	}
	for _, check := range report.Checks {
		if check.State == doctor.Failed {
			return fmt.Errorf("%s: %s. %s", check.Name, check.Detail, check.Action)
		}
	}
	if !report.StartupVerified {
		return errors.New("startup was skipped. Use /doctor to check the Agent")
	}
	return nil
}

// Resolve roots at the Agent boundary, so a missing bundle cannot block Controller.
func checkAgentFiles(ctx context.Context, o Options) (Options, bool, error) {
	if err := checkManualAssets(o); err != nil {
		return o, false, err
	}
	if o.Assets.RuntimeBinary && o.Assets.ModelPath {
		return o, false, validateRole(o)
	}
	var err error
	o.Layout, err = o.Layout.ForModel(o.Config.Model)
	if err != nil {
		return o, false, err
	}
	o.Layout, err = o.Layout.Resolve(!o.Assets.ModelPath)
	if err != nil {
		return o, false, err
	}
	cfg, release, err := setup.ResolveManaged(ctx, o.Config, o.Assets, o.Layout)
	o.Release = release
	if err == nil {
		o.Config = cfg
		return o, false, validateRole(o)
	}
	// Consent needs a verified package and a failure that setup repairs.
	var unprepared *setup.ErrNotPrepared
	if release == nil || !errors.As(err, &unprepared) || !unprepared.NeedsSetup() {
		return o, false, err
	}
	return o, true, nil
}
func checkManualAssets(o Options) error {
	if o.Assets.RuntimeBinary {
		if err := setup.CheckAsset(o.Config.RuntimeBinary, true); err != nil {
			return fmt.Errorf("check runtime %q: %w. Set --runtime-binary to an executable llama-server file", o.Config.RuntimeBinary, err)
		}
	}
	if o.Assets.ModelPath {
		if err := setup.CheckAsset(o.Config.ModelPath, false); err != nil {
			return fmt.Errorf("check model %q: %w. Set --model-path to a readable GGUF file", o.Config.ModelPath, err)
		}
	}
	return nil
}
func prepareAgentFiles(ctx context.Context, o Options, progress func(setup.Progress) error) (config.Config, error) {
	if o.Release == nil {
		return o.Config, errors.New("Agent package is missing; install the native package and retry")
	}
	manager := setup.New(o.Layout, *o.Release, nil)
	installed, err := manager.Prepare(ctx, progress)
	if err != nil {
		return o.Config, err
	}
	o.Config = installed.Apply(o.Config, o.Assets)
	// An operator-owned file can change during a managed download.
	if err := checkManualAssets(o); err != nil {
		return o.Config, err
	}
	return o.Config, validateRole(o)
}

func loadAgentProfile(ctx context.Context, o Options) (setup.HardwareProfile, string, error) {
	root, err := o.Layout.ManagedDataRoot()
	if err != nil {
		return setup.HardwareProfile{}, "", err
	}
	p, err := setup.LoadHardwareProfile(ctx, root)
	return p, filepath.Join(root, setup.HardwareProfileFilename), err
}
func collectAgentProfile(ctx context.Context, o Options) (setup.HardwareProfile, string, error) {
	root, err := o.Layout.ManagedDataRoot()
	if err != nil {
		return setup.HardwareProfile{}, "", err
	}
	p := setup.HardwareProfile{Schema: 1, CapturedAt: time.Now().UTC(), OS: runtime.GOOS, Hardware: hardware.Profile(ctx)}
	p.MetalBudgetBytes = hardware.MetalBudget()
	if err := ctx.Err(); err != nil {
		return setup.HardwareProfile{}, "", err
	}
	if err := setup.SaveHardwareProfile(ctx, root, p); err != nil {
		return setup.HardwareProfile{}, "", err
	}
	return p, filepath.Join(root, setup.HardwareProfileFilename), nil
}

// Reopening the Agent observes the existing job. Keep its settings for the
// stopped workspace, even when the new terminal supplied different defaults.
func (e sessionEffects) loadWorkspace(ctx context.Context, o Options) operationResult {
	bg, err := e.background(ctx, "status", background.Settings{})
	if err != nil {
		return operationResult{kind: managingBackground, err: err}
	}
	if bg != nil {
		cfg, err := bg.Config()
		if err != nil {
			// The current release may no longer include this model. Still allow Stop.
			return operationResult{kind: managingBackground, background: bg}
		}
		o.Config, o.Network, o.Assets = cfg, bg.Network, config.AssetFields{}
		if bg.Network == app.Remote {
			o.RemoteDir, err = o.Layout.ManagedDataRoot()
			if err != nil {
				return operationResult{kind: managingBackground, err: err}
			}
		}
	}
	p, path, err := e.loadProfile(ctx, o)
	r := operationResult{kind: idle, background: bg, options: o, profile: p, profilePath: path, err: err}
	if !o.Assets.ModelPath {
		r.modelFiles = o.Layout.ModelFiles(ctx)
	}
	if o.Network == app.Remote {
		r.enrolment = checkEnrolment(o.RemoteDir)
	}
	return r
}
