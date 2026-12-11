package controller

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/AbhinavSingh95/mica-mesh/internal/protocol"
	"github.com/AbhinavSingh95/mica-mesh/internal/remote"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

const sessionPrefix = "session/"

// Sessions exposes only the Agent protocol on the mutual TLS listener.
type Sessions struct {
	meshv1.UnimplementedAgentSessionsServer
	Controller *Service
	Authority  *remote.Authority
	joinMu     sync.Mutex // Serialize identity changes without holding the scheduler lock across disk I/O.
}

type agentSession struct {
	identity, endpoint string
	ctx                context.Context
	cancel             context.CancelFunc
	out                chan *meshv1.ControllerFrame
	mu                 sync.Mutex
	assignment         uint64
	replies            chan *meshv1.RequestReply
}

func (s *Service) session(workerID, endpoint string) *agentSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := s.sessions[workerID]; a != nil && a.endpoint == endpoint {
		return a
	}
	return nil
}

func (a *agentSession) send(frame *meshv1.ControllerFrame) bool {
	select {
	case <-a.ctx.Done():
		return false
	case a.out <- frame:
		return true
	default:
		// A full control queue means the link cannot carry cancellation.
		a.cancel()
		return false
	}
}

func (api *Sessions) Connect(stream grpc.BidiStreamingServer[meshv1.AgentFrame, meshv1.ControllerFrame]) error {
	ctx := stream.Context()
	cancel, ok := protocol.GenerationCancel(ctx)
	if !ok {
		return status.Error(codes.Internal, "session lifetime unavailable")
	}
	defer cancel()
	p, ok := peer.FromContext(ctx)
	if !ok {
		return status.Error(codes.Unauthenticated, "Agent certificate required")
	}
	tlsPeer, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok || len(tlsPeer.State.VerifiedChains) == 0 {
		return status.Error(codes.Unauthenticated, "Agent certificate required")
	}
	cert := tlsPeer.State.VerifiedChains[0][0]
	expiry := time.AfterFunc(membershipExpiry, cancel)
	defer expiry.Stop()
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	info := first.GetRegister()
	if info == nil || info.Endpoint != "" || !api.Authority.Active(cert) {
		return status.Error(codes.PermissionDenied, "invalid session registration")
	}
	a := &agentSession{identity: cert.Subject.CommonName, endpoint: sessionPrefix + cert.Subject.CommonName + "/" + uuid.NewString(), ctx: ctx, cancel: cancel, out: make(chan *meshv1.ControllerFrame, 16)}
	info.Endpoint = a.endpoint
	s := api.Controller
	if err := api.join(a, info, cert); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case msg := <-a.out:
				if stream.Send(msg) != nil {
					cancel()
					return
				}
			}
		}
	}()
	defer func() {
		cancel()
		<-done
		s.mu.Lock()
		if s.sessions[info.WorkerId] == a {
			s.registry.disconnect(info.WorkerId, a.endpoint, time.Now())
			delete(s.sessions, info.WorkerId)
		}
		s.mu.Unlock()
	}()
	for {
		frame, err := stream.Recv()
		if err != nil {
			return err
		}
		switch data := frame.Payload.(type) {
		case *meshv1.AgentFrame_Heartbeat:
			if !api.Authority.Active(cert) {
				return status.Error(codes.PermissionDenied, "Agent credential revoked")
			}
			s.mu.Lock()
			if s.sessions[info.WorkerId] != a {
				s.mu.Unlock()
				return status.Error(codes.Unavailable, "Agent session replaced")
			}
			err = s.registry.Heartbeat(info.WorkerId, data.Heartbeat, time.Now())
			s.enqueueLocked(info.WorkerId)
			s.mu.Unlock()
			if err != nil {
				return err
			}
			expiry.Reset(membershipExpiry)
		case *meshv1.AgentFrame_Health:
			s.registry.ApplyProbe(Probe{info.WorkerId, a.endpoint, data.Health.GetRevision()}, data.Health.GetHealth(), nil)
		case *meshv1.AgentFrame_Reply:
			if err := a.receive(data.Reply); err != nil {
				return err
			}
		default:
			return status.Error(codes.InvalidArgument, "unexpected Agent message")
		}
	}
}

