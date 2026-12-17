package worker

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/AbhinavSingh95/mica-mesh/internal/protocol"
	mesh "github.com/AbhinavSingh95/mica-mesh/internal/runtime"
	"github.com/AbhinavSingh95/mica-mesh/internal/testutil/fakeruntime"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

func TestRemoteRefusalSurvivesTransportRetries(t *testing.T) {
	offline := status.Error(codes.Unavailable, "offline")
	lost := remoteProblem(offline, "", "")
	denied := remoteProblem(status.Error(codes.PermissionDenied, "revoked"), "", lost)
	if !strings.Contains(lost, "Reconnecting") || !strings.Contains(denied, "/enrol") || remoteProblem(offline, "", denied) != denied {
		t.Errorf("misleading reconnect guidance: %q then %q", lost, denied)
	}
}

func TestRemoteModelRefusalFromOlderController(t *testing.T) {
	const id = "qwen2.5-coder-7b-instruct-q4_k_m"
	legacy := status.Error(codes.FailedPrecondition, "model is outside the release list")
	problem := remoteProblem(legacy, id, "")
	for _, want := range []string{"Qwen2.5 Coder 7B", "Update the Controller", "choose another model"} {
		if !strings.Contains(problem, want) {
			t.Errorf("missing %q in %q", want, problem)
		}
	}
	other := remoteProblem(status.Error(codes.FailedPrecondition, "private details"), id, problem)
	if !strings.Contains(other, "compatible versions") || strings.Contains(other, "private details") {
		t.Errorf("unrelated rejection: %q", other)
	}
}

type slowConsumer struct {
	meshv1.UnimplementedAgentSessionsServer
	result chan error
}

// Stop granting text credits. The Agent must continue to probe, cancel and
// enforce deadlines over the same stream. Then accept new work on that link.
func (s *slowConsumer) Connect(link grpc.BidiStreamingServer[meshv1.AgentFrame, meshv1.ControllerFrame]) (err error) {
	defer func() { s.result <- err }()
	frame, err := link.Recv()
	if err != nil {
		return err
	}
	if frame.GetRegister().GetProtocolMajor() != protocol.RemoteMajor {
		return fmt.Errorf("wrong protocol major")
	}
	if err := link.Send(&meshv1.ControllerFrame{Payload: &meshv1.ControllerFrame_ControllerId{ControllerId: workerID}}); err != nil {
		return err
	}
	for turn, want := range []codes.Code{codes.Canceled, codes.DeadlineExceeded} {
		id := uint64(turn + 1)
		budget := int64(10000)
		if want == codes.DeadlineExceeded {
			budget = 500
		}
		if err := link.Send(&meshv1.ControllerFrame{Payload: &meshv1.ControllerFrame_Dispatch{Dispatch: &meshv1.RemoteDispatch{Assignment: id, Dispatch: dispatchRequest(), BudgetMs: budget}}}); err != nil {
			return err
		}
		events := 0
	readReplies:
		for {
			frame, err := link.Recv()
			if err != nil {
				return err
			}
			switch data := frame.Payload.(type) {
			case *meshv1.AgentFrame_Heartbeat:
				continue
			case *meshv1.AgentFrame_Health:
				if data.Health.GetRevision() != id || !data.Health.GetHealth().GetReport().GetActive() {
					return fmt.Errorf("credit stall lost active health")
				}
				if want == codes.Canceled {
					if err := link.Send(&meshv1.ControllerFrame{Payload: &meshv1.ControllerFrame_CancelAssignment{CancelAssignment: id}}); err != nil {
						return err
					}
				}
			case *meshv1.AgentFrame_Reply:
				if data.Reply.Assignment != id {
					return fmt.Errorf("unexpected assignment")
				}
				if data.Reply.GetEvent() != nil {
					events++
					if events > protocol.EventWindow {
						return fmt.Errorf("exceeded credit window")
					}
					if events == protocol.EventWindow {
						if err := link.Send(&meshv1.ControllerFrame{Payload: &meshv1.ControllerFrame_ProbeRevision{ProbeRevision: id}}); err != nil {
							return err
						}
					}
					continue
				}
				if events != protocol.EventWindow || codes.Code(data.Reply.GetGrpcCode()) != want {
					return fmt.Errorf("terminal status %d after %d events", data.Reply.GetGrpcCode(), events)
				}
				break readReplies
			default:
				return fmt.Errorf("unexpected Agent frame")
			}
		}
	}
	return nil
}

func TestRemoteCreditStallPreservesControlAndDeadline(t *testing.T) {
	rt := fakeruntime.New()
	rt.Events = []mesh.Event{{Kind: mesh.EventStarted}}
	for range protocol.EventWindow + 1 {
		rt.Events = append(rt.Events, mesh.Event{Kind: mesh.EventTextDelta, Text: "a"})
	}
	rt.Events = append(rt.Events, mesh.Event{Kind: mesh.EventCompleted, FinishReason: "stop"})
	svc := ready(t, rt)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	peer := &slowConsumer{result: make(chan error, 1)}
	meshv1.RegisterAgentSessionsServer(server, peer)
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	defer func() { server.Stop(); <-done }()
	conn, err := grpc.NewClient(listener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err = svc.remoteAttempt(ctx, meshv1.NewAgentSessionsClient(conn), func() {})
	select {
	case serverErr := <-peer.result:
		if serverErr != nil {
			t.Fatal(serverErr)
		}
	case <-ctx.Done():
		t.Fatalf("session did not finish: %v", err)
	}
	if len(rt.Received()) != 2 || rt.Counters().Active != 0 {
		t.Fatalf("runtime counts %+v", rt.Counters())
	}
}
