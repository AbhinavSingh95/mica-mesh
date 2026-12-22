package terminal

import (
	"errors"
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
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
		if app == "codex" {
			m.notice = "Check mica.config.toml and models.json in Mica Mesh/Apps/codex."
			return
		}
		m.openGuide(app)
		m.notice = "Check Mica Mesh/Apps/" + app + ". Showing the manual guide."
		return
	}
	p = connect.Profile{App: app, Base: m.base, Model: m.models[m.selection].ID}
	if app == "codex" {
		p.Context = m.models[m.selection].Context
	}
	if _, err := p.Content(); err != nil {
		m.notice = err.Error()
		return
	}
	m.profile, m.step = p, previewApp
}

func (m *connectScreen) differentProfile(p connect.Profile) bool {
	if len(m.models) == 0 {
		return false
	}
	selected := m.models[m.selection]
	return p.Base != m.base || p.Model != selected.ID || (p.App == "codex" && p.Context != selected.Context)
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
			if err := layout.SaveAppProfile(m.profile); err != nil {
				m.notice = "Could not save. Check the Apps folder and reopen setup."
				return nil
			}
			m.apps[m.app].status, m.apps[m.app].detail = "Saved", "View launch steps or disconnect."
			m.step, m.notice = savedApp, ""
		}
	case savedApp:
		switch key {
		case "enter", "c", "C":
			copyCommand := key != "enter"
			if (copyCommand && m.profile.App != "codex") || m.differentProfile(m.profile) {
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
		m.openApps()
		for i, app := range m.apps {
			if app.id == m.profile.App {
				m.app = i
			}
		}
		m.notice = "Profile removed. App data kept."
	}
	return nil
}

func (m *connectScreen) profileContent() (string, string) {
	p := m.profile
	title := m.apps[m.app].title
	path := "~/Library/Application Support/Mica Mesh/Apps/" + p.App + "/" + p.Filename()
	model := p.Model
	if p.App == "codex" {
		path = "~/Library/Application Support/Mica Mesh/Apps/codex/\n" + p.Filename() + " · " + connect.CodexCatalog
		model = fmt.Sprintf("%s · %dK context", modelName(p.Model), p.Context/1024)
	}
	selection := "\n" + m.styles.accent.Render(model) + "\n" + p.Base
	body := selection + "\n\n" + m.styles.muted.Render(path)
	switch m.step {
	case previewApp:
		if p.App == "codex" {
			body += "\n\nRead-only by default. Your usual Codex settings stay unchanged."
			if strings.HasPrefix(p.Base, "https://") {
				body += "\nEnter the owner key when you launch Codex."
			}
			return m.heading("Set up Codex CLI", "Experimental") + body, "S Save · G Preview files · Esc Back"
		}
		body += "\n\nCreate a separate profile. Your defaults stay unchanged."
		if p.App == "aider" {
			body += "\nAsk mode · Repository map off · Git off"
		}
		return m.heading("Set up "+title, "Review") + body, "S Save · G Guide · Esc Back"
	case disconnectApp:
		body += "\n\nRemove this profile. Keep app history and keys."
		return m.heading("Disconnect "+title+"?", "Confirm") + body, "Y Remove · Esc Cancel"
	default:
		if m.differentProfile(m.profile) {
			body += "\n\nDisconnect this profile before changing the settings."
			return m.heading(title, "Different profile") + body, "D Disconnect · Esc Back"
		}
		if p.App == "codex" {
			body = selection
			body += "\n\nRun the command in your project terminal."
			if strings.HasPrefix(p.Base, "https://") {
				body += "\nEnter the owner key when prompted."
			}
			return m.heading(title, "Profile saved") + body, "C Copy command · Enter Preview · D Disconnect · Esc Back"
		}
		body += "\n\nUse the launch steps in another terminal."
		return m.heading(title, "Profile saved") + body, "Enter Launch steps · D Disconnect · Esc Back"
	}
}
