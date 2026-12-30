package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AbhinavSingh95/mica-mesh/internal/cli"
)

func TestHelp(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := cli.Main(context.Background(), []string{"--help"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("help exit status = %d, want 0", code)
	}
	if !strings.Contains(out.String(), "mica-mesh") {
		t.Errorf("help output = %q, want program name", out.String())
	}
	if errOut.Len() != 0 {
		t.Errorf("help stderr = %q, want empty", errOut.String())
	}
}

func TestUnknownCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := cli.Main(context.Background(), []string{"unknown-command"}, nil, &out, &errOut); code == 0 {
		t.Error("unknown command exit status = 0, want failure")
	}
	if !strings.Contains(errOut.String(), "unknown-command") || !strings.Contains(errOut.String(), "--help") {
		t.Errorf("stderr = %q, want offending command and help guidance", errOut.String())
	}
	if out.Len() != 0 {
		t.Errorf("unknown command stdout = %q, want empty", out.String())
	}
}
func TestCommonFlagsBeforeCommand(t *testing.T) {
	for _, args := range [][]string{{"--plain"}, {"--verbose", "--plain", "--help"}, {"--plain", "setup", "--help"}, {"--verbose", "doctor", "--help"}} {
		var out, errOut bytes.Buffer
		if code := cli.Main(context.Background(), args, nil, &out, &errOut); code != 0 || out.Len() == 0 {
			t.Errorf("args=%v code=%d stdout=%q stderr=%q", args, code, out.String(), errOut.String())
		}
	}
}

func TestVersion(t *testing.T) {
	for _, args := range [][]string{{"--version"}, {"version"}} {
		var out, errOut bytes.Buffer
		if code := cli.Main(context.Background(), args, nil, &out, &errOut); code != 0 || !strings.HasPrefix(out.String(), "mica-mesh ") || !strings.Contains(out.String(), "(protocol ") || errOut.Len() != 0 {
			t.Errorf("%v: code=%d stdout=%q stderr=%q", args, code, out.String(), errOut.String())
		}
	}
	var out, errOut bytes.Buffer
	if code := cli.Main(context.Background(), []string{"version", "--local"}, nil, &out, &errOut); code == 0 || out.Len() != 0 || !strings.Contains(errOut.String(), "version takes no options") {
		t.Errorf("version with an option: code=%d stdout=%q stderr=%q", code, out.String(), errOut.String())
	}
}

func TestMistypedCommandSuggestsNearest(t *testing.T) {
	for typed, want := range map[string]string{"stauts": "status", "agnet": "agent", "contrller": "controller"} {
		var out, errOut bytes.Buffer
		if code := cli.Main(context.Background(), []string{typed}, nil, &out, &errOut); code == 0 || !strings.Contains(errOut.String(), `did you mean "`+want+`"`) {
			t.Errorf("%s: code=%d stderr=%q", typed, code, errOut.String())
		}
	}
}

func TestStatusNamesUnreachableController(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	code := cli.Main(context.Background(), []string{"status", "--config", writeConfig(t), "--controller-address", address}, nil, &out, &errOut)
	diagnostic := errOut.String()
	if code == 0 || out.Len() != 0 || !strings.Contains(diagnostic, "cannot reach the Controller at "+address) || !strings.Contains(diagnostic, "--controller-address") || strings.Contains(diagnostic, "rpc error") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, out.String(), diagnostic)
	}
}

func writeConfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestConnectPlain(t *testing.T) {
	t.Setenv("MICA_MESH_API_KEY", "private-key")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Method != "GET" || r.URL.Path != "/v1/models" {
			t.Error("discovery sent credentials or triggered inference")
		}
		io.WriteString(w, `{"object":"list","data":[]}`)
	}))
	defer server.Close()
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{nil, 0, "[]"},
		{[]string{"--test", "missing"}, 1, "not listed"},
		{[]string{"--app", "llm", "--model", "missing"}, 1, "not listed"},
		{[]string{"--app", "other", "--model", "coder"}, 1, "--app"},
		{[]string{"--app", "llm"}, 1, "--model"},
		{[]string{"--model", "coder"}, 1, "--app"},
		{[]string{"--app", "aider", "--model", "coder", "--test", "coder"}, 1, "--test"},
		{[]string{"--app=", "--test", "coder"}, 1, "--app"},
		{[]string{"--help"}, 0, "--base-url"},
		{[]string{"--api-key", "private-key"}, 1, "api-key"},
	} {
		var out, diag bytes.Buffer
		args := append([]string{"connect", "--plain", "--base-url", server.URL}, tc.args...)
		code := cli.Main(t.Context(), args, nil, &out, &diag)
		got := out.String() + diag.String()
		if code != tc.code || !strings.Contains(got, tc.want) || strings.Contains(got, "private-key") {
			t.Errorf("code=%d output=%q", code, got)
		}
	}
}

