package controller

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/AbhinavSingh95/mica-mesh/internal/protocol"
	"github.com/AbhinavSingh95/mica-mesh/internal/remote"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

const (
	probeTimeout    = time.Second
	shutdownTimeout = 2 * time.Second
)

type connectionKey struct{ workerID, endpoint string }
type workerConnection struct {
	conn     *grpc.ClientConn
	users    int
	obsolete bool
}

// RequestCounts describes admitted requests since this Controller started.
// Active counts reservations, not runtime slots still in cleanup.
type RequestCounts struct {
	Active, Peak                int
	Completed, Canceled, Failed uint64
}

// Requests returns a copy without prompt data or request history.
func (s *Service) Requests() RequestCounts {
	s.mu.Lock()
	defer s.mu.Unlock()
	counts := s.counts
	counts.Active = len(s.active)
	return counts
}

// Service owns worker connections, bounded reverse probes and request cancellation.
// The process owner calls Run once, Close to begin shutdown, and stops its RPC listeners.
// Lock ordering is service mutex before registry mutex; network and cancellation
// operations happen outside both. Registry must not be expired by another owner.
type Service struct {
	Usage *remote.Usage // Remote Controller only. Set before serving.
	meshv1.UnimplementedControllerServiceServer
	mu          sync.Mutex
	id          string
	registry    *Registry
	sessions    map[string]*agentSession
	ctx         context.Context
	cancel      context.CancelFunc
	closed      bool
	running     bool
	runDone     chan struct{}
	active      map[Reservation]context.CancelFunc
	counts      RequestCounts
	idle        chan struct{}
	connections map[connectionKey]*workerConnection
	pending     map[string]bool
	queue       []string
	wake        chan struct{}
	logged      map[string]agentLog // Last logged state of each retained Agent; sweep owns it.

	// If shutdown times out, the last handler must release the writer lock.
	closeUsageOnIdle bool
}

// agentLog is the part of an Agent's state worth a log line. Ready, busy and
// probing alternate on every request, so they share the "available" health.
type agentLog struct {
	health string
	ready  bool // The Controller has confirmed readiness at least once.
}

func agentHealth(state meshv1.WorkerState) string {
	switch state {
	case meshv1.WorkerState_WORKER_STATE_UNHEALTHY:
		return "unhealthy"
	case meshv1.WorkerState_WORKER_STATE_PAUSED:
		return "paused"
	case meshv1.WorkerState_WORKER_STATE_UNAVAILABLE:
		return "unavailable"
	default:
		return "available"
	}
}

// New uses the already configured registry. Run owns sweeps and queued probes;
// registration remains visible and ineligible until that reverse proof succeeds.
func New(id string, registry *Registry) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	idle := make(chan struct{})
	close(idle)
	return &Service{id: id, registry: registry, sessions: make(map[string]*agentSession), ctx: ctx, cancel: cancel, active: make(map[Reservation]context.CancelFunc), idle: idle,
		connections: make(map[connectionKey]*workerConnection), pending: make(map[string]bool), wake: make(chan struct{}, 1), logged: make(map[string]agentLog)}
}

// RegisterWorker records membership before queueing an independent reverse probe.
func (s *Service) RegisterWorker(ctx context.Context, req *meshv1.RegisterWorkerRequest) (*meshv1.RegisterWorkerResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, status.Error(codes.Unavailable, "controller is stopping")
	}
	if s.registry.authority != nil {
		return nil, status.Error(codes.PermissionDenied, "join the authenticated Agent session service")
	}
	if err := s.registry.Register(req, time.Now()); err != nil {
		return nil, err
	}
	s.enqueueLocked(req.WorkerId)
	return &meshv1.RegisterWorkerResponse{ControllerId: s.id, HeartbeatIntervalSeconds: 2, MembershipExpirySeconds: 10}, nil
}

