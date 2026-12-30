package terminal

import (
	"fmt"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/AbhinavSingh95/mica-mesh/internal/app"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/runtime"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
)

func (m *screen) commandMenuView(budget int) (string, *tea.Cursor) {
	input, cursor := m.editorView("Commands · type to filter", m.command)
	footer := m.controlsView("↑/↓ Select · Tab Complete · Enter Open · Esc Back")
	if m.notice != "" {
		footer = m.wrap(m.styles.waiting.Render(cleanText(m.notice))) + "\n" + footer
	}
	room := max(1, budget-lipgloss.Height(input)-lipgloss.Height(footer))
	matches := m.matchingCommands()
	rows := 1
	if m.width < 70 {
		rows = 2
	}
	count := min(7, max(1, room/rows))
	selected := min(m.menuSelection, max(0, len(matches)-1))
	start := max(0, selected-count+1)
	var lines []string
	for i := start; i < min(len(matches), start+count); i++ {
		c := matches[i]
		style := m.styles.muted
		prefix := "  "
		if i == selected {
			style, prefix = m.styles.selected, "› "
		}
		detail := c.description
		if c.unavailable != "" {
			detail = c.unavailable
		}
		parts := [][2]string{{fmt.Sprintf("%s%-13s", prefix, "/"+c.name), " " + detail}}
		if rows == 2 {
			parts = [][2]string{{prefix + "/" + c.name, ""}, {"", "  " + detail}}
		}
		width := m.contentWidth()
		for _, part := range parts {
			// Menu descriptions are summaries; full help remains scrollable.
			row := style.Width(width).MaxWidth(width).MaxHeight(1).Render(part[0] + part[1])
			if i != selected && c.unavailable == "" {
				row = lipgloss.NewStyle().MaxWidth(width).MaxHeight(1).Render(m.styles.accent.Render(part[0]) + m.styles.muted.Render(part[1]))
			}
			lines = append(lines, row)
		}
	}
	if len(matches) == 0 {
		lines = []string{m.styles.waiting.Render("No matching command. Esc returns to your draft.")}
	}
	list := lipgloss.NewStyle().Height(room).AlignVertical(lipgloss.Bottom).Render(m.wrap(strings.Join(lines, "\n")))
	if cursor != nil {
		cursor.Y += lipgloss.Height(list)
	}
	return list + "\n" + input + "\n" + footer, cursor
}

