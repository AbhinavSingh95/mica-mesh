package terminal

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/AbhinavSingh95/mica-mesh/internal/app"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
)

// View lays out copied display state. It performs no application work.
func (m *screen) View() tea.View {
	width := m.contentWidth()
	role := ""
	if m.state.role == config.RoleController {
		role = "Controller"
	}
	if m.state.role == config.RoleWorker {
		role = "Agent"
	}
	title := m.styles.accent.Bold(true).Render("Mica Mesh")
	if role != "" {
		title += "  " + m.styles.selected.Bold(true).Padding(0, 1).Render(role)
		if m.state.choosingSetup() {
			title += "  " + m.styles.muted.Render("Setup")
		} else if m.state.network == app.Local {
			title += "  " + m.styles.muted.Render("Local")
		} else if m.state.network == app.Remote {
			title += "  " + m.styles.muted.Render("Remote")
		} else {
			title += "  " + m.styles.muted.Render("LAN")
		}
	} else {
		title += m.styles.muted.Render(" · " + cleanText(m.state.version))
	}
	if m.width < 40 || m.height < 12 {
		return m.frame(title+"\nResize to at least 40 × 12.\n"+m.exitHint()+" · F1 Help", nil)
	}
	budget := m.height - 4 // One top/bottom padding row, title and separator.
	var body string
	var cursor *tea.Cursor
	switch {
	case m.menu:
		body, cursor = m.commandMenuView(budget)
	case m.panelKind == helpPanel:
		body = m.panel(m.helpView(), m.panelControls(), budget)
	case m.panelKind == diagnosisPanel:
		text := m.section("Diagnosis") + "\n" + m.diagnosisStatus()
		if m.state.notice != "" {
			text += "\n" + cleanText(m.state.notice)
		}
		body = m.panel(text+"\n\n"+m.diagnosisView(cleanText(m.state.diagnosis)), m.panelControls(), budget)
	case m.panelKind == profilePanel:
		body = m.panel(m.profileView(), m.panelControls(), budget)
	case m.panelKind == modelPanel:
		controls := m.panelControls()
		if m.canSelectModel() {
			controls = "↑/↓ Select · Enter Choose · " + m.profileShortcut() + " · Esc Back · PgUp/PgDn Details"
		}
		body = m.panel(m.modelView(), controls, budget)
	case m.panelKind == apiPanel:
		body = m.homeMenu(m.apiView(), "Esc Back · / Commands · "+m.exitHint(), budget)
	case m.panelKind == filesPanel:
		body = m.homeMenu(m.modelFilesView(), "Esc Back to review", budget)
	case m.panelKind == statusPanel:
		body = m.panel(m.statusView(), m.panelControls(), budget)
	case m.panelKind == agentsPanel:
		body = m.homeMenu(m.agentsView(), "Esc Back · / Commands · "+m.exitHint(), budget)
	case m.panelKind == logsPanel:
		body = m.logsView(budget)
	case m.editing:
		label, editor := "Controller address", m.prompt
		editor.Placeholder = "HOST:PORT, for example 192.168.1.20:50051"
		if m.input == enrolAgent {
			label, editor.Placeholder = "Agent invitation file", "~/Downloads/invitation"
			if m.state.enrolment.info.Address != "" {
				label += "\nReplaces access to " + cleanText(m.state.enrolment.info.Address) + " on success."
			} else {
				label += "\nDrag the file here or paste its path."
				if m.roomy() {
					label += "\nThe owner issues this file with mica-mesh invite. It works once for 10 minutes."
				}
			}
		}
		if m.input == changePort {
			label, editor.Placeholder = "Runtime port", "1–65535"
		}
		body, cursor = m.editorView(label, editor)
		if m.notice != "" {
			body += "\n" + m.wrap(m.styles.waiting.Render(cleanText(m.notice)))
		}
		controls := "Enter Apply · Esc Back"
		if m.input == enrolAgent {
			controls = "Enter Enrol · Esc Back"
		}
		body += "\n" + m.controlsView(controls)
	case m.state.phase == picking:
		body = m.pickerView(budget)
	case m.state.choosingSetup() && (m.state.phase == idle || m.state.phase == profiling):
		body = m.setupChoices(budget)
	case m.state.phase == choosingNetwork:
		body = m.networkView(budget)
	case m.state.phase == awaitingConsent && m.state.step == reviewStep:
		body = m.idleWorkspace(budget)
	case m.state.phase == awaitingConsent:
		body = m.homeMenu(m.modelFilesView(), "Y Prepare · N Back", budget)
	default:
		if m.state.role == config.RoleController {
			body, cursor = m.controllerView(budget)
		} else {
			body = m.agentView(budget)
		}
	}
	content := title + "\n" + m.styles.muted.Render(strings.Repeat("─", width)) + "\n" + body
	if cursor != nil {
		cursor.Y += 2 // Title and separator; frame padding is applied below.
	}
	return m.frame(content, cursor)
}
func (m *screen) frame(content string, cursor *tea.Cursor) tea.View {
	width := m.contentWidth()
	content = lipgloss.NewStyle().Width(width).MaxWidth(width).Render(content)
	lines := strings.Split(content, "\n")
	if len(lines) > max(1, m.height-2) {
		lines = lines[:max(1, m.height-2)]
	}
	v := tea.NewView(lipgloss.NewStyle().Padding(1, 2).Render(strings.Join(lines, "\n")))
	v.AltScreen = true
	v.WindowTitle = m.windowTitle()
	if cursor != nil {
		cursor.X += 2
		cursor.Y++
		if cursor.Y < m.height-1 && cursor.X < m.width-2 {
			v.Cursor = cursor
		}
	}
	return v
}

// spread ends a line with right-aligned text when both fit on one row.
// Otherwise it keeps the line and drops the extra text.
func spread(line, right string, width int) string {
	gap := width - lipgloss.Width(line) - lipgloss.Width(right)
	if strings.Contains(line, "\n") || gap < 2 {
		return line
	}
	return line + strings.Repeat(" ", gap) + right
}