func TestConnectPlainAppGuide(t *testing.T) {
	t.Setenv("MICA_MESH_API_KEY", "private-key")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "" {
			t.Error("preview sent a key or started inference")
		}
		io.WriteString(w, `{"object":"list","data":[{"id":"small","context_length":2048,"max_input_bytes":16384,"max_output_tokens":512},{"id":"coder","context_length":32768,"max_input_bytes":65536,"max_output_tokens":512}]}`)
	}))
	defer server.Close()
	for _, app := range []string{"llm", "aider", "chat", "curl"} {
		var out, diag bytes.Buffer
		code := cli.Main(t.Context(), []string{"connect", "--base-url", server.URL, "--app", app, "--model", "coder", "--plain"}, nil, &out, &diag)
		var steps []struct{ Title, Hint, Copy string }
		if code != 0 || diag.Len() != 0 || json.Unmarshal(out.Bytes(), &steps) != nil || len(steps) == 0 || strings.Contains(out.String(), "private-key") {
			t.Fatalf("%s: exit %d: %s %s", app, code, &out, &diag)
		}
		if app == "chat" {
			if !strings.Contains(out.String(), server.URL+"/v1") || !strings.Contains(out.String(), "coder") || !strings.Contains(out.String(), "32256") {
				t.Fatalf("missing selected app settings: %s", &out)
			}
			continue
		}
		first := steps[0]
		if first.Title == "" || first.Hint == "" || !strings.Contains(first.Copy, server.URL+"/v1") || !strings.Contains(first.Copy, "coder") || strings.Contains(first.Copy, "small") {
			t.Errorf("wrong guide for %s: %+v", app, steps)
		}
	}
}

func TestConnectPlainTestsOnlyTheSelectedModel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"object":"list","data":[{"id":"small","context_length":2048,"max_input_bytes":16384,"max_output_tokens":512},{"id":"coder","context_length":32768,"max_input_bytes":65536,"max_output_tokens":512}]}`)
		case "/v1/chat/completions":
			body, err := io.ReadAll(r.Body)
			if err != nil || !bytes.Contains(body, []byte(`"model":"coder"`)) {
				t.Error("wrong test model")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("X-Request-Id", "test-id")
			io.WriteString(w, `data: {"model":"coder","choices":[{"delta":{"content":"private answer"}}]}

data: {"model":"coder","choices":[{"finish_reason":"stop"}]}

data: [DONE]

`)
		default:
			t.Error("unexpected API path")
		}
	}))
	defer server.Close()
	var out, diag bytes.Buffer
	code := cli.Main(t.Context(), []string{"connect", "--base-url", server.URL, "--plain", "--test", "coder"}, nil, &out, &diag)
	if code != 0 || diag.Len() != 0 || !strings.Contains(out.String(), "model=coder streaming=ok") || !strings.Contains(out.String(), "request_id=test-id") || strings.Contains(out.String(), "private answer") {
		t.Fatalf("exit %d: %s %s", code, &out, &diag)
	}
}

func TestConnectPlainReportsFailedRequestOnlyOnStderr(t *testing.T) {
	for _, tc := range []struct {
		status     int
		body, want string
	}{
		{http.StatusTooManyRequests, "private response", "busy"},
		{http.StatusOK, `data: {"model":"coder","choices":[{"delta":{"content":"private text"}}]}` + "\n\n", "after first text"},
		{http.StatusOK, "private response", "No valid text"},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/models" {
				io.WriteString(w, `{"object":"list","data":[{"id":"coder","context_length":8192,"max_input_bytes":4096,"max_output_tokens":512}]}`)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("X-Request-Id", "failed-test")
			w.WriteHeader(tc.status)
			io.WriteString(w, tc.body)
		}))
		var out, diag bytes.Buffer
		code := cli.Main(t.Context(), []string{"connect", "--plain", "--base-url", server.URL, "--test", "coder"}, nil, &out, &diag)
		server.Close()
		if code != 1 || out.Len() != 0 || !strings.Contains(diag.String(), tc.want) ||
			!strings.Contains(diag.String(), "request_id=failed-test") || strings.Contains(diag.String(), "private") {
			t.Fatalf("exit %d: %s %s", code, &out, &diag)
		}
	}
}

func TestAppKeyCommands(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "controller")
	run := func(want int, args ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if got := cli.Main(t.Context(), args, nil, &stdout, &stderr); got != want || strings.Contains(stderr.String(), "app.editor.") {
			t.Fatalf("%s exit %d or leaked secret", args[0], got)
		}
		return stdout.String()
	}
	run(0, "owner-key", dir)
	key := run(0, "app-key", dir, "editor")
	if !strings.HasPrefix(key, "app.editor.") || run(0, "app-key", dir) != "editor\n" {
		t.Fatal("expected one named key")
	}
	if run(1, "app-key", dir, "editor") != "" {
		t.Fatal("duplicate key issued")
	}
	run(1, "app-key", dir, "../owner")
	run(1, "app-key", "--revoke", dir)
	run(0, "app-key", "--revoke", dir, "editor")
	if run(0, "app-key", dir) != "" {
		t.Fatal("revoked key still listed")
	}
}