func (m *screen) helpView() string {
	text := m.section("Help") + "\n\nRun one role in each terminal.\nController routes requests. Agent runs the model.\nUse mica-mesh connect in another terminal to test the API.\n\nType / to find a command. Use ↑/↓, Tab and Enter.\n"
	if m.state.role == config.RoleController && m.state.step != noGuide {
		text = m.section("Controller access") + "\n\nEnter starts local access. Use Private LAN to invite Agents. Choose an address and press L, then P for Pairing.\n" +
			"Agents provide the models. Use /agents to connect one.\n"
	}
	if m.state.role == config.RoleWorker {
		text = m.section("Help") + "\n\nAgent opens stopped. Type / to find a command.\n"
		if m.state.choosingSetup() {
			text += "Choose the model to run on this Mac. Match the model your app requests.\n" +
				"At model selection, P saves a local hardware profile. This is optional.\n" +
				"Memory estimates include runtime buffers and context. ! marks models with limited memory.\n" +
				"Choose where the Controller runs. It sends requests to this Agent.\n" +
				"Use Private LAN or remote for an encrypted link. Open LAN is unencrypted.\n" +
				"Use a saved credential or an invitation from a trusted owner.\n" +
				"Press Enter to continue or Esc to go back.\n"
		} else if m.state.enrolment.info.PrivateLAN {
			text += "Run mica-mesh connect on the Controller device. Use /status to check your enrolment ID.\n"
		} else if m.state.network == app.Remote {
			text += "Use /enrol once with an invitation file from the owner.\nPress A for API details. Use /status for the last request ID.\n"
		} else if m.state.network == app.LAN {
			text += "Press R to use a saved remote Controller or join with an invitation.\n"
		}
		if m.state.phase == awaitingConsent && m.state.step == reviewStep {
			text += "Press D for the size, source and destination. Esc closes the details.\nY prepares the model. Esc goes back to the connection choice.\n"
		} else if !m.state.choosingSetup() {
			text += "Press M to inspect the model. Use /setup to prepare the files.\nAfter setup, V tests startup and stops. S starts serving. /stop keeps your files.\n/profile saves optional hardware information.\n"
			if m.state.canBackground() {
				text += "B reviews background serving. Start at login is optional.\n"
			}
		}
	}
	text += "\n" + m.section("Commands")
	for _, c := range m.commands() {
		text += "\n" + m.styles.accent.Render(fmt.Sprintf("/%-11s", c.name)) + " " + c.description
	}
	keys := [][2]string{{"Ctrl-C", "Cancel active work. In a running role, press twice to exit."}, {"PgUp/PgDn", "Scroll details"}, {"F1", "Help"}, {"F2", "Doctor"}, {"F3", "Roles"}, {"F5", "Retry"}}
	if m.state.role == config.RoleController && m.state.phase == running {
		keys = append([][2]string{{"A", "Agents"}, {"U", "Usage"}, {"L", "Logs"}}, keys...)
	}
	if m.state.role == config.RoleWorker && !m.state.choosingSetup() {
		keys = append(keys, [2]string{"F4", "Controller address"}, [2]string{"F6", "Runtime port"})
	}
	text += "\n\n" + m.section("Keys")
	for _, k := range keys {
		text += "\n" + m.styles.accent.Render(fmt.Sprintf("%-11s", k[0])) + "  " + k[1]
	}
	return text
}

func (m *screen) statusView() string {
	out := m.section("Status") + "\n" + m.diagnosisStatus()
	if m.notice != "" {
		out += "\n\n" + cleanText(m.notice)
	}
	if m.state.role == config.RoleWorker {
		if m.state.phase == running && (m.state.agent.Requests.Finished != 0 || m.state.agent.Report.GetActive()) {
			out += "\n\n" + m.requestActivity(true)
		}
		out += "\n\n" + m.agentDetails()
		if m.state.profilePath != "" {
			out += "\n\n" + m.detailGroup("Storage", [][2]string{{"Managed directory", filepath.Dir(m.state.profilePath)}})
		}
	} else {
		endpoint := m.state.endpoint
		if endpoint == "" {
			endpoint = m.listener()
		}
		label := "Controller endpoint"
		if m.state.network == app.PrivateLAN {
			label = "Pairing address"
		}
		connections := [][2]string{{label, endpoint}}
		if m.state.apiBaseURL != "" {
			connections = append(connections, [2]string{"Application API", m.state.apiBaseURL})
		}
		out += "\n" + m.agentCounts() + "\n\n" + m.detailGroup("Connections", connections)
		if ids := m.state.modelIDs(); len(ids) > 0 {
			out += "\n\n" + m.section("Models") + "\n" + cleanText(strings.Join(ids, "\n"))
		}
		out += "\nUse /agents for membership and capacity details."
	}
	if m.state.discoveryProblem != "" {
		out += "\n\n" + m.styles.failure.Render(cleanText(m.state.discoveryProblem))
	}
	if m.state.notice != "" {
		out += "\n\n" + cleanText(m.state.notice)
	}
	return out
}

type apiField struct {
	label, key, value string
}

func contextLimits(tokens int) string {
	if tokens <= 0 {
		return "Unknown"
	}
	return fmt.Sprintf("%d tokens · %d KiB input", tokens, runtime.InputByteLimit(tokens)/1024)
}

