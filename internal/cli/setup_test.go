package cli

import (
	"bytes"
	"context"
	"errors"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSetupRequiresConsentBeforeEffects(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var out, diag bytes.Buffer
	if code := Main(context.Background(), []string{"setup"}, nil, &out, &diag); code == 0 || !strings.Contains(diag.String(), "--yes") {
		t.Fatalf("setup without terminal: code=%d diagnostic=%q", code, diag.String())
	}
}
func TestCommandSpecificHelp(t *testing.T) {
	for _, command := range []string{"setup", "doctor", "start", "run", "status", "version"} {
		t.Run(command, func(t *testing.T) {
			var out, diag bytes.Buffer
			if code := Main(context.Background(), []string{command, "--help"}, nil, &out, &diag); code != 0 || !strings.HasPrefix(out.String(), "Usage: mica-mesh "+command) {
				t.Fatalf("help: code=%d output=%q diagnostic=%q", code, out.String(), diag.String())
			}
		})
	}
}

type terminalReader struct{ *strings.Reader }

func (terminalReader) IsTerminal() (bool, error) { return true, nil }

func TestSetupDeclineHasNoEffects(t *testing.T) {
	const id = "qwen2.5-coder-7b-instruct-q4_k_m"
	layout, err := (setup.Layout{DataRoot: t.TempDir()}).ForModel(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, answer := range []string{"no\n", "", "yes", strings.Repeat("x", 130) + "\n"} {
		t.Run(answer, func(t *testing.T) {
			var diag bytes.Buffer
			called := false
			err := prepareSetup(context.Background(), false, terminalReader{strings.NewReader(answer)}, &diag, layout, func(context.Context, func(setup.Progress) error) (setup.Installation, error) {
				called = true
				return setup.Installation{}, nil
			})
			if err == nil || called || !strings.Contains(diag.String(), "4683073536") || !strings.Contains(err.Error(), "setup --model "+id) {
				t.Fatalf("err=%v prepared=%v diagnostic=%q", err, called, diag.String())
			}
		})
	}
}
func TestSetupFailureGivesOneRetryForSelectedModel(t *testing.T) {
	const id = "qwen2.5-coder-7b-instruct-q4_k_m"
	layout, err := (setup.Layout{DataRoot: t.TempDir()}).ForModel(id)
	if err != nil {
		t.Fatal(err)
	}
	err = prepareSetup(t.Context(), true, nil, io.Discard, layout, func(context.Context, func(setup.Progress) error) (setup.Installation, error) {
		return setup.Installation{}, setup.ErrSetupBusy
	})
	if !errors.Is(err, setup.ErrSetupBusy) || !strings.Contains(err.Error(), "mica-mesh setup --model "+id) || strings.Contains(err.Error(), "run setup again") {
		t.Fatalf("setup recovery: %v", err)
	}
}

func TestSetupYesWorksWithoutTTY(t *testing.T) {
	var diag bytes.Buffer
	called := false
	err := prepareSetup(context.Background(), true, nil, &diag, setup.Layout{DataRoot: t.TempDir()}, func(context.Context, func(setup.Progress) error) (setup.Installation, error) {
		called = true
		return setup.Installation{}, nil
	})
	if err != nil || !called {
		t.Fatalf("err=%v prepared=%v", err, called)
	}
}
func TestSetupProgressUsesStderr(t *testing.T) {
	var diag bytes.Buffer
	err := prepareSetup(context.Background(), false, terminalReader{strings.NewReader("yes\n")}, &diag, setup.Layout{DataRoot: t.TempDir()}, func(ctx context.Context, emit func(setup.Progress) error) (setup.Installation, error) {
		return setup.Installation{}, emit(setup.Progress{Phase: setup.Downloading, CompletedBytes: 12, TotalBytes: 20})
	})
	if err != nil || !strings.Contains(diag.String(), "12/20") || !strings.Contains(diag.String(), "prepared") {
		t.Fatalf("err=%v diagnostic=%q", err, diag.String())
	}
}

// A large download sends many progress updates. Plain setup writes one line
// for each phase and each 10% step.
func TestSetupProgressWritesTenPercentSteps(t *testing.T) {
	var diag bytes.Buffer
	err := prepareSetup(context.Background(), true, nil, &diag, setup.Layout{DataRoot: t.TempDir()}, func(ctx context.Context, emit func(setup.Progress) error) (setup.Installation, error) {
		const total = 1000
		if err := emit(setup.Progress{Phase: setup.Checking, TotalBytes: total}); err != nil {
			return setup.Installation{}, err
		}
		for completed := int64(0); completed <= total; completed += 5 {
			if err := emit(setup.Progress{Phase: setup.Downloading, CompletedBytes: completed, TotalBytes: total}); err != nil {
				return setup.Installation{}, err
			}
		}
		return setup.Installation{}, emit(setup.Progress{Phase: setup.Verifying, CompletedBytes: total, TotalBytes: total})
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(diag.String(), "downloading: "); got != 11 {
		t.Fatalf("downloading lines=%d, want 11:\n%s", got, diag.String())
	}
	for _, want := range []string{"checking: 0/1000 bytes", "downloading: 500/1000 bytes", "downloading: 1000/1000 bytes", "verifying: 1000/1000 bytes"} {
		if !strings.Contains(diag.String(), want+"\n") {
			t.Fatalf("missing %q:\n%s", want, diag.String())
		}
	}
}
func TestSetupFailedPromptHasNoEffects(t *testing.T) {
	called := false
	err := prepareSetup(context.Background(), false, terminalReader{strings.NewReader("yes\n")}, brokenSetupWriter{}, setup.Layout{}, func(context.Context, func(setup.Progress) error) (setup.Installation, error) {
		called = true
		return setup.Installation{}, nil
	})
	if err == nil || called {
		t.Fatalf("err=%v prepared=%v", err, called)
	}
}

type brokenSetupWriter struct{}

func (brokenSetupWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestMissingPackageExplainsHowToLaunchAgent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, args := range [][]string{{"start", "--worker"}, {"setup", "--yes"}} {
		var out, diag bytes.Buffer
		code := Main(context.Background(), args, nil, &out, &diag)
		msg := diag.String()
		if code == 0 || !strings.Contains(msg, "release.json") || !strings.Contains(msg, "macOS package") || strings.Contains(msg, "mica-mesh setup") {
			t.Fatalf("%v: code=%d diagnostic=%q", args, code, msg)
		}
	}
}
func TestDoctorCommandScopeAndProbe(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, test := range []struct {
		args    []string
		success bool
	}{{[]string{"doctor", "--role", "client"}, true}, {[]string{"doctor", "--role", "client", "--probe"}, false}, {[]string{"doctor", "--role", "controller", "--probe"}, false}, {[]string{"doctor", "--role", "worker"}, false}, {[]string{"doctor", "--runtime-binary=", "--model-path="}, false}} {
		var out, diag bytes.Buffer
		code := Main(context.Background(), test.args, nil, &out, &diag)
		if (code == 0) != test.success || out.Len() != 0 {
			t.Fatalf("%v: code=%d stdout=%q stderr=%q", test.args, code, out.String(), diag.String())
		}
	}
}

// This cooperative reader models a deadline callback that is still finishing
// after Read has stopped. Consent must join it before clearing the deadline.
type joinedConsentInput struct {
	entered, readStarted, readReturned, finishCallback chan struct{}
}

func (i *joinedConsentInput) SetReadDeadline(deadline time.Time) error {
	if !deadline.IsZero() {
		close(i.entered)
		<-i.finishCallback
	}
	return nil
}
func (i *joinedConsentInput) Read([]byte) (int, error) {
	close(i.readStarted)
	<-i.entered
	close(i.readReturned)
	return 0, os.ErrDeadlineExceeded
}
func TestConsentJoinsDeadlineCallback(t *testing.T) {
	input := &joinedConsentInput{make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- readConsent(ctx, input) }()
	select {
	case <-input.readStarted:
	case <-time.After(time.Second):
		t.Fatal("read did not start")
	}
	cancel()
	select {
	case <-input.readReturned:
	case <-time.After(time.Second):
		t.Fatal("read did not stop")
	}
	select {
	case <-done:
		t.Fatal("returned before callback finished")
	default:
	}
	close(input.finishCallback)
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("callback was not joined")
	}
}
func TestSetupRejectsIgnoredOptions(t *testing.T) {
	for _, option := range []string{"--runtime-binary=/tmp/server", "--config=/tmp/config", "--model-path=/tmp/model"} {
		if _, err := parse([]string{"setup", "--yes", option}); err == nil {
			t.Errorf("ignored %s", option)
		}
	}
}