// Heartbeat refreshes membership, never a reservation or an idle health proof.
func (s *Service) Heartbeat(ctx context.Context, req *meshv1.HeartbeatRequest) (*meshv1.HeartbeatResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "heartbeat is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, status.Error(codes.Unavailable, "controller is stopping")
	}
	if s.registry.authority != nil {
		return nil, status.Error(codes.PermissionDenied, "join the authenticated Agent session service")
	}
	if req.LeavingEndpoint != "" {
		if err := validateReport(req.Report); err != nil {
			return nil, err
		}
		if req.Report.RuntimeState != meshv1.RuntimeState_RUNTIME_STATE_UNHEALTHY {
			return nil, status.Error(codes.InvalidArgument, "a departing Agent must report its runtime unavailable")
		}
		if !s.registry.disconnect(req.WorkerId, req.LeavingEndpoint, time.Now()) {
			return nil, status.Error(codes.NotFound, "Agent membership does not match or has expired")
		}
		return &meshv1.HeartbeatResponse{}, nil
	}
	if err := s.registry.Heartbeat(req.WorkerId, req.Report, time.Now()); err != nil {
		return nil, err
	}
	s.enqueueLocked(req.WorkerId)
	return &meshv1.HeartbeatResponse{}, nil
}

// GetClusterStatus returns detached membership snapshots without network calls.
func (s *Service) GetClusterStatus(ctx context.Context, _ *meshv1.GetClusterStatusRequest) (*meshv1.GetClusterStatusResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	return &meshv1.GetClusterStatusResponse{ControllerId: s.id, Workers: s.registry.Snapshot(time.Now())}, nil
}

// RunInference makes one dispatch and proxies incrementally with backpressure.
// Completed is retained until the upstream stream terminates with gRPC OK.
func (s *Service) RunInference(req *meshv1.InferenceRequest, out grpc.ServerStreamingServer[meshv1.InferenceEvent]) (result error) {
	ctx := out.Context()
	cancel, ok := protocol.GenerationCancel(ctx)
	if !ok {
		return status.Error(codes.Internal, "generation transport lifetime is not configured")
	}
	defer cancel()
	modelID := s.registry.model.ID
	if s.registry.agentModels {
		modelID = req.GetModelId()
	}
	validated, err := protocol.ValidateRequest(req, modelID)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return status.FromContextError(err).Err()
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return status.Error(codes.Unavailable, "controller is stopping")
	}
	reservation, err := s.registry.Reserve(validated, time.Now())
	if err != nil {
		s.mu.Unlock()
		if s.registry.agentModels && status.Code(err) == codes.Unavailable {
			assigned, loadErr := s.registry.assigned(req.ModelId)
			if loadErr != nil {
				return status.Error(codes.Internal, "cannot read assigned models")
			}
			if !assigned {
				return status.Error(codes.NotFound, "model is not assigned")
			}
		}
		return err
	}
	if len(s.active) == 0 {
		s.idle = make(chan struct{})
	}
	s.active[reservation] = cancel
	concurrent := len(s.active)
	s.counts.Peak = max(s.counts.Peak, concurrent)
	usage := s.Usage
	s.mu.Unlock()
	var terminal *meshv1.Completed
	begin := time.Now()
	defer func() {
		attrs := []any{"request_id", req.RequestId, "worker_id", reservation.WorkerID, "result", status.Code(result).String(), "duration_ms", time.Since(begin).Milliseconds()}
		if terminal != nil && terminal.OutputTokens != nil {
			attrs = append(attrs, "output_tokens", *terminal.OutputTokens)
		}
		slog.Info("request finished", attrs...)
	}()
	defer func() {
		// This cancel also unblocks the inbound transport Send, unlike a handler-only context.
		cancel()
		var releaseUsage bool
		s.mu.Lock()
		delete(s.active, reservation)
		switch status.Code(result) {
		case codes.OK:
			s.counts.Completed++
		case codes.Canceled:
			s.counts.Canceled++
		default:
			s.counts.Failed++
		}
		if s.registry.Release(reservation) {
			s.enqueueLocked(reservation.WorkerID)
		}
		if len(s.active) == 0 {
			close(s.idle)
			releaseUsage = s.closeUsageOnIdle
		}
		s.mu.Unlock()
		if releaseUsage {
			if err := usage.Close(); err != nil {
				slog.Error("close usage after Controller shutdown", "error", err)
			}
		}
	}()
	if usage != nil {
		if err := usage.Record(req.ModelId, concurrent); err != nil {
			slog.Error("persist request count", "error", err)
			return status.Error(codes.Internal, "Controller could not save usage counts")
		}
	}
	dispatch := &meshv1.DispatchRequest{ExpectedWorkerId: reservation.WorkerID, Request: req}
	if s.registry.authority != nil {
		stream := s.session(reservation.WorkerID, reservation.Endpoint)
		if stream == nil {
			return status.Error(codes.Unavailable, "Agent disconnected")
		}
		terminal, result = stream.run(ctx, reservation, dispatch, out)
		return result
	}
	connection, err := s.acquireConnection(reservation.WorkerID, reservation.Endpoint)
	if err != nil {
		return proxyError(ctx, err)
	}
	defer s.releaseConnection(connection)
	upstream, err := meshv1.NewWorkerServiceClient(connection.conn).Dispatch(ctx, dispatch,
		grpc.MaxCallRecvMsgSize(protocol.GenerationMessageBytes), grpc.MaxCallSendMsgSize(protocol.RequestMessageBytes))
	if err != nil {
		return proxyError(ctx, err)
	}
	terminal, result = proxyEvents(ctx, req, reservation, out, upstream.Recv)
	return result
}

