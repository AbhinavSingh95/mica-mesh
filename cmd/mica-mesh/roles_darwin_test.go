package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestBareControllerStartsWithAccessChoice(t *testing.T) {
	home := t.TempDir()
	p := startTerminal(t, stockCLI(t), []string{"controller"}, terminalEnvironment("HOME="+home))
	p.await("Controller access")
	p.await("› This device only")
	p.await("Enter Start")
	if text := p.view(); strings.Contains(text, "Qwen") || strings.Contains(text, "Mac") {
		t.Fatalf("Controller asked for an Agent setting: %s", text)
	}
	p.send("\x1b[B")
	p.await("Enter Review LAN")
	p.send("\x1b")
	p.await("Choose a role")
	p.finish(nil, "/quit\r")
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Fatalf("Controller setup changed the home directory: %v, %v", entries, err)
	}
}

func TestFirstRemoteVisitFromRolePicker(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := startTerminal(t, stockCLI(t), nil, terminalEnvironment("HOME="+home))
	p.await("Choose a role")
	p.send("\x1b[B\r")
	p.await("Choose a model")
	p.send("\x1b[B\r")
	p.await("Where is the Controller?")
	p.send("\x1b[B\x1b[B\r")
	p.await("[Enter] Join a Controller")
	p.await("Qwen2.5 1.5B")
	p.send("\r")
	p.await("Agent invitation file")
	p.send("\x1b")
	p.await("[Enter] Join a Controller")
	p.send("\x1b")
	p.await("Where is the Controller?")
	p.await("› Remote Controller")
	p.send("\x1b")
	p.await("Choose a model")
	p.await("› Qwen2.5 1.5B")
	p.send("\x1b")
	p.await("Choose a role")
	p.finish(nil, "/quit\r")
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Fatalf("browsing remote setup changed the home directory: %v, %v", entries, err)
	}
}

func connectToController(t *testing.T, controller *terminalChild, binary string, env []string) *terminalChild {
	t.Helper()
	controller.send("/api\r")
	controller.await("Base URL")
	base := regexp.MustCompile(`http://127\.0\.0\.1:[0-9]+/v1`).FindString(controller.view())
	if base == "" {
		t.Fatalf("missing HTTP endpoint: %s", controller.view())
	}
	controller.send("\x1b")
	controller.await("1 ready")
	c := startTerminal(t, binary, []string{"connect", "--base-url", base}, env)
	c.await("Controller URL")
	c.send("\r")
	c.await("Applications")
	c.send("m")
	c.await("Test model")
	c.await("Model ID")
	return c
}