// windowTitle distinguishes the two role terminals.
func (m *screen) windowTitle() string {
	switch m.state.role {
	case config.RoleController:
		return "Mica Mesh · Controller"
	case config.RoleWorker:
		return "Mica Mesh · Agent"
	}
	return "Mica Mesh"
}
func (m *screen) wrap(s string) string {
	return lipgloss.NewStyle().Width(m.contentWidth()).MaxWidth(m.contentWidth()).Render(s)
}
func (m *screen) panel(text, footer string, budget int) string {
	foot := m.detailFooter(footer)
	lines := strings.Split(m.wrap(strings.TrimSpace(text)), "\n")
	room := max(0, budget-lipgloss.Height(foot))
	if room == 0 {
		return foot
	}
	start := min(m.scroll, max(0, len(lines)-room))
	end := min(len(lines), start+room)
	content := lipgloss.NewStyle().Height(room).Render(strings.Join(lines[start:end], "\n"))
	return content + "\n" + foot
}

// editorView returns the cursor relative to its own layout. Explicit offsets
// keep it aligned through borders, Unicode text, wrapping, and terminal resize.
func (m *screen) editorView(label string, editor textarea.Model) (string, *tea.Cursor) {
	label = m.wrap(m.styles.accent.Render(label))
	input := editor.View()
	cursor := editor.Cursor()
	if m.roomy() {
		input = m.styles.composer.Width(m.contentWidth()).Padding(0, 1).Render(input)
		if cursor != nil {
			cursor.X += 2 // Border and one column of inner padding.
			cursor.Y++
		}
	}
	if cursor != nil {
		cursor.Y += lipgloss.Height(label)
	}
	return label + "\n" + input, cursor
}

// Short menus keep their controls next to the choices, even in a tall terminal.
// Longer notices use the same scrolling and pinned controls as other panels.
func (m *screen) homeMenu(text, controls string, budget int) string {
	footer := m.detailFooter(controls)
	rows := lipgloss.Height(m.wrap(text)) + lipgloss.Height(footer)
	switch {
	case rows > budget:
		return m.panel(text, "PgUp/PgDn Details · "+controls, budget)
	case rows < budget:
		return text + "\n\n" + footer
	}
	return text + "\n" + footer
}

func (m *screen) pickerView(budget int) string {
	text := m.heading("Choose a role", "One per terminal")
	for i, role := range []struct{ name, detail, short string }{
		{"Controller", "Route app requests to available Agents.", "Route requests"},
		{"Agent", "Run a model for a local or remote Controller.", "Run a model"},
	} {
		text += m.choice(role.name, role.detail, role.short, i == m.selection)
	}
	if m.state.notice != "" {
		text += "\n" + m.styles.failure.Render(cleanText(m.state.notice))
	}
	return m.homeMenu(text, "↑/↓ Select · Enter Open · F1 Help · Ctrl-C or q Exit", budget)
}

func (m *screen) choice(name, detail, short string, selected bool) string {
	prefix, style, border := "  ", m.styles.strong, m.styles.muted
	if selected {
		prefix, style, border = "› ", m.styles.selected.Bold(true), m.styles.accent
	}
	label := style.Render(prefix + name)
	if !m.roomy() {
		if short != "" {
			label += m.styles.muted.Render("  ·  " + short)
		}
		return "\n" + label
	}
	rail := border.Render("│")
	return "\n\n" + rail + " " + label + "\n" + rail + "   " + m.styles.muted.Render(detail)
}

func (m *screen) setupChoices(budget int) string {
	var text string
	controls := "↑/↓ Select · Enter Continue · Esc Back · F1 Help"
	if m.state.role == config.RoleController {
		text = m.heading("Controller access", "Who can connect?")
		action := "Start"
		if m.connectionIndex != 0 {
			action = "Review LAN"
		}
		controls = "↑/↓ Select · Enter " + action + " · Esc Back · F1 Help"
	} else if m.state.step == modelStep {
		step := "1 of 3"
		if !m.roomy() && m.state.profileNotice != "" && m.state.profile.Hardware != nil {
			step = m.state.profileNotice
		}
		text = m.heading("Choose a model", step) + m.modelChoices()
		controls = "↑/↓ Select · Enter Continue · " + m.profileShortcut() + " · Esc Back"
		if m.roomy() {
			controls += " · F1 Help"
		}
		if m.state.phase == profiling {
			controls = "Ctrl-C Cancel"
		}
	} else {
		step := "2 of 3"
		if m.state.manualModel {
			step = "1 of 2"
		}
		text = m.heading("Where is the Controller?", step)
		if m.roomy() {
			text += "\n\n" + m.styles.muted.Render("Model  ") + cleanText(modelName(m.state.cfg.Model))
		}
	}
	if m.state.step == connectionStep {
		for i, choice := range m.connectionChoices() {
			text += m.choice(choice.name, choice.detail, "", i == m.connectionIndex)
		}
	}
	if m.state.notice != "" {
		text += "\n" + m.styles.failure.Render(cleanText(m.state.notice))
	}
	if m.notice != "" {
		text += "\n" + m.styles.waiting.Render(cleanText(m.notice))
	}
	return m.homeMenu(text, controls, budget)
}