// Display and copy the same values. Only the application endpoint belongs
// here. The Agent session address and credentials must stay out of the list.
func (s *sessionSnapshot) apiFields() []apiField {
	base := s.apiBaseURL
	if s.network == app.Remote {
		if s.enrolment.info.Address == "" {
			return nil
		}
		base = s.enrolment.info.APIBaseURL
	} else if base == "" {
		return nil
	}
	var fields []apiField
	if base == "" {
		fields = append(fields, apiField{"Base URL", "", "Ask the owner for the HTTPS base URL ending in /v1."})
	} else {
		fields = append(fields, apiField{"Base URL", "B", base})
	}
	ids := s.modelIDs()
	if len(ids) == 0 {
		message := "Waiting for Agents · /agents"
		if s.statusError {
			message = "Status unavailable · /doctor"
		}
		fields = append(fields, apiField{"Models", "", message})
	}
	for i, id := range ids {
		title := "Model ID"
		if tokens := s.modelContext(id); tokens > 0 {
			title += " · " + contextLimits(tokens)
		}
		// A manually configured ID can contain terminal control characters.
		// Never put hidden content or line breaks on the clipboard.
		key := fmt.Sprint(i + 1)
		if id != cleanText(id) || strings.ContainsAny(id, "\n\t") {
			key = ""
		}
		fields = append(fields, apiField{title, key, id})
	}
	if base != "" {
		fields = append(fields, apiField{"Chat completions", "C", base + "/chat/completions"})
	}
	return fields
}

func (m *screen) apiView() string {
	out := m.heading("API details", "OpenAI-compatible")
	if m.state.enrolment.info.PrivateLAN {
		return out + "\n\nApps run on the Controller device. Open /api there."
	}
	fields := m.state.apiFields()
	remote := m.state.network == app.Remote
	if len(fields) == 0 {
		if remote {
			return out + "\n\nUse /enrol with an invitation from the Controller owner."
		}
		return out + "\n\nStart the Controller to see its URL."
	}
	gap := "\n"
	if m.roomy() {
		gap = "\n\n"
	}
	label := m.styles.accent.Bold(true)
	for _, field := range fields {
		out += gap + label.Render(field.label)
		if field.key != "" {
			out += "  " + m.styles.muted.Render("["+field.key+"] Copy")
		}
		out += "\n" + cleanText(field.value)
	}
	if remote {
		out += gap + label.Render("API key") + "  Ask the Controller owner."
	}
	out += gap + m.styles.muted.Render(fmt.Sprintf("Text only · %d output tokens", runtime.MaxOutputTokens))
	if !remote {
		return out
	}
	switch {
	case m.state.phase == idle && m.state.modelPrepared:
		out += gap + "Press Esc, then S to start this Agent."
	case m.agentStopped():
		out += gap + "Finish Agent setup before testing."
	case m.state.agent.Requests.LastID != "":
		out += gap + label.Render("Last request") + "  " + cleanText(m.state.agent.Requests.LastID)
	}
	return out
}

func (m *screen) workerStatus(w *meshv1.WorkerInfo) (label, action string) {
	if m.state.statusError || !capacityFresh(m.state.statusAt, m.state.now) {
		return "Unavailable", "Wait for a current Controller status."
	}
	switch w.State {
	case meshv1.WorkerState_WORKER_STATE_READY:
		model := w.GetModel().GetId()
		if (m.state.cfg.AgentModels || model == m.state.cfg.Model) && eligible(w, model) {
			return "Ready", ""
		}
	case meshv1.WorkerState_WORKER_STATE_PAUSED:
		return "Paused", cleanText(w.GetReport().GetPauseReason())
	case meshv1.WorkerState_WORKER_STATE_BUSY:
		return "Busy", "Wait for the current request and its cleanup to finish."
	case meshv1.WorkerState_WORKER_STATE_STARTING:
		if w.GetReport().GetRuntimeState() == meshv1.RuntimeState_RUNTIME_STATE_STARTING {
			return "Starting", "Wait for the Agent to load its model."
		}
		return "Starting", "Wait for the Controller to confirm Agent health."
	case meshv1.WorkerState_WORKER_STATE_UNHEALTHY:
		if w.LastError != "" && w.LastError != w.GetReport().GetLastError() {
			// The Controller includes the recovery action for its own probe result.
			return "Unhealthy", ""
		}
		return "Unhealthy", "Run /doctor on the Agent."
	case meshv1.WorkerState_WORKER_STATE_UNAVAILABLE:
		return "Expired", "Check the Agent process and its Controller address so it can reconnect."
	}
	return "Unavailable", "Check /status on the Agent."
}

