package terminal

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/AbhinavSingh95/mica-mesh/internal/app"
	"github.com/AbhinavSingh95/mica-mesh/internal/background"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/controller"
	"github.com/AbhinavSingh95/mica-mesh/internal/discovery"
	"github.com/AbhinavSingh95/mica-mesh/internal/hardware"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"github.com/google/uuid"
)

type flow uint8

const (
	picking flow = iota
	checking
	choosingNetwork
	awaitingConsent
	preparing
	starting
	running
	stopping
	failed
	idle
	profiling
	probing
	checkingRemote
	enrolling
	managingBackground
	managingPairing
)

// Setup choices are separate from the operation in progress. A file check or
// invitation can finish on the same review screen without advancing the guide.
type setupStep uint8

const (
	noGuide setupStep = iota
	modelStep
	connectionStep
	reviewStep
)

type actionKind uint8

const (
	chooseRole actionKind = iota
	acceptNetwork
	useLocalNetwork
	setConnection
	backStep
	consent
	retry
	returnToPicker
	diagnose
	chooseInterface
	chooseController
	changeAddress
	changePort
	enrolAgent
	listAccess
	inviteAgent
	revokeAccess
	selectModel
	toggleMains
	toggleActivity
	profileMachine
	testStartup
	prepareModel
	startAgent
	stopAgent
	controlBackground
	cancelOperation
)

type action struct {
	login         bool
	kind          actionKind
	model         string
	contextTokens int
	role          config.Role
	value         string
	network       app.NetworkMode
}
type controls struct {
	actions         chan action
	interrupt, exit chan struct{}
}

func newControls() controls {
	return controls{make(chan action, 1), make(chan struct{}, 1), make(chan struct{}, 1)}
}

type sessionSnapshot struct {
	pairing                    pairingState
	background                 *background.Status
	manualRuntime              bool
	backgroundIssue            string
	step                       setupStep
	network                    app.NetworkMode
	role                       config.Role
	phase                      flow
	cfg                        config.Config
	endpoint, version, notice  string
	apiBaseURL                 string
	discoveryProblem           string
	diagnosis                  string
	status                     *meshv1.GetClusterStatusResponse
	statusAt, now              time.Time
	statusError                bool
	agent                      app.AgentStatus
	enrolment                  enrolment
	candidates                 []discovery.Candidate
	interfaces                 []discovery.InterfaceAddress
	progress                   setup.Progress
	download                   setup.Download
	counts                     controller.RequestCounts
	profile                    setup.HardwareProfile
	pressure                   hardware.Pressure
	pressureAt                 time.Time
	startupVerified            bool
	profilePath, profileNotice string
	operationBusy              bool
	localModel                 bool
	modelFiles                 map[string]bool
	modelPrepared              bool
	manualModel                bool
}

func (s *sessionSnapshot) choosingSetup() bool {
	return s.step == modelStep || s.step == connectionStep
}

func (s *sessionSnapshot) needsEnrolment() bool {
	return s.network == app.Remote && s.enrolment.problem != ""
}

func (m *screen) canSelectModel() bool {
	return m.state.role == config.RoleWorker && !m.state.manualModel && !m.state.operationBusy && (m.state.phase == idle || m.state.phase == failed)
}

type observationMsg struct{}
type screen struct {
	pairIndex int
	revokeID  string
	login     bool
	state     sessionSnapshot
	display
	selection int
	prompt    textarea.Model
	command   textarea.Model
	progress  progress.Model

	controls            controls
	mailbox             *sessionMailbox
	console             *Console
	panelKind           panelKind
	menu                bool
	menuSelection       int
	modelIndex          int
	contextTokens       int // Uncommitted model picker choice. Zero is automatic.
	connectionIndex     int
	logsPaused          bool
	logRequest          string
	input               actionKind
	editing             bool
	notice, diagnostics string

	scroll int

	exitArmed   bool // A first Ctrl-C asked to exit a running role.
	exitArmedAt time.Time
	motionAt    time.Time
	ticking     bool // One animation tick is pending.

}

type motionMsg time.Time

// moving reports whether the view shows progress that animates.
func (m *screen) moving() bool {
	switch m.state.phase {
	case checking, profiling, probing, preparing, starting, stopping:
		return true
	}
	if m.state.operationBusy {
		return true
	}
	return m.state.role == config.RoleWorker && m.state.phase == running && !m.state.agent.Membership.Registered
}

