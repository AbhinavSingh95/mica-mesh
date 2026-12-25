package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
	"github.com/AbhinavSingh95/mica-mesh/internal/terminal"
)

// Only an explicit open command can replace this process. Never interpret
// copied instructions, app settings or Controller data as shell commands.
func openCodex() error {
	layout := setup.Layout{}
	profile, err := layout.AppProfile("codex")
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("Run mica-mesh connect and set up Codex CLI first.")
	}
	if err != nil {
		return errors.New("Cannot verify the Codex profile. Check Mica Mesh/Apps/codex in mica-mesh connect.")
	}
	path, err := exec.LookPath("codex")
	if err != nil || !filepath.IsAbs(path) {
		return errors.New("Codex CLI not found. Install codex and check your PATH.")
	}
	root, err := layout.ManagedDataRoot()
	if err != nil {
		return err
	}
	console, err := terminal.Open(0, 1, 2)
	if err != nil {
		return err
	}
	key, checkErr := terminal.CheckCodex(context.Background(), profile, console)
	if err := console.Close(); err != nil {
		return errors.Join(checkErr, fmt.Errorf("restore terminal: %w", err))
	}
	if errors.Is(checkErr, context.Canceled) {
		return nil
	}
	if checkErr != nil {
		return checkErr
	}
	// A profile may change while the operator enters the key.
	current, err := layout.AppProfile("codex")
	if err != nil || current != profile {
		return errors.New("Codex profile changed. Review it in mica-mesh connect.")
	}
	env := os.Environ()
	kept := env[:0]
	for _, variable := range env {
		if !strings.HasPrefix(variable, "CODEX_HOME=") && !strings.HasPrefix(variable, "MICA_MESH_API_KEY=") {
			kept = append(kept, variable)
		}
	}
	kept = append(kept, "CODEX_HOME="+filepath.Join(root, "Apps", "codex"))
	if key != "" {
		kept = append(kept, "MICA_MESH_API_KEY="+key)
	}
	args := []string{"codex", "--profile", "mica", "--no-daemon", "--strict-config", "--sandbox", "read-only"}
	if err := syscall.Exec(path, args, kept); err != nil {
		return fmt.Errorf("start Codex CLI: %w", err)
	}
	return nil
}
