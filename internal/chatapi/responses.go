package chatapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	meshcontroller "github.com/AbhinavSingh95/mica-mesh/internal/controller"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
)

type responseObject struct {
	ID         string             `json:"id"`
	Object     string             `json:"object"`
	Model      string             `json:"model"`
	Created    int64              `json:"created_at"`
	Status     string             `json:"status"`
	Output     []outputItem       `json:"output"`
	Error      *apiError          `json:"error"`
	Incomplete *incompleteDetails `json:"incomplete_details"`
	Usage      *responseUsage     `json:"usage"`
}
type incompleteDetails struct {
	Reason string `json:"reason"`
}
type responseUsage struct {
	Input  int64 `json:"input_tokens"`
	Output int64 `json:"output_tokens"`
	Total  int64 `json:"total_tokens"`
}
type outputItem struct {
	ID        string       `json:"id"`
	Type      string       `json:"type"`
	Status    string       `json:"status"`
	Role      string       `json:"role,omitempty"`
	Content   []outputPart `json:"content,omitzero"`
	CallID    string       `json:"call_id,omitempty"`
	Name      string       `json:"name,omitempty"`
	Arguments *string      `json:"arguments,omitempty"`
}
type outputPart struct {
	Type        string   `json:"type"`
	Text        string   `json:"text"`
	Annotations []string `json:"annotations"`
}

// Each exchange has at most one output item. Text streams as it arrives.
// A function call becomes visible only after validation and terminal gRPC OK.
type responseWriter struct {
	w      http.ResponseWriter
	out    responseObject
	item   outputItem
	seq    int
	stream bool
	answer strings.Builder // The terminal Responses event repeats the bounded output.
}
type responseEvent struct {
	Type         string          `json:"type"`
	Sequence     int             `json:"sequence_number"`
	Response     *responseObject `json:"response,omitempty"`
	OutputIndex  *int            `json:"output_index,omitempty"`
	ContentIndex *int            `json:"content_index,omitempty"`
	Item         *outputItem     `json:"item,omitempty"`
	ItemID       string          `json:"item_id,omitempty"`
	Part         *outputPart     `json:"part,omitempty"`
	Delta        string          `json:"delta,omitempty"`
	Text         *string         `json:"text,omitempty"`
	Arguments    string          `json:"arguments,omitempty"`
}

func (s *responseWriter) send(kind string, event responseEvent) error {
	if !s.stream {
		return nil
	}
	event.Type = "response." + kind
	event.Sequence = s.seq
	s.seq++
	if event.Response == nil {
		event.OutputIndex = new(int)
		if event.Item == nil {
			event.ItemID = s.item.ID
			if s.item.Type == "message" {
				event.ContentIndex = new(int)
			}
		}
	}
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", event.Type, data); err != nil {
		return err
	}
	return http.NewResponseController(s.w).Flush()
}

func (s *responseWriter) beginText() error {
	s.item.Type, s.item.Role = "message", "assistant"
	s.item.Content = []outputPart{}
	if err := s.send("output_item.added", responseEvent{Item: &s.item}); err != nil {
		return err
	}
	s.item.Content = []outputPart{{Type: "output_text", Annotations: []string{}}}
	return s.send("content_part.added", responseEvent{Part: &s.item.Content[0]})
}

func (s *responseWriter) delta(delta string, tools bool) error {
	if s.answer.Len()+len(delta) > maxAnswerBytes {
		return errAnswerTooLarge
	}
	s.answer.WriteString(delta)
	if s.item.Type == "" {
		value := s.answer.String()
		if tools && (strings.HasPrefix(callPrefix, value) || strings.HasPrefix(value, callPrefix)) {
			return nil
		}
		if err := s.beginText(); err != nil {
			return err
		}
		delta = value
	}
	return s.send("output_text.delta", responseEvent{Delta: delta})
}

func (s *responseWriter) finishText(value string) error {
	if s.item.Type == "" {
		if err := s.beginText(); err != nil {
			return err
		}
		// A short answer may have matched only part of the marker.
		if value != "" {
			if err := s.send("output_text.delta", responseEvent{Delta: value}); err != nil {
				return err
			}
		}
	}
	part := &s.item.Content[0]
	part.Text = value
	if err := s.send("output_text.done", responseEvent{Text: &part.Text}); err != nil {
		return err
	}
	return s.send("content_part.done", responseEvent{Part: part})
}

