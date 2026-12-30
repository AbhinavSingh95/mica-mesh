package terminal

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/AbhinavSingh95/mica-mesh/internal/connect"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
	"github.com/charmbracelet/x/ansi"
)

func TestConnectKeepsKeysPrivateAndTestsOnlyOnRequest(t *testing.T) {
	m := &connectScreen{display: display{width: 80, height: 24}, jobs: make(chan connectJob, 1)}
	m.setTheme(true)
	press := func(code rune) { m.Update(tea.KeyPressMsg{Code: code}) }
	m.Update(tea.PasteMsg{Content: "https://mesh.example.org/v1/chat/completions"})
	if m.base != "https://mesh.example.org/v1" || len(m.jobs) != 0 {
		t.Fatal("pasting the full app endpoint must preview the base URL before connecting")
	}
	press(tea.KeyEnter)
	m.Update(tea.PasteMsg{Content: "private-key"})
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "API key") || strings.Contains(view, "private-key") || len(m.jobs) != 0 {
		t.Fatal(view)
	}
	press(tea.KeyEnter)
	if len(m.jobs) != 1 || (<-m.jobs).model != "" {
		t.Fatal("connecting must only list models")
	}
	a, b := connect.Model{ID: "first", Context: 2048}, connect.Model{ID: "second", Context: 8192}
	m.Update(connectResult{models: []connect.Model{a, b}})
	press('m')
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
	test := m.pending
	press(tea.KeyEscape)
	m.Update(connectResult{stop: test, test: connect.Result{Total: time.Second}})
	if len(test) != 1 || m.result.Total != 0 {
		t.Fatal("canceled test showed a late result")
	}
	press(tea.KeyEscape)
	press(tea.KeyEscape)
	press(tea.KeyEscape)
	if m.key != "" || m.step != chooseEndpoint {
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
	if !strings.Contains(view(), "Waiting for Agents") || !strings.Contains(view(), "R Recheck") {
		t.Fatal(view())
	}
	press('r')
	if len(m.jobs) != 1 {
		t.Fatal("refresh did not start")
	}
	<-m.jobs
	m.Update(connectResult{models: []connect.Model{{ID: "first"}, {ID: "second", Context: 8192}}})
	press('m')
	press(tea.KeyDown)
	if !strings.Contains(view(), "second") || !strings.Contains(view(), "8192 tokens") {
		t.Fatal(view())
	}
	press(tea.KeyEnter)
	if !strings.Contains(view(), "one short test") || !strings.Contains(view(), "A Apps") {
		t.Fatal(view())
	}
	for range 15 {
		press(tea.KeyPgDown)
	}
	if !strings.Contains(view(), "8192 tokens") || !strings.Contains(view(), "Esc Models (2)") {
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

func useAppHome(t *testing.T) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	return filepath.Join(home, "Library", "Application Support", "Mica Mesh", "Apps")
}

func TestConnectAppGuidesKeepTheSessionAndNeverStartInference(t *testing.T) {
	useAppHome(t)
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	for _, name := range []string{"llm", "aider", "curl"} {
		if err := os.WriteFile(filepath.Join(bin, name), nil, 0700); err != nil {
			t.Fatal(err)
		}
	}
	m := &connectScreen{
		display: display{width: 40, height: 12}, step: appSettings,
		base: "https://mesh.example/v1", key: "private-key",
		models: []connect.Model{{ID: "small"}, {ID: "coder", Context: 32768, InputBytes: 131072, Output: 512}}, selection: 1,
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
		back := "Esc Back"
		if m.step == appSettings {
			back = "Esc Models (2)"
		}
		if !strings.Contains(view, text) || !strings.Contains(view, back) {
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
	check("A Apps")
	press('a')
	check("LLM")
	press(tea.KeyEnter)
	check("LLM · Model")
	press(tea.KeyEnter)
	check("Set up LLM")
	press('g')
	check("Store the key")
	copyStep("llm keys set mica-")
	press(tea.KeyEnter)
	copyStep("-m coder")
	press(tea.KeyEscape)
	press(tea.KeyEscape)
	press(tea.KeyDown)
	check("Aider Ask")
	press(tea.KeyEnter)
	check("Aider Ask · Model")
	press(tea.KeyEnter)
	check("Set up Aider Ask")
	press('g')
	check("Set the key")
	copyStep("read -rs MICA_MESH_API_KEY")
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
	check("Applications")
	press('m')
	press(tea.KeyEnter)
	check("Stream verified")
	copyStep("/v1/chat/completions")

	press('a')
	press(tea.KeyDown)
	press(tea.KeyDown)
	check("Chat apps")
	press(tea.KeyEnter)
	check("Chat apps · Model")
	press(tea.KeyEnter)
	check("Base URL")
	copyStep(m.base)
	press(tea.KeyDown)
	copyStep(m.base + "/chat/completions")
	press(tea.KeyDown)
	copyStep("coder")
	press(tea.KeyDown)
	copyStep("32768")
	press(tea.KeyDown)
	check("Input tokens")
	copyStep("32256")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	check("131072-byte limit")
	check("Context tokens")
	press(tea.KeyDown)
	copyStep("512")
	press(tea.KeyEscape)
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	press(tea.KeyDown)
	check("curl")
	press(tea.KeyEnter)
	check("curl · Model")
	press(tea.KeyEnter)
	check("Try curl")
	copyStep(m.base + "/chat/completions")
	copyStep(`"model":"coder"`)
	press(tea.KeyEnter)
	check("Applications")
	press('m')
	press(tea.KeyEnter)
	check("Stream verified")
}

func TestConnectSavedControllerRequiresExplicitKeyChoice(t *testing.T) {
	const (
		base = "https://mesh.example:8443/v1"
		key  = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	)
	dir := t.TempDir()
	hostDir := filepath.Join(dir, "Controllers", "mesh.example")
	if err := os.MkdirAll(hostDir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(hostDir, "owner.key")
	if err := os.WriteFile(file, []byte(key+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	m := &connectScreen{display: display{width: 80, height: 24}, jobs: make(chan connectJob, 1),
		savedBase: base, keyFile: ownerKeyPath(dir, base)}
	m.setTheme(true)
	press := func(code rune) { m.Update(tea.KeyPressMsg{Code: code}) }
	useFile := func() { m.Update(tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl}) }
	view := func() string { return ansi.Strip(m.View().Content) }
	if !strings.Contains(view(), base) || !strings.Contains(view(), "[R]") {
		t.Fatal(view())
	}
	press('r')
	if m.key != "" || len(m.jobs) != 0 || !strings.Contains(view(), "Ctrl-K") || !strings.Contains(view(), base) {
		t.Fatal("selecting the Agent endpoint must only offer the file")
	}
	useFile()
	if m.key != key || m.base != base || len(m.jobs) != 1 || (<-m.jobs).model != "" {
		t.Fatal("file shortcut did not start discovery on the saved Controller")
	}
	m.Update(connectResult{models: []connect.Model{{ID: "coder", Context: 32768, InputBytes: 131072, Output: 512}}})
	if !strings.Contains(view(), "Applications") || strings.Contains(view(), key) {
		t.Fatal("expected the app list")
	}
	press('m')
	if m.step != appSettings || strings.Contains(view(), key) || !strings.Contains(view(), "128 KiB") {
		t.Fatal("single model should show its settings without exposing the key")
	}
	press('t')
	if len(m.jobs) != 1 || (<-m.jobs).model != "coder" {
		t.Fatal("test did not target the single listed model")
	}
	m.Update(connectResult{err: connect.ErrAccessDenied})
	if m.key != "" || !strings.Contains(view(), "Key rejected") || len(m.jobs) != 0 {
		t.Fatal("rejected key must be cleared without replay")
	}
	press(tea.KeyEscape)
	m.Update(tea.PasteMsg{Content: "https://mesh.example:9443/v1"})
	press(tea.KeyEnter)
	useFile()
	if m.key != "" || len(m.jobs) != 0 || strings.Contains(view(), "Ctrl-K") {
		t.Fatal("key offered to a different endpoint on the same host")
	}
}

func TestConnectRefreshNeverSubstitutesATestTarget(t *testing.T) {
	m := &connectScreen{display: display{width: 40, height: 12}, jobs: make(chan connectJob, 1), base: connect.LocalURL}
	m.setTheme(true)
	m.Update(connectResult{models: []connect.Model{}})
	waiting := ansi.Strip(m.View().Content)
	m.Update(refreshModels{})
	m.Update(refreshModels{})
	if ansi.Strip(m.View().Content) != waiting {
		t.Fatal("automatic discovery changed the waiting screen")
	}
	if len(m.jobs) != 1 || (<-m.jobs).model != "" {
		t.Fatal("expected one discovery request")
	}
	coder := connect.Model{ID: "coder", Context: 32768, Capacity: &connect.Capacity{Ready: 1, ReadyContext: 32768}}
	m.Update(connectResult{models: []connect.Model{coder}})
	m.Update(tea.KeyPressMsg{Code: 'm'})
	if m.step != appSettings {
		t.Fatal("a single model should open on first discovery")
	}
	m.Update(connectResult{test: connect.Result{Total: time.Second}})
	for _, models := range [][]connect.Model{{}, {}, {coder}} {
		m.Update(connectResult{models: models})
	}
	if v := ansi.Strip(m.View().Content); m.step != appSettings || !strings.Contains(v, "coder") || strings.Contains(v, "Stream verified") || len(m.jobs) != 0 {
		t.Fatalf("rejoining the same model should restore settings without a test: %s", v)
	}
	other := connect.Model{ID: "other", Context: 2048}
	for _, models := range [][]connect.Model{{}, {other}, {other}} {
		m.Update(refreshModels{})
		if len(m.jobs) != 1 || (<-m.jobs).model != "" {
			t.Fatal("refresh must only request the list")
		}
		m.Update(connectResult{models: models})
		m.Update(tea.KeyPressMsg{Code: 't'})
		if m.step != chooseModel || len(m.jobs) != 0 {
			t.Fatal("refresh switched to a different model without a choice")
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.Update(refreshModels{})
	if m.step != chooseEndpoint || len(m.jobs) != 0 {
		t.Fatal("stale timer started discovery after leaving the Controller")
	}
}

func TestConnectRecoversSelectionWithoutRepeatingTest(t *testing.T) {
	useAppHome(t)
	m := &connectScreen{display: display{width: 40, height: 12}, jobs: make(chan connectJob, 2), base: connect.LocalURL}
	m.setTheme(true)
	press := func(key rune) { m.Update(tea.KeyPressMsg{Code: key}) }
	view := func() string { return ansi.Strip(m.View().Content) }
	model := connect.Model{ID: "coder", Context: 8192, Capacity: &connect.Capacity{Ready: 1, ReadyContext: 8192}}
	m.Update(connectResult{models: []connect.Model{model}, link: connect.Loopback})
	press('m')
	press('t')
	if len(m.jobs) != 1 || (<-m.jobs).model != model.ID {
		t.Fatal("expected one explicit test")
	}
	m.Update(connectResult{stop: m.pending, err: connect.ErrUnavailable})
	if !strings.Contains(view(), "Cannot reach") {
		t.Fatal(view())
	}
	m.Update(refreshModels{})
	if len(m.jobs) != 1 || (<-m.jobs).model != "" {
		t.Fatal("test was repeated")
	}
	m.Update(connectResult{stop: m.poll, err: connect.ErrUnavailable})
	if v := view(); !strings.Contains(v, "Reconnecting") || !strings.Contains(v, "5s") || !strings.Contains(v, "Esc Cancel") || strings.Contains(v, "ready") {
		t.Fatal(v)
	}
	press('t')
	press(tea.KeyEnter)
	m.Update(tea.PasteMsg{Content: "https://other.example"})
	m.Update(refreshModels{})
	press('r')
	if len(m.jobs) != 1 || (<-m.jobs).model != "" || m.base != connect.LocalURL {
		t.Fatal("expected only one discovery on the same Controller")
	}
	m.Update(connectResult{stop: m.poll, link: connect.OpenLAN, models: []connect.Model{{ID: "other"}, model}})
	if v := view(); !strings.Contains(v, "coder") || !strings.Contains(v, "Open LAN") || strings.Contains(v, "Stream verified") {
		t.Fatal(v)
	}
	press('t')
	if len(m.jobs) != 1 || (<-m.jobs).model != model.ID {
		t.Fatal("recovery changed the selected model")
	}
}

func TestConnectKeepsFailedRequestIDDuringOutage(t *testing.T) {
	useAppHome(t)
	m := &connectScreen{display: display{width: 40, height: 12}, jobs: make(chan connectJob, 1), base: connect.LocalURL}
	m.setTheme(true)
	models := []connect.Model{{ID: "coder", Context: 8192}}
	m.Update(connectResult{models: models, link: connect.Loopback})
	m.Update(tea.KeyPressMsg{Code: 'm'})
	m.Update(tea.KeyPressMsg{Code: 't'})
	if len(m.jobs) != 1 {
		t.Fatal("expected one stream test")
	}
	const id = "0590a5cc-f1e0-4f2c-98e0-9968d131a792"
	m.Update(connectResult{stop: (<-m.jobs).stop, test: connect.Result{RequestID: id}, err: fmt.Errorf("Stream incomplete. Check the Agent.")})
	checkID := func() {
		t.Helper()
		if v := ansi.Strip(m.View().Content); !strings.Contains(v, "[I] Copy ID") || !strings.Contains(v, id) || strings.Contains(v, "Stream verified") {
			t.Fatal(v)
		}
		_, copyID := m.Update(tea.KeyPressMsg{Code: 'i'})
		if copyID == nil || fmt.Sprint(copyID()) != id || len(m.jobs) != 0 {
			t.Fatal("request ID copy failed or sent a request")
		}
	}
	checkID()
	m.Update(refreshModels{})
	if len(m.jobs) != 1 {
		t.Fatal("missing poll")
	}
	m.Update(connectResult{stop: (<-m.jobs).stop, err: connect.ErrUnavailable})
	checkID()
	m.Update(refreshModels{})
	if len(m.jobs) != 1 {
		t.Fatal("missing reconnect")
	}
	m.Update(connectResult{stop: (<-m.jobs).stop, models: models, link: connect.Loopback})
	checkID()
	m.Update(tea.KeyPressMsg{Code: 't'})
	if len(m.jobs) != 1 {
		t.Fatal("expected a fresh test")
	}
	m.Update(connectResult{stop: (<-m.jobs).stop, test: connect.Result{Total: time.Second, RequestID: "fresh"}})
	_, copyID := m.Update(tea.KeyPressMsg{Code: 'i'})
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "Stream verified") || copyID == nil || fmt.Sprint(copyID()) != "fresh" {
		t.Fatal(v)
	}
}

func TestConnectReconnectionStopsOnRejectionOrEscape(t *testing.T) {
	useAppHome(t)
	m := &connectScreen{display: display{width: 80, height: 24}, step: enterKey, base: "https://mesh.example/v1", jobs: make(chan connectJob, 2)}
	m.setTheme(true)
	retry := func() chan struct{} {
		t.Helper()
		m.Update(tea.PasteMsg{Content: "secret"})
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		if len(m.jobs) != 1 {
			t.Fatal("expected a key check")
		}
		m.Update(connectResult{stop: (<-m.jobs).stop, err: connect.ErrUnavailable})
		m.Update(refreshModels{})
		if len(m.jobs) != 1 || strings.Contains(m.View().Content, "secret") {
			t.Fatal("expected a private retry")
		}
		return (<-m.jobs).stop
	}
	stop := retry()
	m.Update(connectResult{stop: stop, err: connect.ErrAccessDenied})
	m.Update(refreshModels{})
	if m.step != enterKey || m.key != "" || len(m.jobs) != 0 {
		t.Fatal("kept retrying a rejected key")
	}
	stop = retry()
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.Update(connectResult{stop: stop, models: []connect.Model{{ID: "late"}}})
	m.Update(refreshModels{})
	if len(stop) != 1 || m.step != chooseEndpoint || m.key != "" || len(m.jobs) != 0 {
		t.Fatal("a canceled retry reopened the connection")
	}
}

func TestConnectShowsLiveCapacityAndKeepsTheSelectedModel(t *testing.T) {
	m := &connectScreen{display: display{width: 80, height: 24}, jobs: make(chan connectJob, 1), base: connect.LocalURL}
	m.setTheme(true)
	view := func() string { return ansi.Strip(m.View().Content) }
	model := connect.Model{ID: "coder", Context: 32768, Capacity: &connect.Capacity{Busy: 1}}
	m.Update(connectResult{models: []connect.Model{model}})
	m.Update(tea.KeyPressMsg{Code: 'm'})
	if v := view(); !strings.Contains(v, "1 busy") || strings.Contains(v, "ready") {
		t.Fatal(v)
	}
	refresh := func(models ...connect.Model) {
		t.Helper()
		m.Update(refreshModels{})
		if len(m.jobs) != 1 || (<-m.jobs).model != "" {
			t.Fatal("expected one discovery request")
		}
		m.Update(connectResult{models: models})
	}
	m.result = connect.Result{Total: time.Second, RequestID: "verified"}
	model.Capacity = &connect.Capacity{Busy: 1, Ready: 1, ReadyContext: 8192}
	refresh(connect.Model{ID: "another"}, model)
	for _, want := range []string{"coder", "1 ready · 1 busy", "8192 tokens available now", "32768 tokens max", "Stream verified", "Esc Models (2)"} {
		if v := view(); !strings.Contains(v, want) {
			t.Fatalf("missing %q in %s", want, v)
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	if v := view(); !strings.Contains(v, "8192 tokens") || !strings.Contains(v, "1 busy") {
		t.Fatal(v)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	model.Capacity = &connect.Capacity{}
	refresh(model)
	if v := view(); !strings.Contains(v, "Offline") || strings.Contains(v, "ready") {
		t.Fatal(v)
	}
	model.Capacity = nil
	refresh(model)
	if v := view(); !strings.Contains(v, "Listed") || strings.Contains(v, "Offline") || strings.Contains(v, "ready") {
		t.Fatal(v)
	}
	m.Update(refreshModels{})
	<-m.jobs
	m.Update(connectResult{err: fmt.Errorf("unreachable")})
	m.Update(refreshModels{})
	if v := view(); !strings.Contains(v, "unreachable") || strings.Contains(v, "coder") || len(m.jobs) != 0 {
		t.Fatal(v)
	}
}

func TestConnectLateDiscoveryCannotInterruptAnAction(t *testing.T) {
	m := &connectScreen{display: display{width: 80, height: 24}, jobs: make(chan connectJob, 1), base: connect.LocalURL}
	m.setTheme(true)
	m.Update(connectResult{models: []connect.Model{{ID: "coder"}}})
	m.Update(tea.KeyPressMsg{Code: 'm'})
	for _, key := range []rune{'t', 'a', tea.KeyEscape} {
		m.Update(refreshModels{})
		if len(m.jobs) != 1 {
			t.Fatal("expected a refresh")
		}
		poll := <-m.jobs
		m.Update(tea.KeyPressMsg{Code: key})
		if len(poll.stop) != 1 {
			t.Fatal("obsolete request was not canceled")
		}
		m.Update(connectResult{stop: poll.stop, err: fmt.Errorf("late error")})
		m.Update(refreshModels{})
		if m.notice != "" {
			t.Fatal(m.notice)
		}
		switch key {
		case 't':
			if len(m.jobs) != 1 || (<-m.jobs).model != "coder" || !strings.Contains(m.View().Content, "Testing stream") {
				t.Fatal("refresh interfered with the explicit test")
			}
			m.Update(connectResult{stop: m.pending, test: connect.Result{Total: time.Second}})
		case 'a':
			if len(m.jobs) != 1 || (<-m.jobs).model != "" || m.step != chooseApp {
				t.Fatal("refresh interrupted the app picker")
			}
			m.Update(connectResult{stop: m.poll, models: m.models})
		case tea.KeyEscape:
			if len(m.jobs) != 0 || m.step != chooseEndpoint {
				t.Fatal("refresh reopened the Controller")
			}
		}
	}
}

func TestConnectChecksCommandsOnlyWhenAppsOpens(t *testing.T) {
	useAppHome(t)
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	// Running a candidate would leave a marker. A name alone is insufficient.
	script := []byte("#!/bin/sh\n: > \"$PATH/ran\"\n")
	for _, name := range []string{"aider", "codex", "claude"} {
		if err := os.WriteFile(filepath.Join(dir, name), script, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "llm"), script, 0600); err != nil {
		t.Fatal(err)
	}
	m := &connectScreen{display: display{width: 80, height: 24}, step: appSettings, base: connect.LocalURL,
		models: []connect.Model{{ID: "coder", Context: 8192, InputBytes: 16384, Output: 512}}, jobs: make(chan connectJob, 1)}
	m.setTheme(true)
	press := func(key rune) { m.Update(tea.KeyPressMsg{Code: key}) }
	view := func() string { return ansi.Strip(m.View().Content) }
	press('a')
	for _, want := range []string{"› Aider Ask", "Detected", "Configure", "Guide only", "Chat apps", "Codex CLI", "Start Coder 7B", "Claude Code", "Unsupported", "Esc Back"} {
		if v := view(); !strings.Contains(v, want) {
			t.Fatalf("missing %q in %s", want, v)
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	press(tea.KeyEnter)
	if !strings.Contains(view(), "Set up Aider Ask") {
		t.Fatal(view())
	}
	press(tea.KeyEscape)
	for _, want := range []string{"Chat apps", "Claude Code", "LLM", "curl", "Models & API"} {
		press(tea.KeyDown)
		if !strings.Contains(view(), "› "+want) {
			t.Fatal(view())
		}
		if want == "Claude Code" {
			press(tea.KeyEnter)
			if !strings.Contains(view(), "Anthropic Messages API") {
				t.Fatal(view())
			}
		}
	}
	press(tea.KeyUp)
	press(tea.KeyEnter)
	if !strings.Contains(view(), "Try curl") {
		t.Fatal(view())
	}
	press(tea.KeyEscape)
	if _, err := os.Stat(filepath.Join(dir, "ran")); !os.IsNotExist(err) || len(m.jobs) > 0 {
		t.Fatal("detection ran an app or a request")
	}
	t.Setenv("PATH", t.TempDir())
	press('r')
	if len(m.jobs) != 1 || (<-m.jobs).model != "" {
		t.Fatal("expected model discovery only")
	}
	m.Update(connectResult{models: m.models})
	press(tea.KeyUp)
	press(tea.KeyUp)
	press(tea.KeyUp)
	if v := view(); !strings.Contains(v, "› Chat apps") || strings.Contains(v, "Detected") || strings.Contains(v, "Codex") || strings.Contains(v, "Claude Code") {
		t.Fatal(v)
	}
	if _, err := os.Stat(filepath.Join(dir, "ran")); !os.IsNotExist(err) || len(m.jobs) > 0 {
		t.Fatal("opening Apps ran a command or started a request")
	}
}

func TestConnectSaveAndDisconnectOffline(t *testing.T) {
	apps := useAppHome(t)
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "llm"), nil, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(apps, "llm", "extra-openai-models.yaml")
	m := &connectScreen{
		display: display{width: 80, height: 24}, step: appSettings, jobs: make(chan connectJob, 1),
		models: []connect.Model{{ID: "coder"}}, base: "https://mesh.example/v1", key: "private-key",
	}
	m.setTheme(true)
	press := func(keys ...rune) string {
		t.Helper()
		for _, k := range keys {
			m.Update(tea.KeyPressMsg{Code: k})
			if len(m.jobs) != 0 || strings.Contains(m.View().Content, "private-key") {
				t.Fatal("unexpected request or key exposure")
			}
		}
		return ansi.Strip(m.View().Content)
	}
	if v := press('a', tea.KeyEnter); !strings.Contains(v, m.base) || !strings.Contains(v, "coder") || !strings.Contains(v, "S Save") {
		t.Fatal(v)
	}
	press(tea.KeyEscape)
	if _, err := os.Stat(apps); !os.IsNotExist(err) {
		t.Fatal("preview wrote files")
	}
	if v := press(tea.KeyEnter, 's'); !strings.Contains(v, "Profile saved") {
		t.Fatal(v)
	}
	data, err := os.ReadFile(file)
	if err != nil || strings.Contains(string(data), "private-key") {
		t.Fatal("profile missing or contains the key")
	}
	if v := press(tea.KeyEnter); !strings.Contains(v, "mica-mesh open llm") {
		t.Fatal(v)
	}
	press(tea.KeyEscape)
	m.Update(connectResult{models: []connect.Model{{ID: "coder"}, {ID: "small"}}})
	if v := press(tea.KeyEnter, 'm', tea.KeyDown, tea.KeyEnter); !strings.Contains(v, "S Update") || !strings.Contains(v, "Replaces coder") {
		t.Fatal(v)
	}
	if v := press(tea.KeyEscape); !strings.Contains(v, "coder") || strings.Contains(v, "small") {
		t.Fatal(v)
	}
	if v := press('m', tea.KeyDown, tea.KeyEnter, 's'); !strings.Contains(v, "small") {
		t.Fatal(v)
	}
	if got, err := os.ReadFile(file); err != nil || !strings.Contains(string(got), "model_name: 'small'") {
		t.Fatal("model change missing")
	}
	press(tea.KeyEscape, tea.KeyEscape)
	t.Setenv("PATH", "")
	if v := press('p', tea.KeyEnter, 'd', tea.KeyEscape); !strings.Contains(v, "D Disconnect") {
		t.Fatal(v)
	}
	if v := press('d', 'y', tea.KeyDown, tea.KeyEnter); !strings.Contains(v, "No saved apps") {
		t.Fatal(v)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("profile not removed")
	}
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	press(tea.KeyEscape, 'p', tea.KeyEnter, 'd')
	if err := os.WriteFile(file, []byte("manual edit"), 0600); err != nil {
		t.Fatal(err)
	}
	if v := press('y'); !strings.Contains(v, "Could not disconnect") {
		t.Fatal(v)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "manual edit" {
		t.Fatal("removed a changed file")
	}
}

func TestForgetLLMKeyOffline(t *testing.T) {
	useAppHome(t)
	t.Setenv("PATH", "")
	layout := setup.Layout{}
	p := connect.Profile{App: "llm", Base: "https://chat.example/v1", Model: "coder"}
	if err := layout.SaveAppProfile(p); err != nil {
		t.Fatal(err)
	}
	if err := layout.SaveLLMKey(p, "private-key"); err != nil {
		t.Fatal(err)
	}
	m := &connectScreen{display: display{width: 40, height: 12}, jobs: make(chan connectJob, 1)}
	m.setTheme(true)
	press := func(key rune, want string) {
		t.Helper()
		m.Update(tea.KeyPressMsg{Code: key})
		v := ansi.Strip(m.View().Content)
		if !strings.Contains(v, want) || strings.Contains(v, "private-key") || len(m.jobs) != 0 {
			t.Fatalf("expected %q without a connection or key disclosure", want)
		}
	}
	press('p', "Saved apps")
	press(tea.KeyEnter, "K Key")
	press('k', "F Forget")
	press('f', "Y Forget")
	press(tea.KeyEscape, "F Forget")
	if key, err := layout.LLMKey(p); err != nil || key != "private-key" {
		t.Fatal("cancel removed a key")
	}
	press('f', p.Base)
	press('y', "Key removed")
	press(tea.KeyEscape, "D Disconnect")
	if key, err := layout.LLMKey(p); err != nil || key != "" {
		t.Fatal("key still present")
	}
	if saved, err := layout.AppProfile("llm"); err != nil || saved != p {
		t.Fatal("forget changed the app profile")
	}
}

func TestAppKeyScope(t *testing.T) {
	const base = "https://mesh.example:8443/v1"
	seen := map[string]bool{base: true}
	for _, app := range []string{"codex", "aider"} {
		for _, url := range []string{base, "https://mesh.example:8444/v1"} {
			p := connect.Profile{App: app, Base: url}
			account := appAccount(p)
			if seen[account] || account == url {
				t.Fatal("Keychain account shared across profiles")
			}
			seen[account] = true
			m := &connectScreen{display: display{width: 80, height: 24}, base: url, profile: p, key: "session-secret", models: []connect.Model{}}
			m.setTheme(true)
			if m.canRecallAppKey() {
				t.Fatal("a multi-app session offered an app key")
			}
			if !canManageAppKey(p) {
				continue // Native Keychain unavailable in this build.
			}
			m.openKeys(p)
			if v := m.View().Content; !strings.Contains(v, "S Save") || !strings.Contains(v, url) || strings.Contains(v, m.key) {
				t.Fatal("incorrect save prompt")
			}
			m.base = "https://different.example/v1"
			if v := m.View().Content; strings.Contains(v, "S Save") || !strings.Contains(v, "F Forget") {
				t.Fatal("offered to save a different Controller's key")
			}
			m.openSaved()
			if v := m.View().Content; !strings.Contains(v, "Ctrl-A") || !strings.Contains(v, "Ctrl-R") || m.key != "" {
				t.Fatal("an app launch must offer an explicit choice")
			}
		}
	}
}

func TestCodexPreviewSaveAndOfflineDisconnect(t *testing.T) {
	apps := useAppHome(t)
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if err := os.WriteFile(filepath.Join(bin, "codex"), nil, 0700); err != nil {
		t.Fatal(err)
	}
	m := &connectScreen{
		display: display{width: 80, height: 24}, step: appSettings, jobs: make(chan connectJob, 1),
		models: []connect.Model{{ID: "qwen2.5-coder-7b-instruct-q4_k_m", Context: 32768}},
		base:   "https://mesh.example/v1", key: "session-secret",
	}
	m.setTheme(true)
	press := func(want string, keys ...rune) {
		t.Helper()
		for _, k := range keys {
			m.Update(tea.KeyPressMsg{Code: k})
		}
		v := m.View().Content
		if !strings.Contains(v, want) || strings.Contains(v, "session-secret") || len(m.jobs) != 0 {
			t.Fatalf("want %q, got %s", want, v)
		}
	}
	press("Update the Controller", 'a')
	press("Update the Controller", tea.KeyUp, tea.KeyEnter)
	coder := m.models[0]
	coder.ResponseTools = true
	coder.Capacity = &connect.Capacity{Ready: 1, ReadyContext: 32768}
	m.Update(connectResult{models: []connect.Model{{ID: "small"}, coder}})
	press("› Codex CLI")
	press("32K context", tea.KeyEnter)
	press("mica.config.toml", 'g')
	press("models.json", tea.KeyEnter)
	press("S Save", tea.KeyEnter)
	if _, err := os.Stat(apps); !os.IsNotExist(err) {
		t.Fatal("preview wrote a file")
	}
	press("Profile saved", 's')
	press("C Copy command")
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'c'})
	if cmd == nil || fmt.Sprint(cmd()) != "mica-mesh open codex" {
		t.Fatal("missing launch command")
	}
	press("Copy requested")
	press("Applications", tea.KeyEscape)
	coder.Context = 8192
	coder.Capacity = &connect.Capacity{Ready: 1, ReadyContext: 8192}
	m.Update(connectResult{models: []connect.Model{coder}})
	press("Smaller context")
	press("32K context", tea.KeyEnter)
	press("S Update", 'm')
	press("8K context", 's')
	press("Saved apps", tea.KeyEscape, tea.KeyEscape, 'p')
	press("mica-mesh open codex", tea.KeyEnter)
	press("API key", 'o')
	press("Profile saved", tea.KeyEscape)
	press("No saved apps", 'd', 'y')
	for _, file := range []string{"mica.config.toml", "models.json"} {
		if _, err := os.Stat(filepath.Join(apps, "codex", file)); !os.IsNotExist(err) {
			t.Fatal(file, "still exists")
		}
	}
}

func TestOpenCodexRejectsBadKeyAndIgnoresCanceledDiscovery(t *testing.T) {
	m := &connectScreen{display: display{width: 80, height: 24}, base: "https://mesh.example/v1", step: enterKey, opening: true, jobs: make(chan connectJob, 1)}
	m.setTheme(true)
	check := func(key string) connectJob {
		t.Helper()
		m.Update(tea.PasteMsg{Content: key})
		if strings.Contains(m.View().Content, key) {
			t.Fatal("owner key visible")
		}
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		if len(m.jobs) != 1 {
			t.Fatal("expected discovery")
		}
		job := <-m.jobs
		if job.model != "" {
			t.Fatal("launch started inference")
		}
		return job
	}
	bad := check("wrong-key")
	if _, cmd := m.Update(connectResult{stop: bad.stop, err: connect.ErrAccessDenied}); cmd != nil || m.key != "" || !strings.Contains(m.View().Content, "Key rejected") {
		t.Fatal("bad key retained or retried")
	}
	job := check("second-key")
	if _, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape}); cmd == nil || m.key != "" {
		t.Fatal("escape retained key or left the prompt open")
	}
	m.Update(connectResult{stop: job.stop, models: []connect.Model{{ID: "late"}}})
	if m.launch != nil || len(m.jobs) != 0 {
		t.Fatal("late discovery could launch Codex")
	}
}

func TestAppModelDisappearsDuringSelection(t *testing.T) {
	useAppHome(t)
	t.Setenv("PATH", t.TempDir())
	m := &connectScreen{display: display{width: 40, height: 12}, base: connect.LocalURL}
	m.setTheme(true)
	m.Update(connectResult{models: []connect.Model{{ID: "first"}, {ID: "second"}}})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(connectResult{models: []connect.Model{{ID: "first"}}})
	if m.step != chooseApp || !strings.Contains(m.View().Content, "went offline") {
		t.Fatal(m.View().Content)
	}
}

func TestOpenChecksFreshCapacityAndRequiresLLMConsent(t *testing.T) {
	apps := useAppHome(t)
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if err := os.WriteFile(filepath.Join(bin, "llm"), nil, 0700); err != nil {
		t.Fatal(err)
	}
	m := &connectScreen{display: display{width: 80, height: 24}, base: "https://mesh.example/v1", key: "session-secret", jobs: make(chan connectJob, 1)}
	m.setTheme(true)
	press := func(key rune) { m.Update(tea.KeyPressMsg{Code: key}) }
	view := func() string {
		t.Helper()
		v := ansi.Strip(m.View().Content)
		if strings.Contains(v, m.key) {
			t.Fatal("key exposed")
		}
		return v
	}
	ready := []connect.Model{{ID: "coder", Context: 8192, Capacity: &connect.Capacity{Ready: 1, ReadyContext: 8192}}}
	busy := []connect.Model{{ID: "coder", Context: 8192, Capacity: &connect.Capacity{Busy: 1}}}
	m.Update(connectResult{models: ready})
	if !strings.Contains(view(), "1 ready · 0 busy") || !strings.Contains(view(), "Enter Configure") {
		t.Fatal(view())
	}
	press(tea.KeyEnter)
	press('s')
	if !strings.Contains(view(), "O Open") || len(m.jobs) != 0 {
		t.Fatal("saving should offer Open without launching")
	}
	job := func() chan struct{} {
		t.Helper()
		if len(m.jobs) != 1 {
			t.Fatal("expected one availability check")
		}
		j := <-m.jobs
		if j.model != "" {
			t.Fatal("Open initiated inference")
		}
		return j.stop
	}
	press('o')
	canceled := job()
	press(tea.KeyEscape)
	m.Update(connectResult{stop: canceled, models: ready})
	if m.launch != nil || m.step != savedApp {
		t.Fatal("late success advanced a canceled launch")
	}
	press('o')
	m.Update(connectResult{stop: job(), models: busy})
	if m.launch != nil || strings.Contains(view(), "O Open") || !strings.Contains(view(), "busy") {
		t.Fatal(view())
	}
	m.Update(refreshModels{})
	m.Update(connectResult{stop: job(), models: ready, link: connect.MutualTLS})
	press('o')
	m.Update(connectResult{stop: job(), models: ready, link: connect.MutualTLS})
	if !strings.Contains(view(), "plain text") || m.launch != nil {
		t.Fatal(view())
	}
	press(tea.KeyEscape)
	if _, err := os.Stat(filepath.Join(apps, "llm", "keys.json")); !os.IsNotExist(err) {
		t.Fatal("wrote a key without consent")
	}
	press('o')
	m.Update(connectResult{stop: job(), models: ready, link: connect.MutualTLS})
	press('s')
	m.Update(connectResult{stop: job(), models: ready, link: connect.MutualTLS})
	if m.launch == nil || m.launch.Profile.Model != "coder" || m.launch.Profile.App != "llm" {
		t.Fatal("did not launch checked profile")
	}
}

func TestOpenFirstUseSelectsRequestedApp(t *testing.T) {
	useAppHome(t)
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	for _, app := range []string{"llm", "aider"} {
		if err := os.WriteFile(filepath.Join(bin, app), nil, 0700); err != nil {
			t.Fatal(err)
		}
	}
	m := &connectScreen{display: display{width: 40, height: 12}, setupApp: "aider", base: connect.LocalURL}
	m.setTheme(true)
	if !strings.Contains(ansi.Strip(m.View().Content), "Set up Aider Ask") {
		t.Fatal(m.View().Content)
	}
	m.Update(connectResult{models: []connect.Model{{ID: "coder"}}})
	if m.step != previewApp || m.profile.App != "aider" || m.launch != nil {
		t.Fatal("open must select the requested app and wait for approval")
	}
}

func TestChooseControllerReusesOnlyVerifiedProfiles(t *testing.T) {
	root := useAppHome(t)
	layout := setup.Layout{}
	const base = "https://mesh.example:8443/v1"
	m := &connectScreen{
		display: display{width: 80, height: 24}, jobs: make(chan connectJob, 1),
		savedBase: "https://mesh.example:9443/v1", keyFile: "owner.key",
	}
	m.setTheme(true)
	for _, app := range []string{"llm", "aider"} {
		if err := layout.SaveAppProfile(connect.Profile{App: app, Base: base, Model: "coder"}); err != nil {
			t.Fatal(err)
		}
	}
	m.loadAppControllers()
	if v := ansi.Strip(m.View().Content); strings.Count(v, base) != 1 || !strings.Contains(v, "Saved · LLM, Aider Ask") {
		t.Fatal(v)
	}
	press := func(key rune) { m.Update(tea.KeyPressMsg{Code: key}) }
	press(tea.KeyDown)
	press(tea.KeyDown)
	press(tea.KeyEnter)
	if m.step != enterKey || m.base != base || m.canUseFile() || len(m.jobs) != 0 {
		t.Fatal("profile choice must confirm the exact HTTPS address without using Agent credentials")
	}
	if err := os.WriteFile(filepath.Join(root, "llm", "extra-openai-models.yaml"), []byte("unrelated data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := layout.RemoveAppProfile(connect.Profile{App: "aider", Base: base, Model: "coder"}); err != nil {
		t.Fatal(err)
	}
	press(tea.KeyEscape)
	if v := ansi.Strip(m.View().Content); strings.Contains(v, base) || strings.Contains(v, "unrelated data") || !strings.Contains(v, m.savedBase) {
		t.Fatal(v)
	}
}

func TestOpenRecoversWithoutAutomaticLaunch(t *testing.T) {
	p := connect.Profile{App: "aider", Base: "https://mesh.example/v1", Model: "coder"}
	m := &connectScreen{display: display{width: 40, height: 12}, profile: p, jobs: make(chan connectJob, 1)}
	m.setTheme(true)
	m.openSaved()
	press := func(key rune) { m.Update(tea.KeyPressMsg{Code: key}) }
	result := func(models []connect.Model, err error) {
		t.Helper()
		if len(m.jobs) != 1 {
			t.Fatal("expected one model check")
		}
		job := <-m.jobs
		if job.model != "" {
			t.Fatal("discovery sent a prompt")
		}
		m.Update(connectResult{stop: job.stop, models: models, link: connect.MutualTLS, err: err})
	}
	check := func(want string) {
		t.Helper()
		v := ansi.Strip(m.View().Content)
		if !strings.Contains(v, want) || strings.Contains(v, "secret-key") || m.launch != nil || m.launchErr != nil || len(m.jobs) != 0 {
			t.Fatalf("wanted %q while waiting, got %s", want, v)
		}
	}
	m.Update(tea.PasteMsg{Content: "secret-key"})
	press(tea.KeyEnter)
	result([]connect.Model{}, nil)
	check("offline")
	press('o')
	check(p.Model)
	ready := connect.Model{ID: p.Model, Context: 8192, Capacity: &connect.Capacity{Ready: 1, ReadyContext: 8192}}
	other := ready
	other.ID = "other"
	busy := ready
	busy.Capacity = &connect.Capacity{Busy: 1}
	m.Update(refreshModels{})
	result([]connect.Model{other, busy}, nil)
	check("busy")
	m.Update(refreshModels{})
	result(nil, connect.ErrUnavailable)
	check("R Retry now")
	m.Update(refreshModels{})
	result([]connect.Model{ready}, nil)
	check("O Open")
	press('o')
	result(nil, context.DeadlineExceeded)
	check("Reconnecting")
	press('r')
	result([]connect.Model{ready}, nil)
	check("O Open")
	press('o')
	result([]connect.Model{busy}, nil)
	check("busy")
	m.Update(refreshModels{})
	result([]connect.Model{ready}, nil)
	check("O Open")
	press('o')
	result([]connect.Model{ready}, nil)
	if m.launch == nil || m.launch.Profile != p || m.launch.Key != "secret-key" {
		t.Fatal("explicit Open lost the original profile or key")
	}
}

func TestOpenOffersReadyModelsWithoutChangingAppOrController(t *testing.T) {
	useAppHome(t)
	p := connect.Profile{App: "aider", Base: connect.LocalURL, Model: "unavailable"}
	layout := setup.Layout{}
	if err := layout.SaveAppProfile(p); err != nil {
		t.Fatal(err)
	}
	m := &connectScreen{display: display{width: 40, height: 12}, profile: p, jobs: make(chan connectJob, 1)}
	m.setTheme(true)
	m.openSaved()
	press := func(key rune) string {
		m.Update(tea.KeyPressMsg{Code: key})
		return ansi.Strip(m.View().Content)
	}
	reply := func(models ...connect.Model) {
		t.Helper()
		if len(m.jobs) != 1 {
			t.Fatal("expected one check")
		}
		job := <-m.jobs
		if job.model != "" {
			t.Fatal("model change sent a prompt")
		}
		m.Update(connectResult{stop: job.stop, models: models, link: connect.Loopback})
	}
	ready := &connect.Capacity{Ready: 1, ReadyContext: 2048}
	a, b := connect.Model{ID: "first", Capacity: ready}, connect.Model{ID: "second", Capacity: ready}
	reply(connect.Model{ID: "busy", Capacity: &connect.Capacity{Busy: 1}}, a, connect.Model{ID: "unlisted"},
		connect.Model{ID: "unsafe/id", Capacity: ready}, b)
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "M Change model") || !strings.Contains(v, "Model offline") {
		t.Fatal(v)
	}
	if v := press('m'); !strings.Contains(v, "1/2") || !strings.Contains(v, "first") || !strings.Contains(v, "S Update") {
		t.Fatal(v)
	}
	m.Update(refreshModels{})
	if len(m.jobs) != 0 {
		t.Fatal("live changes could move the selection during review")
	}
	press(tea.KeyEscape)
	if saved, err := layout.AppProfile(p.App); err != nil || saved != p {
		t.Fatal("cancel changed profile")
	}
	reply(a, b)
	press('m')
	if v := press(tea.KeyDown); !strings.Contains(v, "second") || !strings.Contains(v, "unavailable") {
		t.Fatal(v)
	}
	press('s')
	p.Model = b.ID
	if saved, err := layout.AppProfile(p.App); err != nil || saved != p {
		t.Fatal("wrong profile after update", err)
	}
	reply(a)
	press('o')
	if m.launch != nil || len(m.jobs) != 0 {
		t.Fatal("opened despite loss of capacity")
	}
	m.Update(refreshModels{})
	reply(b)
	if m.launch != nil {
		t.Fatal("refresh launched the app")
	}
	press('o')
	reply(b)
	if m.launch == nil || m.launch.Profile != p {
		t.Fatal("Open did not use the reviewed model")
	}
}

func TestOpenCodexReviewsSmallerWindowAndProtectsConcurrentChange(t *testing.T) {
	useAppHome(t)
	layout := setup.Layout{}
	p := connect.Profile{App: "codex", Base: connect.LocalURL, Model: "qwen2.5-coder-7b-instruct-q4_k_m", Context: 32768}
	if err := layout.SaveAppProfile(p); err != nil {
		t.Fatal(err)
	}
	m := &connectScreen{display: display{width: 40, height: 12}, profile: p, jobs: make(chan connectJob, 1)}
	m.setTheme(true)
	m.openSaved()
	for _, tc := range []struct {
		id    string
		tools bool
		size  int
		want  bool
	}{{"other", true, 8192, false}, {p.Model, false, 8192, false}, {p.Model, true, 9000, false}, {p.Model, true, 8192, true}} {
		m.Update(refreshModels{})
		if len(m.jobs) != 1 {
			t.Fatal("expected one model check")
		}
		model := connect.Model{ID: tc.id, ResponseTools: tc.tools, Context: 32768, Capacity: &connect.Capacity{Ready: 1, Busy: 1, ReadyContext: tc.size}}
		m.Update(connectResult{stop: (<-m.jobs).stop, models: []connect.Model{model}})
		if v := ansi.Strip(m.View().Content); strings.Contains(v, "M Reduce context") != tc.want || m.launch != nil {
			t.Fatal(v)
		}
	}
	m.Update(tea.KeyPressMsg{Code: 'm'})
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "32K tokens") || !strings.Contains(v, "8K tokens") || !strings.Contains(v, "S Update") {
		t.Fatal(v)
	}
	other := p
	other.Context = 16384
	if err := layout.UpdateAppProfile(p, other); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.KeyPressMsg{Code: 's'})
	if saved, err := layout.AppProfile(p.App); err != nil || saved != other || !strings.Contains(ansi.Strip(m.View().Content), "Could not update") {
		t.Fatal("overwrote a concurrent edit or failed to explain it")
	}
}

func TestControllerChoicesFitAndConfirmLAN(t *testing.T) {
	useAppHome(t)
	m := &connectScreen{savedBase: "https://remote.example/v1", jobs: make(chan connectJob, 1)}
	m.setTheme(true)
	const lan = "http://192.168.1.12:8081/v1"
	for _, p := range []connect.Profile{
		{App: "codex", Base: "https://coder.example/v1", Model: "qwen2.5-coder-7b-instruct-q4_k_m", Context: 8192},
		{App: "llm", Base: "https://chat.example/v1", Model: "small"},
		{App: "aider", Base: lan, Model: "coder"},
	} {
		if err := (setup.Layout{}).SaveAppProfile(p); err != nil {
			t.Fatal(err)
		}
	}
	m.loadAppControllers()
	for _, size := range []tea.WindowSizeMsg{{Width: 80, Height: 24}, {Width: 40, Height: 12}} {
		m.Update(size)
		for range 6 {
			m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		}
		if v := ansi.Strip(m.View().Content); !strings.Contains(v, "› Enter a URL") || !strings.Contains(v, "Saved · Aider Ask") {
			t.Fatal(v)
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.step != enterBase || m.base != lan || len(m.jobs) != 0 {
		t.Fatal("review the LAN address before connecting")
	}
}

func TestConnectPrivacySeparatesAppAndAgentLinks(t *testing.T) {
	for _, tc := range []struct {
		base                string
		link                connect.AgentLink
		app, agent, warning string
	}{
		{connect.LocalURL, connect.Loopback, "Local API", "On the Controller device", ""},
		{connect.LocalURL, connect.OpenLAN, "Local API", "Open LAN", "Unencrypted Agent link"},
		{connect.LocalURL, connect.MutualTLS, "Local API", "mutual TLS", ""},
		{"http://192.168.1.2:8081/v1", connect.MutualTLS, "Unencrypted LAN", "mutual TLS", "Unencrypted LAN"},
		{"https://mesh.test/v1", connect.MutualTLS, "HTTPS", "mutual TLS", ""},
		{"https://mesh.test/v1", "", "HTTPS", "Unknown", "Agent link unknown"},
	} {
		m := &connectScreen{display: display{width: 80, height: 24}, base: tc.base, key: "private-key"}
		m.setTheme(true)
		m.Update(connectResult{models: []connect.Model{}, link: tc.link})
		view := ansi.Strip(m.View().Content)
		if !strings.Contains(view, "P Privacy") || !strings.Contains(view, tc.warning) {
			t.Fatal(view)
		}
		m.Update(tea.KeyPressMsg{Code: 'p'})
		view = ansi.Strip(m.View().Content)
		if !strings.Contains(view, tc.app) || !strings.Contains(view, tc.agent) || !strings.Contains(view, "serving Agent") || strings.Contains(view, m.key) {
			t.Fatal(view)
		}
		m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		if m.step != chooseApp {
			t.Fatal("did not return to Apps")
		}
	}
}

func TestOpenApprovalAppliesOnlyToTheCheckedRoute(t *testing.T) {
	p := connect.Profile{App: "aider", Base: connect.LocalURL, Model: "coder"}
	m := &connectScreen{display: display{width: 40, height: 12}, profile: p, jobs: make(chan connectJob, 1)}
	m.setTheme(true)
	m.openSaved()
	press := func(key rune) { m.Update(tea.KeyPressMsg{Code: key}) }
	reply := func(link connect.AgentLink) {
		t.Helper()
		if len(m.jobs) != 1 {
			t.Fatal("expected a fresh check")
		}
		job := <-m.jobs
		if job.model != "" {
			t.Fatal("opening an app sent a prompt")
		}
		models := []connect.Model{{ID: p.Model, Capacity: &connect.Capacity{Ready: 1, ReadyContext: 8192}}}
		m.Update(connectResult{stop: job.stop, models: models, link: link})
	}
	for _, tc := range []struct {
		link connect.AgentLink
		want string
	}{{"", "Agent link unknown"}, {connect.OpenLAN, "Unencrypted Agent link"}} {
		reply(tc.link)
		view := ansi.Strip(m.View().Content)
		if !strings.Contains(view, tc.want) || !strings.Contains(view, "Y Open once") || m.launch != nil {
			t.Fatal(view)
		}
		m.Update(refreshModels{})
		press(tea.KeyEnter)
		if len(m.jobs) != 0 {
			t.Fatal("approval must be explicit")
		}
		press('y')
	}
	if len(m.jobs) != 1 {
		t.Fatal("approval did not request a check")
	}
	m.Update(connectResult{stop: (<-m.jobs).stop, err: connect.ErrUnavailable})
	m.Update(refreshModels{})
	reply(connect.OpenLAN)
	press('o')
	reply(connect.OpenLAN)
	if m.launch != nil || !strings.Contains(ansi.Strip(m.View().Content), "Y Open once") {
		t.Fatal("approval survived a connection loss")
	}
	press('y')
	press(tea.KeyEscape)
	reply(connect.OpenLAN)
	if m.launch != nil {
		t.Fatal("late reply launched an app after cancel")
	}
}
