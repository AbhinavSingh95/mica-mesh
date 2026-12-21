package terminal

import (
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/AbhinavSingh95/mica-mesh/internal/app"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
)

type panelKind uint8

const (
	homePanel panelKind = iota
	helpPanel
	statusPanel
	apiPanel
	filesPanel
	agentsPanel
	logsPanel
	diagnosisPanel
	profilePanel
	modelPanel
)

type menuCommand struct{ name, description, unavailable string }

// Commands route to the existing session actions. Views never start a second
// status poller, runtime, or log owner.
func (m *screen) commands() []menuCommand {
	commands := []menuCommand{{"status", "Show role health and addresses", ""}}
	if m.state.role == config.RoleController || m.state.network == app.Remote {
		commands = append(commands, menuCommand{"api", "Show API details for apps", ""})
	}
	commands = append(commands,
		menuCommand{"logs", "Read recent logs", ""},
		menuCommand{"doctor", "Check local configuration and files", ""},
		menuCommand{"help", "Show commands and keyboard controls", ""})
	if m.state.role == config.RoleController {
		commands = append(commands, menuCommand{"agents", "View Agents and how to connect one", ""}, menuCommand{"clear", "Clear completed test output", ""}, menuCommand{"cancel", "Cancel the current inference request", ""})
	}
	if m.state.role == config.RoleWorker && m.state.step != connectionStep {
		commands = append(commands, menuCommand{"profile", "Save a hardware profile to estimate model fit", ""})
	}
	if m.state.role == config.RoleWorker && !m.state.choosingSetup() {
		if m.state.network == app.LAN {
			commands = append(commands, menuCommand{"remote", "Use a remote Controller", ""})
		}
		commands = append(commands,
			menuCommand{"model", "View or change the model and context", ""},
			menuCommand{"setup", "Check and prepare model files", ""},
			menuCommand{"start", "Start serving requests", ""},
			menuCommand{"stop", "Stop serving and keep this workspace", ""},
			menuCommand{"enrol", "Join with an invitation file", ""},
			menuCommand{"power", "Toggle mains-only serving", ""},
			menuCommand{"activity", "Toggle pause during Mac use", ""},
			menuCommand{"cancel", "Cancel the current operation", ""},
			menuCommand{"controller", "View or select the Controller address", ""},
			menuCommand{"port", "Set the runtime port while stopped", ""})
	}
	if m.state.role != 0 {
		commands = append(commands, menuCommand{"retry", "Retry the operation that failed", ""})
	}
	commands = append(commands, menuCommand{"roles", "Stop this role and choose another", ""}, menuCommand{"quit", "Stop this role and exit", ""})
	for i := range commands {
		c := &commands[i]
		switch c.name {
		case "status", "doctor":
			if m.state.role == 0 {
				c.unavailable = "Choose a role first."
			}
		case "clear":
			if m.requestBusy() {
				c.unavailable = "Wait for request cleanup before clearing output."
			}
		case "profile":
			if m.state.phase == running {
				c.description = "View the saved hardware profile"
			} else if m.state.operationBusy {
				c.unavailable = "Wait, or use /cancel."
			}
		case "setup", "start", "enrol", "remote", "port", "power", "activity":
			if m.state.phase == running {
				c.unavailable = "Use /stop first."
			} else if m.state.operationBusy || m.state.phase == stopping {
				c.unavailable = "Wait, or use /cancel."
			} else if m.state.phase == awaitingConsent || m.state.phase == choosingNetwork {
				c.unavailable = "Finish the choice, or use /cancel."
			} else if c.name == "start" && m.state.needsEnrolment() {
				c.unavailable = "Use /enrol first, or /doctor to check again."
			}
		case "stop":
			if m.state.phase == idle && !m.state.operationBusy {
				c.unavailable = "The Agent is already stopped."
			}
		case "cancel":
			if m.state.role == config.RoleWorker {
				if m.state.phase == running || !m.state.operationBusy && m.state.phase != awaitingConsent && m.state.phase != choosingNetwork {
					c.unavailable = "No operation to cancel. Use /stop to stop serving."
				}
			} else if !m.requestBusy() {
				c.unavailable = "There is no active request."
			} else if m.state.request.cleanup == cleanupChecking {
				c.unavailable = cleanupInProgress
			}
		case "retry":
			r := m.state.agent.Report
			if m.state.phase != failed && !(m.state.phase == running && m.state.role == config.RoleWorker && r != nil && r.RuntimeState == meshv1.RuntimeState_RUNTIME_STATE_UNHEALTHY) {
				c.unavailable = "Retry is available after a failure."
			}
		case "controller":
			if m.state.network == app.Remote {
				c.description = "Show the remote session and application API"
			} else if m.state.network == app.LAN && m.state.agent.Membership.Registered {
				c.unavailable = "Already connected. Stop this role before changing Controller."
			}
		}
	}
	return commands
}

