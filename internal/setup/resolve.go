package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"golang.org/x/sys/unix"
)

// ErrNotPrepared reports unavailable managed assets and preserves their cause.
// Package checks supply their own recovery step. Model setup cannot repair them.
type ErrNotPrepared struct {
	Cause          error
	PackageInvalid bool // The installed release failed verification.
	modelID        string
}

// CommandForModel keeps recovery on the same CLI and model catalogue.
func CommandForModel(id string) string {
	command := "mica-mesh setup"
	if root, err := cliReleaseRoot(); err == nil && root == "" {
		command = "bazel run //cmd/mica-mesh:mica-mesh -- setup"
	}
	if id == config.ReleaseModels()[0].ID {
		return command
	}
	if _, ok := config.LookupModel(id); !ok {
		return command + " --help"
	}
	return command + " --model " + id
}

// NeedsSetup reports whether mica-mesh setup repairs the failure: managed files
// are missing, or the setup receipt is one that setup replaces.
func (e *ErrNotPrepared) NeedsSetup() bool {
	return !e.PackageInvalid && (errors.Is(e.Cause, os.ErrNotExist) || errors.Is(e.Cause, errReceiptUnusable))
}

func (e *ErrNotPrepared) Error() string {
	switch {
	case e.PackageInvalid:
		return e.Cause.Error()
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
		return cfg, nil, &ErrNotPrepared{Cause: fmt.Errorf("%w; reinstall the native package", err), PackageInvalid: true}
	}
	release, err := LoadRelease(ctx, layout.ReleaseRoot)
	if interrupted := ctx.Err(); interrupted != nil {
		return cfg, nil, interrupted
	}
	if err != nil {
		return cfg, nil, &ErrNotPrepared{Cause: err, PackageInvalid: true}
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

const macOSReleases = "/Library/Application Support/Mica Mesh"

// Resolve selects the package once per layout. A Bazel Agent can use the
// installed runtime without changing which CLI or model catalogue runs.
func (l Layout) Resolve(managedModel bool) (Layout, error) {
	if l.ReleaseRoot == "" {
		root, err := agentReleaseRoot()
		if err != nil {
			return l, err
		}
		l.ReleaseRoot = root
	}
	if managedModel {
		var err error
		l.DataRoot, err = l.ManagedDataRoot()
		return l, err
	}
	return l, nil
}

func agentReleaseRoot() (string, error) {
	root, err := cliReleaseRoot()
	if err != nil || root != "" {
		return root, err
	}
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return "", errors.New("managed Agent files require an Apple silicon Mac")
	}
	root, err = activeReleaseRoot("/usr/local/bin/mica-mesh", macOSReleases)
	if err != nil {
		return "", &ErrNotPrepared{Cause: err, PackageInvalid: true}
	}
	return root, nil
}

// cliReleaseRoot returns an empty root only for the unpackaged Bazel binary.
func cliReleaseRoot() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("find CLI: %w", err)
	}
	return installedReleaseRoot(executable)
}

func installedReleaseRoot(executable string) (string, error) {
	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return "", fmt.Errorf("resolve installed CLI path: %w; reinstall the native package", err)
	}
	// Match the build output explicitly. A damaged bin/mica-mesh package
	// must fail its own checks, even when another release is installed.
	build, ok := strings.CutSuffix(resolved, "/bin/cmd/mica-mesh/mica-mesh_/mica-mesh")
	if ok && filepath.Base(filepath.Dir(build)) == "bazel-out" {
		return "", nil
	}
	return filepath.Dir(filepath.Dir(resolved)), nil
}

// Only the installer link selects a version. Never search PATH, the working
// directory or setup receipts for an executable. LoadRelease verifies its files.
func activeReleaseRoot(link, releases string) (string, error) {
	target, err := os.Readlink(link)
	if errors.Is(err, os.ErrNotExist) {
		return "", errors.New("Install the macOS package or start the Agent with both --runtime-binary and --model-path.")
	}
	if err != nil {
		return "", fmt.Errorf("read %s: %w. Check the macOS installation", link, err)
	}
	root := filepath.Dir(filepath.Dir(target))
	if filepath.Dir(root) != releases || validateVersion(filepath.Base(root)) != nil || target != filepath.Join(root, "bin", "mica-mesh") {
		return "", fmt.Errorf("%s does not point to a Mica Mesh release. Check the macOS installation", link)
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("resolve installed release: %w; reinstall the native package", err)
	}
	if resolved != root {
		return "", errors.New("installed release path contains a symlink; reinstall the native package")
	}
	return root, nil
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