func (m *screen) networkView(budget int) string {
	gap := "\n"
	if m.roomy() {
		gap = "\n\n"
	}
	text := m.section("Network access")
	footer := "Esc Back"
	if m.state.role == config.RoleController {
		if m.state.step == reviewStep {
			text = m.heading("LAN access", "Confirm connection")
			footer = "M Start locally · Esc Back"
		}
		text += gap + m.styles.muted.Render("Listen      ") + cleanText(m.listener())
		text += "\n" + m.styles.muted.Render("App API     ") + cleanText(m.state.cfg.HTTPListen)
	} else {
		text += gap + "Listen: " + cleanText(m.listener())
	}
	choices := m.state.interfaces
	if len(choices) == 0 {
		text += gap + m.styles.failure.Render(cleanText(m.state.notice))
		return m.homeMenu(text, "Enter Check LAN again · "+footer, budget)
	}
	warning := "Trusted LAN only. No encryption."
	if m.roomy() {
		warning = "Use a trusted LAN. Mesh traffic is unencrypted."
	}
	text += gap + m.styles.waiting.Render(warning)
	footer = m.styles.selected.Bold(true).Render(" L Start on LAN ") + " · " + footer
	if len(choices) > 1 {
		footer = "↑/↓ Select · " + footer
	}
	if m.roomy() {
		text += gap + m.styles.muted.Render("Address to share on the LAN")
	}
	// Keep the selected address and the confirmation key visible together.
	room := max(1, budget-lipgloss.Height(m.wrap(text))-lipgloss.Height(m.controlsView(footer)))
	start := max(0, m.selection-room+1)
	for i := start; i < min(len(choices), start+room); i++ {
		line := cleanText(choices[i].IPv4) + "  " + cleanText(choices[i].Name)
		if i == m.selection {
			text += "\n" + m.styles.selected.Render("› "+line)
		} else {
			text += "\n  " + line
		}
	}
	return m.homeMenu(text, footer, budget)
}

func (m *screen) listener() string {
	if m.state.role == config.RoleController {
		return m.state.cfg.ControllerListen
	}
	return m.state.cfg.WorkerListen
}
func (m *screen) phaseLabel() string {
	switch m.state.phase {
	case idle:
		return "Stopped"
	case enrolling:
		return "Enrolling"
	case checkingRemote:
		return "Checking credential"
	case profiling:
		return "Profiling"
	case probing:
		return "Testing startup"
	case checking:
		return "Checking"
	case preparing:
		return "Preparing"
	case starting:
		return "Starting"
	case stopping:
		return "Stopping"
	case failed:
		return "Failed"
	}
	return "Waiting"
}
func (m *screen) hasUnconfirmedCleanup() bool {
	if m.forgottenCleanup {
		return true
	}
	for _, r := range m.records {
		if r.cleanup == cleanupUnconfirmed {
			return true
		}
	}
	return false
}

// controllerLayout shares the actual history height with keyboard paging.
// This keeps every retained line reachable when notices or resize reduce it.
func (m *screen) controllerLayout(budget int) (header, input string, cursor *tea.Cursor, historyRows int) {
	header = m.agentCounts()
	if m.roomy() {
		width := min(76, m.contentWidth())
		header = spread(header, m.styles.accent.Render("/agents"), width-4)
		if m.state.apiBaseURL != "" {
			header += "\n" + spread(m.styles.muted.Render("API     ")+cleanText(m.state.apiBaseURL), m.styles.accent.Render("/api"), width-4)
		}
		header = m.styles.border.Width(width).Padding(0, 1).Render(header)
	}
	// A short history can show only the tail of a partial answer.
	if n := len(m.records); !m.roomy() && n > 0 && m.records[n-1].cleanup != cleanupNone {
		header += "\n" + m.styles.waiting.Render(m.records[n-1].stopReason()+" · PgUp History")
	} else {
		header += "\n" + m.styles.muted.Render("Each prompt is a new request.")
	}
	if m.hasUnconfirmedCleanup() {
		header = m.styles.waiting.Render("Cleanup unconfirmed · /help") + "\n" + header
	}
	if m.state.statusError {
		header = m.styles.failure.Render("Status unavailable · /doctor") + "\n" + header
	}
	if m.notice != "" {
		header += "\n" + cleanText(firstLine(m.notice))
	} else if m.state.notice != "" {
		header += "\n" + cleanText(firstLine(m.state.notice))
	}
	label := "Enter a prompt"
	ready := m.canSubmit()
	if !ready {
		label = "Waiting for an Agent"
	}
	if model := m.promptModel(); model != "" && !m.requestBusy() {
		name := cleanText(modelName(model))
		ids := m.state.modelIDs()
		switch {
		case !ready && m.state.cfg.AgentModels && len(ids) > 0:
			// Discovery keeps busy models listed. A draft can also outlive
			// the last Agent serving its model.
			if slices.Contains(ids, model) {
				label = name + " · Busy"
			} else {
				label = name + " · Unavailable"
			}
		case m.roomy() || !m.state.cfg.AgentModels:
			label += " · " + name
		case ready:
			label = name
		default:
			label = name + " · Waiting"
		}
		if len(ids) > 1 || len(ids) == 1 && ids[0] != model {
			label += " · Tab Switch model"
		}
	}
	if r := m.state.request; r.cleanup == cleanupChecking {
		label = m.styles.waiting.Render(m.activity() + " Checking Agent status")
	} else if m.requestBusy() {
		label = m.styles.accent.Render(m.activity()) + " " + m.shimmer("Generating")
		detail := ""
		if n := len(m.records); n > 0 && m.records[n-1].id == r.id && m.records[n-1].worker != "" {
			detail += " · Agent " + m.records[n-1].worker
		}
		if !r.started.IsZero() {
			detail += " · " + duration(m.clock().Sub(r.started))
		}
		if !r.firstText.IsZero() {
			detail += " · first text " + duration(r.firstText.Sub(r.started))
		}
		label += m.styles.muted.Render(detail + " · Esc to cancel")
	}
	newline := "Ctrl-J New line"
	if m.shiftEnter {
		newline = "Shift-Enter New line"
	}
	footer := "Enter Send · " + newline + " · / Commands · " + m.exitHint()
	if m.state.request.cleanup == cleanupChecking {
		footer = "PgUp History · / Commands"
	} else if m.requestBusy() {
		footer = "PgUp History · / Commands · Ctrl-C Cancel request"
	} else if !ready {
		footer = "/agents · / Commands · " + m.exitHint()
	}
	editor := m.prompt
	if !ready {
		editor.Placeholder = "Draft a prompt…"
	} else if len(m.records) == 0 {
		editor.Placeholder = "Try “Name three colours.”"
	}
	input, cursor = m.editorView(label, editor)
	if m.roomy() {
		header += "\n"
		input = "\n" + input
		if cursor != nil {
			cursor.Y++
		}
	}
	if !m.canEdit() {
		cursor = nil
	}
	input += "\n" + m.controlsView(footer)
	header = m.wrap(header)
	input = m.wrap(input)
	// Notices can be long. Keep the input and footer visible while the full
	// actionable diagnostic remains available through F2.
	if lipgloss.Height(header)+lipgloss.Height(input) > budget {
		lines := strings.Split(header, "\n")
		keep := max(0, budget-lipgloss.Height(input))
		header = strings.Join(lines[:min(len(lines), keep)], "\n")
	}
	return header, input, cursor, max(0, budget-lipgloss.Height(header)-lipgloss.Height(input))
}

