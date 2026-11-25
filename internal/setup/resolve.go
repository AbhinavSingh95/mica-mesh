package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"golang.org/x/sys/unix"
)

// ErrNotPrepared reports unavailable managed assets and preserves their cause.
type ErrNotPrepared struct {
	Cause          error
	PackageInvalid bool // The installed release failed verification.
}

func (e *ErrNotPrepared) Error() string {
	if e.PackageInvalid {
		return fmt.Sprintf("check installed package: %v; install the native package, then run mica-mesh setup", e.Cause)
	}
	return fmt.Sprintf("managed files are not prepared: %v; run mica-mesh setup", e.Cause)
}
func (e *ErrNotPrepared) Unwrap() error { return e.Cause }

// ResolveManaged fills asset settings omitted from the file and visited flags.
// It reads local metadata without downloads or writes.
func ResolveManaged(ctx context.Context, cfg config.Config, fields config.AssetFields, layout Layout) (config.Config, error) {
	if fields.RuntimeBinary && !filepath.IsAbs(cfg.RuntimeBinary) {
		return cfg, errors.New("worker runtime_binary must be an absolute path")
	}
	if fields.ModelPath && !filepath.IsAbs(cfg.ModelPath) {
		return cfg, errors.New("worker model_path must be an absolute path")
	}
	if fields.Backend && cfg.Backend != "cpu" && cfg.Backend != "metal" {
		return cfg, errors.New("backend must be metal or cpu")
	}
	if fields.RuntimeBinary && fields.ModelPath {
		return cfg, nil
	}
	if err := ctx.Err(); err != nil {
		return cfg, err
	}
	defaults := config.Default()
	if cfg.ModelDescriptor != defaults.ModelDescriptor || cfg.Model != defaults.Model {
		return cfg, &ErrNotPrepared{Cause: errors.New("managed files require the pinned model descriptor; use manual paths for another descriptor")}
	}
	release, err := LoadRelease(ctx, layout.ReleaseRoot)
	if interrupted := ctx.Err(); interrupted != nil {
		return cfg, interrupted
	}
	if err != nil {
		return cfg, &ErrNotPrepared{Cause: err, PackageInvalid: true}
	}
	if !fields.RuntimeBinary && fields.Backend && cfg.Backend != release.Backend {
		return cfg, &ErrNotPrepared{Cause: errors.New("backend differs from the packaged runtime; set runtime_binary to a matching manual runtime")}
	}
	installed, err := LoadInstallation(ctx, layout, release)
	if interrupted := ctx.Err(); interrupted != nil {
		return cfg, interrupted
	}
	if err != nil {
		return cfg, &ErrNotPrepared{Cause: err}
	}
	if !fields.RuntimeBinary {
		cfg.RuntimeBinary = installed.RuntimeBinary
	}
	if !fields.ModelPath {
		cfg.ModelPath = installed.ModelPath
	}
	if !fields.Backend {
		cfg.Backend = installed.Backend
	}
	return cfg, nil
}

// Resolve fills omitted roots from the installed executable and the user's home.
// It follows the CLI link and does not create or verify any assets.
func (l Layout) Resolve() (Layout, error) {
	if l.ReleaseRoot == "" {
		executable, err := os.Executable()
		if err != nil {
			return l, fmt.Errorf("find installed CLI: %w", err)
		}
		l.ReleaseRoot, err = installedReleaseRoot(executable)
		if err != nil {
			return l, err
		}
	}
	var err error
	l.DataRoot, err = l.ManagedDataRoot()
	return l, err
}

func installedReleaseRoot(executable string) (string, error) {
	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return "", fmt.Errorf("resolve installed CLI path: %w; reinstall the native package", err)
	}
	return filepath.Dir(filepath.Dir(resolved)), nil
}

// ManagedDataRoot selects per-user storage without inspecting the package.
func (l Layout) ManagedDataRoot() (string, error) {
	if l.DataRoot != "" {
		return l.DataRoot, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find managed data home: %w", err)
	}
	return filepath.Join(home, "Library", "Application Support", "Mica Mesh"), nil
}

// CheckAsset checks access to an operator-supplied file without opening it.
// Runtime startup owns content verification and readiness.
func CheckAsset(path string, executable bool) error {
	if !filepath.IsAbs(path) {
		return errors.New("file path must be absolute")
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("path is not a regular file")
	}
	mode := uint32(unix.R_OK)
	if executable {
		mode = unix.X_OK
	}
	return unix.Access(path, mode)
}
