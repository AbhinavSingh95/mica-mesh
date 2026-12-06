// Package runtime defines the replaceable inference boundary owned by a worker.
package runtime

import (
	"context"
	"errors"
	"fmt"
	"unicode/utf8"
)

// Config describes one local runtime instance. Paths are absolute; Port is loopback HTTP.
type Config struct {
	BinaryPath, ModelPath string
	Port                  int
	Model                 Model
}

// Model identifies the configured artifact and its total input/output context budget.
type Model struct {
	ID            string `json:"id"`
	SHA256        string `json:"sha256"`
	ContextTokens int    `json:"context_tokens"`
}

// Role names a chat message author. The values match the model chat template.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

// Message is one application-supplied message. The mesh does not store it.
type Message struct {
	Role    Role
	Content string
}

// Request input limits. They bound the untemplated text; the runtime checks the
// templated token count against the model context separately.
const (
	MaxMessages   = 64
	MaxInputBytes = 16 * 1024
)

// Request is one validated inference. Template/context validation remains runtime-owned.
type Request struct {
	ID, ModelID     string
	Messages        []Message
	MaxOutputTokens int
	Sampling        Sampling
}

// Sampling holds the application's optional generation controls. A nil field or
// an empty Stop keeps the runtime default.
type Sampling struct {
	Temperature *float64
	TopP        *float64
	Seed        *uint32
	Stop        []string
}

// Stop sequence limits follow the OpenAI API.
const (
	MaxStopSequences = 4
	MaxStopBytes     = 256
)

// ValidateSampling checks the ranges the runtime accepts. The error text is
// safe to show to the caller; callers add classification.
func ValidateSampling(s Sampling) error {
	if s.Temperature != nil && !(*s.Temperature >= 0 && *s.Temperature <= 2) {
		return errors.New("temperature must be between 0 and 2")
	}
	if s.TopP != nil && !(*s.TopP >= 0 && *s.TopP <= 1) {
		return errors.New("top_p must be between 0 and 1")
	}
	if len(s.Stop) > MaxStopSequences {
		return fmt.Errorf("stop must contain at most %d sequences", MaxStopSequences)
	}
	for _, stop := range s.Stop {
		if stop == "" || len(stop) > MaxStopBytes || !utf8.ValidString(stop) {
			return fmt.Errorf("each stop sequence must be 1 to %d bytes of UTF-8 text", MaxStopBytes)
		}
	}
	return nil
}

// ValidateMessages checks the application-supplied conversation. The pinned
// chat template accepts any role order; the last message must come from the
// user so the reply answers it. Content is non-empty UTF-8 within
// MaxInputBytes. The error text is safe to show to the caller; callers add
// classification.
func ValidateMessages(messages []Message) error {
	if len(messages) == 0 || len(messages) > MaxMessages {
		return fmt.Errorf("messages must contain 1 to %d items", MaxMessages)
	}
	if messages[len(messages)-1].Role != RoleUser {
		return errors.New("the last message must have the user role")
	}
	size := 0
	for _, m := range messages {
		size += len(m.Content)
		if m.Content == "" || !utf8.ValidString(m.Content) {
			return errors.New("message content must be non-empty UTF-8 text")
		}
	}
	if size > MaxInputBytes {
		return errors.New("message content must total at most 16 KiB")
	}
	return nil
}

// State describes runtime readiness independently of mesh membership and capacity.
type State int

const (
	StateStarting State = iota
	StateReady
	StateUnhealthy
)

// Health includes activity through cancellation cleanup. LastError is diagnostic text.
type Health struct {
	State     State
	Active    bool
	LastError string
}

// Capabilities describes the loaded runtime; the MVP capacity is one.
type Capabilities struct {
	Model          Model
	RuntimeVersion string
	Capacity       int
}

// EventKind identifies the ordered runtime stream payload.
type EventKind int

const (
	EventStarted EventKind = iota
	EventTextDelta
	EventCompleted
)

// Event carries incremental text or terminal usage. Nil token counts mean unavailable.
// The callback may retain the value and pointed-to counts; implementations must not mutate them afterwards.
type Event struct {
	Kind                      EventKind
	Text, FinishReason        string
	InputTokens, OutputTokens *int64
}

var (
	// ErrInvalidInput covers non-transient Start configuration/artifact failures and
	// invalid requests, including template/context overflow rejected before Started.
	ErrInvalidInput = errors.New("invalid runtime input")
	// ErrUnavailable means the runtime cannot currently serve inference.
	ErrUnavailable = errors.New("runtime unavailable")
	// ErrMalformedResponse means the runtime broke its streaming response contract.
	ErrMalformedResponse = errors.New("malformed runtime response")
)

// Runtime owns its process and cleanup. Start waits for verified readiness; Stop reaps
// owned resources. All blocking operations honour their context. Capabilities returns a snapshot.
// Generate emits Started only after template/input validation, then deltas and Completed.
// A callback error cancels generation and returns promptly after bounded cleanup.
// Generate returns only after generation/cleanup ends; failed cleanup leaves it unhealthy.
// Context cancellation/deadline errors retain their identity rather than becoming sentinels.
// Callers serialize Start/Stop and permit one Generate at a time. Implementations
// support concurrent Health/Capabilities calls during startup and generation.
// Generate invokes emit synchronously to preserve downstream backpressure.
// Implementations never retain the callback after Generate returns.
type Runtime interface {
	Start(context.Context, Config) error
	Stop(context.Context) error
	Health(context.Context) (Health, error)
	Capabilities() Capabilities
	Generate(context.Context, Request, func(Event) error) error
}
