package setup

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/AbhinavSingh95/mica-mesh/internal/connect"
)

func TestAppProfileLifecycle(t *testing.T) {
	l := Layout{DataRoot: filepath.Join(canonicalTempDir(t), "data")}
	if _, err := l.AppProfile("llm"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("initial read: %v", err)
	}
	if _, err := os.Stat(l.DataRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("lookup created storage")
	}
	for _, app := range []string{"llm", "aider"} {
		p := connect.Profile{App: app, Base: "https://example.org/v1", Model: "coder"}
		if err := l.SaveAppProfile(p); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(l.DataRoot, "Apps", app)
		file := filepath.Join(dir, p.Filename())
		for path, mode := range map[string]os.FileMode{dir: 0700, file: 0600} {
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != mode {
				t.Fatalf("expected %s mode %o: %v", path, mode, err)
			}
		}
		other := p
		other.Model = "small"
		if l.SaveAppProfile(other) == nil || l.RemoveAppProfile(other) == nil {
			t.Fatal("overwrote or removed another selection")
		}
		if got, err := l.AppProfile(app); err != nil || got != p {
			t.Fatalf("profile: %+v, %v", got, err)
		}
		keys := filepath.Join(dir, "keys.json")
		if err := os.WriteFile(keys, []byte("client data"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := l.RemoveAppProfile(p); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("profile still present")
		}
		if err := os.Symlink(keys, file); err != nil {
			t.Fatal(err)
		}
		if _, err := l.AppProfile(app); err == nil || l.RemoveAppProfile(p) == nil || l.SaveAppProfile(p) == nil {
			t.Fatal("accepted a link")
		}
		if data, err := os.ReadFile(file); err != nil || string(data) != "client data" {
			t.Fatal("changed client data or link")
		}
	}
}

func TestAppProfileRefusesLinkedDirectory(t *testing.T) {
	root := canonicalTempDir(t)
	l := Layout{DataRoot: filepath.Join(root, "data")}
	if err := os.Mkdir(l.DataRoot, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(l.DataRoot, "Apps")); err != nil {
		t.Fatal(err)
	}
	if l.SaveAppProfile(connect.Profile{App: "llm", Base: connect.LocalURL, Model: "small"}) == nil {
		t.Fatal("saved outside the managed directory")
	}
}
