package background

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/AbhinavSingh95/mica-mesh/internal/app"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
	"golang.org/x/sys/unix"
)

const (
	label           = "com.micamesh.agent"
	socketPathLimit = 104 // macOS sockaddr_un.sun_path includes the terminating NUL.
	statusGrace     = 15 * time.Second
)

var errNotLoaded = errors.New("launchd job not loaded")

func openSettings(dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, "settings.json"), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil && (!info.Mode().IsRegular() || info.Size() > 4096) {
		err = errors.New("invalid background settings file")
	}
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}

func writeNew(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	err = errors.Join(err, f.Close())
	if err != nil {
		return errors.Join(err, remove(path))
	}
	return nil
}

func remove(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func plist(binary string) []byte {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>Label</key><string>%s</string>
<key>ProgramArguments</key><array><string>`, label)
	_ = xml.EscapeText(&buf, []byte(binary)) // bytes.Buffer writes cannot fail.
	buf.WriteString(`</string><string>agent-service</string></array>
<key>RunAtLoad</key><true/>
<key>ProcessType</key><string>Background</string>
<key>ExitTimeOut</key><integer>30</integer>
</dict></plist>
`)
	return buf.Bytes()
}

func launchctl(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/launchctl", args...)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	var exit *exec.ExitError
	if args[0] == "print" && errors.As(err, &exit) && exit.ExitCode() == 113 {
		return nil, errNotLoaded
	}
	return out, err
}

type job struct {
	dir, file, login, domain string
	control                  func(context.Context, ...string) ([]byte, error)
}

// A matching label alone does not give us ownership of a launchd job.
// macOS loads the hard link in LaunchAgents on subsequent logins.
func (j job) loaded(ctx context.Context) (bool, error) {
	out, err := j.control(ctx, "print", j.domain+"/"+label)
	if errors.Is(err, errNotLoaded) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for line := range bytes.Lines(out) {
		if path, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("path = ")); ok {
			a, err := os.Lstat(j.file)
			b, otherErr := os.Lstat(string(path))
			if err == nil && otherErr == nil && a.Mode().IsRegular() && os.SameFile(a, b) {
				return true, nil
			}
			break
		}
	}
	return false, errors.New("cannot verify the existing launchd job. Check Login Items in System Settings")
}

func absent(action string) (*Status, error) {
	if action == "status" || action == "stop" {
		return nil, nil
	}
	return nil, errors.New("no background Agent. Start one with B in Agent setup")
}

// Manage serializes explicit owner changes. A nil status means no background job.
func Manage(ctx context.Context, action string, settings Settings) (_ *Status, err error) {
	if runtime.GOOS != "darwin" {
		if action == "status" {
			return nil, nil
		}
		return nil, errors.New("background Agents require macOS")
	}
	start := action == "background"
	dir, lock, err := (setup.Layout{}).BackgroundDirectory(start)
	if errors.Is(err, os.ErrNotExist) && !start {
		return absent(action)
	}
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	mode := unix.LOCK_EX
	if action == "status" {
		mode = unix.LOCK_SH
	}
	if err := unix.Flock(int(lock.Fd()), mode|unix.LOCK_NB); err != nil {
		return nil, errors.New("Agent settings are busy. Try again")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	j := job{
		dir: dir, file: filepath.Join(dir, label+".plist"),
		login:  filepath.Join(home, "Library", "LaunchAgents", label+".plist"),
		domain: fmt.Sprintf("gui/%d", os.Getuid()), control: launchctl,
	}
	return j.manage(ctx, action, settings)
}

func (j job) manage(ctx context.Context, action string, settings Settings) (*Status, error) {
	if action == "background" {
		if err := j.start(ctx, settings); err != nil {
			return nil, err
		}
	}
	f, err := openSettings(j.dir)
	if errors.Is(err, os.ErrNotExist) {
		return absent(action)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if action == "stop" {
		return nil, j.stop(ctx, f)
	}
	var s Status
	if err := json.NewDecoder(io.LimitReader(f, 4096)).Decode(&s.Settings); err != nil {
		return nil, errors.New("cannot read background settings. Run mica-mesh agent stop and set up again")
	}
	marker := filepath.Join(j.dir, "paused")
	switch action {
	case "pause":
		if err := writeNew(marker, nil); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	case "resume":
		if err := remove(marker); err != nil {
			return nil, err
		}
	case "background", "status":
	default:
		return nil, errors.New("use status, pause, resume or stop")
	}
	s.Paused = paused(j.dir)
	return j.inspect(ctx, f, &s)
}

func (j job) inspect(ctx context.Context, f *os.File, s *Status) (*Status, error) {
	call, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(call, "unix", filepath.Join(j.dir, "live"))
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, unix.ECONNREFUSED) {
			return nil, fmt.Errorf("read background Agent status: %w", err)
		}
		if issue, readErr := os.OpenFile(filepath.Join(j.dir, "issue"), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0); readErr == nil {
			defer issue.Close()
			detail, err := io.ReadAll(io.LimitReader(issue, 4096))
			if err != nil {
				return nil, err
			}
			s.Problem = string(detail)
		} else if !errors.Is(readErr, os.ErrNotExist) {
			return nil, readErr
		} else if info, err := f.Stat(); err != nil || time.Since(info.ModTime()) > statusGrace {
			s.Problem = "Agent unavailable. Use mica-mesh agent stop, then start again."
		}
		return s, nil
	}
	defer conn.Close()
	deadline, _ := call.Deadline()
	if err := conn.SetReadDeadline(deadline); err != nil {
		return nil, err
	}
	if err := json.NewDecoder(io.LimitReader(conn, 16384)).Decode(&s.Live); err != nil {
		return nil, errors.New("Agent did not reply. Check again with mica-mesh agent status")
	}
	return s, nil
}

func (j job) start(ctx context.Context, s Settings) (err error) {
	if s.Network != app.Local && s.Network != app.Remote {
		return errors.New("choose This device only or Remote Controller for background use")
	}
	if len(filepath.Join(j.dir, "live")) >= socketPathLimit {
		return errors.New("the home path is too long for background status. Start in this terminal with S")
	}
	loaded, err := j.loaded(ctx)
	if err != nil {
		return fmt.Errorf("check launchd: %w. Sign in to the Mac and try again", err)
	}
	if loaded {
		return errors.New("background Agent already exists. Open mica-mesh agent to manage it")
	}
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	path := filepath.Join(j.dir, "settings.json")
	if err := writeNew(path, data); err != nil {
		return fmt.Errorf("save background settings: %w. Check mica-mesh agent status", err)
	}
	if err := writeNew(j.file, plist(binary)); err != nil {
		return errors.Join(err, remove(path))
	}
	linked, keep := false, false
	defer func() {
		if err != nil && !keep {
			if linked {
				err = errors.Join(err, j.unlinkLogin())
			}
			err = errors.Join(err, remove(j.file), remove(path))
		}
	}()
	if s.Login {
		if err := os.Mkdir(filepath.Dir(j.login), 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		info, err := os.Lstat(filepath.Dir(j.login))
		if err != nil || !info.IsDir() {
			return errors.New("check the LaunchAgents folder, or turn off start at login")
		}
		if err := os.Link(j.file, j.login); err != nil {
			return fmt.Errorf("enable start at login: %w. Try again with login off", err)
		}
		linked = true
	}
	if _, err := j.control(ctx, "bootstrap", j.domain, j.file); err != nil {
		// Cancellation may race a successful bootstrap. Keep the control
		// files if we cannot establish that the job is absent.
		check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if loaded, checkErr := j.loaded(check); loaded || checkErr != nil {
			if loaded {
				return nil
			}
			keep = true
			return fmt.Errorf("check Agent startup with mica-mesh agent status: %w", errors.Join(err, checkErr))
		}
		return fmt.Errorf("macOS could not start the Agent: %w. Check Login Items in System Settings", err)
	}
	return nil
}

// Only remove a login entry that still refers to our own private plist.
func (j job) unlinkLogin() error {
	link, err := os.Lstat(j.login)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	file, err := os.Lstat(j.file)
	if err != nil {
		return err
	}
	if os.SameFile(file, link) {
		return remove(j.login)
	}
	return nil
}

func (j job) stop(ctx context.Context, settings *os.File) error {
	loaded, err := j.loaded(ctx)
	if err != nil {
		return err
	}
	if loaded {
		if _, err := j.control(ctx, "bootout", j.domain+"/"+label); err != nil {
			return fmt.Errorf("stop background Agent: %w. Check mica-mesh agent status", err)
		}
	}
	// bootout can return before SIGTERM cleanup finishes. Do not reuse the
	// ports or discard pause state while the runtime is still shutting down.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		err := unix.Flock(int(settings.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, unix.EWOULDBLOCK) {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.New("Agent is still stopping. Run mica-mesh agent stop again")
		case <-tick.C:
		}
	}
	if err := j.unlinkLogin(); err != nil {
		return err
	}
	for _, name := range []string{"live", "issue", "paused", label + ".plist", "settings.json"} {
		if err := remove(filepath.Join(j.dir, name)); err != nil {
			return err
		}
	}
	return nil
}
