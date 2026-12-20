package config_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	meshruntime "github.com/AbhinavSingh95/mica-mesh/internal/runtime"
	"golang.org/x/sys/unix"
)

func TestAgentContextBudgets(t *testing.T) {
	coder := config.ReleaseModels()[2]
	cfg := config.Default()
	if got := cfg.AgentModel(48<<30, 38<<30); got != cfg.ModelDescriptor {
		t.Fatalf("fixed model changed: %+v", got)
	}
	cfg.Model, cfg.ModelDescriptor = coder.ID, coder.Model
	for _, test := range []struct {
		ram, metal uint64
		want       int
	}{
		{0, 0, 8192},
		{8 << 30, 6 << 30, 8192},
		{8 << 30, 6656 << 20, 16384},
		{48 << 30, 38 << 30, 32768},
		{8 << 30, 9 << 30, 8192},
	} {
		got := cfg.AgentModel(test.ram, test.metal)
		if got.ContextTokens != test.want || got.ID != coder.ID || got.SHA256 != coder.SHA256 {
			t.Fatalf("%+v: got %+v", test, got)
		}
	}
	cfg.ContextTokens = 16384
	if cfg.AgentModel(48<<30, 38<<30).ContextTokens != 16384 || cfg.ModelDescriptor.ContextTokens != 8192 {
		t.Fatal("explicit context ignored or setup descriptor changed")
	}
}

func TestConfigFileTypeHelper(t *testing.T) {
	path := os.Getenv("MICA_CONFIG_FILE_TYPE_TEST")
	if path == "" {
		return
	}
	if _, err := config.Load(path, true); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("non-regular configuration: %v", err)
	}
}

func TestConfigRejectsNonRegularFilesWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "config.pipe")
	if err := unix.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "config-link")
	if err := os.Symlink(fifo, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{fifo, link, dir, os.DevNull} {
		t.Run(filepath.Base(path), func(t *testing.T) {
			// A separate process bounds even a blocked open and is always reaped.
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestConfigFileTypeHelper$")
			cmd.Env = append(os.Environ(), "MICA_CONFIG_FILE_TYPE_TEST="+path, "GORACE="+os.Getenv("GORACE")+" atexit_sleep_ms=0")
			out, err := cmd.CombinedOutput()
			if ctx.Err() != nil {
				t.Fatalf("configuration read blocked: %v", ctx.Err())
			}
			if err != nil {
				t.Fatalf("configuration rejection failed: %v\n%s", err, out)
			}
		})
	}
}

func TestConfigAcceptsSymlinkToRegularFile(t *testing.T) {
	path := configFile(t, `{"runtime_port":8081}`)
	link := filepath.Join(t.TempDir(), "config-link.json")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load(link, true)
	if err != nil || loaded.Config.RuntimePort != 8081 {
		t.Fatalf("regular config symlink: %+v, %v", loaded, err)
	}
}

func configFile(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Defaults protect omitted fields in every command and keep the model identity shared.
func TestDefaults(t *testing.T) {
	got := config.Default()
	want := config.Config{
		ControllerListen: "0.0.0.0:50051", WorkerListen: "0.0.0.0:50052", HTTPListen: "127.0.0.1:8081",
		RuntimePort: 8080, Model: "qwen2.5-0.5b-instruct-q4_k_m",
		MaxOutputTokens: 128, Timeout: 300 * time.Second,
		ModelDescriptor: meshruntime.Model{ID: "qwen2.5-0.5b-instruct-q4_k_m", SHA256: "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db", ContextTokens: 2048},
	}
	if got != want {
		t.Fatalf("Default() = %+v, want %+v", got, want)
	}
	if err := config.Validate(got, config.RoleNone); err != nil {
		t.Fatal(err)
	}
}

// Misspellings and wrong JSON types must never silently become defaults.
func TestStrictConfig(t *testing.T) {
	syntaxCases := []string{
		`{"unknown":1}`, `{"model_descriptor":{"unknown":1}}`, `{"timeout":300}`,
		`{"runtime_port":"8080"}`, `{"max_output_tokens":1.5}`, `{"model":null}`, `{"backend":"metal"}`,
		`{"model_descriptor":null}`, `{"model_descriptor":{"context_tokens":null}}`,
		`{"MODEL_DESCRIPTOR":{"context_tokens":null}}`,
		`{"model_descriptor":{"context_tokens":null},"model_descriptor":{}}`,
		`{"max_output_tokens":null,"max_output_tokens":128}`,
		`null`, `[]`, `{"timeout":"not-a-duration"}`,
	}
	for _, contents := range syntaxCases {
		t.Run(contents, func(t *testing.T) {
			if _, err := config.Load(configFile(t, contents), true); err == nil {
				t.Fatal("Load accepted invalid JSON configuration")
			}
		})
	}
	if _, err := config.Load(configFile(t, `{} {}`), true); err == nil {
		t.Error("Load accepted trailing JSON")
	}
	for _, contents := range []string{
		`{"model_descriptor":{"sha256":"bad"}}`, `{"model_descriptor":{"sha256":"zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"}}`,
		`{"runtime_port":0}`, `{"runtime_port":65536}`, `{"controller_listen":"0.0.0.0:0"}`,
		`{"worker_listen":"0.0.0.0:65536"}`, `{"http_listen":"127.0.0.1"}`, `{"controller_address":"host"}`,
		`{"max_output_tokens":0}`, `{"max_output_tokens":513}`, `{"timeout":"301s"}`, `{"timeout":"0s"}`,
		`{"advertise_address":"0.0.0.0"}`, `{"advertise_address":"::1"}`, `{"model_descriptor":{"context_tokens":0}}`,
		`{"model_descriptor":{"id":""}}`, `{"model":""}`,
		`{"model_descriptor":{"context_tokens":4294967296}}`,
	} {
		t.Run(contents, func(t *testing.T) {
			cfg, err := config.Load(configFile(t, contents), true)
			if err != nil {
				t.Fatalf("typed JSON must load before overrides: %v", err)
			}
			if err := config.Validate(cfg.Config, config.RoleNone); err == nil {
				t.Fatal("Validate accepted invalid configuration")
			}
		})
	}
	for _, contents := range []string{`{"max_output_tokens":1,"timeout":"1s","runtime_port":1}`, `{"max_output_tokens":512,"runtime_port":65535,"model_descriptor":{"context_tokens":4294967295}}`} {
		cfg, err := config.Load(configFile(t, contents), true)
		if err != nil {
			t.Fatal(err)
		}
		if err := config.Validate(cfg.Config, config.RoleNone); err != nil {
			t.Fatal(err)
		}
	}
}

// Only explicitly visited CLI flags replace file values; Load preserves zero for validation.
func TestConfigPrecedence(t *testing.T) {
	cfg, err := config.Load(configFile(t, `{"controller_address":"mesh.local:6000","runtime_port":9000,"max_output_tokens":0,"timeout":"10s","model_descriptor":{"context_tokens":4096}}`), true)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Config.ControllerAddress != "mesh.local:6000" || cfg.Config.RuntimePort != 9000 || cfg.Config.MaxOutputTokens != 0 || cfg.Config.Timeout != 10*time.Second || cfg.Config.ModelDescriptor.ContextTokens != 4096 || cfg.Config.ModelDescriptor.ID != "qwen2.5-0.5b-instruct-q4_k_m" {
		t.Errorf("file values/defaults lost: %+v", cfg)
	}
	cfg.Config.MaxOutputTokens = 42
	if err := config.Validate(cfg.Config, config.RoleNone); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "missing.json")
	got, err := config.Load(missing, false)
	if err != nil || got.Config != config.Default() {
		t.Errorf("optional missing file: %+v, %v", got, err)
	}
	if _, err := config.Load(missing, true); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("required missing file: %v", err)
	}
	if _, err := config.Load(t.TempDir(), false); err == nil {
		t.Error("non-missing read failure was ignored")
	}
}

