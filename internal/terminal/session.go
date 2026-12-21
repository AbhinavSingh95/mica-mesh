package terminal

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/AbhinavSingh95/mica-mesh/internal/app"
	"github.com/AbhinavSingh95/mica-mesh/internal/client"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/discovery"
	"github.com/AbhinavSingh95/mica-mesh/internal/doctor"
	"github.com/AbhinavSingh95/mica-mesh/internal/hardware"
	"github.com/AbhinavSingh95/mica-mesh/internal/protocol"
	"github.com/AbhinavSingh95/mica-mesh/internal/remote"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Options carries the parsed role and connection policy. A zero Role opens the
// picker. Agent resolves an absent Layout or Release only when it needs assets.
type Options struct {
	Config      config.Config
	Assets      config.AssetFields
	Layout      setup.Layout
	Release     *setup.Release
	Role        config.Role
	GuidedSetup bool // A bare interactive role command follows the role picker's setup.
	Network     app.NetworkMode
	RemoteDir   string
	Version     string // Shown in the header. Empty means a development build.
}

func (o Options) displayVersion() string {
	if o.Version == "" {
		return "development"
	}
	return o.Version
}

func (o Options) initialState(now time.Time) sessionSnapshot {
	state := sessionSnapshot{network: o.Network, role: o.Role, phase: idle, cfg: o.Config, version: o.displayVersion(), now: now}
	switch o.Role {
	case 0:
		state.phase = picking
		return state
	case config.RoleWorker:
		state.manualModel = o.Assets.ModelPath
	case config.RoleController:
		state.phase = checking
	}
	if o.GuidedSetup && o.Network == app.LAN {
		state.phase, state.step = idle, connectionStep
		if o.Role == config.RoleWorker && !state.manualModel {
			state.step = modelStep
		}
	}
	return state
}

// Run owns one role at a time inside the Console's single program lifetime.
func Run(ctx context.Context, o Options, c *Console) error {
	if o.Role != 0 && o.Role != config.RoleController && o.Role != config.RoleWorker {
		return errors.New("choose one role: Controller or Agent")
	}
	model := newScreen(o)
	model.console = c
	box := newMailbox()
	model.mailbox = box
	s := newSession(o, productionEffects(), model.controls, box)
	return c.run(ctx, model, func(ctx context.Context, p *tea.Program) error {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		bridge, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-bridge.Done():
					return
				case <-box.wake:
					p.Send(observationMsg{})
				}
			}
		}()
		err := s.run(ctx, ticker.C)
		stop()
		<-done
		return err
	})
}

// textQueue charges accepted bytes until the model consumes them.
type textQueue struct {
	mu    sync.Mutex
	data  [32 * 1024]byte
	n     int
	space chan struct{}
	wake  chan struct{}
}

func newTextQueue(wake chan struct{}) *textQueue {
	return &textQueue{space: make(chan struct{}, 1), wake: wake}
}
func (q *textQueue) put(ctx context.Context, text string) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		q.mu.Lock()
		if len(text) <= len(q.data)-q.n {
			q.n += copy(q.data[q.n:], text)
			q.mu.Unlock()
			notifyModel(q.wake)
			return nil
		}
		q.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-q.space:
		}
	}
}
func (q *textQueue) drain() string {
	q.mu.Lock()
	text := string(q.data[:q.n])
	q.n = 0
	q.mu.Unlock()
	notifyModel(q.space)
	return text
}

type sessionMailbox struct {
	mu    sync.Mutex
	state sessionSnapshot
	wake  chan struct{}
}

func newMailbox() *sessionMailbox                   { return &sessionMailbox{wake: make(chan struct{}, 1)} }
func (m *sessionMailbox) snapshot() sessionSnapshot { m.mu.Lock(); defer m.mu.Unlock(); return m.state }
func (m *sessionMailbox) publish(s sessionSnapshot) {
	m.mu.Lock()
	m.state = s
	m.mu.Unlock()
	notifyModel(m.wake)
}

// discoveryProblem names why a LAN browse or advertisement failed. Callers add
// the manual route for their role. It is empty for nil.
func discoveryProblem(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, discovery.ErrLocalNetworkDenied):
		return "macOS blocked local network access. Allow your terminal app in System Settings › Privacy & Security › Local Network, then restart this role."
	default:
		return "LAN discovery failed. /logs has details."
	}
}

func capacityFresh(at, now time.Time) bool {
	return !at.IsZero() && !now.Before(at) && now.Sub(at) < 3*time.Second
}

// The coordinator owns role transitions. Operation channels hold one terminal
// result; replaceable progress lives in observations. No effect runs in tea.Cmd.
type operationResult struct {
	kind         flow
	enrolment    enrolment
	profile      setup.HardwareProfile
	pressure     hardware.Pressure
	profilePath  string
	options      Options
	needsConsent bool
	localModel   bool
	modelFiles   map[string]bool
	process      *roleHandle
	interfaces   []discovery.InterfaceAddress
	diagnosis    string
	err          error
}
type pollResult struct {
	started time.Time
	status  *meshv1.GetClusterStatusResponse
	agent   app.AgentStatus
	err     error
}
type observations struct {
	mu         sync.Mutex
	progress   setup.Progress
	candidates []discovery.Candidate
	discovery  string // Why the last LAN browse failed; empty after success.
	generation uint64
	wake       chan struct{}
}
type requestOwner struct {
	mu     sync.Mutex
	view   requestView
	cancel context.CancelFunc
	done   chan error
}

func (r *requestOwner) snapshot() requestView { r.mu.Lock(); defer r.mu.Unlock(); return r.view }