func TestSeparateGuidedTerminalsPreserveRoleLifetimes(t *testing.T) {
	for _, order := range []string{"agent-first", "controller-first"} {
		t.Run(order, func(t *testing.T) {
			f := manualTerminalRuntime(t)
			binary := stockCLI(t)
			env := terminalEnvironment("HOME="+t.TempDir(), "MICA_TEST_CONTROL="+f.server.URL)
			var agent, controller *terminalChild
			startAgent := func() {
				agent = startTerminal(t, binary, []string{"agent", "--local", "--config", f.config, "--worker-listen", "127.0.0.1:0", "--controller-address", f.address}, env)
				agent.await("Agent workspace")
				agent.await("Ctrl-C Exit")
				if f.launches.Load() != 0 {
					t.Fatal("opening Agent launched runtime")
				}
				agent.send("/start\r")
				agent.await("Runtime  Ready")
			}
			startController := func() {
				controller = startTerminal(t, binary, []string{"controller", "--local", "--config", f.config, "--controller-listen", f.address, "--http-listen", "127.0.0.1:0"}, env)
			}
			if order == "agent-first" {
				startAgent()
				agent.await("Connecting")
				startController()
			} else {
				startController()
				controller.await("Waiting for Agents")
				controller.send("/agents\r")
				controller.await("mica-mesh agent --local --controller-address " + f.address)
				controller.send("\x1b")
				controller.await("Waiting for Agents")
				startAgent()
			}
			controller.await("1 ready")
			pid := f.pid.Load()
			if pid == 0 || f.launches.Load() != 1 {
				t.Fatal("runtime readiness lacked one owned child")
			}
			check := connectToController(t, controller, binary, env)
			check.send("t")
			waitTerminalEvent(t, f.partial)
			select {
			case got := <-f.prompts:
				if got != "Reply with the word ready." {
					t.Fatal("unexpected test request")
				}
			case <-time.After(time.Second):
				t.Fatal("prompt not observed")
			}
			check.await("Testing stream")
			controller.await("1 busy")
			controller.await("1 active")
			check.resize(30, 8)
			check.await("Resize")
			check.send("\x03")
			waitTerminalEvent(t, f.canceled)
			check.resize(120, 40)
			check.await("Canceled")
			if strings.Contains(check.text(), "hostile") || strings.Contains(check.text(), "partial 🌏") {
				t.Fatal("generated text reached the test display")
			}
			f.processing.Store(false)
			controller.await("1 ready")
			check.send("t")
			check.await("Stream verified")
			check.finish(nil, "\x03")
			if f.pid.Load() != pid || f.launches.Load() != 1 || f.streams.Load() != 2 {
				t.Fatal("cancel restarted runtime or replayed test")
			}
			for _, output := range []string{"pipe", "file"} {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				cmd := exec.CommandContext(ctx, binary, "run", "--config", f.config, "--controller-address", f.address, "plain independent prompt")
				cmd.Env = env
				var stdout, stderr bytes.Buffer
				cmd.Stdout, cmd.Stderr = &stdout, &stderr
				var file *os.File
				if output == "file" {
					var err error
					file, err = os.CreateTemp(t.TempDir(), "plain-output")
					if err != nil {
						t.Fatal(err)
					}
					cmd.Stdout = file
				}
				err := cmd.Run()
				cancel()
				if file != nil {
					if _, err := file.Seek(0, 0); err != nil {
						t.Fatal(err)
					}
					if _, err := stdout.ReadFrom(file); err != nil {
						t.Fatal(err)
					}
					if err := file.Close(); err != nil {
						t.Fatal(err)
					}
				}
				if err != nil || stdout.String() != "reused answer 🌏" || strings.Contains(stderr.String(), "\x1b") {
					t.Fatalf("plain %s output=%q diagnostic=%q error=%v", output, stdout.String(), stderr.String(), err)
				}
			}
			controller.finish(nil, "\x03\x03") // A running role exits on a second Ctrl-C.
			if err := unix.Kill(int(pid), 0); err != nil {
				t.Fatalf("Controller exit killed Agent runtime: %v", err)
			}
			agent.clear()
			agent.await("Connecting")
			startController()
			controller.await("1 ready")
			if f.pid.Load() != pid || f.launches.Load() != 1 {
				t.Fatal("Controller restart restarted runtime")
			}
			agent.finish(syscall.SIGTERM, "")
			if err := unix.Kill(int(pid), 0); err == nil {
				t.Fatal("Agent exit left runtime alive or unreaped")
			}
			f.pid.Store(0)
			controller.clear()
			controller.await("Waiting for Agents")
			controller.send("/agents\r")
			controller.await("0 ready")
			controller.await("Expired")
			controller.send("\x1b")
			controller.await("Waiting for Agents")
			controller.resize(25, 7)
			controller.await("Resize")
			controller.finish(nil, "\x03\x03") // A running role exits on a second Ctrl-C.
		})
	}
}