func (api *Sessions) join(a *agentSession, info *meshv1.RegisterWorkerRequest, cert *x509.Certificate) error {
	s := api.Controller
	if err := s.registry.validateRegistration(info, true); err != nil {
		return err
	}
	api.joinMu.Lock()
	defer api.joinMu.Unlock()
	if row, ok := s.registry.ProbeTarget(info.WorkerId); ok && !strings.HasPrefix(row.Endpoint, sessionPrefix+a.identity+"/") {
		return status.Error(codes.PermissionDenied, "Agent identity conflict")
	}
	if err := api.Authority.Assign(cert, info.Model.Id); err != nil {
		return status.Error(codes.Unavailable, "cannot save Agent model assignment")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || a.ctx.Err() != nil {
		return status.Error(codes.Unavailable, "session closed during registration")
	}
	if err := s.registry.registerValidated(info, time.Now(), true); err != nil {
		return err
	}
	for id, other := range s.sessions {
		if other.identity == a.identity {
			other.cancel()
			s.registry.disconnect(id, other.endpoint, time.Now())
			delete(s.sessions, id)
		}
	}
	s.sessions[info.WorkerId] = a
	a.send(&meshv1.ControllerFrame{Payload: &meshv1.ControllerFrame_ControllerId{ControllerId: s.id}})
	s.enqueueLocked(info.WorkerId)
	return nil
}

func (a *agentSession) receive(reply *meshv1.RequestReply) error {
	if reply.GetAssignment() == 0 || proto.Size(reply) > 6*1024 {
		return status.Error(codes.InvalidArgument, "invalid request reply")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	// An earlier cancelled request may still be in cleanup.
	if a.assignment != reply.Assignment {
		return nil
	}
	select {
	case a.replies <- reply:
		return nil
	default:
		return status.Error(codes.ResourceExhausted, "Agent exceeded stream credit")
	}
}

func (a *agentSession) run(ctx context.Context, r Reservation, d *meshv1.DispatchRequest, out grpc.ServerStreamingServer[meshv1.InferenceEvent]) (*meshv1.Completed, error) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return nil, status.Error(codes.Internal, "request needs a deadline")
	}
	budget := time.Until(deadline).Milliseconds()
	if budget < 1 {
		return nil, status.Error(codes.DeadlineExceeded, "request expired")
	}
	replies := make(chan *meshv1.RequestReply, protocol.EventWindow+1) // One extra slot for terminal status.
	a.mu.Lock()
	a.assignment, a.replies = r.Generation, replies
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.assignment, a.replies = 0, nil
		a.mu.Unlock()
	}()
	if !a.send(&meshv1.ControllerFrame{Payload: &meshv1.ControllerFrame_Dispatch{Dispatch: &meshv1.RemoteDispatch{Assignment: r.Generation, Dispatch: d, BudgetMs: budget}}}) {
		return nil, status.Error(codes.Unavailable, "Agent session unavailable")
	}
	consumed := 0
	ended := false
	completed, err := proxyEvents(ctx, d.Request, r, out, func() (*meshv1.InferenceEvent, error) {
		select {
		case <-ctx.Done():
			return nil, status.FromContextError(ctx.Err()).Err()
		case <-a.ctx.Done():
			return nil, status.Error(codes.Unavailable, "Agent disconnected")
		case reply := <-replies:
			switch data := reply.Payload.(type) {
			case *meshv1.RequestReply_Event:
				consumed++
				if consumed == protocol.EventWindow/2 {
					a.send(&meshv1.ControllerFrame{Payload: &meshv1.ControllerFrame_GrantCredit{GrantCredit: r.Generation}})
					consumed = 0
				}
				return data.Event, nil
			case *meshv1.RequestReply_GrpcCode:
				ended = true
				if data.GrpcCode == 0 {
					return nil, io.EOF
				}
				return nil, status.Error(codes.Code(data.GrpcCode), "Agent request failed")
			default:
				return nil, errors.New("invalid Agent reply")
			}
		}
	})
	if !ended {
		a.send(&meshv1.ControllerFrame{Payload: &meshv1.ControllerFrame_CancelAssignment{CancelAssignment: r.Generation}})
	}
	return completed, err
}
