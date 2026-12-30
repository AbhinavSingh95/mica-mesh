package terminal

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/AbhinavSingh95/mica-mesh/internal/connect"
	"github.com/AbhinavSingh95/mica-mesh/internal/keychain"
	"github.com/AbhinavSingh95/mica-mesh/internal/remote"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
)

type connectStep uint8

const (
	chooseEndpoint connectStep = iota
	enterBase
	enterKey
	reconnecting
	chooseModel
	appSettings
	chooseApp
	chooseAppModel
	appGuide
	chatFields
	previewApp
	previewFiles
	savedApp
	waitApp
	changeAppModel
	disconnectApp
	confirmLLMKey
	confirmRoute
	manageKey
	forgetKey
	appPrivacy
)

type connectJob struct {
	client *connect.Client
	model  string // Empty for discovery.
	stop   chan struct{}
}

type connectResult struct {
	stop   chan struct{} // Identifies the request even if a canceled refresh finishes late.
	models []connect.Model
	link   connect.AgentLink
	test   connect.Result
	err    error
}

const modelRefreshInterval = 5 * time.Second

type refreshModels struct{}

type connectScreen struct {
	display
	step, resume       connectStep
	base, key          string
	savedBase, keyFile string
	appControllers     []controllerChoice
	endpoint           int
	models             []connect.Model
	link               connect.AgentLink
	lastOpened         string
	selection, scroll  int
	apps               []appChoice
	app                int
	profile            connect.Profile
	alternatives       []connect.Profile
	keyTarget          connect.Profile // Empty App selects the Controller Keychain item.
	page               int
	guide              []connect.Step
	notice             string
	result             connect.Result
	jobs               chan connectJob
	pending, poll      chan struct{}
	setupApp           string // First run of open, before a profile exists.
	opening            bool   // Direct open or launch from the offline profile list.
	launch             *Launch
	launchErr          error
}

// Launch requests a handoff to a saved app. Never log Key or pass it in arguments.
type Launch struct {
	Profile connect.Profile
	Key     string
}

// Connect returns a launch only for an explicit Open action.
func Connect(ctx context.Context, base string, c *Console) (*Launch, error) {
	m := &connectScreen{}
	if base != "" {
		u, err := connect.BaseURL(base)
		if err != nil {
			return nil, err
		}
		m.base, m.step = u, enterBase
		if strings.HasPrefix(u, "https://") {
			m.step = enterKey
		}
	}
	return m.run(ctx, c)
}

// OpenApp uses the same masked prompt and live model check as Connect.
func OpenApp(ctx context.Context, app string, c *Console) (*Launch, error) {
	if !installed(app) {
		return nil, fmt.Errorf("Install %s and check your PATH.", app)
	}
	p, err := (setup.Layout{}).AppProfile(app)
	if errors.Is(err, os.ErrNotExist) {
		m := &connectScreen{setupApp: app}
		return m.run(ctx, c)
	}
	if err != nil {
		return nil, fmt.Errorf("Cannot verify the profile. Check Mica Mesh/Apps/%s in mica-mesh connect.", app)
	}
	m := &connectScreen{profile: p, opening: true}
	return m.run(ctx, c)
}

func (m *connectScreen) run(ctx context.Context, c *Console) (*Launch, error) {
	// A foreground request can supersede one queued refresh.
	m.display = display{width: 80, height: 24}
	m.jobs = make(chan connectJob, 2)
	m.setTheme(true)
	if m.opening {
		m.openSaved()
	}
	if dir, err := (setup.Layout{}).ManagedDataRoot(); err == nil {
		// A missing or older Agent credential leaves manual URL entry available.
		if u, err := connect.BaseURL(checkEnrolment(dir).info.APIBaseURL); err == nil {
			m.savedBase, m.keyFile = u, ownerKeyPath(dir, u)
		}
	}
	if m.step == chooseEndpoint {
		m.loadAppControllers()
	}
	err := c.run(ctx, m, func(ctx context.Context, p *tea.Program) error {
		refresh := time.NewTicker(modelRefreshInterval)
		defer refresh.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-refresh.C:
				p.Send(refreshModels{})
			case job := <-m.jobs:
				result := job.run(ctx)
				result.stop = job.stop
				refresh.Reset(modelRefreshInterval)
				p.Send(result)
			}
		}
	})
	if err != nil {
		return nil, err
	}
	return m.launch, m.launchErr
}

