// Package worker owns local inference capacity and worker lifecycle.
package worker

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/AbhinavSingh95/mica-mesh/internal/protocol"
	mesh "github.com/AbhinavSingh95/mica-mesh/internal/runtime"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type lifecycle int

const (
	lifecycleStarting lifecycle = iota
	lifecycleRunning
	lifecycleRecovering
	lifecycleStopping
)

// Service owns one local slot through validation, generation and runtime cleanup.
// RunRuntime is called once by the process owner, independently of membership.
type Service struct {
	PauseReason func(context.Context) string // Optional local owner policy. Set before startup.
	rulesMu     sync.Mutex
	meshv1.UnimplementedWorkerServiceServer
	mu            sync.Mutex
	id            string
	cfg           mesh.Config
	hardware      *meshv1.HardwareInfo
	rt            mesh.Runtime
	report        *meshv1.WorkerReport
	requests      RequestSummary
	localDetail   string // Runtime diagnostics for the operator on this Agent.
	revision      uint64
	lifecycle     lifecycle
	activeCancel  context.CancelFunc
	activeDone    chan struct{}
	runtimeActive bool          // Includes activity whose idle/reap confirmation is still missing.
	idle          chan struct{} // Coalesces readiness, policy and activity changes for membership.
}

// New creates a starting worker. Configuration has already been structurally validated.
// Model verification and readiness remain runtime-owned. Hardware must be non-nil and is copied.
func New(id string, cfg mesh.Config, hardware *meshv1.HardwareInfo, rt mesh.Runtime) *Service {
	return &Service{id: id, cfg: cfg, hardware: proto.Clone(hardware).(*meshv1.HardwareInfo), rt: rt, report: &meshv1.WorkerReport{RuntimeState: meshv1.RuntimeState_RUNTIME_STATE_STARTING}, idle: make(chan struct{}, 1)}
}

// Report returns a detached snapshot suitable for mesh peers.
func (s *Service) Report() *meshv1.WorkerReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	return proto.Clone(s.report).(*meshv1.WorkerReport)
}

// RequestSummary counts finished attempts on this Agent since startup. The
// result describes local generation, not delivery to the application.
type RequestSummary struct {
	Finished, Succeeded uint64
	LastID              string
	LastResult          codes.Code
	LastEnd             time.Time
	LastDuration        time.Duration
}

// LocalReport snapshots activity and private diagnostics together.
func (s *Service) LocalReport() (*meshv1.WorkerReport, RequestSummary) {
	s.mu.Lock()
	defer s.mu.Unlock()
	report := proto.Clone(s.report).(*meshv1.WorkerReport)
	if s.localDetail != "" {
		report.LastError = diagnostic(strings.TrimSpace(report.LastError + " " + s.localDetail))
	}
	return report, s.requests
}

// Health returns the process identity and current local ownership/readiness.
func (s *Service) Health(ctx context.Context, _ *meshv1.HealthRequest) (*meshv1.HealthResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	return s.healthResponse(), nil
}

// The runtime can finish loading after registration. Report its version here
// so a metadata update never resets the Controller's proof of idle capacity.
func (s *Service) healthResponse() *meshv1.HealthResponse {
	return &meshv1.HealthResponse{WorkerId: s.id, Report: s.Report(), RuntimeVersion: s.rt.Capabilities().RuntimeVersion}
}

// Dispatch verifies the reserved process before claiming local capacity.
// Runtime callbacks preserve downstream backpressure.
func (s *Service) Dispatch(dispatch *meshv1.DispatchRequest, out grpc.ServerStreamingServer[meshv1.InferenceEvent]) (result error) {
	ctx := out.Context()
	cancel, ok := protocol.GenerationCancel(ctx)
	if !ok {
		return status.Error(codes.Internal, "generation transport lifetime is not configured")
	}
	defer cancel()
	return s.generate(ctx, cancel, dispatch, out.Send)
}

