package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// Exercise both terminal processes with a stand-in executable. It can only
// succeed after Mica has restored the PTY and selected the isolated profile.
func TestOpenCodexFromSavedProfile(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const script = `#!/bin/sh
set -eu
test "$*" = "--profile mica --no-daemon --strict-config --sandbox read-only"
test "$CODEX_HOME" = "$HOME/Library/Application Support/Mica Mesh/Apps/codex"
test -f "$CODEX_HOME/mica.config.toml"
test -f "$CODEX_HOME/models.json"
test -z "${MICA_MESH_API_KEY-}"
printf 'Codex fixture ready\n'
read -r line
`
	if err := os.WriteFile(filepath.Join(home, "codex"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected request during setup or launch")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, `{"object":"list","data":[{"id":"qwen2.5-coder-7b-instruct-q4_k_m","context_length":32768,"max_output_tokens":512,"max_input_bytes":131072,"responses_tools":true,"capacity":{"ready":1,"ready_context_length":32768}}]}`)
	}))
	defer server.Close()
	binary := stockCLI(t)
	env := terminalEnvironment("HOME="+home, "PATH="+home, "CODEX_HOME=other", "MICA_MESH_API_KEY=unrelated")
	c := startTerminal(t, binary, []string{"connect", "--base-url", server.URL}, env)
	c.await("Controller URL")
	c.send("\r")
	c.await("› Codex CLI")
	c.send("\r")
	c.await("S Save")
	c.send("s")
	c.await("mica-mesh open codex")
	c.finish(nil, "\x03")
	app := startTerminal(t, binary, []string{"open", "codex"}, env)
	app.await("Codex fixture ready")
	app.finish(nil, "\r")
}