// motion schedules the next animation frame. At most one tick is pending, and
// none is scheduled once the work ends.
func (m *screen) motion() tea.Cmd {
	if m.ticking || !m.moving() {
		return nil
	}
	m.ticking = true
	return tea.Tick(motionFrame, func(t time.Time) tea.Msg { return motionMsg(t) })
}

func newScreen(o Options) *screen {
	m := &screen{state: o.initialState(time.Now()), display: display{width: 80, height: 24}, prompt: newPrompt(), progress: progress.New(progress.WithoutPercentage()), controls: newControls()}
	if m.state.step == modelStep {
		m.focusModel()
	}
	m.prompt.DynamicHeight = true
	m.prompt.MinHeight = 1
	// Bubbles counts the existing wrapped row again when budgeting a paste.
	// Leave room for both counts; updatePrompt enforces the 16 KiB byte limit.
	// This positive setting also keeps MaxHeight from limiting logical lines.
	m.prompt.MaxContentHeight = 2 * (promptLimit + 1)
	m.prompt.SetPromptFunc(2, func(info textarea.PromptInfo) string {
		if info.LineNumber == 0 {
			return "› "
		}
		return "  "
	})
	m.command = newPrompt()
	m.command.Prompt = "/"
	m.command.Placeholder = "command" // Reads as "/command" after the prompt.
	m.command.SetHeight(1)
	m.setTheme(true)
	m.resizeEditor()
	return m
}
func (m *screen) Init() tea.Cmd { return tea.RequestBackgroundColor }

func (m *screen) resizeEditor() {
	width := m.contentWidth()
	if m.roomy() {
		width = max(1, width-4) // Border and one padding cell on each side.
	}
	m.prompt.MaxHeight = min(5, max(1, m.height-18))
	m.prompt.SetWidth(width)
	// Refresh wrapped viewport content before Bubbles positions the cursor.
	// Size setters alone retain the old scroll bounds. A nil update starts no
	// effects because this editor has no virtual cursor or viewport animation.
	m.prompt, _ = m.prompt.Update(nil)
	m.command.SetWidth(width)
	m.command.SetHeight(1)
	m.command, _ = m.command.Update(nil)
	m.progress.SetWidth(min(40, max(1, m.contentWidth()-4)))
}

// A Controller may see several Agents serving the same model.
func servesModel(w *meshv1.WorkerInfo) bool {
	return w.GetState() == meshv1.WorkerState_WORKER_STATE_READY || w.GetState() == meshv1.WorkerState_WORKER_STATE_BUSY
}

func (s *sessionSnapshot) modelContext(id string) int {
	if s.role == config.RoleWorker {
		if s.agent.ContextTokens > 0 {
			return s.agent.ContextTokens
		}
		if entry, ok := config.LookupModel(id); ok && entry.Model == s.cfg.ModelDescriptor && len(entry.LargerContexts) > 0 {
			return s.cfg.ContextTokens
		}
		return s.cfg.ModelDescriptor.ContextTokens
	}
	tokens := 0
	if !s.cfg.AgentModels {
		tokens = s.cfg.ModelDescriptor.ContextTokens
	}
	if !s.statusError && capacityFresh(s.statusAt, s.now) {
		for _, w := range s.status.GetWorkers() {
			if servesModel(w) && w.GetModel().GetId() == id {
				tokens = max(tokens, int(w.GetModel().GetContextTokens()))
			}
		}
	}
	return tokens
}

func (s *sessionSnapshot) contextLabel() string {
	if tokens := s.modelContext(s.cfg.Model); tokens > 0 {
		return fmt.Sprintf("%d tokens", tokens)
	}
	return "Auto"
}

