package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBundledRuntimeWithExplicitModelWithoutHome(t *testing.T) {
	binary, dir, _ := consentBundle(t)
	model := filepath.Join(dir, "operator.gguf")
	if err := os.WriteFile(model, []byte("local fixture"), 0400); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "operator.json")
	if err := os.WriteFile(config, []byte(fmt.Sprintf(`{"model_path":%q}`, model)), 0400); err != nil {
		t.Fatal(err)
	}
	// This child environment omits HOME. All operator paths are explicit.
	env := terminalEnvironment()
	t.Run("doctor", func(t *testing.T) {
		_, port, err := net.SplitHostPort(freeEndpoint(t))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, "doctor", "--config", config, "--worker-listen", freeEndpoint(t), "--runtime-port", port)
		cmd.Env = env
		output, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(output), "passed: managed files") || !strings.Contains(string(output), "passed: model file") {
			t.Fatalf("doctor with explicit config and model: %v\n%s", err, output)
		}
	})
	t.Run("guided setup", func(t *testing.T) {
		p := startTerminal(t, binary, []string{"agent", "--local", "--config", config}, env)
		p.await("Ctrl-C Exit")
		p.send("/setup\r")
		p.await("Model files are prepared")
		p.finish(nil, "/quit\r")
	})
}