// peerCommand uses the running Controller's actual bound port. Only numeric
// endpoints from the current session may appear in a copyable command.
func (m *screen) peerCommand() string {
	if m.state.network == app.Remote {
		return ""
	}
	local := m.state.network == app.Local
	if m.state.role == config.RoleWorker {
		target := m.state.cfg.ControllerAddress
		if !local && target == "" {
			return "mica-mesh controller"
		}
		if local && (target == "" || target == "127.0.0.1:50051") {
			return "mica-mesh controller --local"
		}
		addr, err := netip.ParseAddrPort(target)
		if local && err == nil && addr.Addr().Is4() && addr.Addr().IsLoopback() && addr.Port() != 0 {
			return "mica-mesh controller --local --controller-listen " + addr.String()
		}
		return ""
	}
	addr, err := netip.ParseAddrPort(m.state.endpoint)
	if err != nil || !addr.Addr().Is4() || addr.Port() == 0 || addr.Addr().IsUnspecified() || local != addr.Addr().IsLoopback() {
		return ""
	}
	cmd := "mica-mesh agent"
	if local {
		cmd += " --local"
	}
	if !local || addr.String() != "127.0.0.1:50051" {
		cmd += " --controller-address " + addr.String()
	}
	// Only use IDs from the release list in copyable shell commands.
	if model, ok := config.LookupModel(m.state.cfg.Model); ok && !m.state.cfg.AgentModels && model.ID != config.Default().Model {
		cmd += " --model " + model.ID
	}
	return cmd
}

// Peer commands contain only short ASCII arguments. Break between them so a
// copied command still runs in the shell, even in a narrow terminal.
func (m *screen) commandExample(command string) string {
	var out strings.Builder
	width := m.contentWidth()
	for len(command) > width {
		at := strings.LastIndexByte(command[:width-1], ' ')
		if at < 0 {
			break
		}
		out.WriteString(command[:at])
		out.WriteString(" \\\n")
		command = command[at+1:]
	}
	out.WriteString(command)
	return m.styles.accent.Render(out.String())
}

func (m *screen) waitingForAgents() bool {
	if m.state.role != config.RoleController || m.state.phase != running || m.state.statusError ||
		m.state.status == nil || !capacityFresh(m.state.statusAt, m.state.now) ||
		len(m.records) > 0 || m.forgottenCleanup || m.prompt.Value() != "" || m.requestBusy() {
		return false
	}
	// The registry retains expired Agents for diagnosis in /agents.
	for _, w := range m.state.status.Workers {
		if w.GetState() != meshv1.WorkerState_WORKER_STATE_UNAVAILABLE {
			return false
		}
	}
	return true
}

func (m *screen) controllerView(budget int) (string, *tea.Cursor) {
	if m.state.phase == failed {
		return m.homeMenu(m.styles.failure.Render(cleanText(m.state.notice)), "F5 Retry · F2 Doctor · F3 Roles · Ctrl-C Exit", budget), nil
	}
	if m.state.phase != running {
		return m.homeMenu(m.activity()+" "+m.phaseLabel()+"…", m.exitHint(), budget), nil
	}
	if m.waitingForAgents() {
		body := m.styles.waiting.Render("● Waiting for Agents")
		gap := "\n"
		if m.roomy() {
			gap = "\n\n"
		}
		if m.state.discoveryProblem != "" {
			body += gap + m.styles.failure.Render(cleanText(m.state.discoveryProblem))
		}
		if m.state.notice != "" {
			body += gap + cleanText(m.state.notice)
		}
		if m.notice != "" {
			body = m.styles.waiting.Render(cleanText(m.notice)) + gap + body
		}
		return m.homeMenu(body, "/agents · /api · / Commands · "+m.exitHint(), budget), nil
	}
	header, input, cursor, room := m.controllerLayout(budget)
	prefix := header
	if room > 0 {
		rows := m.transcriptRows(room, room+m.scroll)
		end := len(rows) - min(m.scroll, max(0, len(rows)-1))
		start := max(0, end-room)
		// Anchor the newest output to the prompt box, as in a terminal session.
		prefix += "\n" + lipgloss.NewStyle().Height(room).AlignVertical(lipgloss.Bottom).Render(strings.Join(rows[start:end], "\n"))
	}
	if cursor != nil {
		cursor.Y += lipgloss.Height(prefix)
	}
	return prefix + "\n" + input, cursor
}

// Diagnosis uses the normal status feed; checking files must not freeze health
// at the instant F2 was pressed or imply that an occupied port proves readiness.
func (m *screen) diagnosisStatus() string {
	if m.state.phase != running {
		return "Role  " + m.statusLabel(m.phaseLabel())
	}
	if !capacityFresh(m.state.statusAt, m.state.now) || m.state.statusError {
		return m.statusLabel("Unavailable") + " · Waiting for current role status."
	}
	if m.state.role == config.RoleController {
		if m.state.status == nil {
			return "Controller  " + m.statusLabel("Unavailable")
		}
		return "Controller  " + m.statusLabel("Ready")
	}
	out := m.agentStatusView()
	if r := m.state.agent.Report; r != nil && r.LastError != "" {
		out += "\n" + m.styles.failure.Render(cleanText(r.LastError))
	}
	return out
}

