// Package doctor checks local readiness without repairs or outbound connections.
package doctor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/hardware"
	meshruntime "github.com/AbhinavSingh95/mica-mesh/internal/runtime"
	"github.com/AbhinavSingh95/mica-mesh/internal/runtime/llamacpp"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
	"golang.org/x/sys/unix"
)

// Role selects relevant local resources. Client covers direct run/status commands.
type Role string

const (
	Agent      Role = "agent"
	Controller Role = "controller"
	Client     Role = "client"
)

// Mode selects which resource checks are safe for the caller's role lifetime.
type Mode uint8

const (
	Preflight Mode = iota // Check whether a new role can acquire its ports.
	Probe                 // Also start, warm and stop one temporary Agent runtime.
	Active                // Caller owns the role; omit binds and runtime launches.
)

// Options preserves the caller's lifetime and configuration validation policy.
type Options struct {
	Mode         Mode
	Local        bool // Validate loopback-only settings, including ephemeral listeners.
	OutboundOnly bool // Remote Agents and local startup tests need no Agent listener.
}

// CheckState distinguishes failure from an omitted or unavailable observation.
type CheckState string

const (
	Passed     CheckState = "passed"
	Failed     CheckState = "failed"
	NotChecked CheckState = "not checked"
)

// Check holds one result and a concrete recovery action for failures.
type Check struct {
	Name           string
	State          CheckState
	Detail, Action string
}

// Report contains local observations; port results hold only at check time.
type Report struct {
	Checks []Check
	// StartupVerified requires a successful warm-up and clean shutdown.
	StartupVerified bool
}

