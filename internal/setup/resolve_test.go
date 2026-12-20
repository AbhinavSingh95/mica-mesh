package setup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AbhinavSingh95/mica-mesh/internal/config"
)

func TestExplicitEmptyPathDoesNotUseManagedDefault(t *testing.T) {
	m, _ := writePinnedInstallation(t)
	for _, key := range []string{"runtime_binary", "model_path", "RUNTIME_BINARY", "MODEL_PATH"} {
		t.Run(key, func(t *testing.T) {
			name := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(name, []byte(`{"`+key+`":""}`), 0600); err != nil {
				t.Fatal(err)
			}
			loaded, err := config.Load(name, true)
			if err != nil {
				t.Fatal(err)
			}
			if strings.EqualFold(key, "runtime_binary") && !loaded.Assets.RuntimeBinary || strings.EqualFold(key, "model_path") && !loaded.Assets.ModelPath {
				t.Fatal("empty field has no presence")
			}
			cfg, _, err := ResolveManaged(context.Background(), loaded.Config, loaded.Assets, m.layout)
			if err == nil {
				err = config.Validate(cfg, config.RoleWorker)
			}
			var unavailable *ErrNotPrepared
			if err == nil || errors.As(err, &unavailable) {
				t.Fatalf("explicit empty path error = %v", err)
			}
		})
	}
}

func TestMissingCodingModelKeepsSelectionInRecovery(t *testing.T) {
	m, _ := writePinnedInstallation(t)
	const id = "qwen2.5-coder-7b-instruct-q4_k_m"
	entry, ok := config.LookupModel(id)
	if !ok || entry.ContextTokens != 8192 {
		t.Fatalf("unexpected coding model: %+v", entry)
	}
	cfg := config.Default()
	cfg.Model, cfg.ModelDescriptor = id, entry.Model
	_, _, err := ResolveManaged(t.Context(), cfg, config.AssetFields{}, m.layout)
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "mica-mesh setup --model "+id) {
		t.Fatalf("missing model recovery: %v", err)
	}
	layout, err := m.layout.ForModel(id)
	if err != nil {
		t.Fatal(err)
	}
	d := ModelDownload(layout)
	if d.ID != id || d.SizeBytes != 4683073536 || !strings.HasSuffix(d.URL, "/13fb94bfda8c8cf22497dc57b78f391a9acb426a/"+id+".gguf") || filepath.Base(filepath.Dir(d.Path)) != "509287f78cb4d4cf6b3843734733b914b2c158e43e22a7f4bf5e963800894d3c" {
		t.Fatalf("wrong coding model download: %+v", d)
	}
}

func TestManualPathsWorkWithoutReceipt(t *testing.T) {
	cfg := config.Default()
	cfg.RuntimeBinary, cfg.ModelPath = "/manual/server", "/manual/model"
	got, _, err := ResolveManaged(context.Background(), cfg, config.AssetFields{RuntimeBinary: true, ModelPath: true}, Layout{})
	if err != nil || got != cfg {
		t.Fatalf("manual config = %+v, err = %v", got, err)
	}
}

func TestManagedPathsFillOnlyOmittedSettings(t *testing.T) {
	for _, test := range []struct {
		name   string
		fields config.AssetFields
	}{{"all", config.AssetFields{}}, {"manual_runtime", config.AssetFields{RuntimeBinary: true}}, {"manual_model", config.AssetFields{ModelPath: true}}} {
		t.Run(test.name, func(t *testing.T) {
			fields := test.fields
			m, receipt := writePinnedInstallation(t)
			cfg := config.Default()
			if fields.RuntimeBinary {
				cfg.RuntimeBinary = "/manual/server"
			}
			if fields.ModelPath {
				cfg.ModelPath = "/manual/model"
			}
			before, err := os.ReadFile(receipt)
			if err != nil {
				t.Fatal(err)
			}
			got, _, err := ResolveManaged(context.Background(), cfg, fields, m.layout)
			if err != nil {
				t.Fatal(err)
			}
			wantRuntime := filepath.Join(m.layout.ReleaseRoot, "runtime", m.release.Architecture, "llama-server")
			if fields.RuntimeBinary {
				wantRuntime = "/manual/server"
			}
			wantModel := filepath.Join(m.layout.DataRoot, "models", "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db", "model.gguf")
			if fields.ModelPath {
				wantModel = "/manual/model"
			}
			if got.RuntimeBinary != wantRuntime || got.ModelPath != wantModel || got.ModelDescriptor != cfg.ModelDescriptor {
				t.Fatalf("config = %+v", got)
			}
			after, err := os.ReadFile(receipt)
			if err != nil || string(before) != string(after) {
				t.Fatalf("resolution changed receipt: %v", err)
			}
			requireAbsent(t, filepath.Join(m.layout.DataRoot, "setup.lock"))
		})
	}
}