func (m *screen) agentCounts() string {
	ready, busy := 0, 0
	if m.state.status != nil {
		for _, w := range m.state.status.Workers {
			if w == nil {
				continue
			}
			label, _ := m.workerStatus(w)
			switch label {
			case "Ready":
				ready++
			case "Busy":
				busy++
			}
		}
	}
	style := m.styles.ready
	if ready == 0 {
		style = m.styles.waiting
	}
	return style.Render(fmt.Sprintf("Agents  %d ready", ready)) + m.styles.muted.Render(fmt.Sprintf(" · %d busy", busy))
}

func (m *screen) usageView() string {
	r := m.state.counts
	return m.detailGroup("Requests since start", [][2]string{
		{"Active", fmt.Sprint(r.Active)},
		{"Completed", fmt.Sprint(r.Completed)},
		{"Canceled", fmt.Sprint(r.Canceled)},
		{"Failed", fmt.Sprint(r.Failed)},
		{"Peak concurrent", fmt.Sprint(r.Peak)},
	})
}

func (m *screen) agentsView() string {
	out := m.section("Agents") + "\n" + m.agentCounts()
	if m.state.phase != running {
		return out + "\n\nStart the Controller first."
	}
	if m.state.status == nil || m.state.statusError || !capacityFresh(m.state.statusAt, m.state.now) {
		return out + "\n\nWaiting for current Agent status."
	}
	if len(m.state.status.Workers) == 0 {
		out = ""
	}
	for _, w := range m.state.status.Workers {
		if w == nil {
			continue
		}
		label, action := m.workerStatus(w)
		out += "\n\n" + m.styles.accent.Bold(true).Render(agentName(w.WorkerId)) + "  " + m.statusLabel(label)
		out += "\n" + m.detailGroup("", [][2]string{
			{"Host", w.GetHardware().GetHostname()},
			{"Model", w.GetModel().GetId()},
			{"Context", contextLimits(int(w.GetModel().GetContextTokens()))},
			{"Endpoint", w.Endpoint},
			{"Agent ID", w.WorkerId},
		})
		if detail := w.LastError; detail != "" {
			out += "\n" + m.styles.failure.Render(cleanText(detail))
		}
		if action != "" {
			out += "\n" + action
		}
	}
	if m.state.network == app.PrivateLAN {
		return strings.TrimSpace(out + "\n\nUse /pairing to invite an Agent or revoke access.")
	}
	if command := m.peerCommand(); command != "" {
		where := "On the Agent device"
		if m.state.network == app.Local {
			where = "In a second terminal"
		}
		if out != "" {
			out += "\n\n"
		}
		out += m.section(where) + "\n" + m.commandExample(command)
		out += "\nThen use /setup and /start."
	}
	if out == "" {
		return "Waiting for Agents"
	}
	return out
}

// Match a whole request_id field before wrapping. Show the ID once in
// the header so a long ID cannot push the result off a small screen.
func requestLogs(text, id string) string {
	field := "request_id=" + id
	var matches strings.Builder
	for line := range strings.SplitSeq(text, "\n") {
		before, after, ok := strings.Cut(line, field)
		if !ok || (before != "" && !strings.HasSuffix(before, " ")) ||
			(after != "" && !strings.HasPrefix(after, " ")) {
			continue
		}
		matches.WriteString(strings.TrimSuffix(before, " "))
		matches.WriteString(after)
		matches.WriteByte('\n')
	}
	return matches.String()
}

