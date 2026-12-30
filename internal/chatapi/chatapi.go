// Package chatapi serves the Controller's Chat Completions and Responses
// endpoints. Each HTTP request becomes one mesh request through the Controller's
// own gRPC service, so admission, Agent selection and cleanup stay unchanged.
package chatapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AbhinavSingh95/mica-mesh/internal/client"
	meshcontroller "github.com/AbhinavSingh95/mica-mesh/internal/controller"
	"github.com/AbhinavSingh95/mica-mesh/internal/remote"
	"github.com/AbhinavSingh95/mica-mesh/internal/runtime"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Path is the Chat Completions route. ModelsPath lists the served models.
const (
	Path          = "/v1/chat/completions"
	ResponsesPath = "/v1/responses"
	ModelsPath    = "/v1/models"
)

const (
	maxBodyBytes     = 256 * 1024
	maxAnswerBytes   = 64 * 1024 // Bound on text collected for a JSON response.
	defaultMaxTokens = 128
	requestLifetime  = 300 * time.Second
	writeMargin      = 10 * time.Second // Time to report an expired request.
)

// NewServer returns an HTTP server for the endpoint. Every request context
// derives from base, so canceling base cancels in-flight generations and
// reports 503 to clients that are still connected. The caller serves it,
// shuts it down, and then closes c.
func NewServer(base context.Context, c *client.Client, agentLink string, modelsForApp func() []meshcontroller.ModelStatus) *http.Server {
	return &http.Server{
		Handler:           &handler{client: c, agentLink: agentLink, modelsForApp: modelsForApp, created: time.Now().Unix(), base: base},
		BaseContext:       func(net.Listener) context.Context { return base },
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      requestLifetime + writeMargin,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 * 1024,
	}
}

// RequireKey checks an owner or app credential before the API reads or dispatches a request.
func RequireKey(next http.Handler, key remote.OwnerKey, dir string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, secret, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || !(key.Accepts(secret) || remote.AcceptsAppKey(dir, secret)) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, &apiError{http.StatusUnauthorized, "authentication_error", "invalid_api_key", "Supply a valid API key."})
			return
		}
		next.ServeHTTP(w, r)
	})
}

type handler struct {
	agentLink    string
	client       *client.Client
	modelsForApp func() []meshcontroller.ModelStatus
	created      int64           // Unix time the server started; reported as the model's creation time.
	base         context.Context // Canceled when the API shuts down.
}

// chatRequest holds the accepted fields. Any other field is rejected by name,
// so an application never assumes that an option took effect.
type chatRequest struct {
	Model               string                       `json:"model"`
	Messages            []map[string]json.RawMessage `json:"messages"`
	MaxCompletionTokens *int                         `json:"max_completion_tokens"`
	MaxTokens           *int                         `json:"max_tokens"` // Older name of max_completion_tokens.
	Stream              bool                         `json:"stream"`
	StreamOptions       map[string]json.RawMessage   `json:"stream_options"`
	Temperature         *float64                     `json:"temperature"`
	TopP                *float64                     `json:"top_p"`
	Stop                json.RawMessage              `json:"stop"` // A string or an array of strings.
	Seed                *int64                       `json:"seed"`
	User                string                       `json:"user"` // Accepted for compatibility; not used.
	N                   *int                         `json:"n"`
	ResponseFormat      map[string]json.RawMessage   `json:"response_format"`

	// Some clients send their defaults explicitly. Only the disabled values
	// below are equivalent to omission for a text request.
	FrequencyPenalty  float64           `json:"frequency_penalty"`
	PresencePenalty   float64           `json:"presence_penalty"`
	Logprobs          bool              `json:"logprobs"`
	Store             bool              `json:"store"`
	Tools             []json.RawMessage `json:"tools"`
	ToolChoice        *string           `json:"tool_choice"`
	ParallelToolCalls bool              `json:"parallel_tool_calls"`
}

