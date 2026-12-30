package terminal

import (
	"strings"

	"github.com/AbhinavSingh95/mica-mesh/internal/connect"
	"github.com/AbhinavSingh95/mica-mesh/internal/keychain"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
)

func (m *connectScreen) canRecall() bool {
	return keychain.Supported && m.key == "" && strings.HasPrefix(m.base, "https://")
}

func (m *connectScreen) canManageKey() bool {
	return keychain.Supported && m.key != "" && m.models != nil && strings.HasPrefix(m.base, "https://")
}

// Validated base URLs never contain fragments. Keep existing Controller
// accounts unchanged and separate each app by exact URL, port and app ID.
func appAccount(p connect.Profile) string {
	if p.App == "" {
		return p.Base
	}
	return p.Base + "#" + p.App
}

func canManageAppKey(p connect.Profile) bool {
	return strings.HasPrefix(p.Base, "https://") && (p.App == "llm" || keychain.Supported)
}

// Only a single-app launch can recall a key saved for that app.
func (m *connectScreen) canRecallAppKey() bool {
	return m.opening && m.profile.Base == m.base && (m.profile.App == "codex" || m.profile.App == "aider")
}

func (m *connectScreen) openKeys(p connect.Profile) {
	m.stopPoll()
	m.keyTarget = p
	m.step, m.notice, m.scroll = manageKey, "", 0
}

func (m *connectScreen) canSaveKey() bool {
	return m.canManageKey() && m.keyTarget.Base == m.base && m.keyTarget.App != "llm"
}

func (m *connectScreen) manageKeyAction(key string) {
	p := m.keyTarget
	var err error
	switch {
	case m.step == manageKey && strings.EqualFold(key, "s") && m.canSaveKey():
		err = keychain.Save(appAccount(p), m.key)
		m.notice = "Key saved."
	case m.step == manageKey && strings.EqualFold(key, "f"):
		m.step, m.notice, m.scroll = forgetKey, "", 0
		return
	case m.step == forgetKey && strings.EqualFold(key, "y"):
		if p.App == "llm" {
			err = (setup.Layout{}).ForgetLLMKey(p)
		} else {
			err = keychain.Forget(appAccount(p))
		}
		m.notice = "Key removed from this store."
	default:
		return
	}
	m.step, m.scroll = manageKey, 0
	if err != nil {
		m.notice = err.Error()
		if p.App == "llm" {
			m.notice = "Check the profile and Apps/llm/keys.json."
		}
	}
}

func (m *connectScreen) keysView() (string, string) {
	p := m.keyTarget
	title, store := "Controller key", "Keychain"
	if p.App != "" {
		title = p.Title() + " key"
	}
	if p.App == "llm" {
		store = "Apps/llm/keys.json"
	}
	if m.step == forgetKey {
		body := m.heading("Forget "+title+"?", store) + "\n" + p.Base
		return body + "\n\nRemove only this local copy. This does not revoke access on the Controller.", "Y Forget · Esc Cancel"
	}
	body := m.heading(title, store) + "\n" + p.Base + "\n\n"
	footer := "F Forget · Esc Back"
	switch p.App {
	case "":
		body += "Press Ctrl-R at the key prompt to use it."
	case "llm":
		body += "LLM saves a plain text key at launch with your approval. Press Ctrl-L to reuse it."
	default:
		body += "Use Ctrl-A when you run\nmica-mesh open " + p.App
	}
	if m.canSaveKey() {
		body += "\n\nSave this session’s key here?"
		footer = "S Save · " + footer
	}
	return body, footer
}