// Structural validation allows startup to expose missing files as an unhealthy worker.
func TestRoleValidation(t *testing.T) {
	cfg := config.Default()
	if err := config.Validate(cfg, config.RoleController); err != nil {
		t.Fatal(err)
	}
	cfg.ControllerAddress = "mesh.local:50051"
	if err := config.Validate(cfg, config.RoleController); err == nil {
		t.Error("controller joined another controller")
	}
	cfg.ControllerAddress = ""
	for _, paths := range []struct{ binary, model string }{
		{"", "/missing/model"},
		{"/missing/server", ""},
		{"relative/server", "/missing/model"},
		{"/missing/server", "relative/model"},
	} {
		cfg.RuntimeBinary = paths.binary
		cfg.ModelPath = paths.model
		if err := config.Validate(cfg, config.RoleWorker); err == nil {
			t.Errorf("worker accepted paths %q, %q", paths.binary, paths.model)
		}
	}
	cfg.RuntimeBinary = "/missing/server"
	cfg.ModelPath = "/missing/model"
	if err := config.Validate(cfg, config.RoleController|config.RoleWorker); err != nil {
		t.Fatal(err)
	}
}

// File size is bounded before JSON parsing, including otherwise valid padding.
func TestConfigSize(t *testing.T) {
	contents := "{}" + strings.Repeat(" ", 64*1024-2)
	cfg, err := config.Load(configFile(t, contents), true)
	if err != nil || cfg.Config != config.Default() {
		t.Fatalf("64 KiB boundary: %+v, %v", cfg, err)
	}
	if _, err := config.Load(configFile(t, contents+" "), true); err == nil {
		t.Fatal("Load accepted a configuration larger than 64 KiB")
	}
}

func TestAssetFieldPresence(t *testing.T) {
	for _, key := range []string{"runtime_binary", "RUNTIME_BINARY", "Runtime_Binary", "model_path", "MODEL_PATH"} {
		t.Run(key, func(t *testing.T) {
			loaded, err := config.Load(configFile(t, `{"`+key+`":""}`), true)
			if err != nil {
				t.Fatal(err)
			}
			want := config.AssetFields{}
			switch strings.ToLower(key) {
			case "runtime_binary":
				want.RuntimeBinary = true
			case "model_path":
				want.ModelPath = true
			}
			if loaded.Assets != want {
				t.Fatalf("presence = %+v, want %+v", loaded.Assets, want)
			}
		})
	}
	loaded, err := config.Load(configFile(t, `{"runtime_binary":"/manual","runtime_binary":"","model_descriptor":{"id":"model_path"}}`), true)
	if err != nil || !loaded.Assets.RuntimeBinary || loaded.Assets.ModelPath || loaded.Config.RuntimeBinary != "" {
		t.Fatalf("loaded = %+v, err = %v", loaded, err)
	}
}

func TestReleaseModelInConfigUsesPinnedDescriptor(t *testing.T) {
	entry := config.ReleaseModels()[1]
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"model":"`+entry.ID+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load(path, true)
	if err != nil || loaded.Config.ModelDescriptor != entry.Model {
		t.Fatalf("release descriptor: %+v, %v", loaded.Config.ModelDescriptor, err)
	}
	if err := os.WriteFile(path, []byte(`{"model":"`+entry.ID+`","model_descriptor":{"id":"explicit"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err = config.Load(path, true)
	if err != nil || loaded.Config.ModelDescriptor.ID != "explicit" {
		t.Fatalf("overrode an explicit descriptor: %+v, %v", loaded.Config.ModelDescriptor, err)
	}
}
