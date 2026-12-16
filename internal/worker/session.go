package worker

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/AbhinavSingh95/mica-mesh/internal/protocol"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
)

// RunRemote owns one connection per session. A timed-out stream can leave
// gRPC's underlying socket open even when that network path no longer works.
func (s *Service) RunRemote(ctx context.Context, address string, identity *tls.Config, observe func(MembershipStatus)) error {
	observe(MembershipStatus{ControllerAddress: address})
	defer func() { observe(MembershipStatus{ControllerAddress: address}) }()
	delay := time.Second
	var problem string
	for ctx.Err() == nil {
		conn, err := grpc.NewClient("passthrough:///"+address,
			grpc.WithNoProxy(),
			grpc.WithTransportCredentials(credentials.NewTLS(identity)),
			grpc.WithDefaultCallOptions(grpc.MaxCallSendMsgSize(protocol.GenerationMessageBytes), grpc.MaxCallRecvMsgSize(protocol.GenerationMessageBytes)))
		if err != nil {
			return err
		}
		err = s.remoteAttempt(ctx, meshv1.NewAgentSessionsClient(conn), func() {
			delay = time.Second
			problem = ""
			slog.Info("remote Agent connected", "controller", address, "worker_id", s.id)
			observe(MembershipStatus{ControllerAddress: address, Registered: true})
		})
		if closeErr := conn.Close(); closeErr != nil {
			return errors.Join(err, closeErr)
		}
		if ctx.Err() != nil {
			break
		}
		if next := remoteProblem(err, s.cfg.Model.ID, problem); next != problem {
			problem = next
			slog.Warn("remote Agent disconnected", "controller", address, "reason", problem)
			observe(MembershipStatus{ControllerAddress: address, Problem: problem})
		}
		if waitOrWake(ctx, membershipJitter(delay, rand.Int64N), nil) != nil {
			break
		}
		delay = min(2*delay, 10*time.Second)
	}
	return nil
}

// After revocation, later TLS handshakes can fail before gRPC gets another
// status. Preserve the Controller's refusal until a session succeeds.
func remoteProblem(err error, modelID, previous string) string {
	if errors.Is(err, protocol.ErrUnlistedModel) {
		return unsupportedModelProblem(modelID)
	}
	switch status.Code(err) {
	case codes.PermissionDenied, codes.Unauthenticated:
		return "The Controller refused this Agent. Check enrolment with the owner. Use /stop, then /enrol with a new invitation."
	case codes.InvalidArgument, codes.FailedPrecondition, codes.Unimplemented:
		return "The Controller rejected the session. Check that both ends use compatible versions."
	}
	if previous != "" {
		return previous
	}
	return "Reconnecting automatically. Check the network, session port and enrolment with the owner."
}

type remoteRequest struct {
	id      uint64
	cancel  context.CancelFunc
	credits chan struct{}
	done    chan struct{}
}

func (s *Service) remoteAttempt(parent context.Context, client meshv1.AgentSessionsClient, joined func()) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	expiry := time.AfterFunc(10*time.Second, cancel)
	defer expiry.Stop()
	stream, err := client.Connect(ctx)
	if err != nil {
		return err
	}
	var owners sync.WaitGroup
	defer func() { cancel(); owners.Wait() }()
	// A single sender owns the gRPC stream. The unbuffered handoff shares
	// transport backpressure and lets a cancelled generation leave immediately.
	out := make(chan *meshv1.AgentFrame)
	owners.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case frame := <-out:
				if stream.Send(frame) != nil {
					cancel()
					return
				}
			}
		}
	})
	send := func(lifetime context.Context, frame *meshv1.AgentFrame) error {
		select {
		case out <- frame:
			return nil
		case <-lifetime.Done():
			return lifetime.Err()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	info := s.registration("", protocol.RemoteMajor, s.rt.Capabilities().RuntimeVersion)
	if err := send(ctx, &meshv1.AgentFrame{Payload: &meshv1.AgentFrame_Register{Register: info}}); err != nil {
		return err
	}
	ack, err := stream.Recv()
	if err != nil {
		return err
	}
	if uuid.Validate(ack.GetControllerId()) != nil {
		return errors.New("invalid Controller acknowledgement")
	}
	joined()
	owners.Go(func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.idle:
			case <-t.C:
			}
			if send(ctx, &meshv1.AgentFrame{Payload: &meshv1.AgentFrame_Heartbeat{Heartbeat: s.Report()}}) != nil {
				return
			}
		}
	})
	var current *remoteRequest
	for {
		cmd, err := stream.Recv()
		if err != nil {
			return err
		}
		expiry.Reset(10 * time.Second)
		switch msg := cmd.Payload.(type) {
		case *meshv1.ControllerFrame_ProbeRevision:
			report := s.Report()
			// A received dispatch owns this link's slot even before the generation
			// goroutine acquires the runtime. A concurrent probe must see it busy.
			if current != nil {
				select {
				case <-current.done:
				default:
					report.Active = true
				}
			}
			health := &meshv1.HealthResponse{WorkerId: s.id, Report: report, RuntimeVersion: s.rt.Capabilities().RuntimeVersion}
			if err := send(ctx, &meshv1.AgentFrame{Payload: &meshv1.AgentFrame_Health{Health: &meshv1.ProbeReply{Revision: msg.ProbeRevision, Health: health}}}); err != nil {
				return err
			}
		case *meshv1.ControllerFrame_CancelAssignment:
			if current != nil && current.id == msg.CancelAssignment {
				current.cancel()
			}
		case *meshv1.ControllerFrame_GrantCredit:
			if current != nil && current.id == msg.GrantCredit {
				for range protocol.EventWindow / 2 {
					select {
					case current.credits <- struct{}{}:
					default:
						return errors.New("invalid stream credit")
					}
				}
			}
		case *meshv1.ControllerFrame_Dispatch:
			if current != nil {
				select {
				case <-current.done:
				default:
					return errors.New("overlapping remote dispatch")
				}
			}
			d := msg.Dispatch
			if d.GetAssignment() == 0 || d.GetBudgetMs() < 1 || d.GetBudgetMs() > 300000 {
				return errors.New("invalid remote dispatch budget or identity")
			}
			work, stop := context.WithTimeout(ctx, time.Duration(d.BudgetMs)*time.Millisecond)
			r := &remoteRequest{id: d.Assignment, cancel: stop, done: make(chan struct{}), credits: make(chan struct{}, protocol.EventWindow)}
			for range protocol.EventWindow {
				r.credits <- struct{}{}
			}
			current = r
			owners.Go(func() {
				defer stop()
				err := s.generate(work, stop, d.Dispatch, func(event *meshv1.InferenceEvent) error {
					select {
					case <-work.Done():
						return work.Err()
					case <-r.credits:
					}
					return send(work, &meshv1.AgentFrame{Payload: &meshv1.AgentFrame_Reply{Reply: &meshv1.RequestReply{Assignment: r.id, Payload: &meshv1.RequestReply_Event{Event: event}}}})
				})
				code := status.Code(err)
				if work.Err() != nil {
					code = status.FromContextError(work.Err()).Code()
				}
				close(r.done) // The local generation owner has returned, including cleanup.
				if ctx.Err() == nil {
					_ = send(ctx, &meshv1.AgentFrame{Payload: &meshv1.AgentFrame_Reply{Reply: &meshv1.RequestReply{Assignment: r.id, Payload: &meshv1.RequestReply_GrpcCode{GrpcCode: int32(code)}}}})
				}
			})
		default:
			return status.Error(codes.InvalidArgument, "unexpected Controller message")
		}
	}
}