func (s *responseWriter) function(id string, call functionCall) error {
	s.item = outputItem{ID: "fc_" + id, CallID: "call_" + id, Name: call.Name, Type: "function_call", Status: "in_progress", Arguments: new(string)}
	if err := s.send("output_item.added", responseEvent{Item: &s.item}); err != nil {
		return err
	}
	args := string(call.Arguments)
	if err := s.send("function_call_arguments.delta", responseEvent{Delta: args}); err != nil {
		return err
	}
	s.item.Arguments = &args
	return s.send("function_call_arguments.done", responseEvent{Arguments: args})
}

func (s *responseWriter) fail(e *apiError, id string) {
	if e == nil {
		return
	}
	if s.seq == 0 {
		writeChatError(s.w, id, e)
		return
	}
	s.out.Status, s.out.Error = "failed", e
	// A disconnected client cannot receive a second error.
	_ = s.send("failed", responseEvent{Response: &s.out})
}

func (h *handler) responses(w http.ResponseWriter, r *http.Request, id string) {
	data, e := readBody(w, r)
	if e != nil {
		writeChatError(w, id, e)
		return
	}
	var in responseRequest
	if !strictJSON(data, &in) {
		writeChatError(w, id, invalid("Use a stateless text request. Remove unsupported Responses options."))
		return
	}
	req, e := in.meshRequest(id)
	if e != nil {
		writeChatError(w, id, e)
		return
	}
	if len(in.Tools) > 0 {
		models := h.modelsForApp()
		i := slices.IndexFunc(models, func(m meshcontroller.ModelStatus) bool { return m.ID == in.Model })
		if i < 0 {
			writeChatError(w, id, &apiError{http.StatusServiceUnavailable, "server_error", "mesh_unavailable", "Model offline. Start an Agent with this model or choose another model."})
			return
		}
		if !models[i].ResponseTools {
			writeChatError(w, id, invalid("Choose a model with responses_tools enabled or remove tools."))
			return
		}
	}
	s := responseWriter{w: w, stream: in.Stream,
		out:  responseObject{ID: "resp_" + id, Object: "response", Created: time.Now().Unix(), Model: in.Model, Status: "in_progress", Output: []outputItem{}},
		item: outputItem{ID: "msg_" + id, Status: "in_progress"}}
	ctx, cancel := context.WithTimeout(r.Context(), requestLifetime)
	defer cancel()
	var end *meshv1.Completed
	started := false
	err := h.client.Generate(ctx, req, func(event *meshv1.InferenceEvent) error {
		switch p := event.Payload.(type) {
		case *meshv1.InferenceEvent_Started:
			started = true
			if s.stream {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Cache-Control", "no-store")
				if err := s.send("created", responseEvent{Response: &s.out}); err != nil {
					return err
				}
				return s.send("in_progress", responseEvent{Response: &s.out})
			}
		case *meshv1.InferenceEvent_TextDelta:
			return s.delta(p.TextDelta.Text, len(in.Tools) > 0)
		case *meshv1.InferenceEvent_Completed:
			end = p.Completed
		}
		return nil
	})
	if err != nil {
		s.fail(h.classify(ctx, err, started), id)
		return
	}
	value := s.answer.String()
	if len(in.Tools) > 0 && strings.HasPrefix(value, callPrefix) {
		call, ok := in.parseCall(strings.TrimPrefix(value, callPrefix))
		if end.FinishReason != "stop" || !ok {
			s.fail(&apiError{http.StatusBadGateway, "server_error", "invalid_tool_call", "The model returned an incomplete or invalid function call. No call was sent."}, id)
			return
		}
		if s.function(id, call) != nil {
			return
		}
	} else {
		if s.finishText(value) != nil {
			return
		}
	}
	s.out.Status = "completed"
	if end.FinishReason == "length" {
		s.out.Status = "incomplete"
		s.out.Incomplete = &incompleteDetails{"max_output_tokens"}
	}
	s.item.Status = s.out.Status
	if s.send("output_item.done", responseEvent{Item: &s.item}) != nil {
		return
	}
	s.out.Output = append(s.out.Output, s.item)
	if u := usageOf(end); u != nil {
		s.out.Usage = &responseUsage{u.PromptTokens, u.CompletionTokens, u.TotalTokens}
	}
	if s.stream {
		_ = s.send(s.out.Status, responseEvent{Response: &s.out})
		return
	}
	writeJSON(w, http.StatusOK, s.out)
}
