package terminal

import (
	"fmt"
	"net/netip"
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
		if m.state.network == app.Local {
			title += "  " + m.styles.muted.Render("Local")
		} else if m.state.network == app.Remote {
			title += "  " + m.styles.muted.Render("Remote")
		} else if !m.state.canChooseLocal || m.state.phase == running {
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
			controls = "↑/↓ Select · Enter Choose · Esc Back · PgUp/PgDn Details"
		}
		body = m.panel(m.modelView(), controls, budget)
	case m.panelKind == apiPanel:
		body = m.panel(m.apiView(), m.panelControls(), budget)
	case m.panelKind == statusPanel:
		body = m.panel(m.statusView(), m.panelControls(), budget)
	case m.panelKind == agentsPanel:
		body = m.panel(m.agentsView(), m.panelControls(), budget)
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
	case m.state.phase == choosingNetwork:
		choices := m.state.interfaces
		text := m.section("Network access")
		footer := "L Start on LAN"
		if len(choices) == 0 {
			text += "\n" + cleanText(m.state.notice)
			footer = "Enter Check LAN again"
		} else {
			text += "\nListen: " + cleanText(m.listener()) + "\nUse a trusted LAN. Mesh traffic is unencrypted.\n"
			if len(choices) > 1 {
				footer = "↑/↓ Select · " + footer
			}
		}
		if m.state.canChooseLocal {
			footer = "M This Mac only · " + footer
		}
		footer += " · F3 Roles"
		start := max(0, m.selection-1)
		end := min(len(choices), start+max(1, budget-5))
		for i := start; i < end; i++ {
			prefix := "  "
			if i == m.selection {
				prefix = "› "
			}
			line := prefix + cleanText(choices[i].Name) + "  " + cleanText(choices[i].IPv4)
			if i == m.selection {
				line = m.styles.selected.Render(line)
			}
			text += line + "\n"
		}
		body = m.panel(text, footer, budget)
	case m.state.phase == awaitingConsent:
		d := m.state.download
		text := m.section("Prepare Agent files") + "\nAgent reuses a verified model file. It downloads the file over HTTPS only if it is missing or does not match.\n\n" +
			m.detailGroup("", [][2]string{{"Model", d.ID}, {"Size", fmt.Sprintf("%.1f MB (%d bytes)", float64(d.SizeBytes)/1e6, d.SizeBytes)}, {"Source", d.URL}, {"Store", d.Path}})
		// Consent must show the entire source/destination. A short terminal scrolls
		// this panel with PgUp/PgDn; consent controls remain outside the viewport.
		body = m.panel(text, "PgDn Details · Y Prepare · N Back", budget)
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

// windowTitle names the role, so two terminals on one Mac are easy to tell apart.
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
	foot := m.controlsView(footer)
	if m.panelKind != homePanel {
		foot = m.detailFooter(footer)
	}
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

func (m *screen) card(content string) string {
	return m.styles.border.Width(m.contentWidth()).Padding(0, 1).Render(content)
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
	footer := m.controlsView(controls)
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
		prefix, style := "  ", m.styles.strong
		border := m.styles.muted
		if i == m.selection {
			prefix, style = "› ", m.styles.selected.Bold(true)
			border = m.styles.accent
		}
		name := style.Render(prefix + role.name)
		if m.roomy() {
			rail := border.Render("│")
			text += "\n\n" + rail + " " + name + "\n" + rail + "   " + m.styles.muted.Render(role.detail)
		} else {
			text += "\n" + name + m.styles.muted.Render("  ·  "+role.short)
		}
	}
	if m.state.notice != "" {
		text += "\n" + m.styles.failure.Render(cleanText(m.state.notice))
	}
	return m.homeMenu(text, "↑/↓ Select · Enter Open · F1 Help · Ctrl-C or q Exit", budget)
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
func (m *screen) cleanupNotice() string {
	if m.forgottenCleanup {
		return "Cleanup unconfirmed for an earlier request."
	}
	for _, r := range m.records {
		if r.cleanup == cleanupUnconfirmed {
			return "Cleanup unconfirmed for an earlier request."
		}
	}
	return ""
}

// controllerLayout shares the actual history height with keyboard paging.
// This keeps every retained line reachable when notices or resize reduce it.
func (m *screen) controllerLayout(budget int) (header, input string, cursor *tea.Cursor, historyRows int) {
	header = m.agentCounts()
	if m.state.phase != running {
		header += " · " + m.statusLabel(m.phaseLabel())
		if m.state.phase != failed {
			header += " " + m.styles.waiting.Render(m.activity())
		}
	}
	// Application developers need the API address first. /status keeps it when
	// a narrow terminal has no room on this line.
	if m.state.apiBaseURL != "" {
		header = spread(header, m.styles.muted.Render("API "+cleanText(m.state.apiBaseURL)), m.contentWidth())
	}
	if len(m.records) == 0 && !m.requestBusy() && m.roomy() && m.height >= 28 {
		header = m.heading("MICA MESH", "Inference, together.") + "\n\n" + header
	}
	header += "\n" + m.styles.muted.Render(spread("Each prompt is a new request.", "/api App setup", m.contentWidth()))
	if notice := m.cleanupNotice(); notice != "" {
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
	if !m.canSubmit() {
		label += " · Waiting for an Agent"
	}
	if r := m.state.request; m.requestBusy() {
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
		if r.cleanup == cleanupChecking {
			label = m.styles.waiting.Render(m.activity() + " Stopping · checking Agent cleanup")
		}
	}
	newline := "Ctrl-J New line"
	if m.shiftEnter {
		newline = "Shift-Enter New line"
	}
	footer := "Enter Send · " + newline + " · / Commands · " + m.exitHint()
	if m.requestBusy() {
		footer = "PgUp History · / Commands · Ctrl-C Cancel request"
	} else if m.state.phase == failed {
		footer = "/retry · /doctor · /roles · / Commands · " + m.exitHint()
	}
	input, cursor = m.editorView(label, m.prompt)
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
	controls := m.controlsView(footer)
	if !strings.Contains(controls, "\n") && m.state.cfg.Model != "" {
		controls = spread(controls, m.styles.muted.Render(cleanText(m.state.cfg.Model)), m.contentWidth())
	}
	input += "\n" + controls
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
		if addr.String() == "127.0.0.1:50051" {
			return cmd
		}
	}
	return cmd + " --controller-address " + addr.String()
}

func (m *screen) showAgentHandoff() bool {
	return m.state.role == config.RoleController && m.state.phase == running && !m.state.statusError &&
		m.state.status != nil && len(m.state.status.Workers) == 0 && capacityFresh(m.state.statusAt, m.state.now) &&
		len(m.records) == 0 && !m.forgottenCleanup && m.prompt.Value() == "" && !m.requestBusy() && m.peerCommand() != ""
}

func (m *screen) controllerView(budget int) (string, *tea.Cursor) {
	if m.showAgentHandoff() {
		where := "On the Agent Mac, run"
		if m.state.network == app.Local {
			where = "In a second terminal, run"
		}
		body := m.section("Waiting for an Agent") + "\n" + where + "\n" + m.styles.accent.Render(m.peerCommand()) +
			"\nUse /setup, then /start. Leave both terminals open."
		if m.roomy() {
			body += "\n\nUse /api to connect an app."
		}
		if m.state.discoveryProblem != "" {
			body += "\n\n" + m.styles.failure.Render(cleanText(m.state.discoveryProblem))
		}
		return m.panel(body, "PgUp/PgDn Details · / Commands · "+m.exitHint(), budget), nil
	}
	header, input, cursor, room := m.controllerLayout(budget)
	prefix := header
	if room > 0 {
		rows := m.transcriptRows(room, room+m.scroll)
		if len(rows) == 0 {
			rows = []string{""}
			if m.roomy() {
				rows = m.welcomeRows()
			}
		}
		end := max(1, len(rows)-min(m.scroll, max(0, len(rows)-1)))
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
	case idle, enrolling, checkingRemote, profiling, checking, preparing, failed:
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
	out += "\n\n" + m.detailGroup("", [][2]string{{"Runtime", "Stopped"}, {"Model", m.agentModel()}})
	footer := "/cancel Cancel · / Commands · Ctrl-C Cancel"
	if m.state.phase == failed {
		footer = "/retry · /doctor · /roles · / Commands · Ctrl-C Exit"
	}
	return m.homeMenu(out, footer, budget)
}

func (m *screen) shortcut(key, label string) string {
	return m.styles.accent.Bold(true).Render("["+key+"]") + " " + m.styles.accent.Render(label)
}

// Keep the keys next to their settings even on a very wide terminal.
func (m *screen) workspaceSettings() string {
	controller, hint := "Local network", ""
	switch m.state.network {
	case app.Local:
		controller = "This Mac only"
	case app.Remote:
		controller = "Not enrolled"
		if address := m.state.enrolment.info.Address; address != "" {
			controller = cleanText(address)
			hint = m.shortcut("A", "App setup")
		}
	case app.LAN:
		hint = m.shortcut("R", "Use a remote Controller")
		if m.state.canChooseLocal {
			controller = "This Mac or LAN"
		}
	}
	model := cleanText(m.agentModel())
	if !m.roomy() {
		var lines []string
		if hint != "" {
			lines = append(lines, hint)
		}
		if m.state.enrolment.info.Address != "" && lipgloss.Width(controller) <= m.contentWidth() {
			lines = append(lines, m.styles.muted.Render(controller))
		}
		return strings.Join(append(lines, m.shortcut("M", "Model")+m.styles.muted.Render(" · "+model)), "\n")
	}

	modelAction := "Change model"
	if m.state.manualModel {
		modelAction = "Model details"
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
	const minWidth = len("This Mac or LAN")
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
		row("Files", files, ""),
		row("Profile", profile, ""),
	}, "\n")
}

func (m *screen) idleWorkspace(budget int) string {
	footer := "/ Commands · Ctrl-C Exit"
	gap := "\n"
	if m.roomy() {
		footer = "/ Commands · F3 Roles · Ctrl-C Exit"
		gap = "\n\n"
	}
	out := m.heading("Agent workspace", "Stopped") + gap + m.workspaceSettings() + gap
	primary := m.styles.selected.Bold(true)
	switch {
	case m.state.needsEnrolment():
		out += primary.Render(" [Enter] Join a Controller ")
		out += "\n" + cleanText(m.state.enrolment.problem)
	case m.state.modelPrepared:
		out += primary.Render(" [S] Start serving ")
	default:
		out += primary.Render(" [Enter] Prepare files ")
		if m.roomy() {
			out += "  " + m.styles.muted.Render("Downloads need your approval.")
		}
		footer = "[S] Start with prepared files · " + footer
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
	inner := m.contentWidth()
	if m.roomy() {
		inner -= 4 // Card border and padding.
	}
	out := spread(name, m.agentChip(), inner) + "\n" + m.agentStatusView() + "\n" + m.styles.muted.Render("Model    "+cleanText(m.agentModel()))
	if m.state.phase == running && m.state.agent.Membership.Registered {
		out += "\n" + m.requestActivity(false)
	}
	if m.roomy() {
		out = m.card(out)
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
			footer = "A App setup · " + footer
		}
		switch {
		case m.state.agent.Membership.Registered && m.roomy():
			out += "\n\n" + m.styles.muted.Render("Leave this terminal open. Use /status for details or /stop to stop serving.")
		case !m.state.agent.Membership.Registered && len(m.state.candidates) == 0:
			if command := m.peerCommand(); command != "" {
				where := "On the Controller Mac, run"
				if m.state.network == app.Local {
					where = "In a second terminal, run"
				}
				out += "\n" + where + "\n" + m.styles.accent.Render(command)
			} else if m.state.network == app.Remote {
				if m.state.agent.Membership.Problem == "" {
					out += "\nOpening an outbound session. Use /status for details."
				}
			} else {
				out += "\nCheck the Controller at " + cleanText(m.state.cfg.ControllerAddress) + ". Use /controller for connection options."
			}
		}
	}
	if lipgloss.Height(m.wrap(out))+lipgloss.Height(m.controlsView(footer)) > budget {
		footer = "PgUp/PgDn Details · " + footer
	}
	return m.panel(out, footer, budget)
}

// agentModel keeps the home card compact. /status shows the exact API model ID.
func (m *screen) agentModel() string {
	if model, ok := config.LookupModel(m.state.cfg.Model); ok {
		return model.Name
	}
	return m.state.cfg.Model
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
		m.detailGroup("Model", [][2]string{{"Model ID", m.state.cfg.Model}})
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
