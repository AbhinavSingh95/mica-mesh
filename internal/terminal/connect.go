package terminal

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/AbhinavSingh95/mica-mesh/internal/connect"
)

type connectStep uint8

const (
	enterBase connectStep = iota
	enterKey
	chooseModel
	appSettings
	chooseApp
	appGuide
)

type connectJob struct {
	client *connect.Client
	model  string // Empty for discovery.
	stop   chan struct{}
}

type connectResult struct {
	models []connect.Model
	test   connect.Result
	err    error
}

type connectScreen struct {
	display
	step              connectStep
	base, key         string
	models            []connect.Model
	selection, scroll int
	app               string
	page              int
	guide             []connect.Step
	notice            string
	result            connect.Result
	jobs              chan connectJob
	pending           chan struct{}
}

// Connect is a short-lived app client. It owns no mesh role or saved credential.
func Connect(ctx context.Context, base string, c *Console) error {
	if base != "" {
		var err error
		base, err = connect.BaseURL(base)
		if err != nil {
			return err
		}
	}
	jobs := make(chan connectJob, 1)
	m := &connectScreen{display: display{width: 80, height: 24}, base: base, jobs: jobs}
	m.setTheme(true)
	return c.run(ctx, m, func(ctx context.Context, p *tea.Program) error {
		for {
			select {
			case <-ctx.Done():
				return nil
			case job := <-jobs:
				p.Send(job.run(ctx))
			}
		}
	})
}

// The owner joins the HTTP call on both Esc and terminal shutdown.
func (job connectJob) run(parent context.Context) connectResult {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	done := make(chan connectResult, 1)
	go func() {
		var r connectResult
		if job.model == "" {
			r.models, r.err = job.client.Models(ctx)
		} else {
			r.test, r.err = job.client.Test(ctx, job.model)
		}
		done <- r
	}()
	select {
	case r := <-done:
		return r
	case <-job.stop:
		cancel()
		<-done
		return connectResult{err: context.Canceled}
	case <-ctx.Done():
		return <-done
	}
}

func (m *connectScreen) Init() tea.Cmd { return tea.RequestBackgroundColor }

func (m *connectScreen) start(model string) {
	client, err := connect.New(m.base, m.key)
	if err != nil {
		m.notice = err.Error()
		return
	}
	m.notice, m.scroll, m.result = "", 0, connect.Result{}
	m.pending = make(chan struct{}, 1)
	m.jobs <- connectJob{client, model, m.pending}
}

