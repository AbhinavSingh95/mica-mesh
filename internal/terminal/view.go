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
		} else if !m.state.canChooseLocal || m.state.phase == running {
			title += "  " + m.styles.muted.Render("LAN")
		}
	} else {
		title += m.styles.muted.Render(" · " + cleanText(m.state.version))
	}
	if m.width < 40 || m.height < 12 {
		return m.frame(title+"\nResize to at least 40 × 12.\nCtrl-C Cancel or exit · F1 Help", nil)
	}
	budget := m.height - 4 // One top/bottom padding row, title and separator.
	var body string
	var cursor *tea.Cursor
	switch {
	case m.menu:
		body, cursor = m.commandMenuView(budget)
	case m.panelKind == helpPanel:
		body = m.panel(m.helpView(), "PgUp/PgDn Scroll · / Commands · Esc Back · Ctrl-C Cancel/exit", budget)
	case m.panelKind == diagnosisPanel:
		body = m.panel(m.section("Diagnosis")+"\n"+m.diagnosisStatus()+"\n"+cleanText(m.state.notice)+"\n\n"+cleanText(m.state.diagnosis), "PgUp/PgDn Scroll · / Commands · Esc Back · Ctrl-C Cancel/exit", budget)
	case m.panelKind == profilePanel:
		body = m.panel(m.profileView(), "PgUp/PgDn Scroll · / Commands · Esc Back · Ctrl-C", budget)
	case m.panelKind == modelPanel:
		body = m.panel(m.modelView(), "PgUp/PgDn Scroll · / Commands · Esc Back · Ctrl-C", budget)
	case m.panelKind == statusPanel:
		body = m.panel(m.statusView(), "PgUp/PgDn Scroll · / Commands · Esc Back · Ctrl-C Cancel/exit", budget)
	case m.panelKind == agentsPanel:
		body = m.panel(m.agentsView(), "PgUp/PgDn Scroll · / Commands · Esc Back · Ctrl-C Cancel/exit", budget)
	case m.panelKind == logsPanel:
		body = m.logsView(budget)
	case m.editing:
		label := "Controller address (HOST:PORT)"
		if m.input == changePort {
			label = "Runtime port (1–65535)"
		}
		body, cursor = m.editorView(label, m.prompt)
		body += "\n" + m.controlsView("Enter Apply · Esc Back")
	case m.state.phase == picking:
		body = m.pickerView(budget)
	case m.state.phase == choosingNetwork:
		choices := m.state.interfaces
		text := m.section("Network access")
		footer := "N Start on LAN"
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
			footer = "L This Mac only · " + footer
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
		text := m.section("Prepare Agent files") + "\nModel: " + cleanText(d.ID) + fmt.Sprintf("\nDownload if missing: %.1f MB over HTTPS\nExact size: %d bytes\n", float64(d.SizeBytes)/1e6, d.SizeBytes) + "Source: " + cleanText(d.URL) + "\nStore: " + cleanText(d.Path) + "\nVerified files need no new download."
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
	if cursor != nil {
		cursor.X += 2
		cursor.Y++
		if cursor.Y < m.height-1 && cursor.X < m.width-2 {
			v.Cursor = cursor
		}
	}
	return v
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

func (m *screen) pickerView(budget int) string {
	text := m.brandView() + m.styles.accent.Bold(true).Render("Choose a role") + "\nOne role per terminal.\n"
	for i, choice := range []struct{ name, description string }{
		{"Controller", "Connect Agents and test inference."},
		{"Agent", "Prepare the model and serve requests."},
	} {
		prefix := "  "
		style := m.styles.muted
		if i == m.selection {
			prefix, style = "› ", m.styles.selected
		}
		line := style.Bold(true).Render(prefix + choice.name)
		if m.roomy() {
			line = m.card(line + "\n  " + choice.description)
		}
		text += "\n" + line
	}
	return m.panel(text, "↑/↓ Select · Enter Open · F1 Help · Ctrl-C or q Exit", budget)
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
	if len(m.records) == 0 && !m.requestBusy() && m.roomy() && m.height >= 28 {
		header = m.brandView() + header
	}
	if m.state.phase != running {
		header += " · " + m.statusLabel(m.phaseLabel())
		if m.state.phase != failed {
			header += " " + m.styles.waiting.Render(m.activity())
		}
	}
	header += "\n" + m.styles.muted.Render("Each prompt is a new request.")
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
	if m.requestBusy() {
		label = m.activity() + " Generating · Ctrl-C Cancel request"
		if m.state.request.cleanup == cleanupChecking {
			label = m.activity() + " Stopping · checking Agent cleanup"
		}
	}
	footer := "Enter Send · Ctrl-J New line · / Commands · Ctrl-C Cancel/exit"
	if m.requestBusy() {
		footer = "PgUp History · / Commands · Ctrl-C"
	} else if m.state.phase == failed {
		footer = "/retry · /doctor · /roles · / Commands · Ctrl-C Exit"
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
		if m.state.discoveryProblem != "" {
			body += "\n\n" + m.styles.failure.Render(cleanText(m.state.discoveryProblem))
		}
		return m.panel(body, "PgUp/PgDn Details · / Commands · Ctrl-C Exit", budget), nil
	}
	header, input, cursor, room := m.controllerLayout(budget)
	response := ""
	for _, r := range m.records {
		prompt := m.styles.accent.Bold(true).Render("› "+r.prompt) + "\n"
		answer := r.response
		if r.omitted {
			answer = omission + answer
		}
		meta := ""
		if r.worker != "" {
			meta = "Agent " + r.worker + " · "
		}
		switch {
		case r.cleanup == cleanupChecking:
			meta += "Stopping · cleanup in progress"
		case r.cleanup == cleanupConfirmed:
			meta += "Canceled · cleanup confirmed"
		case r.cleanup == cleanupUnconfirmed:
			meta += "Canceled · cleanup unconfirmed"
		case !r.done:
			meta += "Generating · " + duration(r.total)
		case r.failure != "":
			meta += "Failed: " + r.failure + " · Send a new prompt to retry."
		default:
			meta += "Complete · " + r.finish + " · First text " + duration(r.first) + " · Total " + duration(r.total)
		}
		style := m.styles.muted
		if r.cleanup == cleanupChecking || r.cleanup == cleanupUnconfirmed {
			style = m.styles.waiting
		} else if r.failure != "" {
			style = m.styles.failure
		}
		if room <= 2 {
			// Put metadata before the answer in a small viewport so new text
			// remains visible. Page Up still reaches every retained field.
			response += prompt + style.Render(meta) + "\n" + answer + "\n"
		} else {
			response += prompt + "\n" + answer + "\n" + style.Render(meta) + "\n\n"
		}
	}
	prefix := header
	if room > 0 {
		if response == "" && m.roomy() {
			response = m.styles.muted.Render("INFERENCE TEST\nSend a prompt to check the mesh.\nYour application supplies its own context.")
			if !m.canSubmit() {
				response = m.styles.muted.Render("Open /agents to check Agent readiness and connection details.")
			}
		}
		lines := strings.Split(m.wrap(strings.TrimSpace(response)), "\n")
		end := max(1, len(lines)-min(m.scroll, max(0, len(lines)-1)))
		start := max(0, end-room)
		response = lipgloss.NewStyle().Height(room).Render(strings.Join(lines[start:end], "\n"))
		prefix += "\n" + response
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
	if m.state.phase == idle || m.state.phase == profiling {
		return m.styles.muted.Render("Runtime  Stopped")
	}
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
	} else if m.state.agent.Membership.ControllerAddress != "" {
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
	if m.state.phase == running && membership != "Connected" {
		memberLine += " " + m.styles.waiting.Render(m.activity())
	}
	return style.Bold(true).Render(runtimeLine) + "\n" + memberLine
}

func (m *screen) agentView(budget int) string {
	if m.state.phase == idle || m.state.phase == profiling {
		out := m.brandView() + m.styles.accent.Bold(true).Render("Agent workspace")
		profile := "Not saved"
		if !m.state.profile.CapturedAt.IsZero() {
			profile = "Saved " + m.state.profile.CapturedAt.Local().Format("02 Jan 15:04")
		}
		model := "Not checked"
		if m.state.modelPrepared {
			model = "Prepared"
		}
		gap := "\n"
		if m.roomy() {
			gap = "\n\n"
		}
		next := "Enter Prepare files (/setup)"
		if m.state.modelPrepared {
			next = "S Start serving (/start)"
		}
		if m.state.phase == profiling {
			next = m.activity() + " Collecting hardware information…"
		} else if m.state.operationBusy {
			next = m.activity() + " Checking local files…"
		}
		out += gap + m.styles.accent.Render(next)
		out += gap + strings.TrimSpace(m.detailGroup("", [][2]string{{"Model", model}, {"Runtime", "Stopped"}, {"Profile", profile}}))
		out += "\n" + m.styles.muted.Render("Use /profile for optional inventory.")
		if m.state.notice != "" {
			out += "\n\n" + cleanText(m.state.notice)
		}
		if m.state.profileNotice != "" {
			out += "\n" + cleanText(m.state.profileNotice)
		}
		if m.notice != "" {
			out += "\n" + cleanText(m.notice)
		}
		footer := "/ Commands · Ctrl-C Exit"
		if m.state.operationBusy {
			footer = "/cancel Cancel · / Commands · Ctrl-C Cancel"
		}
		if lipgloss.Height(m.wrap(out))+lipgloss.Height(m.controlsView(footer)) > budget {
			footer = "PgUp/PgDn Details · " + footer
		}
		return m.panel(out, footer, budget)
	}
	out := m.agentStatusView()
	if m.state.agent.WorkerID != "" {
		out = m.styles.accent.Bold(true).Render(agentName(m.state.agent.WorkerID)) + "\n" + out
	}
	if m.roomy() {
		out = m.card(out)
	}
	if m.state.phase == preparing {
		out += "\n" + m.preparationView()
	}
	if m.state.agent.Report != nil && m.state.agent.Report.LastError != "" {
		out += "\n" + m.styles.failure.Render(cleanText(m.state.agent.Report.LastError)) + "\n/stop, then /port to change the runtime port. /doctor shows details."
	}
	if m.state.phase == running && !m.state.agent.Membership.Registered {
		problem := m.state.agent.Membership.Problem
		if problem == "" {
			problem = m.state.discoveryProblem
		}
		if problem != "" {
			out += "\n" + m.styles.failure.Render(cleanText(problem))
		}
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
	if m.state.phase == failed {
		footer = "/retry · /doctor · /roles · " + footer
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
		switch {
		case m.state.agent.Membership.Registered && m.roomy():
			out += "\n\n" + m.styles.muted.Render("Leave this terminal open to serve requests.")
		case !m.state.agent.Membership.Registered && len(m.state.candidates) == 0:
			if command := m.peerCommand(); command != "" {
				where := "On the Controller Mac, run"
				if m.state.network == app.Local {
					where = "In a second terminal, run"
				}
				out += "\n" + where + "\n" + m.styles.accent.Render(command)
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

func (m *screen) agentDetails() string {
	endpoint := m.state.agent.Endpoint
	if endpoint == "" {
		endpoint = m.listener()
	}
	model := m.state.cfg.Model
	if model == config.Default().Model {
		model = "Qwen2.5 0.5B"
	}
	controller := m.state.agent.Membership.ControllerAddress
	if controller == "" {
		controller = m.state.cfg.ControllerAddress
	}
	if controller == "" {
		controller = "Not selected"
	}
	out := m.detailGroup("Connections", [][2]string{{"Agent listen", endpoint}, {"Runtime address", fmt.Sprintf("127.0.0.1:%d", m.state.cfg.RuntimePort)}, {"Controller address", controller}}) + "\n\n" +
		m.detailGroup("Model", [][2]string{{"Model", model}})
	if m.state.agent.WorkerID != "" || m.state.agent.Hostname != "" {
		out += "\n\n" + m.detailGroup("Identity", [][2]string{{"Name", agentName(m.state.agent.WorkerID)}, {"Host", m.state.agent.Hostname}, {"Agent ID", m.state.agent.WorkerID}})
	}
	return out
}

func (m *screen) detailGroup(title string, fields [][2]string) string {
	out := m.styles.accent.Bold(true).Render(strings.ToUpper(title))
	for _, field := range fields {
		out += "\n" + m.styles.muted.Render(fmt.Sprintf("%-18s  ", field[0])) + cleanText(field[1])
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
