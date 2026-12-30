package terminal

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/connect"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
)

const claudeRequirement = "Needs the Anthropic Messages API."

type appChoice struct {
	id, title string
	detected  bool
	saved     connect.Profile
	changed   bool
}

func installed(app string) bool {
	path, err := exec.LookPath(app)
	return err == nil && filepath.IsAbs(path)
}

// Only read Mica's profiles. No PATH scan, app launch or credential lookup.
func profileApps() []appChoice {
	apps := []appChoice{{id: "codex"}, {id: "llm"}, {id: "aider"}}
	for i, app := range apps {
		apps[i].title = connect.Profile{App: app.id}.Title()
		p, err := (setup.Layout{}).AppProfile(app.id)
		apps[i].saved, apps[i].changed = p, err != nil && !errors.Is(err, os.ErrNotExist)
	}
	return apps
}

// Scan PATH on entry or explicit recheck. Background model refreshes never
// run apps, read their settings or rearrange the app list.
func (m *connectScreen) openApps() {
	m.stopPoll()
	m.step, m.app, m.scroll, m.notice = chooseApp, 0, 0, ""
	m.apps = nil
	var guides []appChoice
	apps := profileApps()
	if m.models != nil {
		apps = append(apps, appChoice{id: "chat", title: "Chat apps"}, appChoice{id: "curl", title: "curl"}, appChoice{id: "claude", title: "Claude Code"})
	}
	for _, app := range apps {
		if m.models == nil {
			if app.saved.App != "" || app.changed {
				app.detected = installed(app.id)
				m.apps = append(m.apps, app)
			}
			continue
		}
		if app.id != "chat" {
			app.detected = installed(app.id)
		}
		if !app.detected && app.saved.App == "" && !app.changed && app.id != "chat" {
			if app.id == "llm" || app.id == "aider" || app.id == "curl" {
				guides = append(guides, app)
			}
			continue
		}
		m.apps = append(m.apps, app)
	}
	if m.models != nil {
		m.apps = append(m.apps, guides...)
		m.apps = append(m.apps, appChoice{id: "models", title: "Models & API"})
		for i, a := range m.apps {
			if _, action := m.appStatus(a); len(m.models) == 0 || action != "" && (a.detected || a.id == "chat") {
				m.app = i
				break
			}
		}
	}
}

func (m *connectScreen) recheckApps() {
	id := ""
	if len(m.apps) > 0 {
		id = m.apps[m.app].id
	}
	m.openApps()
	for i, a := range m.apps {
		if a.id == id {
			m.app = i
			break
		}
	}
}

// Only the verified Coder release can serve Codex today.
func (m *connectScreen) codexModel() (int, string) {
	for i, model := range m.models {
		if model.ID == config.CoderID {
			if !model.ResponseTools || model.Capacity == nil {
				return -1, "Update the Controller"
			}
			return i, ""
		}
	}
	return -1, "Start Coder 7B"
}

func (m *connectScreen) appStatus(a appChoice) (string, string) {
	switch {
	case a.changed:
		return "Check files", "Review"
	case a.saved.App != "":
		switch {
		case !a.detected:
			return "Not installed", "Manage"
		case m.models == nil:
			return "Saved", "Manage"
		case a.saved.Base != m.base:
			return "Other Controller", "Manage"
		}
		i := slices.IndexFunc(m.models, func(v connect.Model) bool { return v.ID == a.saved.Model })
		if i < 0 {
			return "Model offline", "Manage"
		}
		model := m.models[i]
		if model.Capacity == nil || a.id == "codex" && !model.ResponseTools {
			return "Update the Controller", "Manage"
		}
		if a.saved.Context > model.Context {
			return "Smaller context", "Manage"
		}
		if c := model.Capacity; c.Ready == 0 || c.ReadyContext < a.saved.Context {
			if c.Busy > 0 {
				return "Busy", "Manage"
			}
			return "Model offline", "Manage"
		}
		return "Configured", "Manage"
	case a.id == "claude":
		return "Unsupported", ""
	case a.id == "models":
		return "Test and API details", "View"
	case len(m.models) == 0:
		if a.detected {
			return "Detected", ""
		}
		return "Needs a model", ""
	case a.id == "codex":
		if _, reason := m.codexModel(); reason != "" {
			return reason, ""
		}
	case a.id == "chat":
		return "Manual setup", "View"
	case !a.detected:
		return "Guide only", "View"
	case a.id == "curl":
		return "Detected", "View"
	}
	return "Detected", "Configure"
}

// Each Agent serves one model. Older Controllers omit the counts.
func (m *connectScreen) meshCapacity() string {
	var ready, busy int
	for _, model := range m.models {
		if model.Capacity == nil {
			return ""
		}
		ready += model.Capacity.Ready
		busy += model.Capacity.Busy
	}
	return fmt.Sprintf(" · %d ready · %d busy", ready, busy)
}

