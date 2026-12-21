package terminal

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/AbhinavSingh95/mica-mesh/internal/connect"
	"github.com/charmbracelet/x/ansi"
)

func TestConnectKeepsKeysPrivateAndTestsOnlyOnRequest(t *testing.T) {
	m := &connectScreen{display: display{width: 80, height: 24}, jobs: make(chan connectJob, 1)}
	m.setTheme(true)
	press := func(code rune) { m.Update(tea.KeyPressMsg{Code: code}) }
	m.Update(tea.PasteMsg{Content: "https://mesh.example.org/v1"})
	press(tea.KeyEnter)
	m.Update(tea.PasteMsg{Content: "private-key"})
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "Owner API key") || strings.Contains(view, "private-key") || len(m.jobs) != 0 {
		t.Fatal(view)
	}
	press(tea.KeyEnter)
	if len(m.jobs) != 1 || (<-m.jobs).model != "" {
		t.Fatal("connecting must only list models")
	}
	a, b := connect.Model{ID: "first", Context: 2048}, connect.Model{ID: "second", Context: 8192}
	m.Update(connectResult{models: []connect.Model{a, b}})
	press(tea.KeyDown)
	press('r')
	if len(m.jobs) != 1 || (<-m.jobs).model != "" {
		t.Fatal("refresh sent inference")
	}
	m.Update(connectResult{models: []connect.Model{b, a}})
	press(tea.KeyEnter)
	for key, want := range map[rune]string{'m': "second", 'b': m.base, 'c': m.base + "/chat/completions"} {
		_, cmd := m.Update(tea.KeyPressMsg{Code: key, Text: string(key)})
		if cmd == nil || fmt.Sprint(cmd()) != want {
			t.Errorf("copy %c did not target %s", key, want)
		}
	}
	if len(m.jobs) != 0 {
		t.Fatal("copying settings ran inference")
	}
	press('t')
	press('t')
	if len(m.jobs) != 1 || (<-m.jobs).model != "second" {
		t.Fatal("test changed model or ran twice")
	}
	press(tea.KeyEscape)
	if len(m.pending) != 1 {
		t.Fatal("test was not canceled")
	}
	m.Update(connectResult{})
	press(tea.KeyEscape)
	press(tea.KeyEscape)
	if m.key != "" || m.step != enterBase {
		t.Fatal("key retained across endpoints")
	}
}

func TestCompactConnectRefreshAndSettings(t *testing.T) {
	m := &connectScreen{display: display{width: 40, height: 12}, jobs: make(chan connectJob, 1)}
	m.setTheme(true)
	press := func(code rune) { m.Update(tea.KeyPressMsg{Code: code}) }
	view := func() string { return ansi.Strip(m.View().Content) }
	m.Update(tea.PasteMsg{Content: "https://mesh.example.org#secret"})
	if m.base != "" || strings.Contains(view(), "secret") {
		t.Fatal("invitation exposed in URL field")
	}
	m.Update(tea.PasteMsg{Content: "some-private-token"})
	if strings.Contains(view(), "some-private-token") {
		t.Fatal("a pasted key appeared in the URL field")
	}
	press(tea.KeyEnter)
	if len(m.jobs) != 1 || (<-m.jobs).model != "" || m.base != connect.LocalURL {
		t.Fatal("default did not select the local URL")
	}
	m.Update(connectResult{models: []connect.Model{}})
	if !strings.Contains(view(), "No models listed") || !strings.Contains(view(), "R Refresh") {
		t.Fatal(view())
	}
	press('r')
	if len(m.jobs) != 1 {
		t.Fatal("refresh did not start")
	}
	<-m.jobs
	m.Update(connectResult{models: []connect.Model{{ID: "first"}, {ID: "second", Context: 8192}}})
	press(tea.KeyDown)
	if !strings.Contains(view(), "second") || !strings.Contains(view(), "8192 tokens") {
		t.Fatal(view())
	}
	press(tea.KeyEnter)
	for range 15 {
		press(tea.KeyPgDown)
	}
	if !strings.Contains(view(), "one short test") || !strings.Contains(view(), "Esc Back") {
		t.Fatal(view())
	}
	press('m')
	if !strings.Contains(view(), "Copy requested") {
		t.Fatal(view())
	}
	press(tea.KeyEscape)
	press('r')
	if len(m.jobs) != 1 {
		t.Fatal("refresh did not start")
	}
	<-m.jobs
	m.Update(connectResult{err: fmt.Errorf("offline")})
	press(tea.KeyEnter)
	if v := view(); strings.Contains(v, "Connected") || strings.Contains(v, "second") || !strings.Contains(v, "offline") || m.step != chooseModel {
		t.Fatal(v)
	}
}

func TestConnectAppGuidesKeepTheSessionAndNeverStartInference(t *testing.T) {
	m := &connectScreen{
		display: display{width: 40, height: 12}, step: appSettings,
		base: "https://mesh.example/v1", key: "private-key",
		models: []connect.Model{{ID: "small"}, {ID: "coder"}}, selection: 1,
		result: connect.Result{Total: time.Second}, jobs: make(chan connectJob, 1),
	}
	m.setTheme(true)
	press := func(code rune) tea.Cmd {
		_, cmd := m.Update(tea.KeyPressMsg{Code: code})
		if len(m.jobs) != 0 || strings.Contains(m.View().Content, m.key) {
			t.Fatal("guide started a request or showed the session key")
		}
		return cmd
	}
	check := func(text string) {
		t.Helper()
		view := ansi.Strip(m.View().Content)
		if !strings.Contains(view, text) || !strings.Contains(view, "Esc Back") {
			t.Fatalf("missing %q or controls:\n%s", text, view)
		}
	}
	copyStep := func(want string) {
		t.Helper()
		cmd := press('c')
		if cmd == nil {
			t.Fatal("missing copy command")
		}
		got := fmt.Sprint(cmd())
		if !strings.Contains(got, want) || strings.Contains(got, m.key) || strings.Contains(got, "small") {
			t.Fatalf("unexpected clipboard: %q", got)
		}
	}
	check("App guides")
	press('a')
	check("LLM")
	press(tea.KeyEnter)
	check("Store the key")
	copyStep("llm keys set mica-")
	press(tea.KeyEnter)
	copyStep("-m coder")
	press(tea.KeyEscape)
	press(tea.KeyEscape)
	press(tea.KeyDown)
	check("Aider Ask")
	press(tea.KeyEnter)
	check("Start Aider Ask")
	for range 8 {
		press(tea.KeyPgDown)
	}
	check("--no-git")
	copyStep("--model openai/coder")
	press(tea.KeyEnter)
	check("Optional profile")
	copyStep("AIDER_MODEL='openai/coder'")
	press(tea.KeyEnter)
	copyStep("--env-file ./mica-aider.env")
	press(tea.KeyEnter)
	check("Stream verified")
	copyStep("/v1/chat/completions")
}
