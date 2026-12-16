package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
)

// This proxy only observes CONNECT. It cannot forward, terminate TLS, or serve
// model bytes. The stock CLI retains the actual URL, size, and digest pins.
type heldSetupProxy struct {
	server   *httptest.Server
	requests chan string
	ended    chan struct{}
	reject   atomic.Bool
}

func newHeldSetupProxy(t *testing.T) *heldSetupProxy {
	t.Helper()
	p := &heldSetupProxy{requests: make(chan string, 8), ended: make(chan struct{}, 8)}
	p.server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			select {
			case p.ended <- struct{}{}:
			default:
			}
		}()
		if r.Method != http.MethodConnect {
			t.Errorf("unexpected proxy method %s", r.Method)
			http.Error(w, "CONNECT required", 405)
			return
		}
		select {
		case p.requests <- r.Host:
		default:
			t.Error("unexpected setup request count")
		}
		if p.reject.Load() {
			http.Error(w, "controlled proxy refusal", http.StatusBadGateway)
			return
		}
		<-r.Context().Done()
	}))
	p.server.Config.ReadHeaderTimeout = 2 * time.Second
	p.server.Config.MaxHeaderBytes = 4096
	p.server.Start()
	t.Cleanup(func() { p.server.CloseClientConnections(); p.server.Close() })
	return p
}
func (p *heldSetupProxy) env(t *testing.T, home string) []string {
	// Darwin's test root can start with /var, a symlink. Managed storage
	// deliberately requires physical, no-follow directory components.
	physical, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	home = physical
	return terminalEnvironment("HOME="+home, "HTTPS_PROXY="+p.server.URL, "HTTP_PROXY="+p.server.URL, "NO_PROXY=", "https_proxy="+p.server.URL, "http_proxy="+p.server.URL, "no_proxy=")
}
func (p *heldSetupProxy) await(t *testing.T) {
	t.Helper()
	select {
	case host := <-p.requests:
		if host != "huggingface.co:443" {
			t.Fatalf("production publisher changed or proxy target unexpected: %s", host)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("managed setup did not reach controlled CONNECT")
	}
}
func noActivatedSetup(t *testing.T, home string) {
	t.Helper()
	root := filepath.Join(home, "Library", "Application Support", "Mica Mesh")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if os.IsNotExist(err) && path == root {
			return nil
		}
		if err != nil {
			return err
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(root, path)
			if strings.HasPrefix(rel, "staging/") || strings.HasPrefix(rel, "models/") || strings.HasPrefix(rel, "installations/") {
				t.Errorf("interrupted setup left activated or staged file: %s", rel)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestBareAgentGuidesLocalSetupBeforeConsent(t *testing.T) {
	binary, home, _ := consentBundle(t)
	proxy := newHeldSetupProxy(t)
	p := startTerminal(t, binary, []string{"agent"}, proxy.env(t, home))
	p.await("Choose a model")
	p.send("\r")
	p.await("Where is the Controller?")
	p.await("› This device only")
	p.send("\r")
	p.await("Review setup")
	p.await("This device only")
	p.await("Download needed")
	p.await("Y Prepare model")
	p.send("\rd")
	p.await("https://huggingface.co/")
	p.await("/model.gguf")
	p.send("\x1b")
	p.await("Y Prepare model")
	p.send("n")
	p.await("Where is the Controller?")
	p.finish(nil, "/quit\r")
	select {
	case host := <-proxy.requests:
		t.Fatalf("download without consent: %s", host)
	default:
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Fatalf("setup changed the home directory before consent: %v, %v", entries, err)
	}
}

func TestAgentReviewDistinguishesPreparedAndUnverifiedCopies(t *testing.T) {
	binary, home, root := consentBundle(t)
	env := newHeldSetupProxy(t).env(t, home)
	layout := setup.Layout{DataRoot: filepath.Join(home, "Library", "Application Support", "Mica Mesh"), ReleaseRoot: root}
	writeDoctorInstallation(t, layout)
	// A sparse fixture has the right size but cannot pass a content check.
	// Review reads the receipt and file metadata only.
	openReview := func() *terminalChild {
		p := startTerminal(t, binary, []string{"agent"}, env)
		p.await("Choose a model")
		p.await("Downloaded")
		p.await("Download 1.12 GB")
		p.send("\r")
		p.await("Where is the Controller?")
		p.send("\r")
		p.await("Review setup")
		return p
	}
	p := openReview()
	p.await("S Start serving")
	p.finish(nil, "/quit\r")

	receipts, err := filepath.Glob(filepath.Join(layout.DataRoot, "installations", "*.json"))
	if err != nil || len(receipts) != 1 {
		t.Fatalf("receipts = %v, %v", receipts, err)
	}
	if err := os.Remove(receipts[0]); err != nil {
		t.Fatal(err)
	}
	p = openReview()
	p.await("Local copy found")
	p.await("Y Prepare model")
	p.send("\x1b")
	p.await("Where is the Controller?")
	p.finish(nil, "/quit\r")
	if _, err := os.Stat(receipts[0]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no receipt before consent, got %v", err)
	}
}

func TestStockGuidedAgentConsentHasNoEffects(t *testing.T) {
	for _, ending := range []string{"decline", "interrupt", "term"} {
		t.Run(ending, func(t *testing.T) {
			binary, home, root := consentBundle(t)
			proxy := newHeldSetupProxy(t)
			p := startTerminal(t, binary, []string{"agent", "--local"}, proxy.env(t, home))
			p.await("Agent workspace")
			p.await("Ctrl-C Exit")
			p.await("[Enter] Prepare files")
			p.send("\r")
			p.await("Y Prepare")
			for _, text := range []string{"qwen2.5-0.5b-instruct-q4_k_m", "491400032", "https://huggingface.co/", "/model.gguf"} {
				if !strings.Contains(p.text(), text) {
					t.Fatalf("consent missing %q:\n%s", text, p.text())
				}
			}
			if ending == "term" {
				p.finish(syscall.SIGTERM, "")
			} else {
				if ending == "decline" {
					p.send("\rn") // Enter must not approve the download.
				} else {
					p.send("\x03")
				}
				p.await("Agent workspace")
				p.await("Ctrl-C Exit")
				p.finish(nil, "\x03")
			}
			select {
			case host := <-proxy.requests:
				t.Fatalf("download before consent: %s", host)
			default:
			}
			entries, err := os.ReadDir(home)
			if err != nil || len(entries) != 0 {
				t.Fatalf("consent changed home: %v %v", entries, err)
			}
			if _, err := setup.LoadRelease(context.Background(), root); err != nil {
				t.Fatalf("consent changed release: %v", err)
			}
		})
	}
}

func TestStockGuidedSetupCancelReleasesLockAndStaging(t *testing.T) {
	for _, ending := range []string{"interrupt", "term"} {
		t.Run(ending, func(t *testing.T) {
			binary, home, _ := consentBundle(t)
			proxy := newHeldSetupProxy(t)
			p := startTerminal(t, binary, []string{"agent", "--local"}, proxy.env(t, home))
			p.await("Agent workspace")
			p.await("Ctrl-C Exit")
			p.send("/setup\r")
			p.await("Y Prepare")
			p.send("y")
			proxy.await(t)
			if ending == "term" {
				p.finish(syscall.SIGTERM, "")
			} else {
				p.send("\x03")
				p.await("Agent workspace")
				p.await("Ctrl-C Exit")
				p.finish(nil, "\x03")
			}
			waitTerminalEvent(t, proxy.ended)
			noActivatedSetup(t, home)
			// A second real process must pass the same non-waiting lock and reach
			// the proxy. Receipt inspection alone would not prove lock release.
			retry := startTerminal(t, binary, []string{"agent", "--local"}, proxy.env(t, home))
			retry.await("Agent workspace")
			retry.await("Ctrl-C Exit")
			retry.send("/setup\r")
			retry.await("Y Prepare")
			retry.send("y")
			proxy.await(t)
			retry.finish(syscall.SIGTERM, "")
			waitTerminalEvent(t, proxy.ended)
			noActivatedSetup(t, home)
		})
	}
}

func TestStockGuidedSetupFailureKeepsRecoveryScreen(t *testing.T) {
	binary, home, _ := consentBundle(t)
	proxy := newHeldSetupProxy(t)
	proxy.reject.Store(true)
	p := startTerminal(t, binary, []string{"agent", "--local"}, proxy.env(t, home))
	p.await("Agent workspace")
	p.await("Ctrl-C Exit")
	p.send("/setup\r")
	p.await("Y Prepare")
	p.send("y")
	proxy.await(t)
	p.await("Model setup failed")
	p.await("/retry")
	noActivatedSetup(t, home)
	p.clear()
	p.send("\x1b[15~") // F5: retry re-checks files and obtains consent again.
	p.await("Y Prepare")
	p.send("y")
	proxy.await(t)
	p.await("Model setup failed")
	p.finish(syscall.SIGTERM, "")
	noActivatedSetup(t, home)
	if strings.Contains(p.text(), fmt.Sprintf("%s[31m", "\x1b")) {
		t.Fatal("NO_COLOR produced colored failure output")
	}
}

func TestStockGuidedAgentSavedProfileAcrossStoppedSessions(t *testing.T) {
	f := manualTerminalRuntime(t)
	binary := stockCLI(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := terminalEnvironment("HOME="+home, "MICA_TEST_CONTROL="+f.server.URL)
	args := []string{"agent", "--local", "--config", f.config, "--worker-listen", "127.0.0.1:0", "--controller-address", f.address}
	first := startTerminal(t, binary, args, env)
	first.await("Agent workspace")
	first.await("Ctrl-C Exit")
	if f.launches.Load() != 0 {
		t.Fatal("prepared Agent launched runtime on entry")
	}
	first.send("/profile\r")
	first.await("Hardware profile saved.")
	root := filepath.Join(home, "Library", "Application Support", "Mica Mesh")
	path := filepath.Join(root, setup.HardwareProfileFilename)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	profile, err := setup.LoadHardwareProfile(ctx, root)
	cancel()
	if err != nil || profile.Hardware == nil || profile.CapturedAt.IsZero() {
		t.Fatalf("profile was not saved: %+v %v", profile, err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("profile permissions: %v %v", info, err)
	}
	if f.launches.Load() != 0 {
		t.Fatal("profile launched runtime")
	}
	first.finish(nil, "/quit\r")
	second := startTerminal(t, binary, args, env)
	second.await("Agent workspace")
	second.await("Saved ")
	second.await("Ctrl-C Exit")
	second.send("/model\r")
	second.await("MODEL")
	second.await("Not checked in this session")
	second.finish(nil, "/quit\r")
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(saved) {
		t.Fatalf("opening a session changed saved profile: %v", err)
	}
	if f.launches.Load() != 0 || f.pid.Load() != 0 {
		t.Fatal("inspection started runtime")
	}
	if _, err := os.Stat(filepath.Join(root, "models")); !os.IsNotExist(err) {
		t.Fatalf("inspection created model storage: %v", err)
	}
}

func TestStockGuidedDoctorBeforeSetup(t *testing.T) {
	for _, state := range []string{"fresh", "prepared", "damaged package"} {
		t.Run(state, func(t *testing.T) {
			binary, home, root := consentBundle(t)
			layout := setup.Layout{DataRoot: filepath.Join(home, "Library", "Application Support", "Mica Mesh"), ReleaseRoot: root}
			switch state {
			case "prepared":
				writeDoctorInstallation(t, layout)
			case "damaged package":
				if err := os.Remove(filepath.Join(root, "release.json")); err != nil {
					t.Fatal(err)
				}
			}
			proxy := newHeldSetupProxy(t)
			p := startTerminal(t, binary, []string{"agent", "--local"}, proxy.env(t, home))
			p.await("Ctrl-C Exit")
			p.send("/doctor\r")
			p.await("Role  Stopped")
			p.await("data folder · passed")
			switch state {
			case "fresh":
				p.await("managed files · failed")
				p.await("Use /setup")
				if strings.Contains(p.view(), "reinstall") {
					t.Error("missing preparation was reported as package damage")
				}
			case "prepared":
				p.await("managed files · passed")
				p.await("model file · passed")
			case "damaged package":
				p.await("Install the native package")
			}
			p.finish(nil, "/quit\r")
			if state != "prepared" {
				entries, err := os.ReadDir(home)
				if err != nil || len(entries) != 0 {
					t.Fatalf("diagnosis changed home: %v %v", entries, err)
				}
			}
		})
	}
}

// A changed package can keep its version, so its setup receipt no longer
// matches. Guided /setup offers the consent that replaces the receipt.
func TestStockGuidedSetupOffersConsentForStaleReceipt(t *testing.T) {
	binary, home, root := consentBundle(t)
	layout := setup.Layout{DataRoot: filepath.Join(home, "Library", "Application Support", "Mica Mesh"), ReleaseRoot: root}
	writeDoctorInstallation(t, layout)
	names, err := filepath.Glob(filepath.Join(layout.DataRoot, "installations", "*.json"))
	if err != nil || len(names) != 1 {
		t.Fatalf("receipts = %v, %v", names, err)
	}
	data, err := os.ReadFile(names[0])
	if err != nil {
		t.Fatal(err)
	}
	var record map[string]any
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	record["runtime_commit"] = strings.Repeat("0", 40)
	if data, err = json.Marshal(record); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(names[0], data, 0600); err != nil {
		t.Fatal(err)
	}
	proxy := newHeldSetupProxy(t)
	p := startTerminal(t, binary, []string{"agent", "--local"}, proxy.env(t, home))
	p.await("[Enter] Prepare files")
	p.send("\r")
	p.await("Y Prepare")
	p.send("n")
	p.await("Agent workspace")
	p.await("Ctrl-C Exit")
	p.finish(nil, "\x03")
	select {
	case host := <-proxy.requests:
		t.Fatalf("download before consent: %s", host)
	default:
	}
	if after, err := os.ReadFile(names[0]); err != nil || string(after) != string(data) {
		t.Fatalf("declined consent changed the receipt: %v", err)
	}
}

// A stopped diagnosis reads the installation receipt and checks the model size.
// A sparse file exercises the installed CLI without a download or a runtime.
func writeDoctorInstallation(t *testing.T, layout setup.Layout) {
	t.Helper()
	release, err := setup.LoadRelease(context.Background(), layout.ReleaseRoot)
	if err != nil {
		t.Fatal(err)
	}
	model := setup.ModelDownload(layout)
	if err := os.MkdirAll(filepath.Dir(model.Path), 0700); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(model.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(file.Truncate(model.SizeBytes), file.Close()); err != nil {
		t.Fatal(err)
	}
	record := map[string]any{
		"schema": 1, "version": release.Version, "architecture": release.Architecture,
		"backend": release.Backend, "runtime_version": release.RuntimeVersion,
		"runtime_commit": release.RuntimeCommit, "files": release.Files, "verified_at": time.Now().UTC(),
		"model": map[string]any{"id": model.ID, "size_bytes": model.SizeBytes, "sha256": filepath.Base(filepath.Dir(model.Path)), "context_tokens": 2048},
	}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(layout.DataRoot, "installations", release.Version+"-"+release.Architecture+".json")
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
}