func (m *screen) agentStatusView() string {
	runtimeState := "Starting"
	if r := m.state.agent.Report; r != nil {
		switch r.RuntimeState {
		case meshv1.RuntimeState_RUNTIME_STATE_READY:
			runtimeState = "Ready"
		case meshv1.RuntimeState_RUNTIME_STATE_UNHEALTHY:
			runtimeState = "Failed"
		}
		if r.Active {
			runtimeState = "Busy"
		}
	}
	membership := "Waiting for Controller"
	if m.state.agent.Membership.Registered {
		membership = "Connected"
	} else if m.state.agent.Membership.ControllerAddress != "" || m.state.network == app.Remote {
		membership = "Connecting"
	}
	if m.state.phase != running {
		runtimeState = m.phaseLabel()
	}
	runtimeLine := "Runtime  " + runtimeState
	style := m.styles.waiting
	if runtimeState == "Ready" {
		style = m.styles.ready
	} else if runtimeState == "Failed" {
		style = m.styles.failure
	} else {
		runtimeLine += " " + m.activity()
	}
	memberLine := m.statusLabel(membership)
	if address := m.agentController(); address != "" {
		memberLine += m.styles.muted.Render(" · " + cleanText(address))
	}
	if m.state.phase == running && membership != "Connected" {
		memberLine += " " + m.styles.waiting.Render(m.activity())
	}
	if reason := m.state.agent.Report.GetPauseReason(); reason != "" && m.state.phase == running {
		memberLine += "\nServing paused · " + cleanText(reason)
	}
	if problem := m.state.agent.Membership.Problem; problem != "" && !m.state.agent.Membership.Registered {
		memberLine += "\n" + m.styles.failure.Render(cleanText(problem))
	}
	return style.Bold(true).Render(runtimeLine) + "\n" + memberLine
}

// agentStopped reports that no runtime runs or starts. The stopped workspace
// shows these phases, including a failure: each failed step leaves no runtime.
// The card shows a runtime from /start until it stops.
func (m *screen) agentStopped() bool {
	switch m.state.phase {
	case idle, enrolling, checkingRemote, profiling, probing, checking, preparing, awaitingConsent, failed:
		return true
	}
	return false
}

func (m *screen) agentView(budget int) string {
	if m.agentStopped() {
		return m.workspaceView(budget)
	}
	return m.liveAgentView(budget)
}

func (m *screen) workspaceView(budget int) string {
	if m.state.phase == probing {
		text := m.heading("Testing startup", cleanText(modelName(m.state.cfg.Model)))
		text += "\n\n" + m.activity() + " Warming up the model…\nThe runtime will stop after the test."
		return m.homeMenu(text, "Ctrl-C Cancel", budget)
	}
	if m.state.phase == idle && !m.state.operationBusy {
		return m.idleWorkspace(budget)
	}
	out := m.styles.accent.Bold(true).Render("Agent workspace")
	switch m.state.phase {
	case failed:
		head, rest, _ := strings.Cut(m.state.notice, "\n")
		out += "\n" + m.styles.failure.Render("✗ "+cleanText(head))
		if rest != "" {
			out += "\n" + cleanText(rest)
		}
	case profiling:
		out += "\n" + m.styles.accent.Render(m.activity()+" Collecting hardware information…")
	case enrolling:
		out += "\n" + m.styles.accent.Render(m.activity()+" Enrolling with the Controller…")
	case checkingRemote:
		out += "\n" + m.styles.accent.Render(m.activity()+" Checking saved credential…")
	case preparing:
		out += "\n" + m.preparationView()
	default:
		out += "\n" + m.styles.accent.Render(m.activity()+" Checking local files…")
	}
	if m.state.phase != failed && m.state.notice != "" {
		out += "\n" + cleanText(m.state.notice)
	}
	if m.notice != "" {
		out += "\n" + m.styles.waiting.Render(cleanText(m.notice))
	}
	out += "\n\n" + m.detailGroup("", [][2]string{{"Runtime", "Stopped"}, {"Model", modelName(m.state.cfg.Model)}})
	footer := "/cancel Cancel · / Commands · Ctrl-C Cancel"
	if m.state.phase == failed {
		footer = "/retry · /doctor · /roles · / Commands · Ctrl-C Exit"
		if m.state.step == reviewStep {
			footer = "Esc Back · " + footer
		}
	}
	return m.homeMenu(out, footer, budget)
}

func (m *screen) shortcut(key, label string) string {
	return m.styles.accent.Bold(true).Render("["+key+"]") + " " + m.styles.accent.Render(label)
}