func (m *screen) logsView(budget int) string {
	state := "Live"
	if m.logsPaused {
		state = "Paused"
	}
	hint, back := "Paste request ID to filter", "Esc Back"
	text := m.diagnostics
	if m.logRequest != "" {
		hint, back = "Filtered by request", "Esc Clear filter"
		text = requestLogs(text, m.logRequest)
		if text == "" {
			text = "No match in recent logs."
		} else {
			hint = m.logRequest
		}
	} else if text == "" {
		text = "No session logs yet."
	}
	header := m.wrap(m.section("Logs") + m.styles.muted.Render(" · "+state+"\n"+hint))
	footer := m.detailFooter("PgUp/PgDn Scroll · End Live · / Commands · " + back + " · " + m.exitHint())
	room := max(0, budget-lipgloss.Height(header)-lipgloss.Height(footer))
	if room == 0 {
		return header + "\n" + footer
	}
	lines := strings.Split(m.wrap(strings.TrimSpace(cleanText(text))), "\n")
	end := max(1, len(lines)-min(m.scroll, max(0, len(lines)-room)))
	start := max(0, end-room)
	body := lipgloss.NewStyle().Height(room).Render(strings.Join(lines[start:end], "\n"))
	return header + "\n" + body + "\n" + footer
}

// Keep action feedback outside the scrollable details, including while logs
// are paused. Longer address instructions remain in the status content.
func (m *screen) detailFooter(controls string) string {
	footer := m.controlsView(controls)
	if m.panelKind != homePanel && m.notice != "" && !strings.Contains(m.notice, "\n") {
		footer = m.wrap(m.styles.waiting.Render(cleanText(m.notice))) + "\n" + footer
	}
	return footer
}

// exitHint names what Ctrl-C does now. Active work is canceled first; a
// running role asks for a second press before it exits.
func (m *screen) exitHint() string {
	if m.state.operationBusy || m.state.phase == awaitingConsent {
		return "Ctrl-C Cancel"
	}
	return "Ctrl-C Exit"
}

func (m *screen) panelControls() string {
	return "PgUp/PgDn Scroll · / Commands · Esc Back · " + m.exitHint()
}

// Wrap between hints so a key and its action stay together on narrow screens.
func (m *display) controlsView(controls string) string {
	var lines []string
	line := ""
	for _, hint := range strings.Split(controls, " · ") {
		next := hint
		if line != "" {
			next = line + " · " + hint
		}
		if line != "" && lipgloss.Width(next) > m.contentWidth() {
			lines = append(lines, line)
			line = hint
		} else {
			line = next
		}
	}
	return m.styles.muted.Render(strings.Join(append(lines, line), "\n"))
}

func (m *screen) profileView() string {
	out := m.section("Hardware profile")
	if m.state.phase == profiling {
		out += "\n" + m.activity() + " Collecting and saving hardware information…"
	} else if m.state.profileNotice != "" {
		out += "\n" + cleanText(m.state.profileNotice)
	}
	p := m.state.profile
	if p.Hardware == nil {
		out += "\n\nNo saved profile. Use /profile while the Agent is stopped."
	} else {
		h := p.Hardware
		unknown := "Unknown"
		cpu, cores, ram, gpu, memory := unknown, unknown, unknown, unknown, unknown
		if h.Cpu != nil {
			cpu = *h.Cpu
		}
		if h.CpuCores != nil {
			cores = fmt.Sprint(*h.CpuCores)
		}
		if h.RamBytes != nil {
			ram = fmt.Sprintf("%.1f GiB", float64(*h.RamBytes)/(1<<30))
		}
		if h.Gpu != nil {
			gpu = *h.Gpu
		}
		if h.UnifiedMemory != nil {
			memory = "No"
			if *h.UnifiedMemory {
				memory = "Yes (shared with RAM)"
			}
		}
		out += "\n\n" + m.detailGroup("This Mac", [][2]string{{"Host", h.Hostname}, {"Architecture", h.Architecture}, {"OS", p.OS}, {"CPU", cpu}, {"CPU cores", cores}, {"RAM", ram}, {"GPU", gpu}, {"Unified memory", memory}})
		budget := unknown
		if p.MetalBudgetBytes > 0 {
			budget = fmt.Sprintf("%.1f GiB (shared)", float64(p.MetalBudgetBytes)/(1<<30))
		}
		out += "\n\n" + m.detailGroup("Memory", [][2]string{{"Metal budget", budget}, {"Pressure", m.pressureLabel()}})
		out += "\n\n" + m.detailGroup("Saved record", [][2]string{{"Captured", p.CapturedAt.Local().Format("02 Jan 2006 15:04:05 MST")}, {"File", m.state.profilePath}})
	}
	if m.state.notice != "" {
		out += "\n\n" + cleanText(m.state.notice)
	}
	out += "\n\nHardware inventory only. This is not an inference benchmark."
	if m.state.phase == running {
		out += "\nUse /stop, then /profile to refresh it."
	} else if m.state.step == modelStep {
		out += "\nPress Esc to return to model selection."
	} else {
		out += "\nUse /setup to prepare files or /start to serve."
	}
	return out
}