func (s *Service) generate(ctx context.Context, cancel context.CancelFunc, dispatch *meshv1.DispatchRequest, send func(*meshv1.InferenceEvent) error) (result error) {
	if dispatch.GetExpectedWorkerId() != s.id {
		return status.Error(codes.Unavailable, "selected Agent process is unavailable")
	}
	req := dispatch.GetRequest()
	validated, err := protocol.ValidateRequest(req, s.cfg.Model.ID)
	if err != nil {
		return err
	}
	if err := mesh.CheckInputSize(mesh.MessageBytes(validated.Messages), mesh.InputByteLimit(s.cfg.Model.ContextTokens)); err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	if err := ctx.Err(); err != nil {
		return status.FromContextError(err).Err()
	}
	if reason := s.refreshRules(ctx); reason != "" {
		return status.Error(codes.Unavailable, reason)
	}
	s.mu.Lock()
	if s.report.Active {
		s.mu.Unlock()
		return status.Error(codes.ResourceExhausted, "worker is busy")
	}
	if s.lifecycle != lifecycleRunning || s.report.RuntimeState != meshv1.RuntimeState_RUNTIME_STATE_READY {
		s.mu.Unlock()
		return status.Error(codes.Unavailable, "runtime is not ready")
	}
	s.activeCancel = cancel
	done := make(chan struct{})
	s.activeDone = done
	s.report.Active = true
	id := req.RequestId
	s.report.ActiveRequestId = &id
	s.revision++
	s.mu.Unlock()
	started := false
	var terminal *meshv1.Completed
	begin := time.Now()
	defer func() {
		end, code := time.Now(), status.Code(result)
		elapsed := end.Sub(begin)
		s.mu.Lock()
		s.requests.Finished++
		if code == codes.OK {
			s.requests.Succeeded++
		}
		s.requests.LastID, s.requests.LastResult = id, code
		s.requests.LastEnd, s.requests.LastDuration = end, elapsed
		s.activeCancel = nil
		s.activeDone = nil
		s.updateActivityLocked()
		s.revision++
		close(done)
		s.mu.Unlock()

		attrs := []any{"request_id", id, "result", code.String(), "duration_ms", elapsed.Milliseconds()}
		if terminal != nil && terminal.OutputTokens != nil {
			attrs = append(attrs, "output_tokens", *terminal.OutputTokens)
		}
		slog.Info("request finished", attrs...)
	}()
	err = s.rt.Generate(ctx, validated, func(e mesh.Event) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if terminal != nil {
			return mesh.ErrMalformedResponse
		}
		switch e.Kind {
		case mesh.EventStarted:
			identity := &meshv1.Started{RequestId: req.RequestId, WorkerId: s.id, WorkerHostname: s.hardware.Hostname, ModelId: req.ModelId}
			if started || !protocol.ValidStartedWorker(identity) || e.Text != "" || e.FinishReason != "" || e.InputTokens != nil || e.OutputTokens != nil {
				return mesh.ErrMalformedResponse
			}
			started = true
			return send(&meshv1.InferenceEvent{Payload: &meshv1.InferenceEvent_Started{Started: identity}})
		case mesh.EventTextDelta:
			if !started || !protocol.ValidTextDelta(e.Text) || e.FinishReason != "" || e.InputTokens != nil || e.OutputTokens != nil {
				return mesh.ErrMalformedResponse
			}
			return send(&meshv1.InferenceEvent{Payload: &meshv1.InferenceEvent_TextDelta{TextDelta: &meshv1.TextDelta{Text: e.Text}}})
		case mesh.EventCompleted:
			complete := &meshv1.Completed{FinishReason: e.FinishReason, InputTokens: e.InputTokens, OutputTokens: e.OutputTokens}
			if !started || e.Text != "" || !protocol.ValidCompleted(complete) {
				return mesh.ErrMalformedResponse
			}
			terminal = complete
			return nil
		default:
			return mesh.ErrMalformedResponse
		}
	})
	if err == nil && (!started || terminal == nil) {
		err = mesh.ErrMalformedResponse
	}
	// A returned handler does not prove runtime idle when cleanup failed. Invalidate
	// probes from before this return and retain ownership until a fresh idle result.
	s.mu.Lock()
	s.runtimeActive = true
	s.revision++
	s.mu.Unlock()
	s.refreshHealth(context.WithoutCancel(ctx))
	if errors.Is(err, mesh.ErrUnavailable) || errors.Is(err, mesh.ErrMalformedResponse) {
		s.setState(meshv1.RuntimeState_RUNTIME_STATE_UNHEALTHY, "Runtime generation failed. Check the Agent status.", "")
	}
	if ctx.Err() != nil {
		return status.FromContextError(ctx.Err()).Err()
	}
	if err != nil {
		return runtimeStatus(err)
	}
	if err := send(&meshv1.InferenceEvent{Payload: &meshv1.InferenceEvent_Completed{Completed: terminal}}); err != nil {
		return runtimeStatus(err)
	}
	if err := ctx.Err(); err != nil {
		return status.FromContextError(err).Err()
	}
	return nil
}
func runtimeStatus(err error) error {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, "generation deadline exceeded")
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, "generation canceled")
	case errors.Is(err, mesh.ErrInvalidInput):
		return status.Error(codes.InvalidArgument, "runtime rejected input or context budget")
	case errors.Is(err, mesh.ErrUnavailable):
		return status.Error(codes.Unavailable, "runtime unavailable")
	default:
		return status.Error(codes.Internal, "runtime generation failed")
	}
}
func (s *Service) setState(state meshv1.RuntimeState, publicError, localDetail string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lifecycle == lifecycleStopping {
		return
	}
	s.report.RuntimeState = state
	s.report.LastError = publicError
	s.localDetail = diagnostic(localDetail)
	s.revision++
}
func (s *Service) refreshHealth(ctx context.Context) (mesh.Health, error) {
	s.mu.Lock()
	revision := s.revision
	s.mu.Unlock()
	probe, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	health, err := s.rt.Health(probe)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revision != revision {
		return health, err
	}
	if err == nil {
		s.runtimeActive = health.Active
		s.updateActivityLocked()
	}
	// Shutdown health may confirm activity ended, but cannot restore readiness.
	if s.lifecycle == lifecycleStopping {
		s.revision++
		return health, err
	}
	s.localDetail = diagnostic(health.LastError)
	s.report.LastError = ""
	if err != nil {
		s.report.RuntimeState = meshv1.RuntimeState_RUNTIME_STATE_UNHEALTHY
		s.report.LastError = "Runtime health check failed. Check the Agent status."
	} else {
		switch health.State {
		case mesh.StateReady:
			if s.lifecycle == lifecycleRunning && s.report.RuntimeState != meshv1.RuntimeState_RUNTIME_STATE_READY {
				s.report.RuntimeState = meshv1.RuntimeState_RUNTIME_STATE_READY
				s.wakeMembership()
			}
		case mesh.StateStarting:
			s.report.RuntimeState = meshv1.RuntimeState_RUNTIME_STATE_STARTING
		default:
			s.report.RuntimeState = meshv1.RuntimeState_RUNTIME_STATE_UNHEALTHY
			s.report.LastError = "Runtime is unhealthy. Check the Agent status."
		}
	}
	s.revision++
	return health, err
}

// Coalesce capacity changes while membership sends the latest report.
func (s *Service) wakeMembership() {
	select {
	case s.idle <- struct{}{}:
	default:
	}
}

// Handler ownership and runtime activity independently retain the local slot.
// Call with mu held; discard the request identity only when both are idle.
// The end of activity signals membership, so the Controller can admit the next
// request without waiting for the next periodic heartbeat.
func (s *Service) updateActivityLocked() {
	active := s.activeDone != nil || s.runtimeActive
	if s.report.Active && !active {
		s.wakeMembership()
	}
	s.report.Active = active
	if !active {
		s.report.ActiveRequestId = nil
	}
}

// Keep local diagnostics bounded and fit for display.
func diagnostic(text string) string {
	text = strings.ToValidUTF8(text, "�")
	const maxBytes = 4096
	const suffix = "… [truncated]"
	if len(text) <= maxBytes {
		return text
	}
	end := maxBytes - len(suffix)
	for !utf8.ValidString(text[:end]) {
		end--
	}
	return text[:end] + suffix
}