// Keep the keys next to their settings even on a very wide terminal.
func (m *screen) workspaceSettings() string {
	if m.state.step == reviewStep {
		return m.reviewSettings()
	}
	controller, hint := "Local network", ""
	switch m.state.network {
	case app.Local:
		controller = "This device only"
	case app.Remote:
		controller = "Not enrolled"
		if address := m.state.enrolment.info.Address; address != "" {
			controller = cleanText(address)
		}
	case app.LAN:
		hint = m.shortcut("R", "Use a remote Controller")
	}
	model := cleanText(modelName(m.state.cfg.Model))
	entry, _ := config.LookupModel(m.state.cfg.Model)
	adjustable := !m.state.manualModel && len(entry.LargerContexts) > 0
	if !m.roomy() {
		var lines []string
		if hint != "" {
			lines = append(lines, hint)
		}
		if m.state.enrolment.info.Address != "" && lipgloss.Width(controller) <= m.contentWidth() {
			lines = append(lines, m.styles.muted.Render(controller))
		}
		if adjustable {
			window := "Auto"
			if n := m.state.cfg.ContextTokens; n > 0 {
				window = fmt.Sprintf("%dK", n/1024)
			}
			model += " · " + window
		}
		return strings.Join(append(lines, m.shortcut("M", "Model")+m.styles.muted.Render(" · "+model)), "\n")
	}

	modelAction := "Change model"
	if m.state.manualModel {
		modelAction = "Model details"
	} else if adjustable {
		modelAction = "Model & context"
	}
	files := "Not checked"
	if m.state.modelPrepared {
		files = "Prepared"
	}
	profile := "Optional"
	if !m.state.profile.CapturedAt.IsZero() {
		profile = "Saved " + m.state.profile.CapturedAt.Local().Format("02 Jan 15:04")
	}

	// A long address gets its own line instead of moving all shortcuts.
	const minWidth = len("Local network")
	valueWidth := max(minWidth, lipgloss.Width(controller))
	if valueWidth > 24 {
		valueWidth = minWidth
	}
	row := func(label, value, shortcut string) string {
		line := m.styles.muted.Render(fmt.Sprintf("%-12s", label)) + value
		if shortcut == "" {
			return line
		}
		if gap := valueWidth - lipgloss.Width(value); gap >= 0 {
			return line + strings.Repeat(" ", gap+2) + shortcut
		}
		return line + "\n" + shortcut
	}
	return strings.Join([]string{
		row("Controller", controller, hint),
		row("Model", model, m.shortcut("M", modelAction)),
		row("Context", m.state.contextLabel(), ""),
		row("Files", files, ""),
		row("Profile", profile, ""),
	}, "\n")
}

func (m *screen) reviewSettings() string {
	mode := "Local network"
	if m.state.network == app.Local {
		mode = "This device only"
	} else if m.state.network == app.Remote {
		mode = "Remote"
	}
	out := m.styles.muted.Render("Model       ") + cleanText(modelName(m.state.cfg.Model))
	out += "\n" + m.styles.muted.Render("Context     ") + m.state.contextLabel()
	out += "\n" + m.styles.muted.Render("Connection  ") + mode
	if address := m.agentController(); address != "" && m.state.network != app.Local {
		out += "\n" + m.styles.muted.Render("Agent link  ") + cleanText(address)
	}
	if m.state.modelPrepared {
		out += "\n" + m.styles.muted.Render("Model file  ") + m.styles.ready.Render("Prepared")
	}
	return out
}

func (m *screen) modelFilesView() string {
	d := m.state.download
	return m.heading("Model files", cleanText(modelName(m.state.cfg.Model))) + "\n\nMica verifies your local copy. It downloads the model only if missing.\n\n" +
		m.detailGroup("", [][2]string{
			{"Model ID", d.ID},
			{"Size", fmt.Sprintf("%s (%d bytes)", setup.FormatModelSize(d.SizeBytes), d.SizeBytes)},
			{"Source", d.URL},
			{"Save to", d.Path},
		})
}

func (m *screen) idleWorkspace(budget int) string {
	footer := "/ Commands · Ctrl-C Exit"
	gap := "\n"
	if m.roomy() {
		footer = "/ Commands · F3 Roles · Ctrl-C Exit"
		gap = "\n\n"
	}
	title := m.heading("Agent workspace", "Stopped")
	if m.state.step == reviewStep {
		step := "3 of 3"
		if m.state.manualModel {
			step = "2 of 2"
		}
		title = m.heading("Review setup", step+" · Stopped")
		footer = "Esc Back · / Commands · Ctrl-C Exit"
	}
	out := title + gap + m.workspaceSettings()
	primary := m.styles.selected.Bold(true)
	switch {
	case m.state.phase == awaitingConsent:
		status := "Download needed"
		if m.state.localModel {
			status = "Local copy found"
		}
		out += gap + m.styles.strong.Render(status) + m.styles.muted.Render(" · "+setup.FormatModelSize(m.state.download.SizeBytes))
		if m.roomy() {
			if m.state.localModel {
				out += "\nMica will verify your copy for this version.\nIt downloads a model only if the file is missing."
			} else {
				out += "\nMica will download the model over HTTPS and verify it."
			}
		}
		footer = primary.Render(" Y Prepare model ") + " · D File details · Esc Back"
	case m.state.needsEnrolment():
		out += gap + primary.Render(" [Enter] Join a Controller ")
		out += "\n" + cleanText(m.state.enrolment.problem)
	case m.state.modelPrepared && m.state.step == reviewStep:
		footer = primary.Render(" S Start serving ") + " · V Test startup · Esc Back · / Commands"
	case m.state.modelPrepared:
		out += gap + primary.Render(" [S] Start serving ") + "  " + m.shortcut("V", "Test startup")
	default:
		out += gap + primary.Render(" [Enter] Prepare files ")
		if m.roomy() {
			out += "  " + m.styles.muted.Render("Downloads need your approval.")
		}
		footer = "[S] Start with prepared files · " + footer
	}
	if m.state.startupVerified {
		out += "\n" + m.styles.ready.Render("✓ Startup verified this session")
	}
	if warning := m.pressureWarning(); warning != "" {
		out += "\n" + warning
	}
	if m.state.notice != "" {
		out += "\n" + cleanText(m.state.notice)
	}
	if m.notice != "" {
		out += "\n" + m.styles.waiting.Render(cleanText(m.notice))
	}
	if m.state.profileNotice != "" {
		out += "\n" + cleanText(m.state.profileNotice)
	}
	return m.homeMenu(out, footer, budget)
}