func (m *screen) matchingCommands() []menuCommand {
	query := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(m.command.Value())), "/")
	var exact, prefix, detail []menuCommand
	for _, c := range m.commands() {
		switch {
		case c.name == query:
			exact = append(exact, c)
		case strings.HasPrefix(c.name, query):
			prefix = append(prefix, c)
		case strings.Contains(c.name, query) || strings.Contains(strings.ToLower(c.description), query):
			detail = append(detail, c)
		}
	}
	return append(append(exact, prefix...), detail...)
}

func (m *screen) openPanel(panel panelKind) {
	m.panelKind, m.scroll = panel, 0
	m.menu, m.editing, m.logsPaused = false, false, false
	m.notice = ""
	if panel == logsPanel && m.console != nil {
		m.diagnostics = m.console.diagnostics.text()
	}
}

func (m *screen) activateCommand(name string) {
	for _, c := range m.commands() {
		if c.name == name && c.unavailable != "" {
			m.notice = c.unavailable
			return
		}
	}
	m.openPanel(homePanel)
	switch name {
	case "power":
		m.send(action{kind: toggleMains})
	case "activity":
		m.send(action{kind: toggleActivity})
	case "enrol":
		m.editing, m.input = true, enrolAgent
		m.prompt.Reset()
	case "remote":
		m.send(action{kind: setConnection, network: app.Remote})
	case "profile":
		m.openPanel(profilePanel)
		if m.state.phase != running {
			m.send(action{kind: profileMachine})
		}
	case "model":
		m.focusModel()
		m.openPanel(modelPanel)
	case "setup":
		m.send(action{kind: prepareModel})
	case "start":
		m.send(action{kind: startAgent})
	case "stop":
		m.send(action{kind: stopAgent})
	case "help":
		m.openPanel(helpPanel)
	case "status":
		m.openPanel(statusPanel)
	case "api":
		m.openPanel(apiPanel)
	case "agents":
		m.openPanel(agentsPanel)
	case "logs":
		m.openPanel(logsPanel)
	case "doctor":
		m.openPanel(diagnosisPanel)
		m.send(action{kind: diagnose})
	case "clear":
		if m.hasUnconfirmedCleanup() {
			m.forgottenCleanup = true
		}
		m.records = nil
		// A completed snapshot can be delivered again after clearing the view.
		m.clearedRequest = m.state.request.id
	case "cancel":
		if m.state.role == config.RoleWorker {
			m.send(action{kind: cancelOperation})
		} else {
			notifyModel(m.controls.cancelRequest)
		}
	case "roles":
		m.send(action{kind: returnToPicker})
	case "quit":
		notifyModel(m.controls.exit)
	case "retry":
		m.send(action{kind: retry})
	case "controller":
		if m.state.network == app.Remote {
			m.openPanel(statusPanel)
			m.notice = "Use /enrol while stopped to change the remote Controller."
			return
		}
		if m.state.network == app.Local {
			m.openPanel(statusPanel)
			m.notice = "To change the local target, exit and run:\nmica-mesh agent --local\n  --controller-address 127.0.0.1:PORT"
			return
		}
		m.editing, m.input = true, changeAddress
		m.prompt.Reset()
	case "port":
		m.editing, m.input = true, changePort
		m.prompt.Reset()
	}
}

func (m *screen) focusModel() {
	m.modelIndex = 0
	m.contextTokens = 0
	for i, model := range config.ReleaseModels() {
		if model.ID == m.state.cfg.Model {
			m.modelIndex = i
			if len(model.LargerContexts) > 0 {
				m.contextTokens = m.state.cfg.ContextTokens
			}
			return
		}
	}
}

