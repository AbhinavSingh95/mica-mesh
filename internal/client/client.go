// Package client shares the validated Controller transport between CLI modes.
package client

import (
	"context"
	"errors"
	"io"

	"github.com/AbhinavSingh95/mica-mesh/internal/protocol"
	"github.com/AbhinavSingh95/mica-mesh/internal/runtime"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

// DefaultSystemMessage precedes each CLI prompt. Applications that use the
// Controller API supply their own messages instead.
const DefaultSystemMessage = "You are a helpful assistant."

// MaxPromptBytes leaves room for DefaultSystemMessage within the request input limit.
const MaxPromptBytes = runtime.MaxInputBytes - len(DefaultSystemMessage)

// PromptRequest builds one independent CLI request. Earlier prompts are never included.
func PromptRequest(id, modelID, prompt string, maxOutputTokens int) *meshv1.InferenceRequest {
	return &meshv1.InferenceRequest{RequestId: id, ModelId: modelID, MaxOutputTokens: int32(maxOutputTokens), Messages: []*meshv1.ChatMessage{
		{Role: meshv1.ChatRole_CHAT_ROLE_SYSTEM, Content: DefaultSystemMessage},
		{Role: meshv1.ChatRole_CHAT_ROLE_USER, Content: prompt},
	}}
}

// Client owns one reusable Controller connection. The caller closes it after
// its calls end and supplies the deadlines for Generate and Status.
type Client struct {
	address string
	conn    *grpc.ClientConn
	rpc     meshv1.ControllerServiceClient
}

// UnreachableError reports a call that failed before the Controller answered.
// Err keeps the transport status for callers that need it.
type UnreachableError struct {
	Address string
	Err     error
}

func (e *UnreachableError) Error() string { return "cannot reach the Controller at " + e.Address }
func (e *UnreachableError) Unwrap() error { return e.Err }

// reach classifies a failed call. A Controller's own Unavailable status keeps
// its text: the connection is ready when the Controller sends one.
func (c *Client) reach(err error) error {
	code := status.Code(err)
	if (code == codes.Unavailable || code == codes.DeadlineExceeded) && c.conn.GetState() != connectivity.Ready {
		return &UnreachableError{Address: c.address, Err: err}
	}
	return err
}

// New creates a client for a resolved Controller address. It does not discover
// or probe the Controller; connection errors are reported by the first call.
func New(address string) (*Client, error) {
	conn, err := grpc.NewClient("passthrough:///"+address,
		grpc.WithNoProxy(), // Mesh peers connect directly; proxy settings are for downloads.
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(protocol.GenerationMessageBytes), grpc.MaxCallSendMsgSize(protocol.GenerationMessageBytes)))
	if err != nil {
		return nil, err
	}
	return &Client{address: address, conn: conn, rpc: meshv1.NewControllerServiceClient(conn)}, nil
}

// Generate validates and delivers events synchronously, with no response queue.
// Event data is borrowed during emit; retain only copied data. The caller must
// not mutate req during the call. emit must return promptly or honor ctx.
// Completed is provisional until Generate returns nil after final gRPC OK.
// Consumer or validation failure cancels and finishes the local stream call;
// this does not prove that the remote runtime has finished its cleanup.
func (c *Client) Generate(ctx context.Context, req *meshv1.InferenceRequest, emit func(*meshv1.InferenceEvent) error) error {
	if _, err := protocol.ValidateRequest(req, req.GetModelId()); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := c.rpc.RunInference(ctx, req)
	if err != nil {
		return c.reach(err)
	}
	finished := false
	defer func() {
		cancel()
		// Receive the terminal transport result after local failure. Cancellation
		// bounds this join and keeps the primary callback/validation error.
		for !finished {
			_, err := stream.Recv()
			finished = err != nil
		}
	}()
	started, completed := false, false
	for {
		event, err := stream.Recv()
		if err != nil {
			finished = true
			if err != io.EOF && !started {
				return c.reach(err) // No event arrived, so the Controller may never have answered.
			}
			if err != io.EOF {
				return err
			}
			if !completed {
				return errors.New("stream ended without Completed")
			}
			return nil
		}
		if event == nil || completed {
			return errors.New("malformed inference event order")
		}
		switch p := event.Payload.(type) {
		case *meshv1.InferenceEvent_Started:
			s := p.Started
			if started || !protocol.ValidStartedWorker(s) || s.RequestId != req.RequestId || s.ModelId != req.ModelId {
				return errors.New("malformed Started event")
			}
			started = true
		case *meshv1.InferenceEvent_TextDelta:
			if !started || !protocol.ValidTextDelta(p.TextDelta.GetText()) {
				return errors.New("malformed TextDelta event")
			}
		case *meshv1.InferenceEvent_Completed:
			if !started || !protocol.ValidCompleted(p.Completed) {
				return errors.New("malformed Completed event")
			}
			completed = true
		default:
			return errors.New("unknown inference event")
		}
		if err := emit(event); err != nil {
			return err
		}
	}
}

// Status returns a fresh Controller snapshot. It permits the larger status
// message bound without changing generation's bound or the caller's deadline.
func (c *Client) Status(ctx context.Context) (*meshv1.GetClusterStatusResponse, error) {
	response, err := c.rpc.GetClusterStatus(ctx, &meshv1.GetClusterStatusRequest{}, grpc.MaxCallRecvMsgSize(protocol.StatusMessageBytes))
	if err != nil {
		return nil, c.reach(err)
	}
	if response == nil || uuid.Validate(response.ControllerId) != nil {
		return nil, errors.New("malformed controller status identity")
	}
	return response, nil
}

// Close releases the connection. It does not shut down the remote Controller.
func (c *Client) Close() error { return c.conn.Close() }