type session struct {
	initial         Options // Restore invocation settings when the operator changes roles.
	options         Options
	state           sessionSnapshot
	effects         sessionEffects
	controls        controls
	mailbox         *sessionMailbox
	roleCtx         context.Context
	cancelRole      context.CancelFunc
	operation       chan operationResult
	process         *roleHandle
	processDone     chan error
	client          *controllerConnection
	poll            chan pollResult
	lastPoll        time.Time
	request         *requestOwner
	requestWake     chan struct{}
	observations    observations
	choiceMu        sync.Mutex
	choice          string
	generation      uint64
	operationAction actionKind
}

func newSession(o Options, e sessionEffects, c controls, m *sessionMailbox) *session {
	return &session{initial: o, options: o, state: o.initialState(e.now()), effects: e, controls: c, mailbox: m, requestWake: make(chan struct{}, 1), observations: observations{wake: make(chan struct{}, 1)}}
}
func (s *session) publish() {
	s.state.operationBusy = s.operation != nil
	s.state.now = s.effects.now()
	if s.request != nil {
		s.state.request = s.request.snapshot()
	}
	s.mailbox.publish(s.state)
}
func (s *session) run(ctx context.Context, ticks <-chan time.Time) (result error) {
	defer func() { result = errors.Join(result, s.stopRole()) }()
	if s.options.Role != 0 {
		s.beginRole(ctx, s.options.Role)
	} else {
		s.publish()
	}
	for {
		var requestDone <-chan error
		if s.request != nil && !s.request.snapshot().joined {
			requestDone = s.request.done
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.controls.exit:
			return nil
		case <-s.controls.cancelRequest:
			// Enter and Ctrl-C can arrive before the coordinator sees either. Process
			// the accepted submission first; this request control can never exit a role.
			select {
			case a := <-s.controls.actions:
				if err := s.handle(ctx, a); err != nil {
					return err
				}
			default:
			}
			if s.request != nil && !s.request.snapshot().joined {
				s.cancelRequest()
			} else {
				s.state.notice = "The request has ended. Cleanup status remains shown."
				s.publish()
			}
		case <-s.controls.interrupt:
			if s.request != nil && !s.request.snapshot().joined {
				s.cancelRequest()
				break
			}
			if s.request != nil && s.request.snapshot().cleanup == cleanupChecking {
				s.state.notice = "Cleanup is in progress. Wait for the result."
				s.publish()
				break
			}
			if s.state.role == config.RoleWorker && (s.operation != nil || s.state.phase == awaitingConsent || s.state.phase == choosingNetwork) {
				if err := s.cancelAgent(ctx); err != nil {
					return err
				}
				break
			}
			if s.state.phase == checking || s.state.phase == preparing || s.state.phase == awaitingConsent {
				if err := s.toPicker(); err != nil {
					return err
				}
				break
			}
			return nil
		case a := <-s.controls.actions:
			if err := s.handle(ctx, a); err != nil {
				return err
			}
		case op := <-s.operation:
			s.operation = nil
			s.completeOperation(op)
		case err := <-s.processDone:
			s.processDone = nil
			closeErr := s.stopRole()
			if s.state.role == config.RoleWorker {
				s.roleCtx, s.cancelRole = context.WithCancel(ctx)
			}
			s.fail(errors.Join(err, closeErr, errors.New("role stopped; press F5 to retry or F3 to choose a role")))
		case p := <-s.poll:
			s.poll = nil
			s.applyPoll(p)
		case err := <-requestDone:
			r := s.request
			r.mu.Lock()
			r.view.joined = true
			r.view.ended = s.effects.now()
			if err != nil && r.view.canceled.IsZero() {
				r.view.failure = err.Error()
				code := status.Code(err)
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || code == codes.Canceled || code == codes.DeadlineExceeded {
					r.view.canceled = s.effects.now()
					deadline := r.view.started.Add(s.options.Config.Timeout)
					if (errors.Is(err, context.DeadlineExceeded) || code == codes.DeadlineExceeded) && deadline.Before(r.view.canceled) {
						r.view.canceled = deadline
					}
					r.view.cleanup = cleanupChecking
				}
			}
			r.mu.Unlock()
			r.cancel()
			s.observeCleanup()
			s.publish()
		case <-s.requestWake:
			s.publish()
		case <-s.observations.wake:
			s.observations.mu.Lock()
			if s.observations.generation == s.generation {
				s.state.progress = s.observations.progress
				s.state.candidates = append([]discovery.Candidate(nil), s.observations.candidates...)
				s.state.discoveryProblem = s.observations.discovery
			}
			s.observations.mu.Unlock()
			s.publish()
		case <-ticks:
			s.state.now = s.effects.now()
			if s.state.profile.Hardware != nil && s.state.now.Sub(s.state.profile.CapturedAt) >= 3*time.Second {
				s.state.profileNotice = ""
			}
			s.observeCleanup()
			if !capacityFresh(s.state.statusAt, s.state.now) {
				s.state.status = nil
			}
			s.startPoll()
			s.publish()
		}
	}
}
func (s *session) beginRole(parent context.Context, role config.Role) {
	s.generation++
	s.options.Role = role
	if s.options.Network == app.Local {
		if role == config.RoleController {
			s.options.Config.ControllerAddress = ""
		} else if s.options.Config.ControllerAddress == "" {
			s.options.Config.ControllerAddress = "127.0.0.1:50051"
		}
	}
	s.state = s.options.initialState(s.effects.now())
	s.roleCtx, s.cancelRole = context.WithCancel(parent)
	s.choiceMu.Lock()
	s.choice = ""
	s.choiceMu.Unlock()
	s.observations.mu.Lock()
	s.observations.generation = s.generation
	s.observations.candidates = nil
	s.observations.discovery = ""
	s.observations.progress = setup.Progress{}
	s.observations.mu.Unlock()
	if role == config.RoleWorker {
		s.operation = make(chan operationResult, 1)
		out, ctx, o, e := s.operation, s.roleCtx, s.options, s.effects
		go func() {
			p, path, err := e.loadProfile(ctx, o)
			r := operationResult{kind: idle, profile: p, profilePath: path, err: err}
			if !o.Assets.ModelPath {
				r.modelFiles = o.Layout.ModelFiles(ctx)
			}
			if o.Network == app.Remote {
				r.enrolment = checkEnrolment(o.RemoteDir)
			}
			out <- r
		}()
		s.publish()
		return
	}
	s.operationAction = startAgent
	if !s.state.choosingSetup() {
		s.beginNetwork()
	}
	s.publish()
}

