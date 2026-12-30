package terminal

import (
	"errors"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/AbhinavSingh95/mica-mesh/internal/connect"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
)

func (m *connectScreen) openGuide(id string) {
	guide, err := connect.Guide(id, m.base, m.models[m.selection])
	if err != nil {
		m.step, m.notice = chooseApp, err.Error()
		return
	}
	m.step, m.guide, m.page, m.scroll, m.notice = appGuide, guide, 0, 0, ""
	if id == "codex" {
		// The last step launches the saved profile. Preview only the files.
		m.step, m.guide = previewFiles, guide[:len(guide)-1]
	}
	if id == "chat" {
		m.step = chatFields
	}
}

func (m *connectScreen) previewProfile(app string) {
	m.scroll, m.notice = 0, ""
	p := connect.Profile{App: app, Base: m.base, Model: m.models[m.selection].ID}
	if app == "codex" {
		p.Context = m.models[m.selection].Context
	}
	if _, err := p.Content(); err != nil {
		m.notice = err.Error()
		return
	}
	m.profile, m.step = p, previewApp
	if p == m.apps[m.app].saved {
		m.step, m.notice = savedApp, "Already configured."
	}
}

func (m *connectScreen) canChangeProfile() bool {
	a := m.apps[m.app]
	if len(m.models) == 0 || !a.detected {
		return false
	}
	if a.id == "codex" {
		i, _ := m.codexModel()
		return i >= 0 && (a.saved.Base != m.base || a.saved.Context != m.models[i].Context)
	}
	return len(m.models) > 1 || a.saved.Base != m.base || a.saved.Model != m.models[0].ID
}

// Opening a saved app from the picker always starts a fresh session.
func (m *connectScreen) openSaved() {
	m.base, m.key, m.step, m.opening = m.profile.Base, "", enterKey, true
	m.scroll, m.notice = 0, ""
	if !strings.HasPrefix(m.base, "https://") {
		m.start("")
	}
}

func (m *connectScreen) canOpen() bool {
	return m.models != nil && m.base == m.profile.Base && m.apps[m.app].detected
}

func (m *connectScreen) checkingApp() bool {
	return m.opening || m.step == waitApp || m.step == confirmRoute || m.step == savedApp && m.canOpen()
}

// Only a foreground check carries permission to launch. Once it fails,
// refreshes can offer Open again, but cannot start an app.
func (m *connectScreen) appCheckResult(v connectResult, confirmed bool) tea.Cmd {
	open := m.pending != nil
	m.pending, m.poll, m.alternatives = nil, nil, nil
	if v.err != nil {
		m.step, m.scroll, m.models = waitApp, 0, nil
		m.notice = v.err.Error()
		return nil
	}
	if m.opening || m.step == waitApp || m.step == confirmRoute {
		m.step, m.models, m.selection, m.notice = waitApp, v.models, 0, ""
	} else {
		m.showModels(v.models)
	}
	if _, err := m.profile.ReadyCapacity(v.models); err != nil {
		if m.step == waitApp {
			m.alternatives = m.profile.ReadyAlternatives(v.models)
		}
		return nil
	}
	if !open {
		return nil
	}
	return m.handoff(confirmed)
}

// A successful preflight can hand off only the exact profile that was checked.
func (m *connectScreen) handoff(confirmed bool) tea.Cmd {
	if m.profile.App == "llm" && m.key != "" {
		saved, err := (setup.Layout{}).LLMKey(m.profile)
		if err != nil {
			const hint = "Check Apps/llm/keys.json. Use a private file (0600)."
			if m.opening {
				m.launchErr = errors.New(hint)
				return tea.Quit
			}
			m.notice = hint
			return nil
		}
		if saved != m.key {
			m.step, m.scroll, m.notice = confirmLLMKey, 0, ""
			return nil
		}
	}
	if !confirmed && m.routeWarning() != "" {
		m.step, m.scroll, m.notice = confirmRoute, 0, ""
		return nil
	}
	m.launch = &Launch{Profile: m.profile, Key: m.key}
	return tea.Quit
}