// A saved profile can preview an automatic choice. Only startup samples the Mac.
func (m *screen) previewContext(model config.ReleaseModel) config.ContextSize {
	if size, ok := model.Context(m.contextTokens); ok {
		return size
	}
	p := m.state.profile
	return model.RecommendedContext(p.Hardware.GetRamBytes(), p.MetalBudgetBytes)
}

func (m *screen) modelChoices() string {
	models := config.ReleaseModels()
	width := 0
	for _, entry := range models {
		width = max(width, lipgloss.Width(entry.Name))
	}
	if m.panelKind == modelPanel {
		width += 5 // Number and current model marker.
	}
	out := m.profileSummary()
	allLikely := true
	var selected modelFit
	for i, entry := range models {
		size := m.previewContext(entry)
		entry.Memory = size.Memory
		fit := estimateFit(m.state.profile, entry.Memory)
		if i == m.modelIndex {
			selected = fit
		}
		allLikely = allLikely && fit == fitLikely
		label := entry.Name
		detail := fmt.Sprintf("%s · %d tokens", entry.Purpose, size.Tokens)
		if len(entry.LargerContexts) > 0 && m.contextTokens == 0 {
			detail = entry.Purpose + " · Auto"
		}
		if m.state.profile.Hardware != nil && entry.Memory.WorkingSetMiB > 0 {
			detail += fmt.Sprintf(" · ~%.1f GiB RAM", float64(entry.Memory.WorkingSetMiB)/1024)
		}
		if m.panelKind == modelPanel {
			label = fmt.Sprintf("%d  %s", i+1, label)
			detail = entry.ID
			if entry.ID == m.state.cfg.Model {
				label += " ✓"
			}
		}
		gap := "  "
		warn := fit == fitTight || fit == fitUnlikely
		if warn && !m.roomy() {
			gap = " ! "
		}
		label = fmt.Sprintf("%-*s%s%s", width, label, gap, m.modelFileLabel(entry))
		if warn && m.roomy() {
			label += "  ! Memory"
		}
		out += m.choice(label, detail, "", i == m.modelIndex)
	}
	model := models[m.modelIndex]
	if len(model.LargerContexts) > 0 {
		label := fmt.Sprintf("%d tokens", m.contextTokens)
		if m.contextTokens == 0 {
			label = "Auto"
			if m.state.profile.Hardware != nil {
				label += fmt.Sprintf(" · ~%d tokens", m.previewContext(model).Tokens)
			} else {
				label += fmt.Sprintf(" · up to %d", model.LargerContexts[len(model.LargerContexts)-1].Tokens)
			}
		}
		out += "\n" + m.styles.accent.Render("←/→ Context  ") + label
	} else if !m.roomy() || m.panelKind == modelPanel {
		out += fmt.Sprintf("\n%s · %d tokens", model.Purpose, model.ContextTokens)
	} else {
		out += "\n"
	}
	return out + "\n" + m.fitSummary(model, selected, allLikely)
}