func proxyEvents(ctx context.Context, req *meshv1.InferenceRequest, reservation Reservation, out grpc.ServerStreamingServer[meshv1.InferenceEvent], recv func() (*meshv1.InferenceEvent, error)) (*meshv1.Completed, error) {
	var terminal *meshv1.Completed
	started := false
	for {
		event, err := recv()
		if err == io.EOF {
			if !started || terminal == nil {
				return terminal, status.Error(codes.Internal, "worker stream ended without completion")
			}
			if err := ctx.Err(); err != nil {
				return terminal, status.FromContextError(err).Err()
			}
			if err := out.Send(&meshv1.InferenceEvent{Payload: &meshv1.InferenceEvent_Completed{Completed: terminal}}); err != nil {
				return terminal, proxyError(ctx, err)
			}
			if err := ctx.Err(); err != nil {
				return terminal, status.FromContextError(err).Err()
			}
			return terminal, nil
		}
		if err != nil {
			return terminal, proxyError(ctx, err)
		}
		if ctx.Err() != nil {
			return terminal, status.FromContextError(ctx.Err()).Err()
		}
		if terminal != nil || event == nil {
			return terminal, status.Error(codes.Internal, "invalid worker stream")
		}
		switch payload := event.Payload.(type) {
		case *meshv1.InferenceEvent_Started:
			e := payload.Started
			if started || !protocol.ValidStartedWorker(e) || e.RequestId != req.RequestId || e.WorkerId != reservation.WorkerID || e.ModelId != req.ModelId {
				return terminal, status.Error(codes.Internal, "invalid worker stream identity or order")
			}
			started = true
		case *meshv1.InferenceEvent_TextDelta:
			e := payload.TextDelta
			if !started || !protocol.ValidTextDelta(e.GetText()) {
				return terminal, status.Error(codes.Internal, "invalid worker text delta")
			}
		case *meshv1.InferenceEvent_Completed:
			e := payload.Completed
			if !started || !protocol.ValidCompleted(e) {
				return terminal, status.Error(codes.Internal, "invalid worker completion")
			}
			// Retain only supported terminal metadata, not an entire wire message
			// whose unknown extension fields could consume the buffering budget.
			terminal = &meshv1.Completed{FinishReason: e.FinishReason}
			if e.InputTokens != nil {
				count := *e.InputTokens
				terminal.InputTokens = &count
			}
			if e.OutputTokens != nil {
				count := *e.OutputTokens
				terminal.OutputTokens = &count
			}
			continue
		default:
			return terminal, status.Error(codes.Internal, "invalid worker stream payload")
		}
		if err := out.Send(event); err != nil {
			return terminal, proxyError(ctx, err)
		}
	}
}

func proxyError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return status.FromContextError(ctx.Err()).Err()
	}
	switch status.Code(err) {
	case codes.InvalidArgument:
		// The Controller already checked the request rules, so the Agent rejects
		// only input that does not fit the model context with the output limit.
		return status.Error(codes.InvalidArgument, "Input plus output limit exceeds the model context on the Agent. Shorten the input or lower the output limit.")
	case codes.NotFound:
		return status.Error(codes.NotFound, "worker does not support the requested model")
	case codes.ResourceExhausted:
		return status.Error(codes.ResourceExhausted, "worker generation resource limit exceeded")
	case codes.Unimplemented:
		return status.Error(codes.Unavailable, "Agent does not support dispatch. Use matching releases on Controller and Agent.")
	case codes.Unavailable:
		return status.Error(codes.Unavailable, "worker unavailable")
	case codes.Canceled:
		return status.Error(codes.Canceled, "generation canceled")
	case codes.DeadlineExceeded:
		return status.Error(codes.DeadlineExceeded, "generation deadline exceeded")
	default:
		return status.Error(codes.Internal, "worker generation failed")
	}
}