// Keep only display data in the workspace. Startup rechecks the credential.
type enrolment struct {
	info    remote.AgentInfo
	problem string
}

func checkEnrolment(dir string) enrolment {
	info, _, err := remote.AgentIdentity(dir)
	if errors.Is(err, os.ErrNotExist) {
		return enrolment{problem: "No saved access. Ask the owner for an invitation file."}
	}
	if err != nil {
		return enrolment{problem: err.Error()}
	}
	return enrolment{info: info}
}

func (s *session) checkRemote(a action) {
	kind := checkingRemote
	if a.kind == enrolAgent {
		kind = enrolling
	}
	s.state.phase = kind
	s.state.notice = ""
	s.operation = make(chan operationResult, 1)
	out, parent, o := s.operation, s.roleCtx, s.options
	go func() {
		dir, err := o.Layout.ManagedDataRoot()
		if err == nil && kind == enrolling {
			err = remote.EnrolFile(parent, invitationPath(a.value), dir)
		}
		o.RemoteDir = dir
		r := operationResult{kind: kind, options: o, err: err}
		if err == nil {
			r.enrolment = checkEnrolment(dir)
		}
		out <- r
	}()
	s.publish()
}

// Restoring the invocation's network settings must keep prepared files, the
// runtime port and serving rules chosen in this session.
func (s *session) setNetwork(mode app.NetworkMode) {
	cfg := &s.options.Config
	if mode == app.Local {
		cfg.LocalDefaults(s.options.Role)
	} else if s.options.Network == app.Local {
		initial := s.initial.Config
		cfg.ControllerListen, cfg.ControllerAddress = initial.ControllerListen, initial.ControllerAddress
		cfg.WorkerListen, cfg.HTTPListen = initial.WorkerListen, initial.HTTPListen
		cfg.AdvertiseAddress = initial.AdvertiseAddress
	}
	if mode != app.Remote {
		s.options.RemoteDir = ""
		s.state.enrolment = enrolment{}
	}
	s.options.Network, s.state.network = mode, mode
	if s.state.step != noGuide {
		s.state.step = reviewStep
	}
	if s.state.role == config.RoleController {
		s.state.cfg = *cfg
		s.beginNetwork()
		s.publish()
		return
	}
	s.reviewAgentSettings()
}

func (s *session) reviewAgentSettings() {
	s.state.cfg = s.options.Config
	if s.state.step == reviewStep && !s.state.needsEnrolment() && !s.state.modelPrepared {
		// Read the installation record. Only consent can run prepare.
		s.beginAgentOperation(prepareModel)
		return
	}
	s.publish()
}

