package terminal

import (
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

func (m *connectScreen) profileKey(key string) tea.Cmd {
	layout := setup.Layout{}
	switch m.step {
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
		case "m", "M":
			if m.canChangeProfile() {
				m.pickAppModel()
			}
		case "enter", "c", "C":
			copyCommand := key != "enter"
			if copyCommand != (m.profile.App == "codex") {
				return nil
			}
			current, err := layout.AppProfile(m.profile.App)
			if err != nil || current != m.profile {
				m.scroll, m.notice = 0, "Profile changed. Reopen Apps."
				return nil
			}
			steps := current.LaunchSteps()
			if copyCommand {
				m.scroll, m.notice = 0, "Copy requested · Paste in your project terminal."
				return tea.SetClipboard(steps[0].Copy)
			}
			m.guide, m.page, m.scroll, m.notice = steps, 0, 0, ""
			m.step = appGuide
		case "d", "D":
			m.step, m.scroll, m.notice = disconnectApp, 0, ""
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
	p, app := m.profile, m.apps[m.app]
	body := "\n" + m.styles.accent.Render(profileModelLabel(p)) + "\n" + p.Base
	path := "~/Library/Application Support/Mica Mesh/Apps/" + p.App + "/"
	if p.App != "codex" {
		path += p.Filename()
	}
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
				body += "\nEnter the owner key at launch."
			}
			return m.heading(title, "Experimental") + body, footer + " · G Preview files · Esc Back"
		}
		if p.App == "aider" {
			body += "\nAsk mode · Repository map off · Git off"
		}
		return m.heading(title, "Review") + body, footer + " · G Guide · Esc Back"
	case disconnectApp:
		body += "\n\n" + m.styles.muted.Render(path) + "\nRemove this profile. Keep app history and keys."
		return m.heading("Disconnect "+app.title+"?", "Confirm") + body, "Y Remove · Esc Cancel"
	default:
		if m.models != nil {
			switch {
			case p.Base != m.base:
				body += "\n\nSaved for a different Controller."
			case p.App == "codex":
				if err := p.CheckCodex(m.models); err != nil {
					body += "\n\n" + m.styles.waiting.Render(err.Error())
				}
			}
		}
		footer := "Enter Launch steps"
		if p.App == "codex" {
			body += "\n\nRun in your project\n" + m.styles.accent.Bold(true).Render(p.LaunchSteps()[0].Copy)
			footer = "C Copy command"
		} else {
			body += "\n\nUse the launch steps in another terminal."
		}
		if m.canChangeProfile() {
			footer += " · M Change"
		}
		return m.heading(app.title, "Profile saved") + body, footer + " · D Disconnect · Esc Back"
	}
}