func (m *connectScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = v.Width, v.Height
	case tea.BackgroundColorMsg:
		m.setTheme(v.IsDark())
	case interruptMsg:
		return m, m.escape(true)
	case diagnosticsMsg:
		m.notice = "Input too long. Paste a single value."
	case connectResult:
		m.pending = nil
		m.result = v.test
		if v.err != nil {
			switch {
			case errors.Is(v.err, context.Canceled):
				m.notice = "Canceled. No retry."
			case errors.Is(v.err, context.DeadlineExceeded):
				m.notice = "Timed out. Check the Controller."
			default:
				m.notice = v.err.Error()
			}
			if m.step == enterKey {
				m.key = ""
			}
			if m.step == chooseModel {
				m.models = nil
				m.selection = 0
			}
		} else if v.models != nil {
			// Preserve the selected ID when the Controller reorders its list.
			var selected string
			if len(m.models) > 0 {
				selected = m.models[m.selection].ID
			}
			m.models, m.selection, m.step = v.models, 0, chooseModel
			for i, model := range m.models {
				if model.ID == selected {
					m.selection = i
					break
				}
			}
		}
	case tea.PasteMsg:
		if m.pending != nil {
			break
		}
		value := strings.TrimSpace(v.Content)
		if m.step == enterBase {
			// A mistaken key or invitation paste must never reach the display.
			base, err := connect.BaseURL(value)
			if err != nil {
				m.notice = err.Error()
				break
			}
			m.base, m.notice = base, ""
		} else if m.step == enterKey {
			m.edit("", value)
		}
	case tea.KeyPressMsg:
		key := v.String()
		if key == "ctrl+c" || key == "esc" {
			return m, m.escape(key == "ctrl+c")
		}
		if m.pending != nil || m.width < 40 || m.height < 12 || v.IsRepeat && key != "down" && key != "up" && key != "backspace" {
			break
		}
		if m.step == appSettings || m.step == appGuide {
			switch key {
			case "pgdown":
				_, last := m.content()
				m.scroll = min(last, m.scroll+max(1, m.height-10))
				return m, nil
			case "pgup":
				m.scroll = max(0, m.scroll-max(1, m.height-10))
				return m, nil
			}
		}
		switch m.step {
		case enterBase, enterKey:
			if key != "enter" {
				m.edit(key, v.Text)
				break
			}
			if m.step == enterBase {
				base := m.base
				if base == "" {
					base = connect.LocalURL
				}
				u, err := connect.BaseURL(base)
				if err != nil {
					m.notice = err.Error()
					break
				}
				m.base, m.notice = u, ""
				if strings.HasPrefix(u, "https://") {
					m.step = enterKey
					break
				}
			} else if m.key == "" {
				m.notice = "Enter the owner API key."
				break
			}
			m.start("")
		case chooseModel:
			if strings.EqualFold(key, "r") {
				m.start("")
				break
			}
			if len(m.models) == 0 {
				break
			}
			switch key {
			case "up":
				m.selection = max(0, m.selection-1)
			case "down":
				m.selection = min(len(m.models)-1, m.selection+1)
			case "enter":
				m.step, m.notice = appSettings, ""
			}
		case appSettings:
			switch key {
			case "t", "T":
				m.start(m.models[m.selection].ID)
			case "a", "A":
				m.step, m.app, m.scroll, m.notice = chooseApp, "llm", 0, ""
			default:
				for _, field := range m.fields() {
					if strings.EqualFold(key, field.key) {
						m.scroll = 0
						m.notice = "Copy requested · " + field.label
						return m, tea.SetClipboard(field.value)
					}
				}
			}
		case chooseApp:
			switch key {
			case "up":
				m.app = "llm"
			case "down":
				m.app = "aider"
			case "enter":
				guide, err := connect.Guide(m.app, m.base, m.models[m.selection].ID)
				if err != nil {
					m.step, m.notice = appSettings, err.Error()
					break
				}
				m.step, m.guide, m.page = appGuide, guide, 0
			}
		case appGuide:
			switch key {
			case "c", "C":
				m.scroll, m.notice = 0, "Copy requested"
				return m, tea.SetClipboard(m.guide[m.page].Copy)
			case "enter":
				m.scroll, m.notice = 0, ""
				if m.page+1 < len(m.guide) {
					m.page++
				} else {
					m.step, m.guide = appSettings, nil
				}
			}
		}
	}
	return m, nil
}

func (m *connectScreen) escape(exit bool) tea.Cmd {
	if m.pending != nil {
		notifyModel(m.pending)
		return nil
	}
	m.notice, m.scroll = "", 0
	if exit || m.step == enterBase {
		m.key = ""
		return tea.Quit
	}
	switch m.step {
	case appGuide:
		if m.page > 0 {
			m.page--
		} else {
			m.step, m.guide = chooseApp, nil
		}
	case chooseApp:
		m.step = appSettings
	case appSettings:
		m.step, m.result = chooseModel, connect.Result{}
	default:
		m.key, m.models, m.step = "", nil, enterBase
	}
	return nil
}

func (m *connectScreen) edit(key, text string) {
	field := &m.base
	if m.step == enterKey {
		field = &m.key
	}
	m.notice = ""
	switch key {
	case "ctrl+u":
		*field = ""
	case "backspace":
		if len(*field) > 0 {
			*field = (*field)[:len(*field)-1]
		}
	default:
		if len(*field)+len(text) > 2048 || strings.IndexFunc(text, func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
			m.notice = "Enter one URL or key without spaces."
			return
		}
		*field += text
	}
}

func (m *connectScreen) fields() []apiField {
	return []apiField{
		{"Base URL", "B", m.base},
		{"Model ID", "M", m.models[m.selection].ID},
		{"Chat completions", "C", m.base + "/chat/completions"},
	}
}

func (m *connectScreen) View() tea.View {
	w := m.contentWidth()
	title := m.styles.accent.Bold(true).Render("Mica Mesh") + "  " + m.styles.selected.Bold(true).Padding(0, 1).Render("Connect")
	title += "\n" + m.styles.muted.Render(strings.Repeat("─", w)) + "\n"
	frame := func(body string) tea.View { return m.render(title+body, "Mica Mesh · Connect", nil) }
	if m.width < 40 || m.height < 12 {
		return frame("Resize to at least 40 × 12.")
	}
	if m.pending != nil {
		action := "Checking the Controller…"
		if m.step == appSettings {
			action = "Testing stream…"
		}
		return frame(m.styles.accent.Render(action) + "\n\nEsc Cancel")
	}
	body, _ := m.content()
	return frame(body)
}