func (m *screen) liveAgentView(budget int) string {
	name := ""
	if m.state.agent.WorkerID != "" {
		name = m.styles.accent.Bold(true).Render(agentName(m.state.agent.WorkerID))
	}
	// Keep the serving state close to the Agent name in wide terminals.
	width := min(m.contentWidth(), 76)
	inner := width
	if m.roomy() {
		inner -= 4 // Card border and padding.
	}
	out := spread(name, m.agentChip(), inner) + "\n" + m.agentStatusView() + "\n" + m.styles.muted.Render("Model    "+cleanText(modelName(m.state.cfg.Model))+" · "+m.state.contextLabel())
	if m.state.phase == running && m.state.agent.Membership.Registered {
		out += "\n" + m.requestActivity(false)
	}
	if m.roomy() {
		out = m.styles.border.Width(width).Padding(0, 1).Render(out)
	}
	if note := m.state.contextNote(); note != "" {
		out += "\n" + m.styles.muted.Render(note)
	}
	if m.state.agent.Report != nil && m.state.agent.Report.LastError != "" {
		out += "\n" + m.styles.failure.Render(cleanText(m.state.agent.Report.LastError)) + "\n/stop, then /port to change the runtime port. /doctor shows details."
	}
	if m.state.phase == running && !m.state.agent.Membership.Registered && m.state.agent.Membership.Problem == "" && m.state.discoveryProblem != "" {
		out += "\n" + m.styles.failure.Render(cleanText(m.state.discoveryProblem))
	}
	if m.state.notice != "" {
		out += "\n" + m.styles.waiting.Render(cleanText(m.state.notice))
	}
	if m.notice != "" {
		out += "\n" + m.styles.waiting.Render(cleanText(firstLine(m.notice)))
	}
	footer := "/ Commands · Ctrl-C Exit"
	if m.state.operationBusy && m.state.phase != running {
		footer = "/cancel Cancel · / Commands · Ctrl-C Cancel"
	}
	if m.state.network != app.Local && len(m.state.candidates) > 1 && !m.state.agent.Membership.Registered {
		out += "\nChoose a Controller (↑/↓, Enter):"
		start := max(0, m.selection-1)
		if !m.roomy() {
			start = m.selection
		}
		for i := start; i < min(len(m.state.candidates), start+2); i++ {
			c := m.state.candidates[i]
			prefix := "  "
			if i == m.selection {
				prefix = "› "
			}
			line := prefix + cleanText(c.Hostname) + " · " + cleanText(c.Address)
			if i == m.selection {
				line = m.styles.selected.Render(line)
			}
			out += "\n" + line + "\n" + m.styles.muted.Render(cleanText(c.InstanceID))
		}
	}
	if m.state.phase == running {
		if m.state.network == app.Remote {
			footer = m.shortcut("A", "API details") + " · " + footer
		}
		switch {
		case m.state.agent.Membership.Registered && m.roomy():
			out += "\n\n" + m.styles.muted.Render("Leave this terminal open. Use /status for details or /stop to stop serving.")
		case !m.state.agent.Membership.Registered && len(m.state.candidates) == 0:
			if command := m.peerCommand(); command != "" {
				where := "On the Controller device, run"
				if m.state.network == app.Local {
					where = "In a second terminal, run"
				}
				out += "\n" + where + "\n" + m.commandExample(command)
				if m.state.network == app.LAN {
					out += "\nIf asked, choose Local network (LAN)."
				}
			} else if m.state.network == app.Remote {
				if m.state.agent.Membership.Problem == "" {
					out += "\nOpening an outbound session. Use /status for details."
				}
			} else {
				out += "\nCheck the Controller at " + cleanText(m.state.cfg.ControllerAddress) + ". Use /controller for connection options."
			}
		}
	}
	return m.homeMenu(out, footer, budget)
}

// modelName keeps the home card compact. /status shows the exact API model ID.
func modelName(id string) string {
	if model, ok := config.LookupModel(id); ok {
		return model.Name
	}
	return id
}

// agentChip sums up in one word whether this Agent serves requests now.
func (m *screen) agentChip() string {
	label, style := m.phaseLabel(), m.styles.waiting
	if r := m.state.agent.Report; m.state.phase == running {
		label = "Starting"
		switch {
		case r == nil:
		case r.RuntimeState == meshv1.RuntimeState_RUNTIME_STATE_UNHEALTHY:
			label = "Failed"
		case r.Active:
			label, style = "Busy", m.styles.accent
		case r.PauseReason != "":
			label = "Paused"
		case r.RuntimeState == meshv1.RuntimeState_RUNTIME_STATE_READY && m.state.agent.Membership.Registered:
			label, style = "Serving", m.styles.ready
		case r.RuntimeState == meshv1.RuntimeState_RUNTIME_STATE_READY:
			label = "Waiting"
		}
	}
	if label == "Failed" {
		style = m.styles.failure
	}
	return style.Render("● " + label)
}