// Only offer an existing private file for the enrolled Controller. Inspect
// metadata here. Reading the key requires a separate, explicit action.
func ownerKeyPath(dir, base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || !filepath.IsLocal(u.Hostname()) || u.Hostname() == "." {
		return ""
	}
	path := filepath.Join(dir, "Controllers", u.Hostname(), "owner.key")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return ""
	}
	return path
}

// The owner joins the HTTP call on both Esc and terminal shutdown.
func (job connectJob) run(parent context.Context) connectResult {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	done := make(chan connectResult, 1)
	go func() {
		var r connectResult
		if job.model == "" {
			r.models, r.link, r.err = job.client.Models(ctx)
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

func (m *connectScreen) request(model string) chan struct{} {
	client, err := connect.New(m.base, m.key)
	if err != nil {
		m.notice = err.Error()
		return nil
	}
	stop := make(chan struct{}, 1)
	select {
	case m.jobs <- connectJob{client, model, stop}:
		return stop
	default:
		// Never block terminal input while the owner drains canceled checks.
		m.notice = "Canceling the previous check. Try again."
		return nil
	}
}

func (m *connectScreen) stopPoll() {
	if m.poll != nil {
		notifyModel(m.poll)
		m.poll = nil
	}
}

func (m *connectScreen) start(model string) {
	m.stopPoll()
	m.notice, m.scroll, m.result = "", 0, connect.Result{}
	m.pending = m.request(model)
}

func (m *connectScreen) canRefresh() bool {
	switch m.step {
	case chooseModel, appSettings, chooseAppModel, waitApp, reconnecting:
		return true
	case chooseApp, savedApp:
		return m.models != nil
	}
	return false
}

func (m *connectScreen) refresh() {
	if m.pending == nil && m.poll == nil && m.canRefresh() {
		m.poll = m.request("")
	}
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
	case refreshModels:
		if m.models != nil || m.step == reconnecting {
			m.refresh()
		}
	case connectResult:
		if v.stop != nil && v.stop != m.pending && v.stop != m.poll {
			break
		}
		if m.step == reconnecting {
			m.step, m.notice = m.resume, ""
		}
		// Keep the selection for a fresh list, but block all actions on stale
		// capacity. Recovery always runs as a poll, without launch permission.
		testing := m.pending != nil && m.step == appSettings
		if !testing && (errors.Is(v.err, connect.ErrUnavailable) || errors.Is(v.err, context.DeadlineExceeded)) {
			m.resume, m.step = m.step, reconnecting
			m.pending, m.poll = nil, nil
			m.scroll, m.notice = 0, ""
			// Keep the failed request ID while the Controller is down.
			if m.resume != appSettings || m.result.Total > 0 {
				m.result = connect.Result{}
			}
			break
		}
		// Consent applies to one foreground check of the displayed route.
		confirmed := m.step == confirmRoute && v.link == m.link
		if v.models != nil {
			if m.link != v.link {
				m.result = connect.Result{}
			}
			m.link = v.link
		}
		keyRejected := errors.Is(v.err, connect.ErrAccessDenied) && strings.HasPrefix(m.base, "https://")
		if !keyRejected && m.checkingApp() {
			return m, m.appCheckResult(v, confirmed)
		}
		refresh := m.poll != nil
		m.pending, m.poll = nil, nil
		if v.err == nil {
			if v.models != nil {
				m.showModels(v.models)
			} else {
				m.result = v.test
			}
			break
		}
		if refresh && m.models != nil {
			m.step, m.models, m.selection = chooseModel, nil, 0
			m.scroll, m.result = 0, connect.Result{}
		} else if testing {
			m.models[m.selection].Capacity = nil
			m.result = v.test
		}
		switch {
		case errors.Is(v.err, context.Canceled):
			m.notice = "Canceled."
		case errors.Is(v.err, context.DeadlineExceeded):
			m.notice = "Timed out. Check the Controller."
		case keyRejected:
			m.key, m.models, m.step = "", nil, enterKey
			m.result = connect.Result{}
			m.notice = "Key rejected. Enter a new key."
		default:
			m.notice = v.err.Error()
		}
	case tea.PasteMsg:
		if m.pending != nil {
			break
		}
		value := strings.TrimSpace(v.Content)
		if m.step == chooseEndpoint || m.step == enterBase {
			// A mistaken key or invitation paste must never reach the display.
			base, err := connect.BaseURL(value)
			if err != nil {
				m.notice = err.Error()
				break
			}
			m.base, m.notice, m.step = base, "", enterBase
		} else if m.step == enterKey {
			m.key = ""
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
		if m.scrollable() {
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
		if (m.step == appSettings || m.step == reconnecting) && m.result.RequestID != "" && strings.EqualFold(key, "i") {
			m.scroll, m.notice = 0, "Copy requested · Request ID"
			return m, tea.SetClipboard(m.result.RequestID)
		}
		if m.canRefresh() && strings.EqualFold(key, "r") {
			m.scroll, m.notice = 0, ""
			if m.models == nil && m.step != reconnecting {
				m.notice = "Refreshing…"
			}
			if m.step == chooseApp {
				m.recheckApps()
			}
			m.refresh()
			break
		}
		switch m.step {
		case chooseEndpoint:
			if strings.EqualFold(key, "p") {
				m.openApps()
			} else {
				m.endpointKey(key)
			}
		case enterBase:
			if key != "enter" {
				m.edit(key, v.Text)
				break
			}
			base, err := connect.BaseURL(m.base)
			if err != nil {
				m.notice = err.Error()
				break
			}
			m.base, m.notice = base, ""
			if strings.HasPrefix(base, "https://") {
				m.step = enterKey
			} else {
				m.start("")
			}
		case enterKey:
			if m.canRecall() && (key == "ctrl+r" || key == "ctrl+a" && m.canRecallAppKey()) {
				account := m.base
				if key == "ctrl+a" {
					account = appAccount(m.profile)
				}
				value, err := keychain.Read(account)
				if err != nil {
					m.notice = err.Error()
					break
				}
				m.key = value
			} else if key == "ctrl+l" && m.opening && m.profile.App == "llm" && m.key == "" {
				value, err := (setup.Layout{}).LLMKey(m.profile)
				if err != nil || value == "" {
					m.notice = "No usable LLM key. Paste the API key."
					break
				}
				m.key = value
			} else if key == "ctrl+k" && m.canUseFile() {
				value, err := remote.ReadAPIKeyFile(m.keyFile)
				if err != nil {
					m.notice = err.Error()
					break
				}
				m.key = value
			} else if key != "enter" {
				m.edit(key, v.Text)
				break
			}
			if m.key == "" {
				m.notice = "Enter the API key."
				break
			}
			m.start("")
		case chooseModel, chooseAppModel:
			if len(m.models) == 0 {
				break
			}
			switch key {
			case "up":
				m.selectModel(max(0, m.selection-1))
			case "down":
				m.selectModel(min(len(m.models)-1, m.selection+1))
			case "enter":
				if m.step == chooseAppModel {
					m.reviewApp()
				} else {
					m.openModel()
				}
			}
		case appSettings:
			switch key {
			case "t", "T":
				m.start(m.models[m.selection].ID)
			case "a", "A":
				m.openApps()
			default:
				for _, field := range m.fields() {
					if strings.EqualFold(key, field.key) {
						m.scroll = 0
						m.notice = "Copy requested · " + field.label
						return m, tea.SetClipboard(field.value)
					}
				}
			}
		case manageKey, forgetKey:
			m.manageKeyAction(key)
		case chooseApp:
			switch key {
			case "p", "P":
				if m.models != nil {
					m.stopPoll()
					m.step, m.notice, m.scroll = appPrivacy, "", 0
				}
			case "k", "K":
				if m.canManageKey() {
					m.openKeys(connect.Profile{Base: m.base})
				}
			case "up", "down":
				m.notice = ""
				if key == "up" {
					m.app = max(0, m.app-1)
				} else {
					m.app = max(0, min(len(m.apps)-1, m.app+1))
				}
			case "enter":
				m.selectApp()
			case "m", "M":
				if m.models != nil {
					m.browseModels()
				}
			}
		case previewApp, savedApp, waitApp, changeAppModel, disconnectApp, confirmLLMKey, confirmRoute:
			return m, m.profileKey(key)
		case appGuide, previewFiles, chatFields:
			switch key {
			case "up", "down":
				if m.step == chatFields {
					m.scroll, m.notice = 0, ""
					if key == "up" {
						m.page = max(0, m.page-1)
					} else {
						m.page = min(len(m.guide)-1, m.page+1)
					}
				}
			case "c", "C":
				m.scroll, m.notice = 0, "Copy requested"
				return m, tea.SetClipboard(m.guide[m.page].Copy)
			case "enter":
				m.scroll, m.notice = 0, ""
				if m.step != chatFields && m.page+1 < len(m.guide) {
					m.page++
				} else if m.step == previewFiles {
					m.step, m.guide = previewApp, nil
				} else {
					m.step, m.guide = chooseApp, nil
				}
			}
		}
	}
	return m, nil
}

func (m *connectScreen) canUseFile() bool {
	return m.keyFile != "" && m.base == m.savedBase && m.key == ""
}

type controllerChoice struct{ label, base string }

// Reuse verified app profiles on client-only devices. Do not keep a second
// address book or grant an app profile access to the Agent's key file.
func (m *connectScreen) loadAppControllers() {
	m.appControllers = nil
	for _, app := range profileApps() {
		base := app.saved.Base
		if base == "" || base == connect.LocalURL || base == m.savedBase {
			continue
		}
		i := slices.IndexFunc(m.appControllers, func(c controllerChoice) bool { return c.base == base })
		if i < 0 {
			m.appControllers = append(m.appControllers, controllerChoice{"Saved · " + app.title, base})
		} else {
			m.appControllers[i].label += ", " + app.title
		}
	}
	m.endpoint = 0
	if m.base != "" {
		m.endpoint = max(0, slices.IndexFunc(m.endpoints(), func(c controllerChoice) bool { return c.base == m.base }))
	}
}

func (m *connectScreen) endpoints() []controllerChoice {
	choices := []controllerChoice{{"This device", connect.LocalURL}}
	if m.savedBase != "" {
		choices = append(choices, controllerChoice{"Remote Controller  [R]", m.savedBase})
	}
	choices = append(choices, m.appControllers...)
	return append(choices, controllerChoice{label: "Enter a URL"})
}

func (m *connectScreen) endpointKey(key string) {
	m.notice = ""
	choices := m.endpoints()
	switch key {
	case "up":
		m.endpoint = max(0, m.endpoint-1)
	case "down":
		m.endpoint = min(len(choices)-1, m.endpoint+1)
	case "r", "R":
		if m.savedBase == "" {
			return
		}
		m.endpoint = 1
		fallthrough
	case "enter":
		m.base = choices[m.endpoint].base
		switch {
		case m.base == connect.LocalURL:
			m.start("")
		case strings.HasPrefix(m.base, "https://"):
			m.step = enterKey
		default:
			m.step = enterBase
		}
	}
}

func (m *connectScreen) selectModel(index int) {
	if index != m.selection {
		m.selection = index
		m.result = connect.Result{}
	}
}

func (m *connectScreen) openModel() {
	m.lastOpened = m.models[m.selection].ID
	m.step, m.notice = appSettings, ""
}

func (m *connectScreen) showModels(models []connect.Model) {
	if m.models == nil {
		m.models, m.selection = models, 0
		m.openApps()
		if m.setupApp != "" {
			for i, app := range m.apps {
				if app.id == m.setupApp {
					m.app = i
					if len(models) > 0 {
						m.selectApp()
					}
					break
				}
			}
			m.setupApp = ""
		}
		return
	}
	var selected connect.Model
	if len(m.models) > 0 {
		selected = m.models[m.selection]
	}
	m.models, m.selection = models, 0
	if selected.ID == "" {
		m.notice = ""
		if m.step == chooseModel && len(models) == 1 && m.lastOpened == models[0].ID {
			m.openModel()
		}
		return
	}
	for i, model := range models {
		if model.ID == selected.ID {
			m.selection = i
			if model.Context != selected.Context {
				m.result, m.scroll = connect.Result{}, 0
			}
			return
		}
	}
	m.result, m.scroll = connect.Result{}, 0
	if m.step == appSettings {
		m.step = chooseModel
	}
	if m.step == chooseAppModel {
		m.step, m.notice = chooseApp, "Model went offline. Choose again."
	}
}

func (m *connectScreen) escape(exit bool) tea.Cmd {
	m.stopPoll()
	if !exit && m.step == changeAppModel {
		m.step, m.notice, m.scroll = waitApp, "", 0
		m.refresh()
		return nil
	}
	if m.opening {
		if m.pending != nil {
			notifyModel(m.pending)
		}
		m.key, m.pending, m.launch, m.models = "", nil, nil, nil
		if !exit && len(m.apps) > 0 {
			m.step, m.opening, m.notice, m.scroll = savedApp, false, "", 0
			return nil
		}
		return tea.Quit
	}
	if m.pending != nil {
		notifyModel(m.pending)
		// A completed check may already be queued. Drop it even if it failed.
		m.pending, m.notice = nil, "Canceled."
		if m.checkingApp() {
			m.notice = "Open canceled."
		}
		return nil
	}
	m.notice, m.scroll = "", 0
	if exit || m.step == chooseEndpoint {
		m.key = ""
		return tea.Quit
	}
	switch m.step {
	case appGuide, previewFiles, chatFields:
		if m.step != chatFields && m.page > 0 {
			m.page--
		} else if m.step == previewFiles {
			m.step, m.guide = previewApp, nil
		} else {
			m.step, m.guide = chooseApp, nil
		}
	case appPrivacy:
		m.step = chooseApp
	case manageKey:
		m.step = chooseApp
		if m.keyTarget.App != "" {
			m.step = savedApp
		}
	case forgetKey:
		m.step = manageKey
	case disconnectApp, confirmLLMKey, confirmRoute:
		m.step = savedApp
	case previewApp, chooseAppModel:
		if saved := m.apps[m.app].saved; saved.App != "" {
			m.step, m.profile = savedApp, saved
		} else {
			m.step = chooseApp
		}
	case savedApp:
		m.step = chooseApp
	case appSettings:
		m.result = connect.Result{}
		if len(m.models) > 1 {
			m.step = chooseModel
		} else {
			m.step = chooseApp
		}
	case chooseModel, waitApp:
		if m.models != nil {
			if m.step == waitApp {
				m.step = savedApp
			} else {
				m.step = chooseApp
			}
			break
		}
		fallthrough
	default:
		m.key, m.models, m.selection, m.step = "", nil, 0, chooseEndpoint
		m.lastOpened = ""
		m.result = connect.Result{}
		m.apps = nil
		m.loadAppControllers()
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
	label := "Connect"
	if m.opening {
		label = "Open " + m.profile.Title()
	}
	title := m.styles.accent.Bold(true).Render("Mica Mesh") + "  " + m.styles.selected.Bold(true).Padding(0, 1).Render(label)
	title += "\n" + m.styles.muted.Render(strings.Repeat("─", w)) + "\n"
	frame := func(body string) tea.View { return m.render(title+body, "Mica Mesh · "+label, nil) }
	if m.width < 40 || m.height < 12 {
		return frame("Resize to at least 40 × 12.")
	}
	if m.pending != nil {
		action := "Looking for models…"
		if m.checkingApp() {
			action = "Checking model availability…"
		}
		detail := m.base
		if m.step == appSettings {
			action = "Testing stream…"
			detail = modelName(m.models[m.selection].ID)
		}
		return frame(m.styles.accent.Bold(true).Render(action) + "\n" + m.styles.muted.Render(detail) + "\n\nEsc Cancel")
	}
	body, _ := m.content()
	return frame(body)
}

func (m *connectScreen) availability(c *connect.Capacity) string {
	switch {
	case c == nil:
		return m.styles.muted.Render("Listed")
	case c.Ready > 0:
		label := fmt.Sprintf("%d ready", c.Ready)
		if c.Busy > 0 {
			label += fmt.Sprintf(" · %d busy", c.Busy)
		}
		return m.styles.ready.Render(label)
	case c.Busy > 0:
		return m.styles.waiting.Render(fmt.Sprintf("%d busy", c.Busy))
	default:
		return m.styles.waiting.Render("Offline")
	}
}

func (m *connectScreen) requestIDView() string {
	if m.result.RequestID == "" {
		return ""
	}
	label := m.shortcut("I", "Copy request ID")
	if m.result.Total == 0 {
		label = m.styles.waiting.Render("Last failure") + "  " + m.shortcut("I", "Copy ID")
	}
	// A Controller UUID fits on one row even at the minimum terminal width.
	sep := "  "
	if lipgloss.Width(label)+len(sep)+len(m.result.RequestID) > min(m.contentWidth(), 76)-4 {
		sep = "\n"
	}
	return "\n" + label + sep + m.styles.muted.Render(m.result.RequestID)
}

func (m *connectScreen) settingsView() string {
	model := m.models[m.selection]
	name := m.styles.accent.Bold(true).Render(modelName(model.ID))
	status := m.availability(model.Capacity)
	if m.roomy() && model.Capacity != nil {
		status = m.styles.muted.Render("Agents  ") + status
	}
	body := spread(name, status, min(m.contentWidth(), 72))
	if body == name {
		body += "\n" + status
	}
	if c := model.Capacity; c != nil && c.Ready > 0 && c.ReadyContext < model.Context {
		body += "\n" + m.styles.waiting.Render(fmt.Sprintf("%d tokens available now", c.ReadyContext))
	}
	input := fmt.Sprintf("%d bytes", model.InputBytes)
	if model.InputBytes%1024 == 0 {
		input = fmt.Sprintf("%d KiB", model.InputBytes/1024)
	}
	limits := fmt.Sprintf("%d tokens max · %s input · %d output tokens", model.Context, input, model.Output)
	if m.roomy() {
		body += "\n" + m.styles.muted.Render(limits)
	}
	if m.result.Total > 0 {
		body += "\n" + m.styles.ready.Render("✓ Stream verified") + fmt.Sprintf(" · First text %s · Total %s", duration(m.result.FirstText), duration(m.result.Total))
	}
	body += m.requestIDView()
	hint := "Send one short prompt."
	if c := model.Capacity; c != nil && c.Ready == 0 {
		hint = "Start an Agent first."
		if c.Busy > 0 {
			hint = "Wait for a free Agent."
		}
	}
	if m.roomy() {
		body = m.styles.border.Width(min(m.contentWidth(), 76)).Padding(0, 1).Render(body)
		action := "Test model"
		if m.result.Total > 0 {
			action = "Test again"
		}
		test := m.shortcut("T", action) + m.styles.muted.Render("  "+hint)
		body += "\n\n" + test + "\n" + m.shortcut("A", "Apps") + m.styles.muted.Render("  Check compatibility and setup.")
	} else if c := model.Capacity; c != nil && c.Ready == 0 {
		body += "\n" + hint
	} else if m.result.Total == 0 {
		body += "\nT sends one short test prompt."
	}
	body += "\n\n" + m.styles.strong.Render("OpenAI-compatible") + " · Chat Completions"
	for _, field := range m.fields() {
		label := "[" + field.key + "] " + field.label
		if m.roomy() && len(field.value)+23 <= m.contentWidth() {
			body += "\n" + m.styles.accent.Render(fmt.Sprintf("%-23s", label)) + field.value
		} else {
			body += "\n" + m.styles.accent.Render(label) + "\n" + field.value
		}
	}
	if m.key != "" {
		body += "\n" + m.styles.muted.Render("    API key            Required")
	}
	if !m.roomy() {
		body += "\n" + limits
	}
	return body
}

func (m *connectScreen) chatFieldsView() string {
	field := m.guide[m.page]
	if !m.roomy() {
		return m.heading(field.Title, fmt.Sprintf("%d of %d", m.page+1, len(m.guide))) +
			"\n" + m.styles.accent.Render(field.Copy) + "\n\n" + field.Hint
	}
	body := m.heading("Chat apps", "OpenAI-compatible Chat Completions") + "\n"
	for i, item := range m.guide {
		label := fmt.Sprintf("%-16s", item.Title)
		if m.page == i {
			body += "\n" + m.styles.selected.Bold(true).Render("› "+label)
		} else {
			body += "\n  " + m.styles.muted.Render(label)
		}
		body += item.Copy
	}
	return body + "\n\n" + field.Hint
}

func (m *connectScreen) scrollable() bool {
	switch m.step {
	case enterKey, manageKey, forgetKey, appPrivacy, appSettings, appGuide, previewFiles, chatFields, previewApp, savedApp, waitApp, changeAppModel, disconnectApp, confirmLLMKey, confirmRoute:
		return true
	}
	return false
}

func (m *connectScreen) content() (string, int) {
	w := m.contentWidth()
	var body, footer string
	switch m.step {
	case chooseEndpoint:
		if m.setupApp != "" {
			body = m.heading("Set up "+connect.Profile{App: m.setupApp}.Title(), "Controller")
		} else {
			body = m.heading("Choose a Controller", "Find models")
		}
		choices := m.endpoints()
		for i, choice := range choices {
			detail := choice.base
			if detail == "" {
				detail = "Paste a base URL or full endpoint."
			} else if len(detail) > w-4 {
				detail = detail[:w-5] + "…"
			}
			row := m.choice(choice.label, detail, "", m.endpoint == i)
			if m.roomy() && len(choices) > 4 {
				row = strings.TrimPrefix(row, "\n")
			}
			body += row
		}
		footer = "↑/↓ Select · Enter Continue · P Saved apps · Esc Exit"
		if !m.roomy() && len(choices) > 4 {
			footer = "↑/↓ Select · Enter · P Apps · Esc"
		}
	case reconnecting:
		status := "Every " + modelRefreshInterval.String()
		footer = "R Retry now · Esc Cancel"
		if m.poll != nil {
			status, footer = "Checking now…", "Esc Cancel"
		}
		body = m.heading("Reconnecting", status) + "\n\n" + m.styles.muted.Render(m.base)
		if m.base == connect.LocalURL {
			body += "\nStart the Controller on this device."
		} else {
			body += "\nCheck the Controller and network."
		}
		body += m.requestIDView()
	case appPrivacy:
		body = m.connectionPrivacy()
		footer = "Esc Back"
	case enterBase:
		value := m.base
		if len(value) > w-4 {
			value = "…" + value[len(value)-w+5:]
		}
		body = m.heading("Controller URL", "App connection") + "\n\n› " + value + "▏\n\nUse the base URL or full endpoint."
		if openLAN(m.base) {
			body += "\n" + m.styles.waiting.Render("Unencrypted LAN · Use HTTPS")
		}
		footer = "Enter Continue · Ctrl-U Clear · Esc Back"
	case manageKey, forgetKey:
		body, footer = m.keysView()
	case enterKey:
		body = m.heading("API key", "Session only") + "\n" + m.styles.muted.Render(m.base)
		if m.roomy() {
			body += "\n\nCheck the address. Paste a key issued for this app."
		}
		body += "\n› " + strings.Repeat("•", min(len(m.key), w-4)) + "▏"
		footer = "Enter Connect · Ctrl-U Clear · Esc Back"
		if m.opening {
			footer = "Enter Open · Ctrl-U Clear · Esc Cancel"
		}
		if m.canRecall() {
			if m.canRecallAppKey() {
				body += "\n" + m.shortcut("Ctrl-A", "Use "+m.profile.Title()+" key")
			}
			body += "\n" + m.shortcut("Ctrl-R", "Use Controller key")
		}
		if m.opening && m.profile.App == "llm" && m.key == "" {
			body += "\n" + m.shortcut("Ctrl-L", "Use LLM key")
		}
		if m.canUseFile() {
			body += "\n" + m.shortcut("Ctrl-K", "Use saved key") + m.styles.muted.Render("  owner.key")
		}
	case chooseModel, chooseAppModel:
		footer = "R Refresh · Esc Back"
		if m.models == nil {
			break
		}
		body = spread(m.styles.ready.Render("● Connected"), m.styles.muted.Render(m.base), min(w, 76)) + "\n\n"
		if len(m.models) == 0 {
			body += m.styles.waiting.Render("Waiting for Agents")
			if m.lastOpened == "" {
				body += "\nStart an Agent to see its models."
			} else {
				body += "\n" + modelName(m.lastOpened) + " went offline."
			}
			break
		}
		title, action := "Choose a model", "Settings"
		if m.step == chooseAppModel {
			title, action = m.apps[m.app].title+" · Model", "Continue"
		}
		footer = "↑/↓ Select · Enter " + action + " · " + footer
		body += m.styles.accent.Bold(true).Render(title) + fmt.Sprintf(" · %d/%d\n", m.selection+1, len(m.models))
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
			tokens := model.Context
			if c := model.Capacity; c != nil && c.Ready > 0 {
				tokens = c.ReadyContext
			}
			body += "\n  " + m.availability(model.Capacity) + m.styles.muted.Render(fmt.Sprintf(" · %d tokens", tokens)) + "\n"
		}
	case appSettings:
		body = m.settingsView()
		if warning := m.routeWarning(); warning != "" {
			body = m.styles.waiting.Render(warning) + "\n" + body
		}
		back := "Esc Back"
		if len(m.models) > 1 {
			back = fmt.Sprintf("Esc Models (%d)", len(m.models))
		}
		footer = "B/M/C Copy · R Refresh · " + back + " · Ctrl-C Exit"
		if !m.roomy() {
			footer = "T Test model · A Apps · R Refresh · " + back
		}
	case chooseApp:
		body, footer = m.appsView()
	case previewApp, savedApp, waitApp, changeAppModel, disconnectApp, confirmLLMKey, confirmRoute:
		body, footer = m.profileContent()
	case chatFields:
		body = m.chatFieldsView()
		footer = "↑/↓ Field · C Copy · Enter Done · Esc Back"
	case appGuide, previewFiles:
		step := m.guide[m.page]
		if len(m.guide) == 1 {
			body = m.heading(step.Title, m.apps[m.app].title)
		} else {
			body = m.heading(step.Title, fmt.Sprintf("%d of %d", m.page+1, len(m.guide)))
			if m.roomy() {
				body += "\n"
			}
		}
		body += "\n" + step.Hint + "\n\n"
		if strings.Contains(step.Copy, "\n") {
			body += m.styles.accent.Render(step.Copy)
		} else {
			body += m.commandExample(step.Copy)
		}
		next := "Next"
		if m.page+1 == len(m.guide) {
			next = "Done"
		}
		footer = "C Copy · Enter " + next + " · Esc Back"
	}
	if m.notice != "" {
		body = m.styles.waiting.Render(m.notice) + "\n" + body
	}
	if m.scrollable() && lipgloss.Height(m.wrap(body))+lipgloss.Height(m.controlsView(footer)) > m.height-4 {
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

func openLAN(base string) bool {
	u, err := url.Parse(base)
	return err == nil && u.Scheme == "http" && net.ParseIP(u.Hostname()).IsPrivate()
}

// An encrypted app connection says nothing about how the Controller reaches
// Agents. Likewise a paired Agent cannot protect a plaintext app connection.
func (m *connectScreen) routeWarning() string {
	switch {
	case openLAN(m.base):
		return "Unencrypted LAN · App to Controller"
	case m.link == connect.OpenLAN:
		return "Open LAN · Unencrypted Agent link"
	case m.link == connect.Loopback || m.link == connect.MutualTLS:
		return ""
	default:
		return "Agent link unknown"
	}
}

func (m *connectScreen) connectionPrivacy() string {
	appLink := "Local API"
	if openLAN(m.base) {
		appLink = m.styles.waiting.Render("Unencrypted LAN · Use HTTPS.")
	} else if strings.HasPrefix(m.base, "https://") {
		appLink = "HTTPS · Encrypted"
	}
	var agentLink string
	switch m.link {
	case connect.Loopback:
		agentLink = "On the Controller device"
	case connect.MutualTLS:
		agentLink = "Paired · Encrypted with mutual TLS"
	case connect.OpenLAN:
		agentLink = m.styles.waiting.Render("Open LAN · Unencrypted") + "\nUse Private LAN to pair devices."
	default:
		agentLink = m.styles.waiting.Render("Unknown · Check the Controller.") + "\nUse /privacy or update Mica."
	}
	return m.styles.accent.Bold(true).Render("Privacy") + "\n" + m.styles.muted.Render(m.base) +
		"\n\nApp → Controller\n" + appLink +
		"\n\nController → Agent (reported)\n" + agentLink +
		"\n\nThe Controller and serving Agent can read prompts, code, tool results and replies. Apps can save history and keys. Mica keeps no chat history."
}
