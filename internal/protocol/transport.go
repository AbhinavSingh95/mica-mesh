package protocol

import (
	"context"
	"time"

	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/tap"
)

// RequestMessageBytes leaves 8 KiB for IDs, roles, options and framing
// around the largest 128 KiB conversation.
const RequestMessageBytes = 136 * 1024

// GenerationMessageBytes bounds events and ordinary control responses.
const GenerationMessageBytes = 64 * 1024

// StatusMessageBytes bounds GetClusterStatus responses, which contain many rows.
// Servers use this send limit and RequestMessageBytes as their receive limit;
// clients set per-call generation/control receive limits to GenerationMessageBytes
// and only GetClusterStatus uses StatusMessageBytes. Generation handlers still
// enforce their strict 4KiB text and small identity/completion event contracts.
const StatusMessageBytes = 1024 * 1024

type generationCancelKey struct{}

// GenerationServerOption installs the generation lifetime BEFORE gRPC captures
// the stream's cancellation channel for flow-control waits. Handlers must use
// the stream context directly and defer GenerationCancel's cancel function.
// This uses the public tap API of the pinned grpc-go version; an interceptor or
// handler-derived context cannot unblock a flow-control-stalled Send.
func GenerationServerOption() grpc.ServerOption { return generationServerOption(300 * time.Second) }

func generationServerOption(maxLifetime time.Duration) grpc.ServerOption {
	return grpc.InTapHandle(func(ctx context.Context, info *tap.Info) (context.Context, error) {
		switch info.FullMethodName {
		case meshv1.AgentSessions_Connect_FullMethodName:
			session, cancel := context.WithCancel(ctx)
			return context.WithValue(session, generationCancelKey{}, cancel), nil
		case meshv1.WorkerService_Dispatch_FullMethodName, meshv1.ControllerService_RunInference_FullMethodName:
			capped, cancel := context.WithTimeout(ctx, maxLifetime)
			return context.WithValue(capped, generationCancelKey{}, cancel), nil
		default:
			return ctx, nil
		}
	})
}

// GenerationCancel returns the transport's cancellation function. False means
// GenerationServerOption was not installed; generation must fail before admission.
func GenerationCancel(ctx context.Context) (context.CancelFunc, bool) {
	cancel, ok := ctx.Value(generationCancelKey{}).(context.CancelFunc)
	return cancel, ok
}

// RemoteMajor uses an Agent-initiated stream. A request starts with eight
// event credits. Returning four at a time bounds unread deltas while allowing
// health reports and cancellation to pass a slow reader.
const RemoteMajor = 4
const EventWindow = 8