// Accept paths pasted from Finder or a terminal without evaluating shell input.
func invitationPath(input string) string {
	path := strings.TrimSpace(input)
	if len(path) >= 2 && (path[0] == '\'' || path[0] == '"') && path[0] == path[len(path)-1] {
		path = path[1 : len(path)-1]
	} else {
		path = strings.ReplaceAll(path, "\\ ", " ")
	}
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

func (s *session) completeOperation(r operationResult) {
	if r.kind == profiling || r.kind == checking || r.kind == probing || r.kind == preparing {
		s.state.pressure, s.state.pressureAt = r.pressure, s.effects.now()
	}
	if r.kind == probing {
		s.state.phase = idle
		s.state.startupVerified = r.err == nil
		if r.err != nil {
			s.state.notice = "Startup test failed. " + cleanText(r.err.Error())
		}
		s.publish()
		return
	}
	if r.modelFiles != nil {
		s.state.modelFiles = r.modelFiles
	}
	if r.kind == enrolling || r.kind == checkingRemote {
		s.state.phase = idle
		if r.err != nil {
			s.state.notice = cleanText(r.err.Error())
			if r.kind == enrolling {
				s.state.notice = "Enrolment failed: " + s.state.notice + ". Use /enrol to retry."
			}
			s.publish()
			return
		}
		s.options = r.options
		s.state.enrolment = r.enrolment
		if r.kind == enrolling {
			s.state.notice = "Credential saved on this Mac."
		}
		s.setNetwork(app.Remote)
		return
	}
	if r.kind == idle {
		s.state.phase = idle
		s.state.enrolment = r.enrolment
		s.state.profilePath = r.profilePath
		if r.err == nil {
			s.state.profile, s.state.profilePath = r.profile, r.profilePath
			s.state.profileNotice = ""
		} else if !errors.Is(r.err, os.ErrNotExist) {
			s.state.profileNotice = "Cannot read saved profile: " + cleanText(r.err.Error()) + ". Use /profile to collect it again."
		}
		s.publish()
		return
	}
	if r.kind == profiling && r.err != nil && s.state.step == modelStep {
		// Optional inventory must never block model selection.
		s.state.phase = idle
		s.state.notice = "Profile failed. Retry with P or continue.\n" + cleanText(r.err.Error())
		s.publish()
		return
	}
	if r.kind == profiling && r.err == nil {
		s.state.profile, s.state.profilePath = r.profile, r.profilePath
		s.state.profileNotice = "Profile saved."
		s.state.phase = idle
		s.state.notice = ""
		s.publish()
		return
	}
	if r.kind == choosingNetwork && r.err != nil && s.state.step == reviewStep {
		s.state.phase = choosingNetwork
		s.state.interfaces = nil
		s.state.notice = r.err.Error()
		s.publish()
		return
	}
	if r.err != nil {
		if r.process != nil {
			r.err = errors.Join(r.err, r.process.close(), r.process.wait())
		}
		s.fail(r.err)
		return
	}
	switch r.kind {
	case checking:
		s.options = r.options
		s.state.cfg = r.options.Config
		s.state.interfaces = r.interfaces
		switch {
		case r.needsConsent && s.operationAction == prepareModel:
			s.state.download = setup.ModelDownload(s.options.Layout)
			s.state.localModel = r.localModel
			s.state.phase = awaitingConsent
		case r.needsConsent:
			// Missing files are a normal first step, not a runtime failure.
			s.state.phase = idle
			s.state.notice = "Model files need setup. Press Enter for /setup, then S for /start."
		case s.operationAction == prepareModel:
			s.modelPrepared()
		case s.operationAction == testStartup:
			s.state.modelPrepared = true
			s.state.phase = probing
			s.operation = make(chan operationResult, 1)
			out, ctx, o, e := s.operation, s.roleCtx, s.options, s.effects
			go func() {
				err := e.testStartup(ctx, o)
				out <- operationResult{kind: probing, pressure: e.pressure(), err: err}
			}()
		default:
			s.state.modelPrepared = true
			s.beginNetwork()
		}
	case choosingNetwork:
		s.state.interfaces = r.interfaces
		s.state.phase = choosingNetwork
		s.state.notice = ""
	case preparing:
		s.options.Config = r.options.Config
		s.state.cfg = r.options.Config
		s.modelPrepared()
	case starting:
		s.process = r.process
		s.state.endpoint = r.process.endpoint
		s.state.apiBaseURL = r.process.apiBaseURL
		if r.process.advertiseErr != nil {
			s.state.discoveryProblem = "Agents cannot discover this Controller. " + discoveryProblem(r.process.advertiseErr) + " Agents can still connect by address."
		}
		s.processDone = make(chan error, 1)
		out := s.processDone
		p := r.process
		go func() { out <- p.wait() }()
		if s.options.Role == config.RoleController {
			var err error
			s.client, err = s.effects.connect(r.process.dialAddress)
			if err != nil {
				s.fail(err)
				return
			}
		}
		s.state.phase = running
		s.state.step = noGuide
		s.lastPoll = time.Time{}
		s.startPoll()
	default:
		s.state.diagnosis = r.diagnosis
		s.state.enrolment = r.enrolment
	}
	s.publish()
}
func (s *session) beginNetwork() {
	if s.options.Network != app.LAN {
		s.startRole()
		return
	}
	s.state.phase = checking
	s.operation = make(chan operationResult, 1)
	out, o, e := s.operation, s.options, s.effects
	go func() {
		r := operationResult{kind: choosingNetwork}
		r.interfaces, r.err = e.interfaces()
		if r.err == nil {
			listen := o.Config.WorkerListen
			if o.Role == config.RoleController {
				listen = o.Config.ControllerListen
			}
			host, _, _ := net.SplitHostPort(listen)
			filtered := r.interfaces[:0]
			for _, v := range r.interfaces {
				if o.Config.AdvertiseAddress != "" && v.IPv4 != o.Config.AdvertiseAddress {
					continue
				}
				if ip := net.ParseIP(host); ip != nil && !ip.IsUnspecified() && ip.String() != v.IPv4 {
					continue
				}
				filtered = append(filtered, v)
			}
			r.interfaces = filtered
			if len(filtered) == 0 {
				r.err = errors.New("No usable LAN interface. Check your network connection.")
			}
		}
		out <- r
	}()
}
func (s *session) modelPrepared() {
	s.state.modelPrepared = true
	s.state.phase = idle
	if s.state.step != reviewStep {
		s.state.notice = "Model files are prepared."
	}
}

func (s *session) beginAgentOperation(kind actionKind) {
	if kind == startAgent && s.state.needsEnrolment() {
		s.state.notice = "Use /enrol before starting. If you replaced the credential, run /doctor."
		s.publish()
		return
	}
	s.operationAction = kind
	s.state.notice = ""
	s.operation = make(chan operationResult, 1)
	out, ctx, o, e := s.operation, s.roleCtx, s.options, s.effects
	if kind == profileMachine {
		s.state.phase = profiling
		go func() {
			p, path, err := e.profile(ctx, o)
			out <- operationResult{kind: profiling, profile: p, profilePath: path, pressure: e.pressure(), err: err}
		}()
	} else {
		s.state.modelPrepared = false
		s.state.startupVerified = false
		s.state.phase = checking
		review := s.state.step == reviewStep && kind == prepareModel
		go func() {
			// File checks do not enumerate interfaces or open a listener.
			r := operationResult{kind: checking}
			r.options, r.needsConsent, r.err = e.check(ctx, o)
			if review && r.err == nil && r.needsConsent {
				r.localModel, r.err = r.options.Layout.HasModelFile(ctx)
			}
			r.pressure = e.pressure()
			out <- r
		}()
	}
	s.publish()
}
func (s *session) cancelAgent(ctx context.Context) error {
	backToConnection := s.state.phase == awaitingConsent && s.state.step == reviewStep
	err := s.stopRole()
	s.roleCtx, s.cancelRole = context.WithCancel(ctx)
	s.state.phase = idle
	s.state.endpoint = ""
	s.state.agent = app.AgentStatus{}
	s.state.candidates = nil
	s.state.discoveryProblem = ""
	s.observations.mu.Lock()
	s.observations.candidates = nil
	s.observations.discovery = ""
	s.observations.mu.Unlock()
	s.choiceMu.Lock()
	s.choice = ""
	s.choiceMu.Unlock()
	s.state.notice = "Agent is stopped."
	if backToConnection {
		s.state.step = connectionStep
		s.state.notice = ""
	}
	if err != nil {
		s.state.notice = "Agent stopped with an error: " + cleanText(err.Error()) + ". Use /doctor."
	}
	s.publish()
	return nil
}
func (s *session) startRole() {
	s.state.phase = starting
	s.state.notice = ""
	s.operation = make(chan operationResult, 1)
	out := s.operation
	o := s.options
	ctx := s.roleCtx
	e := s.effects
	generation := s.generation
	resolver := func(ctx context.Context, explicit string) (string, error) {
		s.choiceMu.Lock()
		choice := s.choice
		s.choiceMu.Unlock()
		if choice == "" {
			choice = explicit
		}
		if choice != "" {
			s.observations.mu.Lock()
			if s.observations.generation == generation {
				s.observations.discovery = ""
			}
			s.observations.mu.Unlock()
			return choice, nil
		}
		choices, err := e.candidates(ctx)
		s.observations.mu.Lock()
		if s.observations.generation == generation {
			s.observations.candidates = append([]discovery.Candidate(nil), choices...)
			if problem := discoveryProblem(err); problem != "" {
				s.observations.discovery = problem + " Or enter the Controller address with /controller."
			} else {
				s.observations.discovery = ""
			}
		}
		s.observations.mu.Unlock()
		notifyModel(s.observations.wake)
		if err != nil {
			return "", err
		}
		if len(choices) == 1 {
			return choices[0].Address, nil
		}
		return "", errors.New("waiting for Controller selection")
	}
	go func() {
		p, err := e.start(ctx, o.Config, o.Role, app.Options{Network: o.Network, ResolveController: resolver, RemoteDir: o.RemoteDir})
		out <- operationResult{kind: starting, process: p, err: err}
	}()
}
func (s *session) prepare() {
	s.state.phase = preparing
	s.state.notice = ""
	s.operation = make(chan operationResult, 1)
	out := s.operation
	o := s.options
	ctx := s.roleCtx
	generation := s.generation
	go func() {
		cfg, err := s.effects.prepare(ctx, o, func(p setup.Progress) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			s.observations.mu.Lock()
			if s.observations.generation == generation {
				s.observations.progress = p
			}
			s.observations.mu.Unlock()
			notifyModel(s.observations.wake)
			return nil
		})
		o.Config = cfg
		out <- operationResult{kind: preparing, options: o, modelFiles: o.Layout.ModelFiles(ctx), pressure: s.effects.pressure(), err: err}
	}()
	s.publish()
}
func (s *session) fail(err error) {
	s.state.phase = failed
	s.state.status = nil
	var unavailable *setup.ErrNotPrepared
	if errors.As(err, &unavailable) && unavailable.PackageInvalid {
		s.state.notice = "Agent package unavailable\n" + cleanText(err.Error())
		s.publish()
		return
	}
	operation := "Operation"
	switch s.operationAction {
	case profileMachine:
		operation = "Hardware profile"
	case prepareModel:
		operation = "Model setup"
	case testStartup:
		operation = "Startup test"
	case startAgent:
		operation = "Agent start"
		if s.state.role == config.RoleController {
			operation = "Controller start"
		}
	}
	s.state.notice = operation + " failed: " + cleanText(err.Error()) + "\nUse /retry, /doctor, or /roles."
	if s.operationAction == startAgent && s.state.role == config.RoleWorker {
		s.state.notice += " Use /setup if model files are missing."
	}
	s.publish()
}
func (s *session) handle(ctx context.Context, a action) error {
	if s.state.choosingSetup() {
		switch a.kind {
		case profileMachine:
			if s.state.step != modelStep {
				return nil
			}
		case selectModel, setConnection, backStep, returnToPicker, diagnose, cancelOperation:
		default:
			return nil
		}
	}
	var blocked bool
	switch a.kind {
	case consent, acceptNetwork, useLocalNetwork, chooseInterface:
		blocked = s.operation != nil
	case toggleMains, toggleActivity, selectModel, setConnection, backStep, enrolAgent, profileMachine, prepareModel, testStartup, startAgent, changePort, changeAddress, retry:
		blocked = s.state.role == config.RoleWorker && (s.operation != nil || s.state.phase == awaitingConsent || s.state.phase == choosingNetwork)
	}
	if blocked {
		s.state.notice = "An operation is in progress. Use /cancel, or wait for it to finish."
		s.publish()
		return nil
	}
	switch a.kind {
	case backStep:
		if s.state.role == config.RoleController && s.state.phase == choosingNetwork {
			if s.state.step == noGuide {
				return s.toPicker()
			}
			s.state.phase, s.state.interfaces = idle, nil
		}
		if s.state.phase != idle {
			return nil
		}
		switch s.state.step {
		case reviewStep:
			s.state.step = connectionStep
		case connectionStep:
			if s.state.role == config.RoleController || s.state.manualModel {
				return s.toPicker()
			}
			s.state.step = modelStep
		case modelStep:
			return s.toPicker()
		}
		s.state.notice = ""
		s.publish()
	case setConnection:
		if s.process != nil || s.operation != nil {
			return nil
		}
		// The existing /remote shortcut is also available on a stopped LAN Agent.
		shortcut := !s.state.choosingSetup() && s.state.network == app.LAN
		if s.state.role == config.RoleWorker && a.network == app.Remote && (s.state.step == connectionStep || shortcut) {
			s.checkRemote(a)
		} else if s.state.step == connectionStep && (a.network == app.Local || a.network == app.LAN) {
			s.state.notice = ""
			s.setNetwork(a.network)
		}
	case selectModel:
		if s.state.role != config.RoleWorker || s.process != nil {
			return nil
		}
		model, ok := config.LookupModel(a.value)
		if !ok {
			return nil
		}
		if s.state.manualModel {
			s.state.notice = "Restart without --model-path to select a managed model."
			s.publish()
			return nil
		}
		if s.options.Config.ContextTokens != a.contextTokens {
			s.options.Config.ContextTokens = a.contextTokens
			s.state.startupVerified = false
		}
		if model.ID != s.options.Config.Model {
			s.options.Config.Model, s.options.Config.ModelDescriptor = model.ID, model.Model
			s.options.Config.ModelPath = ""
			s.state.modelPrepared = false
			s.state.startupVerified = false
		}
		s.state.notice = ""
		if s.state.step == modelStep {
			s.state.step = connectionStep
		}
		s.reviewAgentSettings()
	case toggleMains, toggleActivity:
		if s.state.role != config.RoleWorker || s.process != nil {
			return nil
		}
		switch a.kind {
		case toggleMains:
			s.options.Config.MainsOnly = !s.options.Config.MainsOnly
			s.state.notice = "Serve only on mains power · " + onOff(s.options.Config.MainsOnly)
		case toggleActivity:
			s.options.Config.PauseOnUse = !s.options.Config.PauseOnUse
			s.state.notice = "Pause until the Mac is idle for five minutes · " + onOff(s.options.Config.PauseOnUse)
		}
		s.state.cfg = s.options.Config
		s.publish()
	case enrolAgent:
		if s.state.role == config.RoleWorker && s.process == nil {
			s.checkRemote(a)
		}
	case profileMachine, prepareModel, testStartup, startAgent:
		if a.kind == testStartup && (!s.state.modelPrepared || s.state.phase != idle) {
			return nil
		}
		if s.state.role != config.RoleWorker {
			return nil
		}
		if s.process != nil {
			s.state.notice = "Agent is running. Use /stop first."
			s.publish()
			return nil
		}
		s.beginAgentOperation(a.kind)
	case stopAgent, cancelOperation:
		if a.kind == cancelOperation && s.process != nil {
			s.state.notice = "Agent is running. Use /stop to stop it."
			s.publish()
			return nil
		}
		if s.state.role == config.RoleWorker {
			return s.cancelAgent(ctx)
		}
	case chooseRole:
		if s.state.phase == picking && (a.role == config.RoleController || a.role == config.RoleWorker) {
			s.options.GuidedSetup = true
			s.beginRole(ctx, a.role)
		}
	case useLocalNetwork:
		if s.state.role != config.RoleController || s.state.step != reviewStep || s.state.phase != choosingNetwork {
			return nil
		}
		s.state.interfaces = nil
		s.setNetwork(app.Local)
	case acceptNetwork, chooseInterface:
		if s.state.phase != choosingNetwork {
			return nil
		}
		if len(s.state.interfaces) == 0 {
			s.beginNetwork()
			s.publish()
			return nil
		}
		if a.kind == chooseInterface {
			found := false
			for _, v := range s.state.interfaces {
				if v.IPv4 == a.value {
					found = true
				}
			}
			if !found {
				return nil
			}
			s.options.Config.AdvertiseAddress = a.value
			s.state.cfg = s.options.Config
		} else if len(s.state.interfaces) > 1 {
			return nil
		} else {
			s.options.Config.AdvertiseAddress = s.state.interfaces[0].IPv4
			s.state.cfg = s.options.Config
		}
		s.startRole()
		s.publish()
	case consent:
		if s.state.phase == awaitingConsent {
			s.prepare()
		}
	case returnToPicker:
		return s.toPicker()
	case retry:
		if s.state.phase == failed || s.state.phase == running && s.state.role == config.RoleWorker && s.state.agent.Report != nil && s.state.agent.Report.RuntimeState == meshv1.RuntimeState_RUNTIME_STATE_UNHEALTHY {
			role := s.options.Role
			if err := s.stopRole(); err != nil {
				if role == config.RoleWorker {
					s.fail(fmt.Errorf("stop Agent before retry: %w", err))
					return nil
				}
				return err
			}
			if role == config.RoleWorker {
				s.roleCtx, s.cancelRole = context.WithCancel(ctx)
				s.beginAgentOperation(s.operationAction)
			} else {
				s.options.GuidedSetup = false // Retry the settings the operator confirmed.
				s.beginRole(ctx, role)
			}
		}
	case chooseController, changeAddress:
		if s.options.Network == app.Local {
			s.state.notice = "To change the local target, exit and run mica-mesh agent --local --controller-address 127.0.0.1:PORT."
			s.publish()
			return nil
		}
		if s.state.role != config.RoleWorker || s.state.agent.Membership.Registered {
			return nil
		}
		cfg := s.options.Config
		cfg.ControllerAddress = strings.TrimSpace(a.value)
		o := s.options
		o.Config = cfg
		if a.kind == chooseController {
			found := false
			for _, c := range s.state.candidates {
				if c.Address == cfg.ControllerAddress {
					found = true
				}
			}
			if !found {
				return nil
			}
		}
		if s.process == nil {
			o.Config.RuntimeBinary = "/unused/runtime"
			o.Config.ModelPath = "/unused/model"
		}
		if cfg.ControllerAddress == "" {
			s.state.notice = "Enter a Controller address as HOST:PORT."
		} else if err := validateRole(o); err != nil {
			s.state.notice = err.Error()
		} else {
			s.options.Config.ControllerAddress = cfg.ControllerAddress
			s.state.cfg = s.options.Config
			s.state.discoveryProblem = ""
			if s.process == nil {
				s.state.notice = "Controller address saved. Use /start to connect."
			} else {
				s.choiceMu.Lock()
				s.choice = cfg.ControllerAddress
				s.choiceMu.Unlock()
				s.state.notice = "Controller selected. Connecting now."
				if s.process.reconnect != nil { // Test handles may omit it.
					s.process.reconnect()
				}
			}
		}
		s.publish()
	case changePort:
		port, err := strconv.Atoi(strings.TrimSpace(a.value))
		if err != nil || port < 1 || port > 65535 {
			s.state.notice = "Use a runtime port from 1 to 65535."
			s.publish()
			return nil
		}
		if s.state.role != config.RoleWorker {
			return nil
		}
		if s.process != nil {
			s.state.notice = "Agent is running. Use /stop before /port."
			s.publish()
			return nil
		}
		s.options.Config.RuntimePort = port
		s.state.startupVerified = false
		s.state.cfg = s.options.Config
		s.state.notice = "Runtime port updated. Use /start when ready."
		s.publish()
	case submit:
		s.submit(a.value, a.model)
	case diagnose:
		if s.operation != nil {
			s.state.diagnosis = "A check is in progress. Wait, then use /doctor again."
			s.publish()
			return nil
		}
		s.state.diagnosis = "Checking local configuration and files…"
		s.publish()
		s.operation = make(chan operationResult, 1)
		out := s.operation
		o := s.options
		role := doctor.Controller
		if s.state.role == config.RoleWorker {
			role = doctor.Agent
		}
		mode := doctor.Preflight
		if s.process != nil && s.state.phase == running {
			mode = doctor.Active
		}
		e := s.effects
		go func() {
			check, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			r, err := e.diagnose(check, o.Config, o.Layout, role, doctor.Options{
				Mode: mode, Local: o.Network == app.Local, OutboundOnly: o.Network == app.Remote,
			})
			var b strings.Builder
			result := operationResult{kind: picking}
			if o.Network == app.Remote {
				result.enrolment = checkEnrolment(o.RemoteDir)
				if problem := result.enrolment.problem; problem != "" {
					fmt.Fprintf(&b, "Agent credential · failed\n%s\nUse /enrol with a fresh invitation.\n", problem)
				} else {
					fmt.Fprintf(&b, "Agent credential · passed\n%s · Expires %s\n", result.enrolment.info.Address, result.enrolment.info.ExpiresAt.Local().Format("02 Jan 2006"))
				}
			}
			for _, c := range r.Checks {
				fmt.Fprintf(&b, "%s · %s\n%s\n%s\n", c.Name, c.State, c.Detail, c.Action)
			}
			switch {
			case errors.Is(err, context.DeadlineExceeded):
				b.WriteString("Diagnosis timed out. Use /doctor to retry.")
			case errors.Is(err, context.Canceled):
				b.WriteString("Diagnosis canceled. Use /doctor to retry.")
			case err != nil:
				b.WriteString(err.Error())
			}
			result.diagnosis = b.String()
			out <- result
		}()
		s.publish()
	}
	return nil
}
func (s *session) toPicker() error {
	role := s.options.Role
	err := s.stopRole()
	if err != nil && role != config.RoleWorker {
		return err
	}
	s.options = s.initial
	s.options.Role = 0
	if s.options.Network == app.Remote {
		s.options.Network = app.LAN
		s.options.RemoteDir = ""
	}
	s.state = sessionSnapshot{network: s.options.Network, phase: picking, cfg: s.options.Config, version: s.options.displayVersion()}
	if err != nil {
		s.state.notice = "Agent stopped with an error: " + cleanText(err.Error()) + ". Choose Agent and use /doctor."
	}
	s.publish()
	return nil
}
func (s *session) stopRole() error {
	if s.cancelRole == nil && s.operation == nil {
		return nil
	}
	s.state.phase = stopping
	s.publish()
	if s.cancelRole != nil {
		s.cancelRole()
	}
	if s.request != nil {
		s.request.cancel()
	}
	var result error
	var startupProcess *roleHandle
	// Startup may return a handle after cancellation. Adopt and close it before join.
	if s.operation != nil {
		r := <-s.operation
		s.operation = nil
		if r.process != nil {
			s.process = r.process
			startupProcess = r.process
		}
		if r.err != nil && !errors.Is(r.err, context.Canceled) {
			result = errors.Join(result, r.err)
		}
	}
	if s.process != nil {
		result = errors.Join(result, s.process.close())
		if startupProcess != nil {
			result = errors.Join(result, startupProcess.wait())
		}
	}
	if s.poll != nil {
		<-s.poll
		s.poll = nil
	}
	if s.request != nil && !s.request.snapshot().joined {
		<-s.request.done
	}
	if s.processDone != nil {
		result = errors.Join(result, <-s.processDone)
		s.processDone = nil
	}
	if s.client != nil {
		result = errors.Join(result, s.client.close())
	}
	s.process = nil
	s.client = nil
	s.request = nil
	s.cancelRole = nil
	s.state.request = requestView{}
	s.state.status = nil
	s.lastPoll = time.Time{}
	return result
}
func (s *session) startPoll() {
	now := s.effects.now()
	if s.state.phase != running || s.poll != nil || !s.lastPoll.IsZero() && now.Sub(s.lastPoll) < time.Second {
		return
	}
	s.lastPoll = now
	s.poll = make(chan pollResult, 1)
	out := s.poll
	p := s.process
	c := s.client
	ctx := s.roleCtx
	var cleanupUntil time.Time
	if s.request != nil {
		r := s.request.snapshot()
		if r.cleanup == cleanupChecking {
			cleanupUntil = r.canceled.Add(10 * time.Second)
		}
	}
	go func() {
		// Timestamp immediately before dispatch, not when this goroutine is scheduled.
		r := pollResult{started: s.effects.now()}
		deadline := r.started.Add(2 * time.Second)
		if !cleanupUntil.IsZero() && cleanupUntil.Before(deadline) {
			deadline = cleanupUntil
		}
		if c != nil {
			call, cancel := context.WithDeadline(ctx, deadline)
			r.status, r.err = c.status(call)
			cancel()
		} else {
			r.agent, _ = p.snapshot()
		}
		out <- r
	}()
}
func (s *session) applyPoll(p pollResult) {
	s.state.agent = p.agent
	if p.agent.Report != nil {
		s.state.startupVerified = p.agent.Report.RuntimeState == meshv1.RuntimeState_RUNTIME_STATE_READY
	}
	s.state.statusAt = p.started
	s.state.status = p.status
	s.state.statusError = p.err != nil
	s.lastPoll = p.started
	if p.err != nil {
		s.state.status = nil
	}
	if s.request != nil {
		r := s.request.snapshot()
		if r.cleanup == cleanupChecking && p.err == nil && p.status != nil && s.effects.now().Before(r.canceled.Add(10*time.Second)) && !p.started.After(r.canceled.Add(10*time.Second)) {
			for _, w := range p.status.Workers {
				if confirmsCleanup(w, r.workerID, r.canceled, p.started) {
					s.request.mu.Lock()
					s.request.view.cleanup = cleanupConfirmed
					s.request.mu.Unlock()
					break
				}
			}
		}
	}
	s.observeCleanup()
	s.publish()
}
func (s *session) observeCleanup() {
	if s.request == nil {
		return
	}
	s.request.mu.Lock()
	defer s.request.mu.Unlock()
	r := &s.request.view
	if r.cleanup != cleanupChecking {
		return
	}
	// Once the stream ends without Started, no Agent can prove cleanup.
	// Refresh capacity before offering another prompt.
	unknownAgent := r.joined && r.workerID == "" && s.state.statusAt.After(r.ended)
	if unknownAgent || !s.effects.now().Before(r.canceled.Add(10*time.Second)) {
		r.cleanup = cleanupUnconfirmed
	}
}
func (s *session) cancelRequest() {
	r := s.request
	r.mu.Lock()
	if r.view.canceled.IsZero() {
		r.view.canceled = s.effects.now()
		r.view.cleanup = cleanupChecking
	}
	r.mu.Unlock()
	r.cancel()
	s.publish()
}
func (s *session) submit(prompt, model string) {
	s.state.submissions++
	s.state.notice = ""
	now := s.effects.now()
	if s.state.phase != running || s.client == nil || s.state.statusError || !capacityFresh(s.state.statusAt, now) {
		s.publish()
		return
	}
	if s.request != nil {
		r := s.request.snapshot()
		if !r.joined || r.cleanup == cleanupChecking {
			s.publish()
			return
		}
	}
	// Use the model shown when Enter was pressed, even if membership changed.
	cfg := s.options.Config
	if !cfg.AgentModels {
		model = cfg.Model
	}
	if !s.state.readyFor(model) {
		s.publish()
		return
	}
	req := client.PromptRequest(uuid.NewString(), model, prompt, cfg.MaxOutputTokens)
	if _, err := protocol.ValidateRequest(req, model); err != nil {
		s.state.notice = err.Error()
		s.publish()
		return
	}
	ctx, cancel := context.WithTimeout(s.roleCtx, cfg.Timeout)
	r := &requestOwner{view: requestView{id: req.RequestId, prompt: prompt, started: now, text: newTextQueue(s.mailbox.wake)}, cancel: cancel, done: make(chan error, 1)}
	s.request = r
	s.publish()
	c := s.client
	go func() {
		err := c.generate(ctx, req, func(event *meshv1.InferenceEvent) error {
			switch v := event.Payload.(type) {
			case *meshv1.InferenceEvent_Started:
				r.mu.Lock()
				r.view.workerID = v.Started.WorkerId
				r.view.hostname = v.Started.WorkerHostname
				r.mu.Unlock()
				notifyModel(s.requestWake)
			case *meshv1.InferenceEvent_TextDelta:
				r.mu.Lock()
				if r.view.firstText.IsZero() {
					r.view.firstText = s.effects.now()
				}
				r.mu.Unlock()
				if err := r.view.text.put(ctx, v.TextDelta.Text); err != nil {
					return err
				}
			case *meshv1.InferenceEvent_Completed:
				r.mu.Lock()
				r.view.finish, r.view.outputTokens = v.Completed.FinishReason, v.Completed.GetOutputTokens()
				r.mu.Unlock()
			}
			return nil
		})
		r.done <- err
	}()
}