func (m *connectScreen) profileKey(key string) tea.Cmd {
	layout := setup.Layout{}
	switch m.step {
	case confirmRoute:
		if strings.EqualFold(key, "y") {
			m.start("")
		}
	case waitApp:
		switch key {
		case "m", "M":
			if len(m.alternatives) > 0 {
				// Freeze the choices during review. Open checks live capacity again.
				m.stopPoll()
				m.step, m.page, m.scroll, m.notice = changeAppModel, 0, 0, ""
			}
		case "o", "O":
			if _, err := m.profile.ReadyCapacity(m.models); err == nil {
				m.start("")
			}
		}
	case changeAppModel:
		switch key {
		case "up":
			m.page, m.scroll = max(0, m.page-1), 0
		case "down":
			m.page, m.scroll = min(len(m.alternatives)-1, m.page+1), 0
		case "s", "S":
			next := m.alternatives[m.page]
			if err := layout.UpdateAppProfile(m.profile, next); err != nil {
				m.scroll, m.notice = 0, "Could not update. Reopen the profile in Connect."
				return nil
			}
			m.profile, m.alternatives = next, nil
			if len(m.apps) > 0 {
				m.apps[m.app].saved = next
			}
			m.step, m.scroll, m.notice = waitApp, 0, "Profile updated."
			m.refresh()
		}
	case previewApp:
		switch key {
		case "g", "G":
			m.openGuide(m.profile.App)
		case "s", "S":
			m.scroll = 0
			var err error
			if old := m.apps[m.app].saved; old.App != "" {
				err = layout.UpdateAppProfile(old, m.profile)
			} else {
				err = layout.SaveAppProfile(m.profile)
			}
			if err != nil {
				m.notice = "Could not save. Check the Apps folder and reopen setup."
				return nil
			}
			m.apps[m.app].saved = m.profile
			m.step, m.notice = savedApp, ""
		}
	case savedApp:
		switch key {
		case "k", "K":
			if canManageAppKey(m.profile) {
				m.openKeys(m.profile)
			}
		case "m", "M":
			if m.canChangeProfile() {
				m.pickAppModel()
			}
		case "o", "O", "c", "C":
			current, err := layout.AppProfile(m.profile.App)
			if err != nil || current != m.profile {
				m.scroll, m.notice = 0, "Profile changed. Reopen Apps."
				return nil
			}
			if key == "c" || key == "C" {
				m.scroll, m.notice = 0, "Copy requested · Paste in your terminal."
				return tea.SetClipboard("mica-mesh open " + current.App)
			}
			if m.models == nil && m.apps[m.app].detected {
				m.openSaved()
			} else if _, err := current.ReadyCapacity(m.models); m.canOpen() && err == nil {
				m.start("")
			}
		case "d", "D":
			m.stopPoll()
			m.step, m.scroll, m.notice = disconnectApp, 0, ""
		}
	case confirmLLMKey:
		if key == "s" || key == "S" {
			if err := layout.SaveLLMKey(m.profile, m.key); err != nil {
				m.notice = "Cannot save the key. Check Apps/llm/keys.json and the profile."
				return nil
			}
			m.step = savedApp
			m.start("")
		}
	case disconnectApp:
		if key != "y" && key != "Y" {
			return nil
		}
		if err := layout.RemoveAppProfile(m.profile); err != nil {
			m.step, m.scroll, m.notice = savedApp, 0, "Could not disconnect. Check the file and reopen Apps."
			return nil
		}
		m.recheckApps()
		m.notice = "Profile removed. App data kept."
	}
	return nil
}

func profileModelLabel(p connect.Profile) string {
	name := modelName(p.Model)
	if p.Context != 0 {
		name += fmt.Sprintf(" · %dK context", p.Context/1024)
	}
	return name
}

