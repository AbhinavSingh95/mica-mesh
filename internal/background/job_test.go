package background

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AbhinavSingh95/mica-mesh/internal/app"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
)

func testJob(t *testing.T) job {
	t.Helper()
	t.Chdir(t.TempDir())
	var active string
	return job{dir: ".", file: label + ".plist", login: filepath.Join("LaunchAgents", label+".plist"), domain: "gui/501",
		control: func(_ context.Context, args ...string) ([]byte, error) {
			switch args[0] {
			case "print":
				if active == "" {
					return nil, errNotLoaded
				}
				return []byte("\tpath = " + active + "\n"), nil
			case "bootstrap":
				active = args[2]
			case "bootout":
				active = ""
			default:
				t.Fatal(args)
			}
			return nil, nil
		},
	}
}

func TestBackgroundLifecycle(t *testing.T) {
	j := testJob(t)
	cfg := config.Default()
	cfg.LocalDefaults(config.RoleWorker)
	cfg.MainsOnly, cfg.PauseOnUse = true, true
	cfg.Model = config.CoderID
	cfg.ContextTokens = 32768
	cfg.ControllerAddress = "127.0.0.1:15051"
	cfg.WorkerListen = "127.0.0.1:15052"
	cfg.RuntimePort = 18080
	s := NewSettings(cfg, app.Local, false)
	run := func(action string) *Status {
		t.Helper()
		st, err := j.manage(t.Context(), action, s)
		if err != nil {
			t.Fatal(action, err)
		}
		return st
	}
	if run("status") != nil {
		t.Fatal("fresh install has an Agent")
	}
	st := run("background")
	if st.State() != "Starting" || st.Login {
		t.Fatal(st)
	}
	if _, err := os.Lstat(j.login); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected login entry", err)
	}
	if _, err := j.manage(t.Context(), "background", s); err == nil {
		t.Fatal("started a duplicate Agent")
	}
	if !run("pause").Paused || !run("status").Paused || run("resume").Paused {
		t.Fatal("pause did not survive reopening")
	}
	restored, err := run("status").Config()
	if err != nil || NewSettings(restored, app.Local, false) != s || restored.ModelDescriptor.ID != cfg.Model {
		t.Fatalf("lost serving settings: %+v %v", restored, err)
	}
	run("pause")
	run("stop")
	if run("status") != nil || paused(".") {
		t.Fatal("stop left owner state")
	}
	s.Login = true
	run("background")
	if a, err := os.Stat(j.login); err != nil || a.Mode().Perm() != 0600 {
		t.Fatal("missing private login entry", err)
	}
	run("stop")
	if _, err := os.Stat(j.login); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stop left login enabled", err)
	}
}

func TestBackgroundPreservesOtherLoginFiles(t *testing.T) {
	j := testJob(t)
	s := NewSettings(config.Default(), app.Remote, true)
	if err := j.start(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(j.login); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(j.login, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := j.manage(t.Context(), "stop", s); err != nil {
		t.Fatal(err)
	}
	if err := j.start(t.Context(), s); err == nil {
		t.Fatal("replaced login item")
	}
	if data, err := os.ReadFile(j.login); err != nil || string(data) != "unrelated" {
		t.Fatal("changed unrelated login item")
	}
	if st, err := j.manage(t.Context(), "status", s); err != nil || st != nil {
		t.Fatal("failed login change left active setup", err)
	}
}

func TestFailedBootstrapRollsBack(t *testing.T) {
	j := testJob(t)
	j.control = func(_ context.Context, args ...string) ([]byte, error) {
		if args[0] == "print" {
			return nil, errNotLoaded
		}
		return nil, errors.New("denied")
	}
	if err := j.start(t.Context(), NewSettings(config.Default(), app.Remote, true)); err == nil {
		t.Fatal("reported success")
	}
	for _, path := range []string{"settings.json", j.file, j.login} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("left %s: %v", path, err)
		}
	}
	xml := string(plist("/Users/example & test/Mica Mesh"))
	if !strings.Contains(xml, "example &amp; test/Mica Mesh</string>") {
		t.Fatal("incorrect executable path")
	}
}

func TestBackgroundActivityKeepsRequestIdentityPrivate(t *testing.T) {
	a := app.AgentStatus{WorkerID: "agent-a", Hostname: "private-host"}
	if s := snapshot(a); s.LastResult != "" || !s.LastEnd.IsZero() {
		t.Fatal("idle Agent reported a request")
	}
	a.Requests.LastID = "private-request"
	a.Requests.Finished, a.Requests.Succeeded = 2, 1
	a.Requests.LastEnd, a.Requests.LastDuration = time.Now(), 340*time.Millisecond
	data, err := json.Marshal(snapshot(a))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "private-") {
		t.Fatal("status socket exposed a request ID or host name")
	}
	var live Live
	if err := json.Unmarshal(data, &live); err != nil {
		t.Fatal(err)
	}
	if live.WorkerID != a.WorkerID || live.Finished != 2 || live.Succeeded != 1 || live.LastResult != "OK" ||
		!live.LastEnd.Equal(a.Requests.LastEnd) || live.LastDuration != a.Requests.LastDuration {
		t.Fatal(live)
	}
}

func TestBackgroundReportsActualCapacity(t *testing.T) {
	s := Status{Live: Live{Ready: true, Connected: true, Reason: app.OwnerPause}}
	if s.State() != "Resuming" {
		t.Fatal(s.State())
	}
	s.Reason = "Waiting for mains power"
	if s.State() != "Paused" {
		t.Fatal("resume bypassed power rule")
	}
	s.Paused, s.Busy = true, true
	if s.State() != "Busy" {
		t.Fatal("owner pause hid an active request")
	}
	s.Live = Live{Problem: "Agent stopped"}
	if s.State() != "Unavailable" {
		t.Fatal("stale pause hid a failure")
	}
}

func TestOtherJobWithSameLabelIsNeverStopped(t *testing.T) {
	j := testJob(t)
	if err := j.start(t.Context(), NewSettings(config.Default(), app.Remote, false)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("other.plist", []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	j.control = func(_ context.Context, args ...string) ([]byte, error) {
		if args[0] != "print" {
			t.Fatalf("acted on a different job: %v", args)
		}
		return []byte("path = other.plist\n"), nil
	}
	if _, err := j.manage(t.Context(), "stop", Settings{}); err == nil {
		t.Fatal("unverified job reported stopped")
	}
	if _, err := os.Stat(j.file); err != nil {
		t.Fatal("lost owner controls", err)
	}
}

func TestBackgroundStartupFailureIsActionable(t *testing.T) {
	j := testJob(t)
	if err := j.start(t.Context(), NewSettings(config.Default(), app.Remote, false)); err != nil {
		t.Fatal(err)
	}
	const issue = "Model files missing. Run mica-mesh setup."
	if err := os.WriteFile("issue", []byte(issue), 0600); err != nil {
		t.Fatal(err)
	}
	status, err := j.manage(t.Context(), "status", Settings{})
	if err != nil || status.State() != "Unavailable" || status.Problem != issue {
		t.Fatalf("missing failure details: %+v %v", status, err)
	}
	if _, err := j.manage(t.Context(), "stop", Settings{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("issue"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stale problem survives stop")
	}
}