var requestFields = fieldSet(
	"model", "messages", "max_completion_tokens", "max_tokens", "stream", "stream_options",
	"temperature", "top_p", "stop", "seed", "user", "n", "response_format",
	"frequency_penalty", "presence_penalty", "logprobs", "store", "tools", "tool_choice", "parallel_tool_calls",
)

// A message name is accepted and not used.
var messageFields = fieldSet("role", "content", "name")

func fieldSet(names ...string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

// developer is the newer OpenAI name for system instructions.
var roles = map[string]meshv1.ChatRole{
	"system":    meshv1.ChatRole_CHAT_ROLE_SYSTEM,
	"developer": meshv1.ChatRole_CHAT_ROLE_SYSTEM,
	"user":      meshv1.ChatRole_CHAT_ROLE_USER,
	"assistant": meshv1.ChatRole_CHAT_ROLE_ASSISTANT,
}

// apiError is the OpenAI error object. Messages are fixed or generated by mesh
// validation; runtime output never reaches them.
type apiError struct {
	status  int
	Type    string `json:"type"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func invalid(message string) *apiError {
	return &apiError{http.StatusBadRequest, "invalid_request_error", "invalid_request", message}
}

func unsupported(field string) *apiError {
	message := fmt.Sprintf("Remove the unsupported field %q.", field)
	switch field {
	case "tools", "tool_choice", "parallel_tool_calls", "messages[].tool_calls", "messages[].function_call":
		message = fmt.Sprintf("Disable tools in your app. Text chat does not support %q.", field)
	case "frequency_penalty", "presence_penalty":
		message = fmt.Sprintf("Set %q to 0 or omit it.", field)
	}
	return &apiError{http.StatusBadRequest, "invalid_request_error", "unsupported_parameter", message}
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == ModelsPath || strings.HasPrefix(r.URL.Path, ModelsPath+"/"):
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeError(w, &apiError{http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "Use GET " + ModelsPath + "."})
			return
		}
		h.models(w, strings.TrimPrefix(r.URL.Path, ModelsPath))
		return
	case r.URL.Path != Path && r.URL.Path != ResponsesPath:
		writeError(w, &apiError{http.StatusNotFound, "invalid_request_error", "not_found", "Use POST " + Path + ", POST " + ResponsesPath + " or GET " + ModelsPath + "."})
		return
	case r.Method != http.MethodPost:
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, &apiError{http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "Use POST " + r.URL.Path + "."})
		return
	}
	id := uuid.NewString()
	w.Header().Set("X-Request-Id", id)
	if r.URL.Path == ResponsesPath {
		h.responses(w, r, id)
		return
	}
	in, req, includeUsage, apiErr := decode(w, r, id)
	if apiErr != nil {
		writeChatError(w, id, apiErr)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestLifetime)
	defer cancel()
	out := response{ID: "chatcmpl-" + id, Created: time.Now().Unix(), Model: in.Model}
	if in.Stream {
		h.stream(ctx, w, req, out, includeUsage)
		return
	}
	var answer strings.Builder
	var completed *meshv1.Completed
	started := false
	err := h.client.Generate(ctx, req, func(e *meshv1.InferenceEvent) error {
		switch p := e.Payload.(type) {
		case *meshv1.InferenceEvent_Started:
			started = true
		case *meshv1.InferenceEvent_TextDelta:
			if answer.Len()+len(p.TextDelta.Text) > maxAnswerBytes {
				return errAnswerTooLarge
			}
			answer.WriteString(p.TextDelta.Text)
		case *meshv1.InferenceEvent_Completed:
			completed = p.Completed
		}
		return nil
	})
	if err != nil {
		if apiErr := h.classify(ctx, err, started); apiErr != nil {
			writeChatError(w, id, apiErr)
		}
		return
	}
	out.Object = "chat.completion"
	out.Choices = []choice{{Message: &message{Role: "assistant", Content: answer.String()}, FinishReason: &completed.FinishReason}}
	out.Usage = usageOf(completed)
	writeJSON(w, http.StatusOK, out)
}

// models answers GET /v1/models and GET /v1/models/{id} for served models.
func (h *handler) models(w http.ResponseWriter, rest string) {
	type capacity struct {
		Ready        int `json:"ready"`
		Busy         int `json:"busy"`
		ReadyContext int `json:"ready_context_length"`
	}
	type model struct {
		ID              string   `json:"id"`
		Object          string   `json:"object"`
		Created         int64    `json:"created"`
		OwnedBy         string   `json:"owned_by"`
		ContextLength   int      `json:"context_length"`
		MaxInputBytes   int      `json:"max_input_bytes"`
		MaxOutputTokens int      `json:"max_output_tokens"`
		Capacity        capacity `json:"capacity"`
		ResponseTools   bool     `json:"responses_tools,omitempty"`
	}
	// A cached list or 404 can hide a change in Agent membership.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Mica-Agent-Link", h.agentLink)
	available := h.modelsForApp()
	served := make([]model, 0, len(available))
	for _, m := range available {
		entry := model{
			ID: m.ID, Object: "model", Created: h.created, OwnedBy: "mica-mesh",
			ContextLength: m.ContextTokens, MaxInputBytes: runtime.InputByteLimit(m.ContextTokens),
			MaxOutputTokens: runtime.MaxOutputTokens,
			ResponseTools:   m.ResponseTools,
			Capacity:        capacity{Ready: m.Ready, Busy: m.Busy, ReadyContext: m.ReadyContextTokens},
		}
		if rest == "/"+m.ID {
			writeJSON(w, http.StatusOK, entry)
			return
		}
		served = append(served, entry)
	}
	if rest == "" {
		writeJSON(w, http.StatusOK, struct {
			Object string  `json:"object"`
			Data   []model `json:"data"`
		}{"list", served})
		return
	}
	writeError(w, &apiError{http.StatusNotFound, "invalid_request_error", "model_not_found", "Select an ID from /v1/models."})
}

// stream sends headers at Started, so errors before admission keep their HTTP
// status. A success terminator follows only the final mesh OK. With
// includeUsage, a chunk with no choices carries the token counts before it.
func (h *handler) stream(ctx context.Context, w http.ResponseWriter, req *meshv1.InferenceRequest, out response, includeUsage bool) {
	rc := http.NewResponseController(w)
	out.Object = "chat.completion.chunk"
	send := func(v any) error {
		data, _ := json.Marshal(v) // Fixed types with string and integer fields cannot fail.
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			return err
		}
		return rc.Flush()
	}
	chunk := func(d delta, finish *string) response {
		out.Choices = []choice{{Delta: &d, FinishReason: finish}}
		return out
	}
	started := false
	var completed *meshv1.Completed
	err := h.client.Generate(ctx, req, func(e *meshv1.InferenceEvent) error {
		switch p := e.Payload.(type) {
		case *meshv1.InferenceEvent_Started:
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
			started = true
			return send(chunk(delta{Role: "assistant"}, nil))
		case *meshv1.InferenceEvent_TextDelta:
			return send(chunk(delta{Content: p.TextDelta.Text}, nil))
		case *meshv1.InferenceEvent_Completed:
			completed = p.Completed
		}
		return nil
	})
	if err == nil {
		err := send(chunk(delta{}, &completed.FinishReason))
		if u := usageOf(completed); err == nil && includeUsage && u != nil {
			out.Choices, out.Usage = []choice{}, u
			err = send(out)
		}
		if err == nil {
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			_ = rc.Flush()
		}
		return
	}
	apiErr := h.classify(ctx, err, started)
	if apiErr == nil {
		return
	}
	if !started {
		writeChatError(w, req.RequestId, apiErr)
		return
	}
	// Headers are sent: report the failure in the stream and omit [DONE].
	// A write error here means the client is gone; nothing else can be done.
	_ = send(struct {
		Error *apiError `json:"error"`
	}{apiErr})
}

var errAnswerTooLarge = errors.New("answer exceeds the JSON response bound")

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, *apiError) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if tooLarge := (*http.MaxBytesError)(nil); errors.As(err, &tooLarge) {
		return nil, &apiError{http.StatusRequestEntityTooLarge, "invalid_request_error", "request_too_large", "The request body must be at most 256 KiB."}
	}
	if err != nil {
		return nil, invalid("Could not read the request body. Send it again.")
	}
	// encoding/json replaces invalid UTF-8; reject it so text reaches the model unchanged.
	if !utf8.Valid(data) {
		return nil, invalid("The request body must be UTF-8 JSON.")
	}
	return data, nil
}

func decode(w http.ResponseWriter, r *http.Request, id string) (in chatRequest, req *meshv1.InferenceRequest, includeUsage bool, apiErr *apiError) {
	data, apiErr := readBody(w, r)
	if apiErr != nil {
		return in, nil, false, apiErr
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	var fields map[string]json.RawMessage
	if err := decoder.Decode(&fields); err != nil || fields == nil {
		return in, nil, false, invalid("The request body must be one JSON object.")
	}
	if _, err := decoder.Token(); err != io.EOF {
		return in, nil, false, invalid("The request body must contain one JSON object.")
	}
	if apiErr := checkFields(fields, requestFields, ""); apiErr != nil {
		return in, nil, false, apiErr
	}
	if err := json.Unmarshal(data, &in); err != nil {
		if typeErr := (*json.UnmarshalTypeError)(nil); errors.As(err, &typeErr) && typeErr.Field != "" {
			return in, nil, false, invalid(fmt.Sprintf("The field %q has the wrong type.", typeErr.Field))
		}
		return in, nil, false, invalid("The request body is not valid JSON.")
	}
	switch {
	case strings.TrimSpace(in.Model) == "":
		return in, nil, false, invalid("Set model to an ID from GET /v1/models.")
	case in.FrequencyPenalty != 0:
		return in, nil, false, unsupported("frequency_penalty")
	case in.PresencePenalty != 0:
		return in, nil, false, unsupported("presence_penalty")
	case in.Logprobs:
		return in, nil, false, unsupported("logprobs")
	case in.Store:
		return in, nil, false, unsupported("store")
	case len(in.Tools) > 0:
		return in, nil, false, unsupported("tools")
	case in.ToolChoice != nil && *in.ToolChoice != "none":
		return in, nil, false, unsupported("tool_choice")
	case in.ParallelToolCalls:
		return in, nil, false, unsupported("parallel_tool_calls")
	}
	limit, apiErr := outputLimit(in)
	if apiErr != nil {
		return in, nil, false, apiErr
	}
	if in.N != nil && *in.N != 1 {
		return in, nil, false, invalid("n must be 1. Send one request for each answer.")
	}
	if in.ResponseFormat != nil {
		if apiErr := checkFields(in.ResponseFormat, fieldSet("type"), "response_format."); apiErr != nil {
			return in, nil, false, apiErr
		}
		var kind string
		if json.Unmarshal(in.ResponseFormat["type"], &kind) != nil || kind != "text" {
			return in, nil, false, invalid(`Only response_format {"type": "text"} is supported.`)
		}
	}
	if in.StreamOptions != nil {
		if !in.Stream {
			return in, nil, false, invalid("stream_options requires stream: true.")
		}
		if apiErr := checkFields(in.StreamOptions, fieldSet("include_usage"), "stream_options."); apiErr != nil {
			return in, nil, false, apiErr
		}
		if raw, ok := in.StreamOptions["include_usage"]; ok && json.Unmarshal(raw, &includeUsage) != nil {
			return in, nil, false, invalid(`The field "stream_options.include_usage" has the wrong type.`)
		}
	}
	req = &meshv1.InferenceRequest{RequestId: id, ModelId: in.Model, MaxOutputTokens: int32(limit), Temperature: in.Temperature, TopP: in.TopP}
	if in.Seed != nil {
		if *in.Seed < 0 || *in.Seed > math.MaxUint32 {
			return in, nil, false, invalid("seed must be between 0 and 4294967295.")
		}
		seed := uint32(*in.Seed)
		req.Seed = &seed
	}
	if req.Stop, apiErr = stopSequences(in.Stop); apiErr != nil {
		return in, nil, false, apiErr
	}
	for _, m := range in.Messages {
		message, apiErr := chatMessage(m)
		if apiErr != nil {
			return in, nil, false, apiErr
		}
		req.Messages = append(req.Messages, message)
	}
	return in, req, includeUsage, nil
}

// checkFields names the first field that is not allowed, in a stable order.
func checkFields(fields map[string]json.RawMessage, allowed map[string]bool, prefix string) *apiError {
	var names []string
	for name := range fields {
		if !allowed[name] {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	slices.Sort(names)
	return unsupported(prefix + names[0])
}

// outputLimit applies the default and accepts either name for the limit. It
// checks the range that int32 must hold; the mesh checks it again.
func outputLimit(in chatRequest) (int, *apiError) {
	name, limit := "max_completion_tokens", defaultMaxTokens
	switch {
	case in.MaxCompletionTokens != nil && in.MaxTokens != nil && *in.MaxCompletionTokens != *in.MaxTokens:
		return 0, invalid("Send max_completion_tokens or max_tokens, not two different values.")
	case in.MaxCompletionTokens != nil:
		limit = *in.MaxCompletionTokens
	case in.MaxTokens != nil:
		name, limit = "max_tokens", *in.MaxTokens
	}
	if limit < 1 || limit > runtime.MaxOutputTokens {
		return 0, invalid(fmt.Sprintf("%s must be between 1 and %d.", name, runtime.MaxOutputTokens))
	}
	return limit, nil
}

// stopSequences accepts null, one string, or an array of strings.
func stopSequences(raw json.RawMessage) ([]string, *apiError) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return []string{one}, nil
	}
	var many []string
	if json.Unmarshal(raw, &many) != nil {
		return nil, invalid("stop must be a string or an array of strings.")
	}
	return many, nil
}

// chatMessage converts one message. Content is a string or an array of text
// parts; the parts are joined with newlines.
func chatMessage(fields map[string]json.RawMessage) (*meshv1.ChatMessage, *apiError) {
	// The Python SDK serializes unused assistant fields as null. Never
	// discard an actual tool call, refusal or non-text response.
	for _, name := range []string{"refusal", "annotations", "audio", "function_call", "tool_calls"} {
		if string(fields[name]) == "null" {
			delete(fields, name)
		}
	}
	if apiErr := checkFields(fields, messageFields, "messages[]."); apiErr != nil {
		return nil, apiErr
	}
	var roleName string
	role, ok := meshv1.ChatRole(0), false
	if json.Unmarshal(fields["role"], &roleName) == nil {
		role, ok = roles[roleName]
	}
	if !ok {
		return nil, invalid("Message role must be system, developer, user, or assistant.")
	}
	raw := fields["content"]
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return &meshv1.ChatMessage{Role: role, Content: text}, nil
	}
	var parts []map[string]json.RawMessage
	if json.Unmarshal(raw, &parts) != nil {
		return nil, invalid("Message content must be a string or an array of text parts.")
	}
	var content strings.Builder
	for i, part := range parts {
		var kind, value string
		if json.Unmarshal(part["type"], &kind) != nil || kind != "text" {
			return nil, invalid("Only text content parts are supported.")
		}
		if apiErr := checkFields(part, fieldSet("type", "text"), "messages[].content[]."); apiErr != nil {
			return nil, apiErr
		}
		if json.Unmarshal(part["text"], &value) != nil {
			return nil, invalid("A text content part needs a text string.")
		}
		if i > 0 {
			content.WriteByte('\n')
		}
		content.WriteString(value)
	}
	return &meshv1.ChatMessage{Role: role, Content: content.String()}, nil
}

// classify maps a failed generation to its HTTP error. It returns nil when
// the client has gone, because no response can reach it. API shutdown also
// cancels the request, but its client can still be connected.
func (h *handler) classify(ctx context.Context, err error, started bool) *apiError {
	switch {
	case errors.Is(err, errAnswerTooLarge):
		return &apiError{http.StatusInternalServerError, "server_error", "response_too_large", "The answer exceeded 64 KiB. Use stream: true."}
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return &apiError{http.StatusGatewayTimeout, "server_error", "timeout", "The request exceeded the 300-second limit."}
	case h.base.Err() != nil:
		return &apiError{http.StatusServiceUnavailable, "server_error", "controller_stopping", "The Controller is stopping. Retry when it is running again."}
	case ctx.Err() != nil:
		return nil
	}
	switch status.Code(err) {
	case codes.InvalidArgument:
		return invalid(status.Convert(err).Message())
	case codes.NotFound:
		return &apiError{http.StatusNotFound, "invalid_request_error", "model_not_found", "Select an ID from /v1/models."}
	case codes.ResourceExhausted:
		return &apiError{http.StatusTooManyRequests, "rate_limit_error", "mesh_busy", "All eligible Agents are busy. Retry later."}
	case codes.Unavailable:
		// A dispatch can lose its Agent before Started, even with another ready.
		message := "Check that an Agent is ready for this model before sending a new request."
		if started {
			message = "The Agent became unavailable. The reply is incomplete. Send a new request when an Agent is ready."
		}
		return &apiError{http.StatusServiceUnavailable, "server_error", "mesh_unavailable", message}
	case codes.DeadlineExceeded:
		return &apiError{http.StatusGatewayTimeout, "server_error", "timeout", "The request exceeded the 300-second limit."}
	default:
		return &apiError{http.StatusInternalServerError, "server_error", "upstream_error", "The Agent stream failed."}
	}
}

// Field order follows the OpenAI response objects.
type response struct {
	ID      string   `json:"id"`
	Created int64    `json:"created"`
	Model   string   `json:"model"`
	Object  string   `json:"object"`
	Choices []choice `json:"choices"`
	Usage   *usage   `json:"usage,omitempty"`
}

type choice struct {
	Index        int      `json:"index"`
	Message      *message `json:"message,omitempty"`
	Delta        *delta   `json:"delta,omitempty"`
	FinishReason *string  `json:"finish_reason"`
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type delta struct {
	Role    string `json:"role,omitempty"`
	Content string `json:"content,omitempty"`
}

type usage struct {
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	TotalTokens      int64 `json:"total_tokens"`
}

// usageOf returns nil when the runtime did not report both counts.
func usageOf(c *meshv1.Completed) *usage {
	if c.InputTokens == nil || c.OutputTokens == nil {
		return nil
	}
	return &usage{*c.InputTokens, *c.OutputTokens, *c.InputTokens + *c.OutputTokens}
}

// A chat request can fail before an Agent has a request ID to log.
func writeChatError(w http.ResponseWriter, id string, e *apiError) {
	// Client-facing explanations may include field names or other user input.
	slog.Warn("chat request failed", "http_status", e.status, "code", e.Code, "request_id", id)
	writeError(w, e)
}

func writeError(w http.ResponseWriter, e *apiError) {
	writeJSON(w, e.status, struct {
		Error *apiError `json:"error"`
	}{e})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	data, _ := json.Marshal(v) // Fixed types with string and integer fields cannot fail.
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(append(data, '\n'))
}