func (m *connectScreen) profileContent() (string, string) {
	p := m.profile
	body := "\n" + m.styles.accent.Render(profileModelLabel(p)) + "\n" + p.Base
	if m.step == confirmRoute {
		hint := "Check /privacy on the Controller\nbefore sharing code."
		switch {
		case openLAN(m.base):
			hint = "Others could read your requests.\nUse HTTPS for the app."
		case m.link == connect.OpenLAN:
			hint = "Others could read your requests.\nUse Private LAN for Agents."
		}
		return m.heading("Open "+p.Title()+"?", "Privacy") + "\n" + m.styles.waiting.Render(m.routeWarning()) +
			"\n" + hint + "\n" + p.Base, "Y Open once · Esc Cancel"
	}
	if m.step == changeAppModel {
		next := m.alternatives[m.page]
		action, footer := "Change model", "S Update · Esc Back"
		oldLabel, newLabel := modelName(p.Model), modelName(next.Model)
		if p.App == "codex" {
			action = "Reduce context"
			oldLabel = fmt.Sprintf("%dK tokens", p.Context/1024)
			newLabel = fmt.Sprintf("%dK tokens", next.Context/1024)
		}
		if len(m.alternatives) > 1 {
			action += fmt.Sprintf(" · %d/%d", m.page+1, len(m.alternatives))
			footer = "↑/↓ Select · " + footer
		}
		body = m.heading(action, p.Title()) +
			"\n\nSaved  " + oldLabel +
			"\nNew    " + m.styles.selected.Bold(true).Render(newLabel) +
			"\n" + m.styles.muted.Render(p.Base)
		return body, footer
	}
	if m.step == waitApp {
		if m.models == nil {
			return m.heading("Controller unavailable", p.Title()) + body, "R Retry · Esc Cancel"
		}
		capacity, err := p.ReadyCapacity(m.models)
		if err != nil {
			checks := "Checking every " + modelRefreshInterval.String()
			footer := "R Refresh · Esc Cancel"
			if len(m.alternatives) > 0 {
				action := "M Change model"
				if p.App == "codex" {
					action = "M Reduce context"
				}
				footer = action + " · " + footer
			}
			return m.heading(checks, p.Title()) + body + "\n" + m.styles.waiting.Render(err.Error()), footer
		}
		return m.heading("Ready to open", p.Title()) + body + "\n" + m.availability(capacity), "O Open · Esc Cancel"
	}
	path := "~/Library/Application Support/Mica Mesh/Apps/" + p.App + "/"
	if p.App != "codex" {
		path += p.Filename()
	}
	if m.step == confirmLLMKey {
		body = "\n" + p.Base + "\n\nSave this key in plain text?\nApps/llm/keys.json · Private file\nReplaces the key for this URL."
		if warning := m.routeWarning(); warning != "" {
			return m.heading("LLM key", "HTTPS") + body + "\n" + m.styles.waiting.Render(warning), "S Save key · Esc Cancel"
		}
		return m.heading("LLM key", "HTTPS") + body, "S Save and open · Esc Cancel"
	}
	app := m.apps[m.app]
	switch m.step {
	case previewApp:
		title, footer := "Set up "+app.title, "S Save"
		if old := app.saved; old.App != "" {
			title, footer = "Change "+app.title, "S Update"
			body += "\n\n" + m.styles.muted.Render("Replaces "+profileModelLabel(old)+"\n"+old.Base)
		}
		body += "\n\n" + m.styles.muted.Render(path) + "\nYour app defaults stay unchanged."
		if p.App == "codex" {
			body += "\nRead-only by default. Codex controls tool access."
			if strings.HasPrefix(p.Base, "https://") {
				body += "\nOpen shares this session’s key with Codex."
			}
			return m.heading(title, "Experimental") + body, footer + " · G Preview files · Esc Back"
		}
		if p.App == "aider" {
			body += "\nPrivate folder · Ask mode · Git off"
			if strings.HasPrefix(p.Base, "https://") {
				body += "\nOpen shares this session’s key with Aider."
			}
		} else if strings.HasPrefix(p.Base, "https://") {
			body += "\nLLM needs a separate key file. Review it at launch."
		}
		return m.heading(title, "Review") + body, footer + " · G Guide · Esc Back"
	case disconnectApp:
		body += "\n\n" + m.styles.muted.Render(path) + "\nRemove this profile. Keep app history and keys."
		if canManageAppKey(p) {
			body += "\nTo forget the key first, press Esc then K."
		}
		return m.heading("Disconnect "+app.title+"?", "Confirm") + body, "Y Remove · Esc Cancel"
	default:
		footer := "C Copy command"
		if !m.roomy() {
			footer = "C Copy"
		}
		switch {
		case !app.detected:
			body += "\n\nInstall " + p.App + " and reopen Connect."
		case m.models == nil:
			footer = "O Open · " + footer
		case p.Base != m.base:
			body += "\n\nSaved for a different Controller."
		default:
			if capacity, err := p.ReadyCapacity(m.models); err != nil {
				body += "\n" + m.styles.waiting.Render(err.Error())
				footer = "R Refresh · " + footer
			} else {
				body += "\n" + m.availability(capacity) + fmt.Sprintf(" · %d tokens available", capacity.ReadyContext)
				footer = "O Open · " + footer
			}
		}
		body += "\n" + m.styles.accent.Bold(true).Render("mica-mesh open "+p.App)
		if app.detected && m.roomy() {
			if p.App == "codex" {
				body += "\nRead-only · Current folder"
			} else if p.App == "aider" {
				body += "\nAsk mode · Private folder"
			}
		}
		if m.canOpen() && m.key != "" && p.App != "llm" {
			body += "\nOpen shares this session’s key with " + app.title + "."
		}
		if m.canChangeProfile() {
			footer += " · M Change"
		}
		if canManageAppKey(p) {
			footer += " · K Key"
		}
		return m.heading(app.title, "Profile saved") + body, footer + " · D Disconnect · Esc Back"
	}
}