func TestReceiptCannotRedirectExecution(t *testing.T) {
	m, name := writePinnedInstallation(t)
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var record map[string]any
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	record["runtime_binary"] = "/outside/server"
	data, err = json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	got, _, err := ResolveManaged(context.Background(), config.Default(), config.AssetFields{}, m.layout)
	var unavailable *ErrNotPrepared
	if !errors.As(err, &unavailable) || got.RuntimeBinary == "/outside/server" {
		t.Fatalf("redirect = %+v, %v", got, err)
	}
}

func TestManagedResolutionRejectsUnpreparedFiles(t *testing.T) {
	for _, failure := range []string{"release", "receipt", "model_size", "runtime_link", "descriptor", "canceled"} {
		t.Run(failure, func(t *testing.T) {
			m, receipt := writePinnedInstallation(t)
			cfg := config.Default()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var err error
			switch failure {
			case "release":
				err = os.Remove(filepath.Join(m.layout.ReleaseRoot, "release.json"))
			case "receipt":
				err = os.Remove(receipt)
			case "model_size":
				err = os.Truncate(activeModel(m), 1)
			case "runtime_link":
				server := filepath.Join(m.layout.ReleaseRoot, "runtime", m.release.Architecture, "llama-server")
				outside := filepath.Join(t.TempDir(), "server")
				if err = os.Rename(server, outside); err == nil {
					err = os.Symlink(outside, server)
				}
			case "descriptor":
				cfg.ModelDescriptor.ContextTokens++
			case "canceled":
				cancel()
			}
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = ResolveManaged(ctx, cfg, config.AssetFields{}, m.layout)
			var unavailable *ErrNotPrepared
			if failure == "canceled" {
				if !errors.Is(err, context.Canceled) || errors.As(err, &unavailable) {
					t.Fatalf("canceled check reported as a file failure: %v", err)
				}
			} else if !errors.As(err, &unavailable) {
				t.Fatalf("unprepared error = %v", err)
			}
		})
	}
}

// Each message names its recovery once. Only failures that setup repairs lead
// to guided consent.
func TestNotPreparedNamesOneRecoveryStep(t *testing.T) {
	for _, tc := range []struct {
		failure, step string
		needsSetup    bool
	}{
		{"missing receipt", "; run mica-mesh setup", true},
		{"stale receipt", "; run mica-mesh setup", true},
		{"model size", "; move it aside, then run mica-mesh setup", false},
		{"model link", "; move it aside, then run mica-mesh setup", false},
		{"missing manifest", "Use the CLI from the macOS package.", false},
		{"damaged package", "; reinstall the native package", false},
		{"descriptor", "; use manual paths for another descriptor", false},
	} {
		t.Run(tc.failure, func(t *testing.T) {
			m, receipt := writePinnedInstallation(t)
			cfg := config.Default()
			var err error
			switch tc.failure {
			case "missing receipt":
				err = os.Remove(receipt)
			case "stale receipt":
				var data []byte
				if data, err = os.ReadFile(receipt); err == nil {
					data = []byte(strings.Replace(string(data), `"version":"0.1.0"`, `"version":"0.0.9"`, 1))
					err = os.WriteFile(receipt, data, 0600)
				}
			case "model size":
				err = os.Truncate(activeModel(m), 1)
			case "model link":
				outside := filepath.Join(t.TempDir(), "model")
				if err = os.Rename(activeModel(m), outside); err == nil {
					err = os.Symlink(outside, activeModel(m))
				}
			case "missing manifest":
				err = os.Remove(filepath.Join(m.layout.ReleaseRoot, "release.json"))
			case "damaged package":
				err = os.WriteFile(filepath.Join(m.layout.ReleaseRoot, "release.json"), []byte("{"), 0600)
			case "descriptor":
				cfg.ModelDescriptor.ContextTokens++
			}
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = ResolveManaged(context.Background(), cfg, config.AssetFields{}, m.layout)
			var unavailable *ErrNotPrepared
			if !errors.As(err, &unavailable) {
				t.Fatalf("error = %v", err)
			}
			message := err.Error()
			cause, found := strings.CutSuffix(message, tc.step)
			if !found {
				t.Fatalf("message does not end with %q: %s", tc.step, message)
			}
			for _, step := range []string{"run ", "reinstall", "move ", "Install", "use manual"} {
				if strings.Contains(cause, step) {
					t.Errorf("message repeats a recovery step %q: %s", step, message)
				}
			}
			if unavailable.NeedsSetup() != tc.needsSetup {
				t.Errorf("NeedsSetup = %v, want %v", unavailable.NeedsSetup(), tc.needsSetup)
			}
		})
	}
}