func (m *screen) modelKey(key string) {
	models := config.ReleaseModels()
	if len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
		index := int(key[0] - '1')
		if index >= len(models) {
			return
		}
		m.modelIndex, key = index, "enter"
	}
	switch key {
	case "up":
		m.modelIndex = max(0, m.modelIndex-1)
	case "down":
		m.modelIndex = min(len(models)-1, m.modelIndex+1)
	case "tab":
		m.modelIndex = (m.modelIndex + 1) % len(models)
	case "left", "right":
		model := models[m.modelIndex]
		if len(model.LargerContexts) == 0 {
			return
		}
		sizes := []int{0, model.ContextTokens}
		for _, size := range model.LargerContexts {
			sizes = append(sizes, size.Tokens)
		}
		i := slices.Index(sizes, m.contextTokens)
		if key == "left" {
			i += len(sizes) - 1
		} else {
			i++
		}
		m.contextTokens = sizes[i%len(sizes)]
	case "p", "P":
		m.send(action{kind: profileMachine})
	case "enter":
		id := models[m.modelIndex].ID
		tokens := 0
		if len(models[m.modelIndex].LargerContexts) > 0 {
			tokens = m.contextTokens
		}
		unchanged := m.state.step != modelStep && id == m.state.cfg.Model && tokens == m.state.cfg.ContextTokens
		if unchanged || m.send(action{kind: selectModel, value: id, contextTokens: tokens}) {
			m.openPanel(homePanel)
		}
	default:
		return
	}
	m.scroll = 0
}

type connectionChoice struct {
	mode         app.NetworkMode
	name, detail string
}

func (m *screen) connectionChoices() []connectionChoice {
	if m.state.role == config.RoleController {
		return []connectionChoice{
			{app.Local, "This device only", "Run an Agent in a second terminal."},
			{app.LAN, "Local network (LAN)", "Allow Agents on your trusted network."},
		}
	}
	return []connectionChoice{
		{app.Local, "This device only", "Run the Controller in another terminal."},
		{app.LAN, "Local network (LAN)", "Find a Controller on a trusted network."},
		{app.Remote, "Remote Controller  [R]", "Use a saved connection or an invitation file."},
	}
}

func (m *screen) connectionKey(key string) {
	choices := m.connectionChoices()
	switch key {
	case "up":
		m.connectionIndex = max(0, m.connectionIndex-1)
	case "down":
		m.connectionIndex = min(len(choices)-1, m.connectionIndex+1)
	case "tab":
		m.connectionIndex = (m.connectionIndex + 1) % len(choices)
	case "enter":
		m.send(action{kind: setConnection, network: choices[m.connectionIndex].mode})
	case "r", "R":
		if m.state.role == config.RoleWorker {
			m.send(action{kind: setConnection, network: app.Remote})
		}
	}
}

func (m *screen) menuKey(v tea.KeyPressMsg) {
	matches := m.matchingCommands()
	switch v.String() {
	case "esc":
		m.menu = false
		m.notice = ""
	case "up":
		m.menuSelection = max(0, m.menuSelection-1)
	case "down":
		m.menuSelection = min(max(0, len(matches)-1), m.menuSelection+1)
	case "tab":
		if len(matches) > 0 {
			m.command.SetValue(matches[min(m.menuSelection, len(matches)-1)].name)
			m.command.CursorEnd()
			m.menuSelection = 0
		}
	case "enter":
		if len(matches) > 0 {
			m.activateCommand(matches[min(m.menuSelection, len(matches)-1)].name)
		}
	case "/":
		if m.command.Value() == "" && m.canEdit() && m.panelKind == homePanel && !m.requestBusy() {
			// A second slash starts a literal prompt, without command parsing.
			m.menu = false
			m.prompt.SetValue("/")
			m.prompt.CursorEnd()
		}
	default:
		m.updateCommand(v)
	}
}

func (m *screen) updateCommand(msg tea.Msg) {
	insertion := ""
	switch v := msg.(type) {
	case tea.PasteMsg:
		insertion = v.Content
	case tea.KeyPressMsg:
		insertion = v.Text
		if v.String() == "ctrl+j" {
			return
		}
	}
	if strings.ContainsAny(insertion, "\r\n\t") || !utf8.ValidString(insertion) || len(m.command.Value())-len(m.command.SelectedText())+len(insertion) > 64 {
		m.notice = "Use a command name of at most 64 bytes."
		return
	}
	m.command, _ = updatePrompt(m.command, msg)
	m.menuSelection = 0
	m.notice = ""
}