func (m *connectScreen) appsView() (string, string) {
	footer := "↑/↓ Select"
	if len(m.apps) > 0 {
		_, action := m.appStatus(m.apps[m.app])
		if action == "" {
			action = "Details"
		}
		footer += " · Enter " + action
	}
	if m.models != nil {
		footer += " · M Models · P Privacy · R Recheck"
	}
	if m.canManageKey() {
		footer += " · K Keychain"
	}
	footer += " · Esc Back"
	w := min(m.contentWidth(), 72)
	title := "Applications"
	var summary string
	if m.models == nil {
		title = "Saved apps"
		if len(m.apps) == 0 {
			return m.heading(title, "This device") + "\nNo saved apps available.\nConnect to a Controller to set one up.", "Esc Back"
		}
	} else if len(m.models) == 0 {
		summary = m.styles.waiting.Render("Waiting for Agents")
	} else {
		count := fmt.Sprintf("%d models", len(m.models))
		if len(m.models) == 1 {
			count = "1 model"
		}
		summary = m.styles.ready.Render("● Connected") + " · " + count
		if m.roomy() {
			summary += m.meshCapacity()
		}
	}
	var b strings.Builder
	if warning := m.routeWarning(); m.models != nil && warning != "" {
		b.WriteString(m.styles.waiting.Render(warning) + "\n")
	}
	if m.roomy() {
		if m.models != nil {
			line := spread(summary, m.styles.muted.Render(m.base), w)
			if line == summary {
				line += "\n" + m.styles.muted.Render(m.base)
			}
			b.WriteString(line + "\n\n")
		}
		b.WriteString(m.styles.accent.Bold(true).Render(title) + "\n\n")
	} else {
		b.WriteString(spread(m.styles.accent.Bold(true).Render(title), summary, w) + "\n")
	}
	rows := m.height - 4 - lipgloss.Height(m.controlsView(footer)) - strings.Count(b.String(), "\n")
	if m.notice != "" {
		rows -= lipgloss.Height(m.wrap(m.notice))
	}
	rows = max(1, rows)
	first := max(0, m.app-rows+1)
	for i := first; i < min(len(m.apps), first+rows); i++ {
		a := m.apps[i]
		status, action := m.appStatus(a)
		name := "  " + a.title
		if i == m.app {
			name = "› " + a.title
		}
		line := spread(name, status, w)
		if m.roomy() {
			line = spread(fmt.Sprintf("%-19s%s", name, status), action, w)
		}
		if i == m.app {
			line = m.styles.selected.Bold(true).Render(line)
		} else if action == "" || !a.detected && a.id != "models" && a.id != "chat" && m.models != nil {
			line = m.styles.muted.Render(line)
		}
		b.WriteString(line + "\n")
	}
	if m.roomy() && m.models != nil && m.notice == "" {
		a := m.apps[m.app]
		var hint string
		switch {
		case a.changed:
			hint = "Check the files in Mica Mesh/Apps/" + a.id + "."
		case a.saved.App != "":
			hint = profileModelLabel(a.saved) + " · " + a.saved.Base
		case a.id == "claude":
			hint = claudeRequirement
		case a.id == "models":
			hint = "Check capacity, send a test or copy API settings."
		case len(m.models) == 0:
			hint = "Start an Agent to set up an app."
		case a.id == "codex":
			if i, reason := m.codexModel(); i >= 0 {
				hint = fmt.Sprintf("Qwen2.5 Coder 7B · %dK context · Read-only", m.models[i].Context/1024)
			} else {
				hint = reason + " to use Codex."
			}
		case a.id == "chat":
			hint = "Copy settings for an OpenAI-compatible chat app."
		case a.id == "curl":
			hint = "Preview a test request for your terminal."
		case !a.detected:
			hint = "View manual setup instructions."
		default:
			hint = "Save a separate profile. Your app defaults stay unchanged."
		}
		b.WriteString("\n" + m.styles.muted.Render(hint))
	}
	return b.String(), footer
}

func (m *connectScreen) selectApp() {
	if len(m.apps) == 0 {
		return
	}
	a := m.apps[m.app]
	m.notice, m.scroll = "", 0
	switch {
	case a.changed:
		m.notice = "Check the files in Mica Mesh/Apps/" + a.id + "."
	case a.saved.App != "":
		m.stopPoll()
		m.profile, m.step = a.saved, savedApp
	case a.id == "claude":
		m.notice = claudeRequirement
	case a.id == "models":
		m.browseModels()
	default:
		m.pickAppModel()
	}
}

func (m *connectScreen) browseModels() {
	m.stopPoll()
	m.notice, m.scroll, m.step = "", 0, chooseModel
	if len(m.models) == 1 {
		m.openModel()
	}
}

func (m *connectScreen) pickAppModel() {
	a := m.apps[m.app]
	if len(m.models) == 0 {
		m.notice = "Start an Agent. This list updates automatically."
		return
	}
	m.stopPoll()
	if a.id == "codex" {
		i, reason := m.codexModel()
		if i < 0 {
			m.notice = reason
			return
		}
		m.selectModel(i)
	} else if len(m.models) > 1 {
		if i := slices.IndexFunc(m.models, func(model connect.Model) bool { return model.ID == a.saved.Model }); i >= 0 {
			m.selectModel(i)
		}
		m.step, m.scroll, m.notice = chooseAppModel, 0, ""
		return
	}
	m.reviewApp()
}

func (m *connectScreen) reviewApp() {
	m.stopPoll()
	a := m.apps[m.app]
	if !a.detected || (connect.Profile{App: a.id}).Filename() == "" {
		m.openGuide(a.id)
		return
	}
	m.previewProfile(a.id)
}
