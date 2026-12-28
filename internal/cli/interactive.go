package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/AbhinavSingh95/mica-mesh/internal/app"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
	"github.com/AbhinavSingh95/mica-mesh/internal/terminal"
)

// Guided returns an explicit app launch only after terminal I/O has stopped.
// The caller must restore the terminal before starting the app.
func Guided(ctx context.Context, args []string, console *terminal.Console) (*terminal.Launch, error) {
	args, _, _, _, err := commonFlags(args)
	if err != nil {
		return nil, err
	}
	if len(args) > 0 && args[0] == "open" {
		return terminal.OpenApp(ctx, args[1], console)
	}
	if len(args) > 0 && args[0] == "connect" {
		c, err := parse(args)
		if err != nil {
			return nil, err
		}
		if c.connectModel != "" {
			return nil, fmt.Errorf("use --plain with --test or --app, or choose the model in Connect")
		}
		return terminal.Connect(ctx, c.baseURL, console)
	}
	options, err := guidedOptions(args)
	if err != nil {
		return nil, err
	}
	return nil, terminal.Run(ctx, options, console)
}

func guidedOptions(args []string) (terminal.Options, error) {
	options := terminal.Options{Config: config.Default(), Network: app.LAN, Version: setup.InstalledVersion()}
	if len(args) == 0 || args[0] == "ui" && len(args) == 1 {
		home, err := os.UserHomeDir()
		if err != nil {
			return options, fmt.Errorf("find configuration home: %w", err)
		}
		loaded, err := config.Load(filepath.Join(home, ".config", "mica-mesh", "config.json"), false)
		if err != nil {
			return options, err
		}
		options.Config, options.Assets = loaded.Config, loaded.Assets
		options.Config.AgentModels = !loaded.ModelSet
		return options, nil
	}
	if args[0] == "ui" {
		return options, fmt.Errorf("ui has no role options; use agent or controller")
	}
	c, err := parse(args)
	if err != nil {
		return options, err
	}
	if c.name != "controller" && c.name != "agent" {
		return options, fmt.Errorf("guided mode needs agent or controller; use --help")
	}
	if c.remoteAgent {
		options.Network = app.Remote
		options.RemoteDir = c.remoteDir
	} else if c.remoteDir != "" {
		return options, fmt.Errorf("use controller --plain --remote DIR for the cloud service")
	}
	options.Config = c.cfg
	options.Assets = c.assets
	options.Role = c.roles
	options.GuidedSetup = len(args) == 1
	if c.local {
		options.Network = app.Local
	}
	return options, nil
}