func (s *sessionSnapshot) modelIDs() []string {
	if s.role != config.RoleController || !s.cfg.AgentModels {
		return []string{s.cfg.Model}
	}
	if s.statusError || !capacityFresh(s.statusAt, s.now) {
		return nil
	}
	var ids []string
	for _, w := range s.status.GetWorkers() {
		if !servesModel(w) {
			continue
		}
		if id := w.GetModel().GetId(); id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func (m *screen) send(a action) bool {
	select {
	case m.controls.actions <- a:
		return true
	default:
		m.notice = "An action is in progress. Wait, then try again."
		return false
	}
}
func notifyModel(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}
func (m *screen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case motionMsg:
		m.ticking = false
		m.motionAt = time.Time(v)
	case tea.BackgroundColorMsg:
		m.setTheme(v.IsDark())
	case tea.WindowSizeMsg:
		m.width, m.height = v.Width, v.Height
		m.resizeEditor()
	case observationMsg:
		previous := m.state
		m.state = m.mailbox.snapshot()
		m.updateSelection(previous)
		if m.panelKind == pairingPanel {
			devices := m.state.pairing.devices
			m.pairIndex = min(m.pairIndex, max(0, len(devices)-1))
			if path := m.state.pairing.created; path != "" && path != previous.pairing.created {
				for i, item := range devices {
					if item.Invitation == path {
						m.pairIndex = i
					}
				}
				m.scroll = 0
			}
		}
		if (previous.background == nil) != (m.state.background == nil) || previous.role != m.state.role || previous.step == reviewStep && m.state.step == connectionStep {
			m.openPanel(homePanel)
			m.prompt.Reset()
		} else if m.panelKind == homePanel && m.state.role == config.RoleWorker && (previous.phase != m.state.phase || previous.network != m.state.network) {
			m.scroll = 0
		}
	case diagnosticsMsg:
		if m.console != nil {
			if !m.logsPaused {
				m.diagnostics = m.console.diagnostics.text()
			}
			if strings.Contains(m.diagnostics, "Input rejected.") {
				m.notice = "Input rejected. Use at most 16 KiB per paste and shorter terminal sequences."
			}
		}
	case interruptMsg:
		notifyModel(m.controls.interrupt)
	case tea.KeyPressMsg:
		key := v.String()
		if key == "ctrl+c" {
			m.ctrlC()
			break
		}
		m.exitArmed = false
		if m.state.background != nil || m.panelKind == backgroundPanel {
			if !v.IsRepeat && !m.state.operationBusy {
				m.backgroundKey(key)
			}
			break
		}
		if m.menu {
			m.menuKey(v)
			break
		}
		if m.panelKind == pairingPanel && m.revokeID != "" {
			if !v.IsRepeat && (key == "y" || key == "Y") {
				m.send(action{kind: revokeAccess, value: m.revokeID})
			}
			m.revokeID = ""
			break
		}
		if key == "/" && !m.editing {
			m.menu = true
			m.menuSelection = 0
			m.command.Reset()
			m.notice = ""
			break
		}
		if m.panelKind == logsPanel && key == "esc" && m.logRequest != "" {
			m.logRequest = ""
			m.openPanel(logsPanel)
			break
		}
		if m.panelKind == logsPanel && key == "end" {
			m.openPanel(logsPanel)
			break
		}
		if key == "pgup" || key == "pgdown" {
			step := max(1, m.height-10)
			if (key == "pgup") == (m.panelKind == logsPanel) {
				m.scroll += step
			} else {
				m.scroll = max(0, m.scroll-step)
			}
			if m.panelKind == logsPanel {
				m.logsPaused = m.scroll > 0
				if !m.logsPaused {
					m.openPanel(logsPanel)
				}
			}
			break
		}
		if key == "f1" {
			if m.panelKind == helpPanel {
				m.openPanel(homePanel)
			} else {
				m.activateCommand("help")
			}
			break
		}
		if key == "esc" {
			if m.editing {
				m.prompt.Reset()
			} else if m.panelKind == homePanel && !m.state.operationBusy {
				switch {
				case m.state.phase == idle && m.state.step != noGuide, m.state.role == config.RoleController && m.state.phase == choosingNetwork:
					m.send(action{kind: backStep})
				case m.state.role == config.RoleWorker && (m.state.phase == awaitingConsent || m.state.phase == choosingNetwork || m.state.phase == failed && m.state.step == reviewStep):
					m.send(action{kind: cancelOperation})
				}
			}
			m.openPanel(homePanel)
			break
		}
		if key == "f2" {
			if m.panelKind == diagnosisPanel {
				m.openPanel(homePanel)
			} else {
				m.activateCommand("doctor")
			}
			break
		}
		if key == "f3" {
			if m.state.phase != stopping {
				m.activateCommand("roles")
			}
			break
		}
		if m.panelKind == pairingPanel {
			if !v.IsRepeat && !m.state.operationBusy && m.width >= 40 && m.height >= 12 {
				return m, m.pairingKey(key)
			}
			break
		}
		if m.panelKind == modelPanel && m.canSelectModel() {
			m.modelKey(key)
			break
		}
		if m.panelKind == apiPanel && !v.IsRepeat && m.width >= 40 && m.height >= 12 {
			for _, field := range m.state.apiFields() {
				if field.key != "" && strings.EqualFold(key, field.key) {
					// OSC 52 is write-only here. The terminal may decline it.
					label, _, _ := strings.Cut(field.label, " · ")
					m.notice = "Copy requested · " + label
					return m, tea.SetClipboard(field.value)
				}
			}
		}
		if m.panelKind != homePanel {
			break
		}
		if m.state.choosingSetup() && !m.editing {
			if m.state.phase == idle && !m.state.operationBusy && (!v.IsRepeat || key == "up" || key == "down") {
				if m.state.step == modelStep {
					m.modelKey(key)
				} else {
					m.connectionKey(key)
				}
			}
			break
		}
		if m.editing {
			if key == "enter" {
				if m.input == enrolAgent && strings.TrimSpace(m.prompt.Value()) == "" {
					m.notice = "Drag in the invitation file or paste its path."
					break
				}
				if m.send(action{kind: m.input, value: m.prompt.Value()}) {
					m.editing = false
					m.notice = ""
					m.prompt.Reset()
				}
				break
			}
			var accepted bool
			m.prompt, accepted = updatePrompt(m.prompt, v)
			if !accepted {
				m.rejectEdit()
			} else {
				m.notice = ""
			}
			break
		}
		if m.state.phase == picking {
			switch key {
			case "up", "k", "down", "j", "tab":
				m.selection = 1 - m.selection
			case "enter":
				role := config.RoleController
				if m.selection == 1 {
					role = config.RoleWorker
				}
				if m.send(action{kind: chooseRole, role: role}) {
					m.state.role = role
					m.state.phase = checking
				}
			case "q":
				notifyModel(m.controls.exit)
			}
			break
		}
		if key == "f5" {
			m.activateCommand("retry")
			break
		}
		if key == "f4" && m.state.role == config.RoleWorker {
			m.activateCommand("controller")
			break
		}
		if key == "f6" && m.state.role == config.RoleWorker {
			m.activateCommand("port")
			break
		}
		choices := len(m.state.interfaces)
		if m.state.phase != choosingNetwork {
			choices = len(m.state.candidates)
		}
		if m.state.phase == choosingNetwork || m.state.phase == running && m.state.role == config.RoleWorker && choices > 1 && !m.state.agent.Membership.Registered {
			switch key {
			case "m", "M":
				if m.state.phase == choosingNetwork && m.state.role == config.RoleController && m.state.step == reviewStep {
					m.send(action{kind: useLocalNetwork})
				}
			case "up":
				m.selection = max(0, m.selection-1)
			case "down", "tab":
				m.selection = min(max(0, choices-1), m.selection+1)
			case "enter", "l", "L":
				if m.state.phase == choosingNetwork {
					// Enter also selects a role or submits /start. It can retry discovery, but cannot open LAN access.
					// N means No or Back on other screens, so it has no action here.
					confirmKey := "l"
					if choices == 0 {
						confirmKey = "enter"
					}
					if strings.ToLower(key) != confirmKey {
						break
					}
					if choices > 1 {
						m.send(action{kind: chooseInterface, value: m.state.interfaces[m.selection].IPv4})
					} else {
						m.send(action{kind: acceptNetwork})
					}
				} else if key == "enter" && choices > 0 {
					m.send(action{kind: chooseController, value: m.state.candidates[m.selection].Address})
				}
			}
			break
		}
		if m.state.enrolment.info.PrivateLAN && m.state.phase == running && strings.EqualFold(key, "p") {
			m.activateCommand("privacy")
			break
		}
		if m.state.role == config.RoleWorker && m.state.network == app.Remote && (key == "a" || key == "A") {
			m.activateCommand("api")
			break
		}
		if m.state.phase == awaitingConsent {
			if (key == "d" || key == "D") && m.state.step == reviewStep {
				m.openPanel(filesPanel)
			}
			if key == "y" || key == "Y" {
				m.send(action{kind: consent})
			}
			if key == "n" || key == "N" {
				m.send(action{kind: cancelOperation})
			}
			break
		}
		if m.state.role == config.RoleWorker && m.state.phase == idle && !m.state.operationBusy && !v.IsRepeat {
			switch {
			case (key == "r" || key == "R") && m.state.network == app.LAN:
				m.activateCommand("remote")
			case key == "m" || key == "M":
				m.activateCommand("model")
			case (key == "e" || key == "E") && m.state.network == app.Remote && m.state.enrolment.info.Address != "":
				m.activateCommand("enrol")
			case key == "enter" && m.state.needsEnrolment():
				m.activateCommand("enrol")
			case key == "enter" && !m.state.modelPrepared:
				m.activateCommand("setup")
			case (key == "b" || key == "B") && m.state.canBackground():
				m.login = false
				m.openPanel(backgroundPanel)
			case (key == "v" || key == "V") && m.state.modelPrepared:
				m.send(action{kind: testStartup})
			case key == "s" || key == "S":
				m.activateCommand("start")
			}
			break
		}
		if m.state.role == config.RoleController && m.state.phase == running && !v.IsRepeat {
			switch key {
			case "p", "P":
				if m.state.network == app.PrivateLAN {
					m.activateCommand("pairing")
				}
			case "a", "A":
				m.activateCommand("agents")
			case "l", "L":
				m.activateCommand("logs")
			case "u", "U":
				m.activateCommand("usage")
			}
		}
	case tea.PasteMsg:
		if m.menu {
			m.updateCommand(v)
			break
		}
		if m.panelKind == logsPanel {
			id := strings.TrimSpace(v.Content)
			if len(id) != 36 || uuid.Validate(id) != nil {
				m.notice = "Paste the full request ID."
				break
			}
			m.logRequest = id
			m.openPanel(logsPanel)
			break
		}
		if m.editing {
			if m.input == enrolAgent && strings.Contains(v.Content, "://") {
				m.notice = "Use the file path. Keep the invitation link private."
				break
			}
			var accepted bool
			m.prompt, accepted = updatePrompt(m.prompt, v)
			if !accepted {
				m.rejectEdit()
			} else {
				m.notice = ""
			}
		}
	}
	return m, m.motion()
}

func (m *screen) updateSelection(previous sessionSnapshot) {
	if previous.step != m.state.step {
		m.scroll, m.selection = 0, 0
		if m.state.step == modelStep {
			m.focusModel()
		}
		if m.state.step == connectionStep && previous.step == reviewStep {
			for i, choice := range m.connectionChoices() {
				if choice.mode == m.state.network {
					m.connectionIndex = i
				}
			}
		} else if m.state.step == noGuide {
			m.connectionIndex = 0
		}
		return
	}
	if previous.role != m.state.role || previous.phase != m.state.phase {
		m.selection = 0
		return
	}
	switch m.state.phase {
	case choosingNetwork:
		m.selection = min(m.selection, max(0, len(m.state.interfaces)-1))
	case running:
		// Discovery can insert, remove, or readdress a Controller between keys.
		if m.selection < len(previous.candidates) {
			id := previous.candidates[m.selection].InstanceID
			for i, candidate := range m.state.candidates {
				if candidate.InstanceID == id {
					m.selection = i
					return
				}
			}
		}
		m.selection = min(m.selection, max(0, len(m.state.candidates)-1))
	}
}
func (m *screen) rejectEdit() {
	m.notice = "Input rejected. Use at most 16 KiB of text."
}

const exitConfirmWindow = 3 * time.Second

// A running role requires a second Ctrl-C before stopping its services.
func (m *screen) ctrlC() {
	if m.state.phase != running || m.exitArmed && m.state.now.Sub(m.exitArmedAt) < exitConfirmWindow {
		m.exitArmed = false
		notifyModel(m.controls.interrupt)
		return
	}
	m.exitArmed, m.exitArmedAt = true, m.state.now
	m.notice = "Press Ctrl-C again to exit. Exiting stops the Controller and the application API."
	if m.state.role == config.RoleWorker {
		m.notice = "Press Ctrl-C again to exit. Use /stop to stop serving and keep this workspace."
	}
}
func cleanText(s string) string { var c sanitizer; return c.text(s) }
func eligible(w *meshv1.WorkerInfo, model string) bool {
	return w != nil && w.State == meshv1.WorkerState_WORKER_STATE_READY && w.Report != nil && w.Report.RuntimeState == meshv1.RuntimeState_RUNTIME_STATE_READY && !w.Report.Active && w.Report.ActiveRequestId == nil && w.ReservedRequestId == nil && w.GetModel().GetId() == model && w.Capacity == 1 && w.HeartbeatAgeMilliseconds < 10000
}
func duration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%d ms", max(0, d.Milliseconds()))
	}
	return fmt.Sprintf("%.1f s", d.Seconds())
}