func TestGuidedSIGTERMDuringGenerationJoinsRequestOnly(t *testing.T) {
	f := manualTerminalRuntime(t)
	binary := stockCLI(t)
	env := terminalEnvironment("HOME="+t.TempDir(), "MICA_TEST_CONTROL="+f.server.URL)
	agent := startTerminal(t, binary, []string{"agent", "--local", "--config", f.config, "--worker-listen", "127.0.0.1:0", "--controller-address", f.address}, env)
	agent.await("Agent workspace")
	agent.await("Ctrl-C Exit")
	if f.launches.Load() != 0 {
		t.Fatal("opening Agent launched runtime")
	}
	agent.send("/start\r")
	agent.await("Runtime  Ready")
	controller := startTerminal(t, binary, []string{"controller", "--local", "--config", f.config, "--controller-listen", f.address, "--http-listen", "127.0.0.1:0"}, env)
	controller.await("1 ready")
	check := connectToController(t, controller, binary, env)
	check.send("t")
	waitTerminalEvent(t, f.partial)
	check.await("Testing stream")
	pid := int(f.pid.Load())
	if err := controller.child.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	waitTerminalEvent(t, f.canceled)
	f.processing.Store(false)
	controller.finish(nil, "")
	check.await("Stream incomplete")
	check.finish(nil, "\x03")
	if err := unix.Kill(pid, 0); err != nil || f.launches.Load() != 1 {
		t.Fatalf("request shutdown stopped runtime: %v", err)
	}
	agent.finish(syscall.SIGTERM, "")
	if err := unix.Kill(pid, 0); err == nil {
		t.Fatal("Agent did not reap runtime")
	}
	f.pid.Store(0)
}

func TestGuidedDiagnosisDoesNotFailOwnedPorts(t *testing.T) {
	for _, ephemeral := range []bool{false, true} {
		t.Run(fmt.Sprintf("ephemeral=%v", ephemeral), func(t *testing.T) {
			f := manualTerminalRuntime(t)
			binary := stockCLI(t)
			env := terminalEnvironment("HOME="+t.TempDir(), "MICA_TEST_CONTROL="+f.server.URL)
			address := freeEndpoint(t)
			if ephemeral {
				address = "127.0.0.1:0"
			}
			agent := startTerminal(t, binary, []string{"agent", "--local", "--config", f.config, "--worker-listen", address, "--controller-address", f.address, "--controller-listen", "127.0.0.1:0"}, env)
			agent.await("Agent workspace")
			agent.await("Ctrl-C Exit")
			if f.launches.Load() != 0 {
				t.Fatal("opening Agent launched runtime")
			}
			agent.send("/start\r")
			agent.await("Runtime  Ready")
			controller := startTerminal(t, binary, []string{"controller", "--local", "--config", f.config, "--controller-listen", f.address, "--worker-listen", "127.0.0.1:0", "--http-listen", "127.0.0.1:0"}, env)
			controller.await("1 ready")
			pid := int(f.pid.Load())
			for _, role := range []*terminalChild{agent, controller} {
				role.send("\x1bOQ") // F2
				role.await("DIAGNOSIS")
				role.await("configuration · passed")
				if role == agent {
					role.await("runtime probe · not checked")
				} else {
					role.await("controller connection · not checked")
				}
				text := role.view()
				for _, port := range []string{"Agent port", "controller port", "application API port", "runtime port"} {
					if strings.Contains(text, port+" · failed") {
						t.Errorf("diagnosis rejected an owned port:\n%s", text)
					}
				}
				if strings.Contains(text, "Use doctor --probe") {
					t.Error("diagnosis recommends another runtime probe while Agent is active")
				}
			}
			if !strings.Contains(agent.view(), "Runtime  Ready") {
				t.Error("diagnosis hides the running Agent's runtime health")
			}
			if f.launches.Load() != 1 || int(f.pid.Load()) != pid {
				t.Fatal("diagnosis restarted the owned runtime")
			}
			controller.finish(nil, "\x03\x03") // A running role exits on a second Ctrl-C.
			agent.finish(nil, "\x03\x03")
			f.pid.Store(0)
		})
	}
}

