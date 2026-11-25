package setup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/AbhinavSingh95/mica-mesh/internal/config"
)

func TestBundledRuntimeWithManualModelNeedsNoManagedData(t *testing.T) {
	root, release := releaseFixture(t)
	layout := Layout{ReleaseRoot: root, DataRoot: filepath.Join(canonicalTempDir(t), "unused")}
	cfg := config.Default()
	cfg.ModelPath = filepath.Join(t.TempDir(), "operator.gguf")
	model := []byte("operator-owned model fixture")
	if err := os.WriteFile(cfg.ModelPath, model, 0400); err != nil {
		t.Fatal(err)
	}
	fields := config.AssetFields{ModelPath: true}
	got, _, err := ResolveManaged(context.Background(), cfg, fields, layout)
	if err != nil {
		t.Fatalf("resolve packaged runtime with manual model: %v", err)
	}
	want := cfg
	want.RuntimeBinary = filepath.Join(root, "runtime", release.Architecture, "llama-server")
	want.Backend = release.Backend
	if got != want {
		t.Fatalf("resolved config = %+v, want %+v", got, want)
	}
	requireAbsent(t, layout.DataRoot)
	requireFile(t, cfg.ModelPath, model)
}

func TestBundledRuntimeWithManualModelChecksCompatibility(t *testing.T) {
	root, release := releaseFixture(t)
	layout := Layout{ReleaseRoot: root, DataRoot: filepath.Join(canonicalTempDir(t), "unused")}
	cfg := config.Default()
	cfg.ModelPath = "/manual/model.gguf"
	fields := config.AssetFields{ModelPath: true, Backend: true}
	if release.Backend == "metal" {
		cfg.Backend = "cpu"
	} else {
		cfg.Backend = "metal"
	}
	var unavailable *ErrNotPrepared
	if _, _, err := ResolveManaged(context.Background(), cfg, fields, layout); !errors.As(err, &unavailable) || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("incompatible packaged backend: %v", err)
	}
	cfg.Backend = release.Backend
	cfg.ModelDescriptor.ContextTokens++
	if _, _, err := ResolveManaged(context.Background(), cfg, fields, layout); !errors.As(err, &unavailable) || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unpinned descriptor: %v", err)
	}
	cfg.ModelDescriptor = config.Default().ModelDescriptor
	unclean := Layout{ReleaseRoot: root + "/.", DataRoot: layout.DataRoot}
	if _, _, err := ResolveManaged(context.Background(), cfg, fields, unclean); !errors.As(err, &unavailable) {
		t.Fatalf("unclean release root: %v", err)
	}
	server := filepath.Join(root, "runtime", release.Architecture, "llama-server")
	if err := os.WriteFile(server, []byte("changed runtime"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ResolveManaged(context.Background(), cfg, fields, layout); !errors.As(err, &unavailable) || !unavailable.PackageInvalid {
		t.Fatalf("damaged package: %v", err)
	}
	requireAbsent(t, layout.DataRoot)
}
