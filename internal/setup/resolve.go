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
// Its message names each recovery step once: mica-mesh setup when setup repairs
// the cause, otherwise the step that the cause names. A package cause names the
// reinstall; setup then follows for the managed model.
type ErrNotPrepared struct {
	Cause          error
	PackageInvalid bool // The installed release failed verification.
	modelID        string
}

// CommandForModel keeps recovery instructions on the selected release model.
func CommandForModel(id string) string {
	if id == config.ReleaseModels()[0].ID {
		return "mica-mesh setup"
	}
	if _, ok := config.LookupModel(id); !ok {
		return "mica-mesh setup --help"
	}
	return "mica-mesh setup --model " + id
}

// NeedsSetup reports whether mica-mesh setup repairs the failure: managed files
// are missing, or the setup receipt is one that setup replaces.
func (e *ErrNotPrepared) NeedsSetup() bool {
	return !e.PackageInvalid && (errors.Is(e.Cause, os.ErrNotExist) || errors.Is(e.Cause, errReceiptUnusable))
}

func (e *ErrNotPrepared) Error() string {
	switch {
	case e.PackageInvalid:
		return fmt.Sprintf("check installed package: %v. Then run %s if Agent uses the managed model", e.Cause, CommandForModel(e.modelID))
	case e.NeedsSetup():
		return fmt.Sprintf("managed files are not prepared: %v; run %s", e.Cause, CommandForModel(e.modelID))
	}
	return fmt.Sprintf("managed files are not prepared: %v", e.Cause)
}
func (e *ErrNotPrepared) Unwrap() error { return e.Cause }

// ResolveManaged fills asset settings omitted from the file and visited flags.
// It returns the verified release even when the managed model check fails.
// Guided setup can then ask for consent without reading the package again.
func ResolveManaged(ctx context.Context, cfg config.Config, fields config.AssetFields, layout Layout) (config.Config, *Release, error) {
	if fields.RuntimeBinary && !filepath.IsAbs(cfg.RuntimeBinary) {
		return cfg, nil, errors.New("worker runtime_binary must be an absolute path")
	}
	if fields.ModelPath && !filepath.IsAbs(cfg.ModelPath) {
		return cfg, nil, errors.New("worker model_path must be an absolute path")
	}
	if fields.RuntimeBinary && fields.ModelPath {
		return cfg, nil, nil
	}
	if err := ctx.Err(); err != nil {
		return cfg, nil, err
	}
	entry, ok := config.LookupModel(cfg.Model)
	if !ok || cfg.ModelDescriptor != entry.Model {
		return cfg, nil, &ErrNotPrepared{Cause: errors.New("managed files require the pinned model descriptor; use manual paths for another descriptor")}
	}
	layout.model = entry
	if err := checkReleaseRoot(layout.ReleaseRoot); err != nil {
		return cfg, nil, &ErrNotPrepared{Cause: fmt.Errorf("%w; reinstall the native package", err), PackageInvalid: true, modelID: entry.ID}
	}
	release, err := LoadRelease(ctx, layout.ReleaseRoot)
	if interrupted := ctx.Err(); interrupted != nil {
		return cfg, nil, interrupted
	}
	if err != nil {
		return cfg, nil, &ErrNotPrepared{Cause: err, PackageInvalid: true, modelID: entry.ID}
	}
	if fields.ModelPath {
		packaged := installation(layout, release, layout.selectedModel())
		return packaged.Apply(cfg, fields), &release, nil
	}
	installed, err := LoadInstallation(ctx, layout, release)
	if interrupted := ctx.Err(); interrupted != nil {
		return cfg, nil, interrupted
	}
	if err != nil {
		return cfg, &release, &ErrNotPrepared{Cause: err, modelID: entry.ID}
	}
	return installed.Apply(cfg, fields), &release, nil
}

func checkReleaseRoot(root string) error {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return errors.New("release root must be an absolute directory path")
	}
	return nil
}

// Apply fills only the paths the operator left to the package.
func (installed Installation) Apply(cfg config.Config, fields config.AssetFields) config.Config {
	if !fields.RuntimeBinary {
		cfg.RuntimeBinary = installed.RuntimeBinary
	}
	if !fields.ModelPath {
		cfg.ModelPath = installed.ModelPath
	}
	return cfg
}

// Resolve locates the release from the executable. It needs the user's data
// root only when setup owns the model. It never creates or verifies assets.
func (l Layout) Resolve(managedModel bool) (Layout, error) {
	if l.ReleaseRoot == "" {
		executable, err := os.Executable()
		if err != nil {
			return l, fmt.Errorf("find installed CLI: %w; reinstall the native package", err)
		}
		l.ReleaseRoot, err = installedReleaseRoot(executable)
		if err != nil {
			return l, err
		}
	}
	if managedModel {
		var err error
		l.DataRoot, err = l.ManagedDataRoot()
		return l, err
	}
	return l, nil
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
		return "", fmt.Errorf("find managed data home: %w; set HOME to your home folder", err)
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