func (m *screen) modelFileLabel(model config.ReleaseModel) string {
	local, known := m.state.modelFiles[model.ID]
	switch {
	case m.state.modelFiles == nil:
		return setup.FormatModelSize(model.Size)
	case !known:
		return "Check file"
	case local:
		return "Downloaded"
	case !m.roomy():
		return "↓ " + setup.FormatModelSize(model.Size)
	default:
		return "Download " + setup.FormatModelSize(model.Size)
	}
}

func (m *screen) modelView() string {
	state := "Not checked in this session"
	if m.state.modelPrepared {
		state = "Prepared. Runtime readiness is checked at /start."
	}
	out := m.section("Model")
	if m.state.phase == profiling {
		return out + "\n" + m.activity() + " Saving hardware profile…"
	}
	if m.canSelectModel() {
		out = m.modelChoices()
		if m.roomy() {
			out = m.heading("Change model", "Agent stopped") + out
		}
		if m.state.phase == failed {
			out += "\n" + m.styles.failure.Render(cleanText(m.state.notice))
		}
		out += "\n" + m.styles.muted.Render("✓ Current model · Enter to apply")
		preview := config.ReleaseModels()[m.modelIndex]
		preview.Memory = m.previewContext(preview).Memory
		details := [][2]string{
			{"Model", preview.Name},
			{"File size", setup.FormatModelSize(preview.Size)},
			{"Context cache", fmt.Sprintf("%d MiB", preview.Memory.KVCacheMiB)},
			{"Estimated RAM", fmt.Sprintf("%.1f GiB including cache", float64(preview.Memory.WorkingSetMiB)/1024)},
		}
		if budget := m.state.profile.MetalBudgetBytes; budget > 0 {
			details = append(details, [2]string{"Metal", fmt.Sprintf("%.1f of %.1f GiB (shared)", float64(preview.Memory.MetalMiB)/1024, float64(budget)/(1<<30))})
		}
		out += "\n\n" + m.detailGroup("Highlighted model", details)
	}
	out += "\n\n" + m.detailGroup("Current model", [][2]string{{"Model ID", m.state.cfg.Model}, {"Files", state}, {"Context", m.state.contextLabel()}})
	if m.state.startupVerified {
		out += "\n" + m.styles.ready.Render("✓ Startup verified this session")
	}
	if m.state.cfg.ModelPath != "" {
		out += "\n\n" + m.detailGroup("Local files", [][2]string{{"Model path", m.state.cfg.ModelPath}, {"Runtime", m.state.cfg.RuntimeBinary}})
	}
	if m.state.manualModel {
		out += "\nRestart without --model-path to select a managed model."
	} else if m.state.phase == running {
		out += "\nUse /stop before changing the model."
	}
	if m.state.phase == idle {
		out += "\n\n/setup  Prepare and verify model files.\n/start  Start the Agent with prepared files."
	}
	return out
}

func (m *screen) privacyView() string {
	text := m.section("Privacy") + "\n"
	switch {
	case m.state.choosingSetup() || m.state.needsEnrolment():
		text += "Choose this device to keep mesh traffic local. Private LAN and remote Agents use encrypted connections."
	case m.state.network == app.PrivateLAN || m.state.enrolment.info.PrivateLAN:
		text += "Private LAN · Encrypted Agent connection\nBoth devices verify each other. Apps connect on the Controller device."
	case m.state.network == app.Remote:
		text += "Remote · HTTPS for apps, mutual TLS for Agents. Only use invitations from an owner you trust."
	case m.state.network == app.Local:
		text += "This device only · Local processes can use the API without a key."
	default:
		text += m.styles.waiting.Render("Open LAN · No encryption or device verification.") + "\nUse Private LAN to protect requests in transit."
	}
	return text + "\n\nThe Controller and serving Agent can read requests and replies, including code and tool results.\n\nMica does not save chat history. Apps can keep their own history."
}