func TestInstalledReleaseRootFollowsExecutableLink(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(root, "bundle", "bin", "mica-mesh")
	if err := os.MkdirAll(filepath.Dir(executable), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(executable, []byte("fixture"), 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "mica-mesh")
	if err := os.Symlink(executable, link); err != nil {
		t.Fatal(err)
	}
	releaseRoot, err := installedReleaseRoot(link)
	wantRoot, wantErr := filepath.EvalSymlinks(filepath.Join(root, "bundle"))
	if wantErr != nil {
		t.Fatal(wantErr)
	}
	if err != nil || releaseRoot != wantRoot {
		t.Fatalf("release root = %q, %v", releaseRoot, err)
	}
	if _, err := installedReleaseRoot(filepath.Join(root, "missing")); err == nil {
		t.Fatal("accepted missing executable")
	}
}

func TestBazelCLIHasNoPackageVersion(t *testing.T) {
	root := canonicalTempDir(t)
	exe := filepath.Join(root, "bazel-out/darwin_arm64-fastbuild/bin/cmd/mica-mesh/mica-mesh_/mica-mesh")
	if err := os.MkdirAll(filepath.Dir(exe), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("development"), 0755); err != nil {
		t.Fatal(err)
	}
	got, err := installedReleaseRoot(exe)
	if err != nil || got != "" {
		t.Fatalf("development CLI claimed a package at %q: %v", got, err)
	}
}

func TestActiveReleaseUsesVerifiedRuntimeAndPreparedModel(t *testing.T) {
	m, _ := writePinnedInstallation(t)
	releases := canonicalTempDir(t)
	root := filepath.Join(releases, m.release.Version)
	if err := os.Rename(m.layout.ReleaseRoot, root); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "mica-mesh")
	if err := os.Symlink(filepath.Join(root, "bin", "mica-mesh"), link); err != nil {
		t.Fatal(err)
	}
	selected, err := activeReleaseRoot(link, releases)
	if err != nil {
		t.Fatal(err)
	}
	layout := Layout{ReleaseRoot: selected, DataRoot: m.layout.DataRoot}
	cfg, _, err := ResolveManaged(t.Context(), config.Default(), config.AssetFields{}, layout)
	wantRuntime := filepath.Join(root, "runtime", m.release.Architecture, "llama-server")
	if err != nil || cfg.RuntimeBinary != wantRuntime || cfg.ModelPath != activeModel(m) {
		t.Fatalf("runtime %q, model %q, error %v", cfg.RuntimeBinary, cfg.ModelPath, err)
	}
	if err := os.WriteFile(wantRuntime, []byte("damaged"), 0755); err != nil {
		t.Fatal(err)
	}
	_, _, err = ResolveManaged(t.Context(), config.Default(), config.AssetFields{}, layout)
	var unavailable *ErrNotPrepared
	if !errors.As(err, &unavailable) || !unavailable.PackageInvalid || unavailable.NeedsSetup() {
		t.Fatalf("damaged runtime did not fail package verification: %v", err)
	}
}

func TestActiveReleaseRejectsUntrustedTargets(t *testing.T) {
	releases := canonicalTempDir(t)
	outside := canonicalTempDir(t)
	if err := os.Symlink(outside, filepath.Join(releases, "redirect")); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{
		"", "relative/bin/mica-mesh", filepath.Join(outside, "bin/mica-mesh"),
		filepath.Join(releases, "redirect/bin/mica-mesh"),
		filepath.Join(releases, "missing/bin/mica-mesh"),
		filepath.Join(releases, "0.1.0/bin/unrelated"),
	} {
		link := filepath.Join(t.TempDir(), "mica-mesh")
		if target != "" {
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
		}
		if root, err := activeReleaseRoot(link, releases); err == nil || root != "" {
			t.Errorf("accepted target %q as %q", target, root)
		}
	}
}
