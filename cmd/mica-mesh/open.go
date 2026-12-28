package main

import (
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

// Only an explicit Open action can replace this process. Never interpret
// copied instructions, app settings or Controller data as shell commands.
func openApp(launch terminal.Launch) error {
	p := launch.Profile
	layout := setup.Layout{}
	root, err := layout.ManagedDataRoot()
	if err != nil {
		return err
	}
	path, err := exec.LookPath(p.App)
	if err != nil || !filepath.IsAbs(path) {
		return fmt.Errorf("Install %s and check your PATH.", p.App)
	}
	// Recheck the exact selection after discovery and terminal restoration.
	if current, err := layout.AppProfile(p.App); err != nil || current != p {
		return errors.New("Profile changed. Review it in mica-mesh connect.")
	}
	dir := filepath.Join(root, "Apps", p.App)
	args := []string{p.App}
	env := os.Environ()
	kept := env[:0]
	for _, variable := range env {
		name, _, _ := strings.Cut(variable, "=")
		if name == "MICA_MESH_API_KEY" || name == "OPENAI_API_KEY" || name == "OPENAI_BASE_URL" ||
			p.App == "codex" && name == "CODEX_HOME" ||
			p.App == "llm" && strings.HasPrefix(name, "LLM_") ||
			p.App == "aider" && (strings.HasPrefix(name, "AIDER_") || name == "HOME" || name == "PWD" || name == "OPENAI_API_BASE") {
			continue
		}
		kept = append(kept, variable)
	}
	switch p.App {
	case "codex":
		args = append(args, "--profile", "mica", "--no-daemon", "--strict-config", "--sandbox", "read-only")
		kept = append(kept, "CODEX_HOME="+dir)
		if launch.Key != "" {
			kept = append(kept, "MICA_MESH_API_KEY="+launch.Key)
		}
	case "llm":
		args = append(args, "chat", "-m", p.LLMKeyName()+"-"+p.Model)
		kept = append(kept, "LLM_USER_PATH="+dir)
	case "aider":
		// Aider loads .env from the working directory and home with override
		// enabled. Keep both away from unrelated project settings and keys.
		if err := os.Chdir(dir); err != nil {
			return fmt.Errorf("open Aider folder: %w", err)
		}
		key := launch.Key
		if key == "" {
			key = "local"
		}
		kept = append(kept, "HOME="+dir, "PWD="+dir, "AIDER_OPENAI_API_KEY="+key)
		args = append(args, "--openai-api-base", p.Base, "--env-file", filepath.Join(dir, p.Filename()),
			"--model", "openai/"+p.Model, "--chat-mode", "ask", "--map-tokens", "0", "--no-git",
			"--no-analytics", "--no-check-update", "--no-show-release-notes", "--no-show-model-warnings")
	default:
		return errors.New("Choose a supported app in mica-mesh connect.")
	}
	if err := syscall.Exec(path, args, kept); err != nil {
		return fmt.Errorf("start %s: %w", p.App, err)
	}
	return nil
}
