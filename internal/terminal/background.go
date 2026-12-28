package terminal

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/AbhinavSingh95/mica-mesh/internal/app"
	"github.com/AbhinavSingh95/mica-mesh/internal/background"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
)

// BackgroundDetails presents the same live activity in the Agent workspace
// and agent status. An older running Agent reports only the finished count.
func BackgroundDetails(live background.Live) string {
	var rows []string
	if live.WorkerID != "" {
		rows = append(rows, "Agent              "+agentName(live.WorkerID))
	}
	if live.Tokens > 0 {
		rows = append(rows, fmt.Sprintf("Context            %d tokens", live.Tokens),
			fmt.Sprintf("Requests finished  %d", live.Finished))
	}
	if !live.LastEnd.IsZero() {
		rows = append(rows, fmt.Sprintf("Successful         %d", live.Succeeded),
			"Last result        "+requestResult(live.LastResult, live.LastDuration, live.LastEnd))
	}
	return strings.Join(rows, "\n")
}

func (s sessionSnapshot) canBackground() bool {
	return runtime.GOOS == "darwin" && s.role == config.RoleWorker && s.phase == idle &&
		s.modelPrepared && !s.manualModel && !s.manualRuntime && s.network != app.LAN && !s.needsEnrolment()
}

func (s *session) controlBackground(a action) {
	if s.operation != nil || s.process != nil || s.state.role != config.RoleWorker {
		return
	}
	if a.value == "background" {
		if s.state.background != nil || !s.state.canBackground() {
			return
		}
	} else if s.state.background == nil {
		return
	}
	s.operationAction = controlBackground
	s.state.backgroundIssue = ""
	s.operation = make(chan operationResult, 1)
	out, ctx, manage := s.operation, s.roleCtx, s.effects.background
	opts := background.NewSettings(s.options.Config, s.options.Network, a.login)
	s.state.notice = ""
	s.publish()
	go func() {
		status, err := manage(ctx, a.value, opts)
		out <- operationResult{kind: managingBackground, background: status, err: err}
	}()
}

func (s *session) applyBackground(status *background.Status, err error) {
	if err != nil {
		if s.operationAction == chooseRole && s.state.background == nil {
			s.state.notice = cleanText(err.Error())
		} else {
			s.state.backgroundIssue = cleanText(err.Error())
		}
	} else {
		s.state.backgroundIssue = ""
		if status == nil && s.state.background != nil {
			s.state.notice = "Background Agent stopped."
			s.state.modelPrepared = s.state.modelPrepared || s.state.background.Tokens > 0
		}
		s.state.background = status
	}
	s.publish()
}

func (m *screen) backgroundKey(key string) {
	if (m.width < 40 || m.height < 12) && key != "esc" {
		return
	}
	switch strings.ToLower(key) {
	case "pgup":
		m.scroll = max(0, m.scroll-max(1, m.height-10))
	case "pgdown":
		m.scroll += max(1, m.height-10)
	case "esc":
		if m.panelKind != homePanel {
			m.openPanel(homePanel)
		} else {
			m.send(action{kind: returnToPicker})
		}
	case "l":
		if m.panelKind == backgroundPanel {
			m.login = !m.login
		}
	case "enter":
		if m.panelKind == backgroundPanel {
			m.send(action{kind: controlBackground, value: "background", login: m.login})
		}
	case "p":
		if m.panelKind == homePanel {
			actionName := "pause"
			if m.state.background.Paused {
				actionName = "resume"
			}
			m.send(action{kind: controlBackground, value: actionName})
		}
	case "s":
		if m.panelKind == homePanel {
			m.openPanel(stopBackgroundPanel)
		}
	case "y":
		if m.panelKind == stopBackgroundPanel {
			m.send(action{kind: controlBackground, value: "stop"})
		}
	}
}

func (m *screen) backgroundView(budget int) string {
	bg := m.state.background
	gap := "\n"
	if m.roomy() {
		gap = "\n\n"
	}
	var body, controls string
	switch m.panelKind {
	case backgroundPanel:
		if m.roomy() {
			body = m.heading("Run in background", "Keeps running after this terminal closes.") + gap + m.reviewSettings() + gap
			if m.state.cfg.MainsOnly {
				body += "Mains power only\n"
			}
			if m.state.cfg.PauseOnUse {
				body += "Pause during use\n"
			}
		} else {
			body = m.styles.accent.Bold(true).Render("Run in background") + "\n" + cleanText(modelName(m.state.cfg.Model)) + "\n" + cleanText(m.agentController()) + "\n"
		}
		body += m.styles.muted.Render("Start at login") + "  " + m.styles.strong.Render(onOff(m.login))
		if m.login {
			body += "\nStarts each time you sign in."
		} else {
			body += "\nStops when you sign out."
		}
		if m.roomy() {
			if warning := m.pressureWarning(); warning != "" {
				body += "\n" + warning
			}
			body += gap + "Manage with " + m.styles.accent.Render("mica-mesh agent")
		}
		loginAction := "L Enable login"
		if m.login {
			loginAction = "L Disable login"
		}
		controls = "Enter Start · " + loginAction + " · Esc Back"
	case stopBackgroundPanel:
		body = m.heading("Stop background Agent?", cleanText(modelName(bg.Model))) + gap + "Model files stay on this Mac."
		if bg.Login {
			body += "\nStart at login will turn off."
		}
		if bg.Busy {
			body += gap + m.styles.waiting.Render("This will interrupt the current request.")
		}
		controls = "Y Stop Agent · Esc Back"
	default:
		state := bg.State()
		style := m.styles.waiting
		if m.state.backgroundIssue != "" {
			state = "Check status"
		} else if state == "Serving" {
			style = m.styles.ready
		}
		body = m.styles.accent.Bold(true).Render(cleanText(modelName(bg.Model))) + "  " + style.Render("● "+state)
		control := "P Pause"
		if bg.Paused {
			control = "P Resume"
		}
		controls = control + " · S Stop · Esc Roles · Ctrl-C Close"
		if m.state.backgroundIssue != "" {
			break // Do not present the previous connection or activity as current.
		}
		connection := "Connecting"
		if bg.Connected {
			connection = "Connected"
		} else if bg.Problem != "" {
			connection = "Disconnected"
		}
		if bg.Controller != "" {
			connection += " · " + cleanText(bg.Controller)
		}
		body += "\n" + connection
		switch {
		case bg.Problem != "":
			body += gap + m.styles.waiting.Render(cleanText(bg.Problem))
		case bg.Paused && bg.Busy:
			body += gap + "Finishing the current request. New requests are paused."
		case bg.Paused:
			body += gap + "New requests are paused."
		case bg.Reason != "" && bg.Reason != app.OwnerPause:
			body += gap + cleanText(bg.Reason)
		}
		body += gap + "Start at login     " + onOff(bg.Login)
		if details := BackgroundDetails(bg.Live); details != "" {
			body += "\n" + details
		}
		if m.roomy() && state == "Serving" {
			body += gap + "You can close this terminal. Reopen with " + m.styles.accent.Render("mica-mesh agent") + "."
		}
	}
	if m.state.backgroundIssue != "" {
		body += gap + m.styles.waiting.Render(m.state.backgroundIssue)
	}
	if m.state.operationBusy {
		controls = "Updating Agent…"
		if m.panelKind == stopBackgroundPanel {
			controls = "Stopping Agent…"
		}
		if m.panelKind == backgroundPanel {
			controls = "Starting Agent…"
		}
	}
	return m.homeMenu(body, controls, budget)
}
