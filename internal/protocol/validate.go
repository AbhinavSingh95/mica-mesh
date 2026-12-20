// Package protocol validates shared mesh wire contracts at controller and worker boundaries.
package protocol

import (
	"unicode/utf8"

	"github.com/AbhinavSingh95/mica-mesh/internal/runtime"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Major is the only supported protocol major, advertised and checked during
// registration. Major 3 replaced the single prompt with an ordered message list.
const Major uint32 = 3

// ErrUnlistedModel preserves the registration status sent by older Controllers.
// Agents can match it with errors.Is after a gRPC round trip.
var ErrUnlistedModel = status.Error(codes.FailedPrecondition, "model is outside the release list")

var roles = map[meshv1.ChatRole]runtime.Role{
	meshv1.ChatRole_CHAT_ROLE_SYSTEM:    runtime.RoleSystem,
	meshv1.ChatRole_CHAT_ROLE_USER:      runtime.RoleUser,
	meshv1.ChatRole_CHAT_ROLE_ASSISTANT: runtime.RoleAssistant,
}

// ValidateRequest checks the untemplated wire request and returns it for the
// runtime. The configured model is caller-owned; unsupported IDs return
// NotFound, malformed input InvalidArgument. Runtime template/token validation
// happens after worker admission.
func ValidateRequest(req *meshv1.InferenceRequest, modelID string) (runtime.Request, error) {
	if req == nil {
		return runtime.Request{}, status.Error(codes.InvalidArgument, "request is required")
	}
	if err := uuid.Validate(req.RequestId); err != nil {
		return runtime.Request{}, status.Error(codes.InvalidArgument, "request_id must be a UUID")
	}
	if len(req.Messages) > runtime.MaxMessages {
		return runtime.Request{}, status.Errorf(codes.InvalidArgument, "messages must contain 1 to %d items", runtime.MaxMessages)
	}
	messages := make([]runtime.Message, len(req.Messages))
	for i, m := range req.Messages {
		role, ok := roles[m.GetRole()]
		if !ok {
			return runtime.Request{}, status.Error(codes.InvalidArgument, "message role must be system, user, or assistant")
		}
		messages[i] = runtime.Message{Role: role, Content: m.GetContent()}
	}
	if err := runtime.ValidateMessages(messages, runtime.MaxInputBytes); err != nil {
		return runtime.Request{}, status.Error(codes.InvalidArgument, err.Error())
	}
	if req.MaxOutputTokens < 1 || req.MaxOutputTokens > runtime.MaxOutputTokens {
		return runtime.Request{}, status.Errorf(codes.InvalidArgument, "max_output_tokens must be between 1 and %d", runtime.MaxOutputTokens)
	}
	sampling := runtime.Sampling{Temperature: req.Temperature, TopP: req.TopP, Seed: req.Seed, Stop: req.Stop}
	if err := runtime.ValidateSampling(sampling); err != nil {
		return runtime.Request{}, status.Error(codes.InvalidArgument, err.Error())
	}
	if req.ModelId != modelID {
		return runtime.Request{}, status.Error(codes.NotFound, "model is not supported")
	}
	return runtime.Request{ID: req.RequestId, ModelID: req.ModelId, Messages: messages, MaxOutputTokens: int(req.MaxOutputTokens), Sampling: sampling}, nil
}

// ValidStartedWorker checks the process ID and hostname in a Started event.
// Each receiver matches the event to its request and any reserved worker.
func ValidStartedWorker(s *meshv1.Started) bool {
	return s != nil && uuid.Validate(s.WorkerId) == nil && s.WorkerHostname != "" &&
		len(s.WorkerHostname) <= 1024 && utf8.ValidString(s.WorkerHostname)
}

// ValidTextDelta checks the payload of one event. An empty answer has no deltas.
func ValidTextDelta(text string) bool {
	return text != "" && len(text) <= 4096 && utf8.ValidString(text)
}

// ValidCompleted checks the supported finish reason and optional token counts.
func ValidCompleted(c *meshv1.Completed) bool {
	return c != nil && (c.FinishReason == "stop" || c.FinishReason == "length") &&
		c.GetInputTokens() >= 0 && c.GetOutputTokens() >= 0
}
