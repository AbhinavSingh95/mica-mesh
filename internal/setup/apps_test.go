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
		if err := l.UpdateAppProfile(p, other); err != nil {
			t.Fatal(err)
		}
		if l.UpdateAppProfile(p, p) == nil {
			t.Fatal("accepted a stale selection")
		}
		if got, err := l.AppProfile(app); err != nil || got != other {
			t.Fatalf("after update: %+v, %v", got, err)
		}
		if err := l.RemoveAppProfile(other); err != nil {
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

func TestCodexProfileProtectsBothFiles(t *testing.T) {
	l := Layout{DataRoot: filepath.Join(canonicalTempDir(t), "data")}
	p := connect.Profile{App: "codex", Base: connect.LocalURL, Model: "qwen2.5-coder-7b-instruct-q4_k_m", Context: 32768}
	if err := l.SaveAppProfile(p); err != nil {
		t.Fatal(err)
	}
	if got, err := l.AppProfile("codex"); err != nil || got != p {
		t.Fatalf("saved %+v, %v", got, err)
	}
	next := p
	next.Context = 8192
	next.Base = "https://mesh.example/v1"
	if err := l.UpdateAppProfile(p, next); err != nil {
		t.Fatal(err)
	}
	if got, err := l.AppProfile("codex"); err != nil || got != next {
		t.Fatalf("updated %+v, %v", got, err)
	}
	dir := filepath.Join(l.DataRoot, "Apps", "codex")
	catalog := filepath.Join(dir, connect.CodexCatalog)
	profile := filepath.Join(dir, p.Filename())
	if err := os.WriteFile(catalog, []byte("manual edit"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := l.AppProfile("codex"); err == nil || l.UpdateAppProfile(next, p) == nil || l.RemoveAppProfile(next) == nil || l.SaveAppProfile(p) == nil {
		t.Fatal("accepted a changed catalog")
	}
	if got, err := os.ReadFile(catalog); err != nil || string(got) != "manual edit" {
		t.Fatal("changed catalog overwritten")
	}
	if err := os.Remove(catalog); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profile, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if l.SaveAppProfile(p) == nil {
		t.Fatal("replaced another file")
	}
	if _, err := os.Stat(catalog); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial save left the catalog")
	}
	if data, err := os.ReadFile(profile); err != nil || string(data) != "unrelated" {
		t.Fatal("overwrote user settings")
	}
}

func TestLLMKeyScopeAndFileOwnership(t *testing.T) {
	l := Layout{DataRoot: filepath.Join(canonicalTempDir(t), "data")}
	p := connect.Profile{App: "llm", Base: "https://example.org:8443/v1", Model: "coder"}
	if err := l.SaveAppProfile(p); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(l.DataRoot, "Apps", "llm", "keys.json")
	if key, err := l.LLMKey(p); err != nil || key != "" {
		t.Fatal("saved a key with the profile")
	}
	if l.SaveLLMKey(p, "") == nil || l.ForgetLLMKey(p) != nil {
		t.Fatal("empty save or missing key not handled")
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("forget created a key file")
	}
	if err := l.SaveLLMKey(p, "first"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("expected private key storage")
	}
	other := p
	other.Base = "https://example.org:8444/v1"
	if err := l.UpdateAppProfile(p, other); err != nil {
		t.Fatal(err)
	}
	if key, err := l.LLMKey(other); err != nil || key != "" {
		t.Fatal("reused a key for a different port")
	}
	if l.SaveLLMKey(p, "stale") == nil {
		t.Fatal("accepted an outdated profile")
	}
	if err := l.SaveLLMKey(other, "second"); err != nil {
		t.Fatal(err)
	}
	if l.ForgetLLMKey(p) == nil {
		t.Fatal("accepted a stale profile")
	}
	if err := l.ForgetLLMKey(other); err != nil {
		t.Fatal(err)
	}
	if key, err := l.LLMKey(other); err != nil || key != "" {
		t.Fatal("current alias still present")
	}
	if key, err := l.LLMKey(p); err != nil || key != "first" {
		t.Fatal("lost previous alias")
	}
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := l.LLMKey(other); err == nil || l.SaveLLMKey(other, "third") == nil || l.ForgetLLMKey(other) == nil {
		t.Fatal("accepted a shared file")
	}
	if err := os.Rename(file, file+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file+".old", file); err != nil {
		t.Fatal(err)
	}
	if _, err := l.LLMKey(other); err == nil || l.SaveLLMKey(other, "third") == nil || l.ForgetLLMKey(other) == nil {
		t.Fatal("accepted a symlink")
	}
}