// Run never repairs files or makes outbound connections. Probe explicitly owns
// one runtime start/warm-up/stop. Failed checks belong in the report; errors mean
// the requested checks could not run (invalid options or canceled invocation).
// Active does not assess health: the caller must show its current role status.
func Run(ctx context.Context, cfg config.Config, layout setup.Layout, role Role, options Options) (Report, error) {
	return run(ctx, cfg, layout, role, options, func() meshruntime.Runtime { return llamacpp.New() })
}
func run(ctx context.Context, cfg config.Config, layout setup.Layout, role Role, options Options, newRuntime func() meshruntime.Runtime) (Report, error) {
	var report Report
	mode := options.Mode
	if role != Agent && role != Controller && role != Client {
		return report, errors.New("select doctor --role agent, controller, or client")
	}
	if mode != Preflight && mode != Probe && mode != Active {
		return report, errors.New("invalid diagnosis mode")
	}
	if mode == Probe && role != Agent {
		return report, errors.New("use --probe only with --role agent")
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	record := func(name, detail, action string, err error) bool {
		check := Check{Name: name, State: Passed, Detail: detail}
		if err != nil {
			check.State = Failed
			check.Detail = err.Error()
			check.Action = action
		}
		report.Checks = append(report.Checks, check)
		return err == nil
	}
	port := func(name, address, action string) bool {
		if ctx.Err() != nil {
			return false
		}
		if mode == Active {
			report.Checks = append(report.Checks, Check{Name: name, State: NotChecked, Detail: "This session owns the role. See current status; no new port bind was attempted."})
			return true
		}
		err := checkPort(ctx, address)
		if ctx.Err() != nil {
			return false
		}
		return record(name, "Available at check time.", action, err)
	}
	// Only the Agent runs the Metal runtime. The Controller and the client also
	// run on Intel Macs.
	ready := true
	if role == Agent {
		var archErr error
		if runtime.GOARCH != "arm64" {
			archErr = errors.New("unsupported native architecture")
		}
		ready = record("architecture", runtime.GOARCH, "Install the native package on an Apple silicon Mac.", archErr)
	}
	roles := config.Role(0)
	if role == Controller {
		roles = config.RoleController
	}
	validate := config.Validate
	if options.Local {
		validate = config.ValidateLocal
	}
	if !record("configuration", "Configuration is valid.", "Correct the configuration or command options, then run doctor again.", validate(cfg, roles)) {
		return report, nil
	}
	if role == Controller {
		port("controller port", cfg.ControllerListen, "Stop the process you own on this port, or set --controller-listen HOST:PORT.")
		port("application API port", cfg.HTTPListen, "Stop the process you own on this port, or set --http-listen HOST:PORT.")
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	if role != Agent {
		report.Checks = append(report.Checks, Check{Name: "Agent files and runtime", State: NotChecked, Detail: "This role needs no local runtime or model."}, Check{Name: "controller connection", State: NotChecked, Detail: "Doctor makes no outbound connection. Use mica-mesh status to check the controller."})
		return report, ctx.Err()
	}
	setupCommand := setup.CommandForModel(cfg.Model)
	managedModel := cfg.ModelPath == ""
	if cfg.RuntimeBinary == "" || managedModel {
		var err error
		layout, err = layout.Resolve(managedModel)
		if err != nil {
			return report, err
		}
		resolved, _, err := setup.ResolveManaged(ctx, cfg, config.AssetFields{RuntimeBinary: cfg.RuntimeBinary != "", ModelPath: !managedModel}, layout)
		if interrupted := ctx.Err(); interrupted != nil {
			return report, interrupted
		}
		action := "Use /setup in the Agent workspace or run " + setupCommand + "."
		var unavailable *setup.ErrNotPrepared
		if errors.As(err, &unavailable) {
			err = unavailable.Cause
			if unavailable.PackageInvalid {
				action = "Install the native package or start the Agent with both --runtime-binary and --model-path."
			}
		}
		if err != nil {
			err = fmt.Errorf("package %s: %w", layout.ReleaseRoot, err)
		} else {
			cfg = resolved
		}
		ready = record("managed files", "Verified package: "+layout.ReleaseRoot, action, err) && ready
	}
	if managedModel {
		folderErr := writableParent(layout.DataRoot)
		if folderErr != nil {
			folderErr = fmt.Errorf("%s: %w", layout.DataRoot, folderErr)
		}
		ready = record("data folder", layout.DataRoot, "Give your user write access to the managed data folder, then run doctor again.", folderErr) && ready
	}
	if cfg.RuntimeBinary != "" {
		ready = record("runtime file", cfg.RuntimeBinary, "Set --runtime-binary to an executable llama-server file, or run "+setupCommand+".", setup.CheckAsset(cfg.RuntimeBinary, true)) && ready
	}
	if cfg.ModelPath != "" {
		ready = record("model file", cfg.ModelPath, "Set --model-path to the prepared GGUF file, or run "+setupCommand+".", setup.CheckAsset(cfg.ModelPath, false)) && ready
	}
	if !options.OutboundOnly {
		ready = port("Agent port", cfg.WorkerListen, "Stop the process you own on this port, or set --worker-listen HOST:PORT.") && ready
	}
	ready = port("runtime port", net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.RuntimePort)), "Keep the current port owner running; set --runtime-port to a free port.") && ready
	if err := ctx.Err(); err != nil {
		return report, err
	}
	if mode == Active {
		report.Checks = append(report.Checks, Check{Name: "runtime probe", State: NotChecked, Detail: "The active Agent supplies runtime health. No extra runtime was started."})
	} else if mode == Probe && ready {
		rt := newRuntime()
		startup, cancel := context.WithTimeout(ctx, 120*time.Second)
		model := cfg.AgentModel(hardware.ContextBudget(hardware.CurrentPressure()))
		startErr := rt.Start(startup, meshruntime.Config{BinaryPath: cfg.RuntimeBinary, ModelPath: cfg.ModelPath, Port: cfg.RuntimePort, Model: model})
		cancel()
		// Cleanup outlives caller cancellation, within the runtime's existing bounded
		// termination/reap policy. Stop is required even after a partial Start.
		cleanup, cancelCleanup := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		stopErr := rt.Stop(cleanup)
		cancelCleanup()
		if err := ctx.Err(); err != nil {
			return report, errors.Join(err, stopErr)
		}
		report.StartupVerified = record("runtime probe", fmt.Sprintf("Runtime became ready and stopped. Context: %d tokens.", model.ContextTokens), "Check the runtime and model paths and --runtime-port; then run doctor --probe again.", errors.Join(startErr, stopErr))
	} else {
		report.Checks = append(report.Checks, Check{Name: "runtime probe", State: NotChecked, Detail: "Use doctor --probe after the required local checks pass."})
	}
	return report, ctx.Err()
}

func writableParent(path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("managed data folder must be absolute")
	}
	for {
		info, err := os.Lstat(path)
		if err == nil {
			if !info.IsDir() {
				return errors.New("managed data parent must be a directory without a link")
			}
			return unix.Access(path, unix.W_OK|unix.X_OK)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		parent := filepath.Dir(path)
		if parent == path {
			return err
		}
		path = parent
	}
}
func checkPort(ctx context.Context, address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	// Reject names here so a diagnosis never causes a DNS lookup.
	if host != "" && net.ParseIP(host) == nil {
		return errors.New("use a numeric local IPv4 address for the port check")
	}
	var lc net.ListenConfig
	listener, err := lc.Listen(ctx, "tcp4", address)
	if err != nil {
		return err
	}
	return listener.Close()
}