func TestGuidedRuntimePortFailureCanRecover(t *testing.T) {
	f := manualTerminalRuntime(t)
	data, err := os.ReadFile(f.config)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		RuntimePort int `json:"runtime_port"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	occupied, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", cfg.RuntimePort))
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	env := terminalEnvironment("HOME="+t.TempDir(), "MICA_TEST_CONTROL="+f.server.URL)
	agent := startTerminal(t, stockCLI(t), []string{"agent", "--local", "--config", f.config, "--worker-listen", "127.0.0.1:0", "--controller-address", f.address}, env)
	agent.await("Agent workspace")
	agent.await("Ctrl-C Exit")
	if f.launches.Load() != 0 {
		t.Fatal("opening Agent launched runtime")
	}
	agent.send("/start\r")
	agent.await("Runtime  Failed")
	agent.await("/stop, then /port to change the runtime port.")
	// The listener belongs to this test and must remain usable throughout.
	conn, err := net.DialTimeout("tcp4", occupied.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	agent.send("/stop\r")
	agent.await("Agent workspace")
	agent.await("Ctrl-C Exit")
	agent.send("/port\r")
	agent.await("Runtime port")
	_, port, err := net.SplitHostPort(freeEndpoint(t))
	if err != nil {
		t.Fatal(err)
	}
	agent.send(port + "\r")
	agent.await("Runtime port updated")
	agent.await("Agent workspace")
	if f.launches.Load() != 0 {
		t.Fatal("port edit launched runtime")
	}
	agent.send("/start\r")
	agent.await("Runtime  Ready")
	pid := int(f.pid.Load())
	agent.finish(syscall.SIGTERM, "")
	if err := unix.Kill(pid, 0); err == nil {
		t.Fatal("recovered Agent did not reap runtime")
	}
	f.pid.Store(0)
}

func TestGuidedSlashNavigationPreservesRequestAndRoleLifetimes(t *testing.T) {
	f := manualTerminalRuntime(t)
	binary := stockCLI(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := terminalEnvironment("HOME="+home, "MICA_TEST_CONTROL="+f.server.URL)
	agent := startTerminal(t, binary, []string{"agent", "--local", "--config", f.config, "--worker-listen", "127.0.0.1:0", "--controller-address", f.address}, env)
	agent.await("Agent workspace")
	agent.await("Ctrl-C Exit")
	if f.launches.Load() != 0 {
		t.Fatal("opening Agent launched runtime")
	}
	agent.send("/start\r")
	agent.await("Runtime  Ready")
	name := regexp.MustCompile(`[A-Z][a-z]+-[0-9a-f]{8}`).FindString(agent.view())
	if name == "" {
		t.Fatal("Agent has no readable name")
	}
	pid := int(f.pid.Load())
	agent.send("/logs\r")
	agent.await("LOGS")
	agent.await("Agent listening")
	agent.send("\x1b")
	controller := startTerminal(t, binary, []string{"controller", "--local", "--config", f.config, "--controller-listen", f.address, "--http-listen", "127.0.0.1:0"}, env)
	controller.await("1 ready")
	controller.send("/agents\r")
	controller.await("AGENTS")
	controller.await(name)
	controller.await("Agent ID")
	controller.send("\x1b")
	controller.await("A Agents")
	check := connectToController(t, controller, binary, append(env, "PATH="+t.TempDir()))
	check.send("a")
	check.await("Applications")
	check.await("› Chat apps")
	check.send("\x1b[B\r")
	check.await("llm openai endpoint add")
	check.send("\r")
	check.await("llm chat -m")
	check.send("\r")
	check.await("Applications")
	check.send("m")
	check.await("Test model")
	check.send("t")
	waitTerminalEvent(t, f.partial)
	controller.send("/logs\r")
	controller.await("LOGS")
	check.send("\x1b")
	waitTerminalEvent(t, f.canceled)
	check.await("Canceled")
	f.processing.Store(false)
	controller.send("\x1b")
	controller.await("1 ready")
	check.send("t")
	check.await("Stream verified")
	controller.await("1 completed")
	controller.send("u")
	controller.await("REQUESTS SINCE START")
	controller.await("Canceled             1")
	controller.send("\x1b")
	controller.await("A Agents")
	check.finish(nil, "\x03")
	if strings.Contains(controller.view(), "reused answer") || f.streams.Load() != 2 || int(f.pid.Load()) != pid || f.launches.Load() != 1 {
		t.Fatal("view commands changed inference or runtime ownership")
	}
	controller.finish(nil, "/quit\r")
	if err := unix.Kill(pid, 0); err != nil {
		t.Fatalf("Controller exit stopped the Agent runtime: %v", err)
	}
	agent.finish(nil, "/quit\r")
	if err := unix.Kill(pid, 0); err == nil {
		t.Fatal("Agent quit did not reap its runtime")
	}
	f.pid.Store(0)
}