// diagnosisView marks each /doctor check line and indents its detail and
// action under it. Other text passes through unchanged.
func (m *screen) diagnosisView(text string) string {
	marks := []struct {
		suffix, mark string
		style        lipgloss.Style
	}{{" · passed", "✓", m.styles.ready}, {" · failed", "✗", m.styles.failure}, {" · not checked", "–", m.styles.muted}}
	var out []string
	under := 0 // Detail and action rows that follow a check line.
	for _, line := range strings.Split(text, "\n") {
		marked := false
		for _, k := range marks {
			if strings.HasSuffix(line, k.suffix) {
				out, marked, under = append(out, k.style.Render(k.mark)+" "+line), true, 2
				break
			}
		}
		switch {
		case marked:
		case under > 0:
			style := lipgloss.NewStyle() // The action row.
			if under == 2 {
				style = m.styles.muted // The detail row.
			}
			under--
			for _, row := range wrapRows(line, m.contentWidth()-2) {
				if row != "" {
					out = append(out, "  "+style.Render(row))
				}
			}
		case line != "":
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

func (m *screen) agentController() string {
	if address := m.state.agent.Membership.ControllerAddress; address != "" {
		return address
	}
	if m.state.network == app.Remote {
		if m.state.agent.Endpoint != "" {
			return m.state.agent.Endpoint
		}
		return m.state.enrolment.info.Address
	}
	return m.state.cfg.ControllerAddress
}

func (m *screen) requestActivity(details bool) string {
	r := m.state.agent.Requests
	count, last := "None finished yet", ""
	if r.Finished > 0 {
		count = fmt.Sprintf("%d of %d successful", r.Succeeded, r.Finished)
		last = r.LastResult.String() + " · " + duration(r.LastDuration) + " · " + r.LastEnd.Local().Format("15:04:05")
	}
	if !details {
		out := "Requests  " + count
		if r.Finished != 0 {
			out += "\nLast      " + last
		}
		return out
	}
	rows := [][2]string{{"Finished", count}}
	if id := m.state.agent.Report.GetActiveRequestId(); id != "" {
		rows = append(rows, [2]string{"Active request", id})
	}
	if r.Finished != 0 {
		rows = append(rows, [2]string{"Last result", last}, [2]string{"Last request ID", r.LastID})
	}
	return m.detailGroup("Requests since start", rows)
}

func (m *screen) agentDetails() string {
	endpoint := m.state.agent.Endpoint
	if endpoint == "" {
		endpoint = m.listener()
	}
	controller := m.agentController()
	if controller == "" {
		controller = "Not selected"
	}
	connections := [][2]string{{"Agent listen", endpoint}, {"Controller address", controller}}
	if m.state.network == app.Remote {
		info := m.state.enrolment.info
		connections = [][2]string{{"Outbound session", controller}}
		if info.Address != "" && info.Address == controller {
			api := info.APIBaseURL
			if api == "" {
				api = "Ask the owner for the HTTPS base URL"
			}
			connections = append(connections, [2]string{"Application API", api}, [2]string{"Credential expiry", info.ExpiresAt.Local().Format("02 Jan 2006")})
		} else if m.state.needsEnrolment() {
			connections = append(connections, [2]string{"Enrolment", m.state.enrolment.problem + " Use /enrol."})
		}
	}
	connections = append(connections, [2]string{"Runtime address", fmt.Sprintf("127.0.0.1:%d", m.state.cfg.RuntimePort)})
	out := m.detailGroup("Connections", connections) + "\n\n" +
		m.detailGroup("Model", [][2]string{{"Model ID", m.state.cfg.Model}, {"Context", m.state.contextLabel()}})
	var identity [][2]string
	if m.state.agent.WorkerID != "" || m.state.agent.Hostname != "" {
		identity = [][2]string{{"Name", agentName(m.state.agent.WorkerID)}, {"Host", m.state.agent.Hostname}, {"Agent ID", m.state.agent.WorkerID}}
	}
	if info := m.state.enrolment.info; info.EnrolmentID != "" && info.Address == controller {
		identity = append(identity, [2]string{"Enrolment ID", info.EnrolmentID})
	}
	if len(identity) > 0 {
		out += "\n\n" + m.detailGroup("Identity", identity)
	}
	out += "\n\n" + m.detailGroup("Serving rules", [][2]string{{"Mains only", onOff(m.state.cfg.MainsOnly)}, {"Pause during use", onOff(m.state.cfg.PauseOnUse)}})
	return out
}

func onOff(enabled bool) string {
	if enabled {
		return "On"
	}
	return "Off"
}

// labelWidth fits the longest detail label, "Controller endpoint".
const labelWidth = 19

// detailGroup aligns values in one column. Wrapped values stay in that column
// when the terminal leaves room for it; an empty title omits the heading.
func (m *screen) detailGroup(title string, fields [][2]string) string {
	var lines []string
	if title != "" {
		lines = append(lines, m.styles.accent.Bold(true).Render(strings.ToUpper(title)))
	}
	indent := strings.Repeat(" ", labelWidth+2)
	valueWidth := m.contentWidth() - len(indent)
	for _, field := range fields {
		value := cleanText(field[1])
		if valueWidth >= 20 {
			rows := strings.Split(lipgloss.NewStyle().Width(valueWidth).Render(value), "\n")
			for i := range rows {
				rows[i] = strings.TrimRight(rows[i], " ")
			}
			value = strings.Join(rows, "\n"+indent)
		}
		lines = append(lines, m.styles.muted.Render(fmt.Sprintf("%-*s  ", labelWidth, field[0]))+value)
	}
	return strings.Join(lines, "\n")
}

// completion summarizes a finished answer. "stop" is the normal finish, so only
// a token-limit finish is named. Speed counts tokens after the first text.
func completion(r record) string {
	out := "Complete"
	if r.first > 0 {
		out += " · First text " + duration(r.first)
	}
	out += " · Total " + duration(r.total)
	if r.outputTokens > 0 {
		unit := "tokens"
		if r.outputTokens == 1 {
			unit = "token"
		}
		out += fmt.Sprintf(" · %d %s", r.outputTokens, unit)
		if generation := r.total - r.first; r.first > 0 && r.outputTokens > 1 && generation > 0 {
			out += fmt.Sprintf(" · %.0f tok/s", float64(r.outputTokens-1)/generation.Seconds())
		}
	}
	if r.finish == "length" {
		out += " · Stopped at the token limit"
	}
	return out
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

func (m *screen) preparationView() string {
	p := m.state.progress
	switch p.Phase {
	case setup.Downloading:
		if p.TotalBytes > 0 {
			fraction := min(1.0, max(0.0, float64(p.CompletedBytes)/float64(p.TotalBytes)))
			return m.styles.accent.Render(fmt.Sprintf("Downloading · %d%% · %.1f / %.1f MB", int(fraction*100), float64(p.CompletedBytes)/1e6, float64(p.TotalBytes)/1e6)) + "\n" + m.progress.ViewAs(fraction)
		}
		return m.styles.waiting.Render("Downloading · " + m.activity())
	case setup.Verifying:
		return m.styles.waiting.Render("Verifying files · " + m.activity())
	case setup.Saving:
		return m.styles.waiting.Render("Saving files · " + m.activity())
	case setup.Complete:
		return m.styles.ready.Render("Files verified")
	default:
		return m.styles.waiting.Render("Checking files · " + m.activity())
	}
}