func (s *Service) enqueueLocked(workerID string) {
	if s.closed || s.pending[workerID] {
		return
	}
	s.pending[workerID] = true
	s.queue = append(s.queue, workerID)
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run keeps sweeps independent of the single probe loop: a slow peer cannot
// postpone expiry. Queueing coalesces heartbeats to one pending item per worker.
func (s *Service) Run(ctx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return status.Error(codes.Unavailable, "controller is stopping")
	}
	if s.running {
		s.mu.Unlock()
		return status.Error(codes.FailedPrecondition, "controller lifecycle already running")
	}
	s.running = true
	s.runDone = make(chan struct{})
	s.mu.Unlock()
	probesDone := make(chan struct{})
	go func() { defer close(probesDone); s.probeLoop() }()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	defer func() {
		s.stop()
		<-probesDone
		s.mu.Lock()
		close(s.runDone)
		s.mu.Unlock()
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-s.ctx.Done():
			return nil
		case <-ticker.C:
			s.sweep(time.Now())
		}
	}
}
func (s *Service) probeLoop() {
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.wake:
		}
		for {
			s.mu.Lock()
			if s.closed || len(s.queue) == 0 {
				s.mu.Unlock()
				break
			}
			workerID := s.queue[0]
			s.queue = s.queue[1:]
			delete(s.pending, workerID)
			s.mu.Unlock()
			s.probeWorker(workerID)
		}
	}
}
func (s *Service) probeWorker(workerID string) {
	target, ok := s.registry.ProbeTarget(workerID)
	if !ok {
		return
	}
	if s.registry.authority != nil {
		if session := s.session(workerID, target.Endpoint); session != nil {
			session.send(&meshv1.ControllerFrame{Payload: &meshv1.ControllerFrame_ProbeRevision{ProbeRevision: target.Revision}})
		}
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, probeTimeout)
	defer cancel()
	connection, err := s.acquireConnection(target.WorkerID, target.Endpoint)
	if err != nil {
		s.registry.ApplyProbe(target, nil, err)
		return
	}
	defer s.releaseConnection(connection)
	health, err := meshv1.NewWorkerServiceClient(connection.conn).Health(ctx, &meshv1.HealthRequest{}, grpc.MaxCallRecvMsgSize(protocol.GenerationMessageBytes), grpc.MaxCallSendMsgSize(protocol.GenerationMessageBytes))
	// A rejected stale failure must not close a connection used by a newer request.
	s.registry.ApplyProbe(target, health, err)
}
func (s *Service) sweep(now time.Time) {
	s.mu.Lock()
	var cancels []context.CancelFunc
	for _, reservation := range s.registry.Expire(now) {
		if cancel, ok := s.active[reservation]; ok {
			cancels = append(cancels, cancel)
		}
	}
	live := make(map[string]string)
	type event struct {
		level   slog.Level
		message string
		attrs   []any
	}
	var events []event
	for _, row := range s.registry.Snapshot(now) {
		live[row.WorkerId] = row.Endpoint
		previous, known := s.logged[row.WorkerId]
		next := agentLog{health: agentHealth(row.State), ready: previous.ready || row.State == meshv1.WorkerState_WORKER_STATE_READY}
		attrs := []any{"worker_id", row.WorkerId, "host", row.GetHardware().GetHostname(), "endpoint", row.Endpoint}
		switch {
		case !known:
			events = append(events, event{slog.LevelInfo, "Agent registered", attrs})
		case next.health != previous.health && next.health == "available":
			events = append(events, event{slog.LevelInfo, "Agent available again", attrs})
		case next.health != previous.health:
			attrs = append(attrs, "heartbeat_age_ms", row.HeartbeatAgeMilliseconds)
			if row.LastError != "" {
				attrs = append(attrs, "error", row.LastError)
			}
			events = append(events, event{slog.LevelWarn, "Agent " + next.health, attrs})
		}
		if next.ready && !previous.ready {
			events = append(events, event{slog.LevelInfo, "Agent ready", attrs})
		}
		s.logged[row.WorkerId] = next
	}
	for workerID := range s.logged {
		if _, ok := live[workerID]; !ok {
			delete(s.logged, workerID)
			events = append(events, event{slog.LevelInfo, "Agent removed", []any{"worker_id", workerID}})
		}
	}
	// Keep queued work bounded by retained membership even if probes fall behind
	// repeated process restarts. One already-running probe stays timeout-bound.
	kept := 0
	for _, workerID := range s.queue {
		if _, ok := live[workerID]; ok {
			s.queue[kept] = workerID
			kept++
		} else {
			delete(s.pending, workerID)
		}
	}
	clear(s.queue[kept:])
	s.queue = s.queue[:kept]
	var closeConnections []*grpc.ClientConn
	for key, c := range s.connections {
		if live[key.workerID] == key.endpoint {
			continue
		}
		delete(s.connections, key)
		c.obsolete = true
		if c.users == 0 {
			closeConnections = append(closeConnections, c.conn)
		}
	}
	s.mu.Unlock()
	for _, e := range events {
		slog.Log(context.Background(), e.level, e.message, e.attrs...)
	}
	for _, cancel := range cancels {
		cancel()
	}
	for _, connection := range closeConnections {
		// grpc Close only errors when already closed; overlapping shutdown is harmless.
		_ = connection.Close()
	}
}
func (s *Service) acquireConnection(workerID, endpoint string) (*workerConnection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, status.Error(codes.Unavailable, "controller is stopping")
	}
	key := connectionKey{workerID, endpoint}
	c := s.connections[key]
	if c == nil {
		// Heartbeats drive bounded reverse probes. Limit transport backoff and
		// stalled handshakes so a retained connection cannot hide a recovered
		// worker behind gRPC's default 120-second/20-second waits.
		transportBackoff := backoff.DefaultConfig
		transportBackoff.MaxDelay = time.Second
		// NewClient does not do network I/O; the first cancellable RPC connects.
		conn, err := grpc.NewClient(endpoint,
			grpc.WithNoProxy(), // Mesh peers connect directly; proxy settings are for downloads.
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithConnectParams(grpc.ConnectParams{Backoff: transportBackoff, MinConnectTimeout: 2 * time.Second}))
		if err != nil {
			return nil, err
		}
		c = &workerConnection{conn: conn}
		s.connections[key] = c
	}
	c.users++
	return c, nil
}
func (s *Service) releaseConnection(c *workerConnection) {
	s.mu.Lock()
	c.users--
	closeConnection := c.obsolete && c.users == 0
	s.mu.Unlock()
	if closeConnection {
		// Close may have closed this retired connection during shutdown.
		_ = c.conn.Close()
	}
}
func (s *Service) stop() {
	s.mu.Lock()
	s.closed = true
	s.queue = nil
	s.pending = make(map[string]bool)
	cancels := make([]context.CancelFunc, 0, len(s.active))
	for _, cancel := range s.active {
		cancels = append(cancels, cancel)
	}
	s.mu.Unlock()
	s.cancel()
	for _, cancel := range cancels {
		cancel()
	}
}

// Close rejects admission, cancels actual transports, joins Run/handlers, then
// closes reusable connections. The bounded wait reports any incomplete shutdown.
func (s *Service) Close() error {
	s.stop()
	s.mu.Lock()
	idle, runDone := s.idle, s.runDone
	s.mu.Unlock()
	timer := time.NewTimer(shutdownTimeout)
	defer timer.Stop()
	var err error
	for _, done := range []<-chan struct{}{idle, runDone} {
		if done == nil {
			continue
		}
		select {
		case <-done:
		case <-timer.C:
			err = errors.New("controller shutdown did not finish within two seconds")
		}
		if err != nil {
			break
		}
	}
	s.mu.Lock()
	usage := s.Usage
	s.Usage = nil
	if usage != nil && len(s.active) != 0 {
		s.closeUsageOnIdle = true
		usage = nil
	}
	connections := make([]*grpc.ClientConn, 0, len(s.connections))
	for key, c := range s.connections {
		c.obsolete = true
		connections = append(connections, c.conn)
		delete(s.connections, key)
	}
	s.mu.Unlock()
	for _, connection := range connections {
		err = errors.Join(err, connection.Close())
	}
	if usage != nil {
		err = errors.Join(err, usage.Close())
	}
	return err
}
