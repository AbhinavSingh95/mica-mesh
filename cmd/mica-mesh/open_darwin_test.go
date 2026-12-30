package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// Exercise both terminal processes with a stand-in executable. It can only
// succeed after Mica has restored the PTY and selected the isolated profile.
func TestOpenFromSavedProfile(t *testing.T) {
	var offline, openLAN atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected request during setup or launch")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if openLAN.Load() {
			w.Header().Set("Mica-Agent-Link", "open-lan")
		} else {
			w.Header().Set("Mica-Agent-Link", "loopback")
		}
		if offline.Load() {
			fmt.Fprint(w, `{"object":"list","data":[]}`)
			return
		}
		fmt.Fprint(w, `{"object":"list","data":[{"id":"qwen2.5-coder-7b-instruct-q4_k_m","context_length":32768,"max_output_tokens":512,"max_input_bytes":131072,"responses_tools":true,"capacity":{"ready":1,"ready_context_length":32768}}]}`)
	}))
	defer server.Close()
	binary := stockCLI(t)
	for _, tc := range []struct{ app, title, checks string }{
		{"codex", "Codex CLI", `
test "$*" = "--profile mica --no-daemon --strict-config --sandbox read-only"
test "$CODEX_HOME" = "$HOME/Library/Application Support/Mica Mesh/Apps/codex"
test -f "$CODEX_HOME/mica.config.toml"
test -f "$CODEX_HOME/models.json"`},
		{"llm", "LLM", `
test "$LLM_USER_PATH" = "$HOME/Library/Application Support/Mica Mesh/Apps/llm"
test -f "$LLM_USER_PATH/extra-openai-models.yaml"
test "$1" = chat
test "$2" = -m
case "$3" in mica-*-qwen2.5-coder-7b-instruct-q4_k_m) ;; *) exit 1 ;; esac`},
		{"aider", "Aider Ask", `
test "$PWD" = "$HOME"
test "$AIDER_OPENAI_API_KEY" = local
test "$1" = --openai-api-base
test "$2" = "$EXPECTED_BASE"
test "$4" = "$PWD/mica-aider.env"
test -f "$4"
case "$*" in *"--chat-mode ask --map-tokens 0 --no-git"*) ;; *) exit 1 ;; esac`},
	} {
		t.Run(tc.app, func(t *testing.T) {
			home, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			script := `#!/bin/sh
set -eu
test -z "${MICA_MESH_API_KEY-}"
test -z "${OPENAI_API_KEY-}"
` + tc.checks + `
printf 'Client ready\n'
read -r line
`
			if err := os.WriteFile(filepath.Join(home, tc.app), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			env := terminalEnvironment("HOME="+home, "PATH="+home, "EXPECTED_BASE="+server.URL+"/v1",
				"CODEX_HOME=other", "MICA_MESH_API_KEY=unrelated", "OPENAI_API_KEY=unrelated",
				"AIDER_OPENAI_API_KEY=unrelated", "LLM_USER_PATH=other")
			c := startTerminal(t, binary, []string{"connect", "--base-url", server.URL}, env)
			c.await("Controller URL")
			c.send("\r")
			c.await("› " + tc.title)
			c.send("\r")
			c.await("S Save")
			c.send("s")
			c.await("mica-mesh open " + tc.app)
			c.send("o")
			c.await("Client ready")
			c.finish(nil, "\r")
			offline.Store(tc.app == "aider")
			openLAN.Store(tc.app == "aider")
			app := startTerminal(t, binary, []string{"open", tc.app}, env)
			if offline.Load() {
				app.resize(40, 12)
				app.await("Model offline")
				offline.Store(false)
				app.send("r")
				app.await("O Open")
				app.send("o")
				app.await("Unencrypted Agent link")
				app.await("Y Open once")
				app.send("y")
			}
			app.await("Client ready")
			app.finish(nil, "\r")
		})
	}
}