func (m *connectScreen) content() (string, int) {
	w := m.contentWidth()
	var body, footer string
	switch m.step {
	case enterBase:
		value := m.base
		if value == "" {
			value = m.styles.muted.Render(connect.LocalURL)
		} else if len(value) > w-4 {
			value = "…" + value[len(value)-w+5:]
		}
		body = m.heading("Controller URL", "App access") + "\n\n› " + value + "▏\n\nUse the base URL from /api."
		footer = "Enter Continue · Ctrl-U Clear · Esc Exit"
	case enterKey:
		body = m.styles.accent.Bold(true).Render("Owner API key") + "\n" + lipgloss.NewStyle().MaxHeight(2).Width(w).Render(m.base)
		body += "\n› " + strings.Repeat("•", min(len(m.key), w-4)) + "▏\nKey stays in this session."
		footer = "Enter Connect · Ctrl-U Clear · Esc Back"
	case chooseModel:
		footer = "R Refresh · Esc Back"
		if m.models == nil {
			break
		}
		body = spread(m.styles.ready.Render("● Connected"), m.styles.muted.Render(m.base), min(w, 76)) + "\n\n"
		if len(m.models) == 0 {
			body += "No models listed.\nStart an Agent, then refresh."
			break
		}
		footer = "↑/↓ Select · Enter Settings · " + footer
		body += m.styles.accent.Bold(true).Render("Choose a model") + fmt.Sprintf(" · %d/%d\n", m.selection+1, len(m.models))
		rows := max(1, (m.height-7-lipgloss.Height(m.controlsView(footer)))/2)
		first := max(0, m.selection-rows+1)
		for i := first; i < min(len(m.models), first+rows); i++ {
			model := m.models[i]
			name := modelName(model.ID)
			if len(name) > w-2 {
				name = name[:w-3] + "…"
			}
			if i == m.selection {
				body += m.styles.selected.Bold(true).Render("› " + name)
			} else {
				body += "  " + name
			}
			body += "\n  " + m.styles.muted.Render(fmt.Sprintf("%d tokens", model.Context)) + "\n"
		}
	case appSettings:
		model := m.models[m.selection]
		body = m.styles.accent.Bold(true).Render("OpenAI-compatible · Text only")
		for _, f := range m.fields() {
			body += "\n" + m.styles.accent.Render("["+f.key+"] "+f.label) + "\n" + f.value
		}
		body += fmt.Sprintf("\n\nContext  %d tokens\nInput    %d bytes\nOutput   %d tokens", model.Context, model.InputBytes, model.Output)
		if m.key != "" {
			body += "\nAPI key  Use the owner key in your app."
		} else {
			body += "\nAPI key  Not required."
		}
		if m.result.RequestID != "" {
			body += "\nRequest  " + m.result.RequestID
		}
		body += "\n\nT sends one short test prompt."
		footer = "A App guides · T Test stream · B/M/C Copy · Esc Back"
	case chooseApp:
		body = m.heading("Choose an app", "Preview setup")
		body += m.choice("LLM", "Register the model for text chat.", "Chat", m.app == "llm")
		body += m.choice("Aider Ask", "Ask about code without editing files.", "Code", m.app == "aider")
		footer = "↑/↓ Select · Enter Preview · Esc Back"
	case appGuide:
		step := m.guide[m.page]
		body = m.heading(step.Title, fmt.Sprintf("%d of %d", m.page+1, len(m.guide)))
		if m.roomy() {
			body += "\n"
		}
		body += "\n" + step.Hint + "\n\n" + m.styles.accent.Render(step.Copy)
		next := "Next"
		if m.page+1 == len(m.guide) {
			next = "Done"
		}
		footer = "C Copy · Enter " + next + " · Esc Back"
	}
	if m.notice != "" {
		body = m.styles.waiting.Render(m.notice) + "\n" + body
	}
	if m.step == appSettings && m.result.Total > 0 {
		body = m.styles.ready.Render("✓ Stream verified") + fmt.Sprintf(" · First text %s · Total %s\n", duration(m.result.FirstText), duration(m.result.Total)) + body
	}
	if (m.step == appSettings || m.step == appGuide) && lipgloss.Height(m.wrap(body))+lipgloss.Height(m.controlsView(footer)) > m.height-4 {
		footer += " · PgUp/PgDn Scroll"
	}
	foot := m.controlsView(footer)
	lines := strings.Split(m.wrap(strings.TrimSpace(body)), "\n")
	room := max(1, m.height-4-lipgloss.Height(foot))
	last := max(0, len(lines)-room)
	start := min(m.scroll, last)
	content := strings.Join(lines[start:min(len(lines), start+room)], "\n")
	if lipgloss.Height(content)+lipgloss.Height(foot) < m.height-4 {
		content += "\n"
	}
	return content + "\n" + foot, last
}
