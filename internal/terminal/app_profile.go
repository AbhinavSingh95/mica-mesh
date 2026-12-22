package terminal

import (
	"errors"
	"os"

	"github.com/AbhinavSingh95/mica-mesh/internal/connect"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
)

func (m *connectScreen) openGuide(id string) {
	guide, err := connect.Guide(id, m.base, m.models[m.selection])
	if err != nil {
		m.step, m.notice = appSettings, err.Error()
		return
	}
	m.step, m.guide, m.page, m.scroll, m.notice = appGuide, guide, 0, 0, ""
	if id == "chat" {
		m.step = chatFields
	}
}

func (m *connectScreen) previewProfile(app string) {
	m.scroll, m.notice = 0, ""
	p, err := (setup.Layout{}).AppProfile(app)
	if err == nil {
		m.profile, m.step = p, savedApp
		return
	}
	if len(m.models) == 0 {
		m.notice = "Profile unavailable. Reopen Saved apps."
		return
	}
	if !errors.Is(err, os.ErrNotExist) {
		m.openGuide(app)
		m.notice = "Check Mica Mesh/Apps/" + app + ". Showing the manual guide."
		return
	}
	p = connect.Profile{App: app, Base: m.base, Model: m.models[m.selection].ID}
	if _, err := p.Content(); err != nil {
		m.notice = err.Error()
		return
	}
	m.profile, m.step = p, previewApp
}

func (m *connectScreen) differentProfile(p connect.Profile) bool {
	return len(m.models) > 0 && (p.Base != m.base || p.Model != m.models[m.selection].ID)
}

func (m *connectScreen) profileKey(key string) {
	layout := setup.Layout{}
	switch m.step {
	case previewApp:
		switch key {
		case "g", "G":
			m.openGuide(m.profile.App)
		case "s", "S":
			m.scroll = 0
			if err := layout.SaveAppProfile(m.profile); err != nil {
				m.notice = "Could not save. Check the Apps folder and reopen setup."
				return
			}
			m.apps[m.app].status, m.apps[m.app].detail = "Saved", "View launch steps or disconnect."
			m.step, m.notice = savedApp, ""
		}
	case savedApp:
		switch key {
		case "enter":
			if m.differentProfile(m.profile) {
				return
			}
			current, err := layout.AppProfile(m.profile.App)
			if err != nil || current != m.profile {
				m.scroll, m.notice = 0, "Profile changed. Reopen Apps."
				return
			}
			m.guide, m.page, m.scroll, m.notice = m.profile.LaunchSteps(), 0, 0, ""
			m.step = appGuide
		case "d", "D":
			m.step, m.scroll, m.notice = disconnectApp, 0, ""
		}
	case disconnectApp:
		if key != "y" && key != "Y" {
			return
		}
		if err := layout.RemoveAppProfile(m.profile); err != nil {
			m.step, m.scroll, m.notice = savedApp, 0, "Could not disconnect. Check the file and reopen Apps."
			return
		}
		m.openApps()
		for i, app := range m.apps {
			if app.id == m.profile.App {
				m.app = i
			}
		}
		m.notice = "Profile removed. App data kept."
	}
}

func (m *connectScreen) profileContent() (string, string) {
	p := m.profile
	title := m.apps[m.app].title
	path := "~/Library/Application Support/Mica Mesh/Apps/" + p.App + "/" + p.Filename()
	body := "\n" + m.styles.accent.Render(p.Model) + "\n" + p.Base + "\n\n" + m.styles.muted.Render(path)
	switch m.step {
	case previewApp:
		body += "\n\nCreate a separate profile. Your defaults stay unchanged."
		if p.App == "aider" {
			body += "\nAsk mode · Repository map off · Git off"
		}
		return m.heading("Set up "+title, "Review") + body, "S Save · G Guide · Esc Back"
	case disconnectApp:
		body += "\n\nRemove only this file. Keep app history and keys."
		return m.heading("Disconnect "+title+"?", "Confirm") + body, "Y Remove · Esc Cancel"
	default:
		if m.differentProfile(m.profile) {
			body += "\n\nDisconnect this profile to switch the model or Controller."
			return m.heading(title, "Different profile") + body, "D Disconnect · Esc Back"
		}
		body += "\n\nUse the launch steps in another terminal."
		return m.heading(title, "Profile saved") + body, "Enter Launch steps · D Disconnect · Esc Back"
	}
}
