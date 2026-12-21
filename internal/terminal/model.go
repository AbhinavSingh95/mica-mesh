package terminal

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/AbhinavSingh95/mica-mesh/internal/app"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/discovery"
	"github.com/AbhinavSingh95/mica-mesh/internal/hardware"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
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

type cleanupState uint8

const (
	cleanupNone cleanupState = iota
	cleanupChecking
	cleanupConfirmed
	cleanupUnconfirmed
)

const cleanupInProgress = "Cleanup is in progress. Wait for the result."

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
	selectModel
	toggleMains
	toggleActivity
	submit
	profileMachine
	testStartup
	prepareModel
	startAgent
	stopAgent
	cancelOperation
)

type action struct {
	kind          actionKind
	model         string
	contextTokens int
	role          config.Role
	value         string
	network       app.NetworkMode
}
type controls struct {
	actions                        chan action
	interrupt, exit, cancelRequest chan struct{}
}

func newControls() controls {
	return controls{make(chan action, 1), make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{}, 1)}
}

type requestView struct {
	id, prompt, workerID, hostname, finish, failure string
	outputTokens                                    int64
	started, firstText, ended, canceled             time.Time
	joined, timedOut                                bool
	cleanup                                         cleanupState
	text                                            *textQueue
}
type sessionSnapshot struct {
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
	request                    requestView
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
	submissions                uint64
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
type record struct {
	id, prompt, response, worker, finish, failure string
	omitted                                       bool
	outputTokens                                  int64 // Zero when the Agent did not report a count.
	first, total                                  time.Duration
	cleanup                                       cleanupState
	done, timedOut                                bool
}
type screen struct {
	state                    sessionSnapshot
	width, height, selection int
	prompt                   textarea.Model
	command                  textarea.Model
	progress                 progress.Model
	styles                   screenStyles
	controls                 controls
	mailbox                  *sessionMailbox
	console                  *Console
	panelKind                panelKind
	menu                     bool
	menuSelection            int
	modelIndex               int
	contextTokens            int    // Uncommitted model picker choice. Zero is automatic.
	testModel                string // Controller prompt target, independent of app requests.
	connectionIndex          int
	logsPaused               bool
	input                    actionKind
	editing                  bool
	notice, diagnostics      string
	records                  []record
	forgottenCleanup         bool
	clean                    sanitizer
	scroll                   int
	pendingSubmission        uint64
	previousRequest          string
	clearedRequest           string
	exitArmed                bool // A first Ctrl-C asked to exit a running role.
	exitArmedAt              time.Time
	waitNotice               string // The refused-Enter hint, dropped once Enter can send.
	motionAt                 time.Time
	ticking                  bool   // One animation tick is pending.
	recall                   int    // Prompts back from the newest record; zero edits the draft.
	draft                    string // The unsent draft, kept while recalling.
	shiftEnter               bool   // The terminal reports Shift-Enter apart from Enter.
}

type motionMsg time.Time

// moving reports whether the view shows progress that animates.
func (m *screen) moving() bool {
	switch m.state.phase {
	case checking, profiling, probing, preparing, starting, stopping:
		return true
	}
	if m.requestBusy() || m.state.operationBusy {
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

// recallPrompt steps through earlier test prompts, newest first, so a check
// can be sent again. It copies visible text only; no request context is kept.
func (m *screen) recallPrompt(older bool) bool {
	next := m.recall - 1
	if older {
		next = m.recall + 1
	}
	if next < 0 || next > len(m.records) {
		return false
	}
	if m.recall == 0 {
		m.draft = m.prompt.Value()
	}
	m.recall = next
	if next == 0 {
		m.prompt.SetValue(m.draft)
	} else {
		m.prompt.SetValue(m.records[len(m.records)-next].prompt)
	}
	m.prompt.CursorEnd()
	return true
}

// exitConfirmWindow bounds the second Ctrl-C that exits a running role.
const exitConfirmWindow = 3 * time.Second

func newScreen(o Options) *screen {
	m := &screen{state: o.initialState(time.Now()), width: 80, height: 24, prompt: newPrompt(), progress: progress.New(progress.WithoutPercentage()), controls: newControls()}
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
func (m *screen) requestBusy() bool {
	r := m.state.request
	return r.id != "" && (!r.joined || r.cleanup == cleanupChecking)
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

func (m *screen) promptModel() string {
	if m.state.cfg.AgentModels {
		return m.testModel
	}
	return m.state.cfg.Model
}

// Keep a draft on its original model. Only Tab can move it to another one.
func (m *screen) updateTestModel() {
	if m.state.role != config.RoleController {
		m.testModel = ""
		return
	}
	if !m.state.cfg.AgentModels || m.requestBusy() || m.testModel != "" && m.prompt.Value() != "" {
		return
	}
	ids := m.state.modelIDs()
	if slices.Contains(ids, m.testModel) {
		return
	}
	m.testModel = ""
	for _, id := range ids {
		m.testModel = id
		if m.state.readyFor(id) {
			break
		}
	}
}

func (m *screen) canSubmit() bool {
	return m.state.role == config.RoleController && m.state.phase == running && !m.requestBusy() &&
		!m.state.statusError && capacityFresh(m.state.statusAt, m.state.now) && m.state.readyFor(m.promptModel())
}

func (s *sessionSnapshot) readyFor(model string) bool {
	for _, w := range s.status.GetWorkers() {
		if model != "" && eligible(w, model) {
			return true
		}
	}
	return false
}

// canEdit allows drafting the next prompt while sending waits for an Agent or
// for the current request. A submitted prompt stays frozen until it is accepted.
func (m *screen) canEdit() bool {
	return m.state.role == config.RoleController && m.state.phase == running && m.state.request.id != "pending"
}

// A model can lose capacity between Enter and admission. Keep the hint with
// the draft so that editing or switching models clears it.
func (m *screen) showSubmitWait() {
	switch {
	case m.requestBusy() && m.state.request.cleanup == cleanupChecking:
		m.notice = "Wait for the cleanup check, then press Enter."
	case m.requestBusy():
		m.notice = "Wait for the answer to finish, or press Ctrl-C to cancel it."
	case m.canSubmit():
		// A newer status update may already show capacity again.
		m.notice = "Prompt not sent. Press Enter to retry."
		return
	case m.state.statusError || !capacityFresh(m.state.statusAt, m.state.now):
		m.notice = "Wait for current Agent status, then press Enter."
	case m.state.cfg.AgentModels && m.promptModel() != "":
		m.notice = "Wait for this model, then press Enter."
	default:
		m.notice = "Wait for a ready Agent, then press Enter."
	}
	m.waitNotice = m.notice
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
	case tea.KeyboardEnhancementsMsg:
		m.shiftEnter = v.SupportsKeyDisambiguation()
	case tea.WindowSizeMsg:
		m.width, m.height = v.Width, v.Height
		m.resizeEditor()
	case observationMsg:
		previous := m.state
		m.state = m.mailbox.snapshot()
		if m.pendingSubmission != 0 {
			if previous.role != m.state.role {
				m.pendingSubmission = 0
			} else if m.state.submissions < m.pendingSubmission {
				// Keep the draft frozen until its action has been consumed. A status
				// update can reach the mailbox before the pending submission does.
				m.state.request = previous.request
			} else {
				if m.state.request.id != "" && m.state.request.id != m.previousRequest {
					m.prompt.Reset()
				} else if m.state.notice == "" {
					m.showSubmitWait()
				}
				m.pendingSubmission = 0
			}
		}
		if m.pendingSubmission == 0 {
			m.consume()
		}
		m.updateTestModel()
		if m.notice == cleanupInProgress && m.state.request.cleanup != cleanupChecking {
			m.notice = ""
		}
		if m.notice != "" && m.notice == m.waitNotice {
			if m.canSubmit() {
				m.notice = ""
			} else {
				m.showSubmitWait()
			}
		}
		m.updateSelection(previous)
		if previous.role != m.state.role || previous.step == reviewStep && m.state.step == connectionStep {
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
		m.interrupt()
	case tea.KeyPressMsg:
		key := v.String()
		if key == "ctrl+c" {
			m.ctrlC()
			break
		}
		m.exitArmed = false
		if m.menu {
			m.menuKey(v)
			break
		}
		if key == "/" && !m.editing && (m.panelKind != homePanel || !m.canEdit() || m.prompt.Value() == "") {
			m.menu = true
			m.menuSelection = 0
			m.command.Reset()
			m.notice = ""
			break
		}
		if m.panelKind == logsPanel && key == "end" {
			m.openPanel(logsPanel)
			break
		}
		if key == "pgup" || key == "pgdown" {
			step := max(1, m.height-10)
			history := m.state.role == config.RoleController && m.state.phase == running && m.panelKind == homePanel && !m.waitingForAgents()
			if history {
				_, _, _, rows := m.controllerLayout(max(0, m.height-4))
				step = max(1, rows)
			}
			if (key == "pgup") == (history || m.panelKind == logsPanel) {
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
		if key == "esc" && m.panelKind == homePanel && !m.editing && m.requestBusy() {
			m.interrupt() // Esc cancels the running request, as the status line says.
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
			case key == "enter" && m.state.needsEnrolment():
				m.activateCommand("enrol")
			case key == "enter" && !m.state.modelPrepared:
				m.activateCommand("setup")
			case (key == "v" || key == "V") && m.state.modelPrepared:
				m.send(action{kind: testStartup})
			case key == "s" || key == "S":
				m.activateCommand("start")
			}
			break
		}
		if m.canEdit() {
			if key == "tab" && m.state.cfg.AgentModels && !m.requestBusy() {
				ids := m.state.modelIDs()
				if len(ids) > 0 {
					m.testModel = ids[(slices.Index(ids, m.testModel)+1)%len(ids)]
					m.notice = ""
				}
				break
			}
			// Up on the first line and Down on the last line recall earlier prompts.
			if key == "up" && m.prompt.Line() == 0 && m.recallPrompt(true) || key == "down" && m.prompt.Line() == m.prompt.LineCount()-1 && m.recallPrompt(false) {
				break
			}
			if key == "enter" {
				if m.waitingForAgents() {
					break
				}
				prompt := m.prompt.Value()
				switch {
				case strings.TrimSpace(prompt) == "":
					m.notice = "Enter a prompt first."
				case !m.canSubmit():
					m.showSubmitWait()
				case m.send(action{kind: submit, value: prompt, model: m.promptModel()}):
					m.notice = ""
					m.recall, m.draft = 0, ""
					m.pendingSubmission = m.state.submissions + 1
					m.previousRequest = m.state.request.id
					m.state.request = requestView{id: "pending"}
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
		}
	case tea.PasteMsg:
		if m.menu {
			m.updateCommand(v)
			break
		}
		if m.editing || m.panelKind == homePanel && m.canEdit() {
			if m.editing && m.input == enrolAgent && strings.Contains(v.Content, "://") {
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
	m.notice = "Input rejected. A prompt can contain at most 16 KiB of UTF-8 text."
}

// ctrlC cancels an active request. A running role exits only on a second press
// within exitConfirmWindow, so a late press after a short answer cannot stop the
// Controller and its application API by accident. Other states keep one press.
func (m *screen) ctrlC() {
	if m.requestBusy() || m.state.phase != running || m.exitArmed && m.state.now.Sub(m.exitArmedAt) < exitConfirmWindow {
		m.exitArmed = false
		m.interrupt()
		return
	}
	m.exitArmed, m.exitArmedAt = true, m.state.now
	m.notice = "Press Ctrl-C again to exit. Exiting stops the Controller and the application API."
	if m.state.role == config.RoleWorker {
		m.notice = "Press Ctrl-C again to exit. Use /stop to stop serving and keep this workspace."
	}
}
func (m *screen) interrupt() {
	if m.state.request.cleanup == cleanupChecking {
		m.notice = cleanupInProgress
		if m.state.request.joined {
			return
		}
	}
	if m.requestBusy() {
		notifyModel(m.controls.cancelRequest)
	} else {
		notifyModel(m.controls.interrupt)
	}
}
func (m *screen) consume() {
	r := m.state.request
	if r.id == "" || r.id == m.clearedRequest {
		return
	}
	if len(m.records) == 0 || m.records[len(m.records)-1].id != r.id {
		m.records = append(m.records, record{id: r.id, prompt: cleanText(r.prompt)})
		m.clean = sanitizer{}
		if m.panelKind == homePanel {
			m.scroll = 0
		}
	}
	rec := &m.records[len(m.records)-1]
	if r.text != nil {
		rec.response += m.clean.text(r.text.drain())
	}
	if r.workerID != "" {
		rec.worker = agentName(r.workerID)
	}
	rec.finish, rec.outputTokens = r.finish, r.outputTokens
	rec.failure = cleanText(r.failure)
	rec.cleanup = r.cleanup
	rec.timedOut = r.timedOut
	rec.done = r.joined && r.cleanup != cleanupChecking
	if !r.firstText.IsZero() {
		rec.first = r.firstText.Sub(r.started)
	}
	end := r.ended
	if end.IsZero() {
		end = m.state.now
	}
	rec.total = end.Sub(r.started)
	m.trimHistory()
}

const transcriptLimit = 32 * 1024
const omission = "[Earlier text omitted.]\n"

func (m *screen) trimHistory() {
	bytes := func() int {
		n := 0
		for _, r := range m.records {
			n += len(r.prompt) + len(r.response)
			if r.omitted {
				n += len(omission)
			}
		}
		return n
	}
	for i := 0; i < len(m.records)-1 && bytes() > transcriptLimit; i++ {
		if m.records[i].done && m.records[i].response != "" {
			m.records[i].response = ""
			m.records[i].omitted = true
		}
	}
	for len(m.records) > 1 && (len(m.records) > 32 || bytes() > transcriptLimit) {
		if m.records[0].cleanup == cleanupUnconfirmed {
			m.forgottenCleanup = true
		}
		copy(m.records, m.records[1:])
		m.records[len(m.records)-1] = record{}
		m.records = m.records[:len(m.records)-1]
	}
	if len(m.records) > 0 && bytes() > transcriptLimit {
		r := &m.records[0]
		r.omitted = true
		keep := max(0, transcriptLimit-len(r.prompt)-len(omission))
		r.response = suffix(r.response, keep)
	}
}
func suffix(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := len(s) - n
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return strings.Clone(s[i:])
}
func cleanText(s string) string { var c sanitizer; return c.text(s) }
func eligible(w *meshv1.WorkerInfo, model string) bool {
	return w != nil && w.State == meshv1.WorkerState_WORKER_STATE_READY && w.Report != nil && w.Report.RuntimeState == meshv1.RuntimeState_RUNTIME_STATE_READY && !w.Report.Active && w.Report.ActiveRequestId == nil && w.ReservedRequestId == nil && w.GetModel().GetId() == model && w.Capacity == 1 && w.HeartbeatAgeMilliseconds < 10000
}
func confirmsCleanup(w *meshv1.WorkerInfo, id string, canceled, started time.Time) bool {
	if id == "" || w == nil || w.WorkerId != id || canceled.IsZero() || !started.After(canceled) || w.State != meshv1.WorkerState_WORKER_STATE_READY || w.Report == nil || w.Report.RuntimeState != meshv1.RuntimeState_RUNTIME_STATE_READY || w.Report.Active || w.Report.ActiveRequestId != nil || w.ReservedRequestId != nil {
		return false
	}
	elapsed := uint64(started.Sub(canceled) / time.Millisecond)
	return elapsed > 0 && w.HeartbeatAgeMilliseconds < elapsed
}
func duration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%d ms", max(0, d.Milliseconds()))
	}
	return fmt.Sprintf("%.1f s", d.Seconds())
}
