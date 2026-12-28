package chatapi

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	responseInput = `{"model":"test-model","input":"Read the marker"`
	readTool      = `"tools":[{"type":"function","name":"read","parameters":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}}]`
	readCall      = `{"name":"read","arguments":{"path":"marker"}}`
)

func responsesURL(t *testing.T, c *controller) string {
	t.Helper()
	url, _ := serve(t, c)
	return strings.TrimSuffix(url, Path) + ResponsesPath
}

func events(t *testing.T, r *http.Response) []responseEvent {
	t.Helper()
	if r.StatusCode != 200 || r.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("expected SSE, got %s %s", r.Status, r.Header.Get("Content-Type"))
	}
	var got []responseEvent
	scanner := bufio.NewScanner(r.Body)
	for scanner.Scan() {
		line := scanner.Text()
		if !scanner.Scan() {
			t.Fatal("missing data")
		}
		var e responseEvent
		if err := json.Unmarshal([]byte(strings.TrimPrefix(scanner.Text(), "data: ")), &e); err != nil {
			t.Fatal(err)
		}
		if e.Sequence != len(got) || line != "event: "+e.Type || !scanner.Scan() || scanner.Text() != "" {
			t.Fatalf("invalid frame %d: %q, %+v", len(got), line, e)
		}
		got = append(got, e)
	}
	if err := scanner.Err(); err != nil || len(got) == 0 {
		t.Fatalf("stream: %v (%d events)", err, len(got))
	}
	return got
}

func TestResponsesFunctionExchange(t *testing.T) {
	requests := make(chan *meshv1.InferenceRequest, 2)
	url := responsesURL(t, &controller{tools: true, generate: func(req *meshv1.InferenceRequest, out grpc.ServerStreamingServer[meshv1.InferenceEvent]) error {
		requests <- req
		if len(req.Messages) == 2 {
			return send(out, started(req), text("MICA_"), text("CALL "), text(readCall), completed(25, 10))
		}
		return answer(req, out)
	}})
	r := post(t, url, responseInput+`,"stream":true,`+readTool+`}`)
	stream := events(t, r)
	var kinds []string
	for _, e := range stream {
		kinds = append(kinds, strings.TrimPrefix(e.Type, "response."))
	}
	want := []string{"created", "in_progress", "output_item.added", "function_call_arguments.delta", "function_call_arguments.done", "output_item.done", "completed"}
	if !slices.Equal(kinds, want) {
		t.Fatalf("events: %v", kinds)
	}
	out := stream[6].Response
	call := out.Output[0]
	if out.Usage.Total != 35 || call.Name != "read" || call.CallID == "" || call.Type != "function_call" || *call.Arguments != `{"path":"marker"}` || stream[3].Delta != *call.Arguments || stream[4].Arguments != *call.Arguments {
		t.Fatalf("call: %+v, usage: %+v", call, out.Usage)
	}
	first := <-requests
	if first.Messages[0].Role != roles["system"] || !strings.Contains(first.Messages[0].Content, "MICA_CALL") || first.Messages[1].Content != "Read the marker" {
		t.Fatalf("first request: %v", first)
	}
	replay, err := json.Marshal(call)
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"model":"test-model","instructions":"Answer briefly.","input":[{"role":"developer","content":"Use text."},{"role":"user","content":[{"type":"input_text","text":"Read the marker"}]},%s,{"type":"function_call_output","call_id":%q,"output":"Red"}],%s}`, replay, call.CallID, readTool)
	r = post(t, url, body)
	var result responseObject
	decodeBody(t, r, &result)
	if result.Status != "completed" || len(result.Output) != 1 || result.Output[0].Content[0].Text != "Red" || result.ID == out.ID {
		t.Fatalf("response: %+v", result)
	}
	m := (<-requests).Messages
	if len(m) != 6 || m[0].Content != "Answer briefly." || m[1].Content != "Use text." || m[4].Role != roles["assistant"] || m[4].Content != "MICA_CALL "+readCall || m[5].Role != roles["user"] || !strings.Contains(m[5].Content, `"Red"`) {
		t.Fatalf("replayed messages: %v", m)
	}
}

func TestResponsesKeepTextInert(t *testing.T) {
	for _, tc := range []struct{ output, choice string }{
		{"MICA", "auto"}, {"MICA_CALL " + readCall, "none"}, {readCall, "auto"}, {"```json\nMICA_CALL " + readCall + "\n```", "auto"},
	} {
		url := responsesURL(t, &controller{tools: true, generate: func(req *meshv1.InferenceRequest, out grpc.ServerStreamingServer[meshv1.InferenceEvent]) error {
			end := completed(10, 3)
			end.GetCompleted().FinishReason = "length"
			return send(out, started(req), text(tc.output), end)
		}})
		stream := events(t, post(t, url, responseInput+`,"stream":true,"tool_choice":"`+tc.choice+`",`+readTool+`}`))
		last := stream[len(stream)-1]
		if last.Type != "response.incomplete" || last.Response.Incomplete.Reason != "max_output_tokens" || last.Response.Output[0].Content[0].Text != tc.output || stream[4].Delta != tc.output {
			t.Fatalf("unexpected stream for %q: %+v", tc.output, stream)
		}
	}
}

func TestResponsesNoCallUntilValidatedAndComplete(t *testing.T) {
	for _, tc := range []struct{ name, output, finish string }{
		{"undeclared", `{"name":"write","arguments":{}}`, "stop"},
		{"missing argument", `{"name":"read","arguments":{}}`, "stop"},
		{"wrong type", `{"name":"read","arguments":{"path":null}}`, "stop"},
		{"repeated argument", `{"name":"read","arguments":{"path":"first","path":"other"}}`, "stop"},
		{"duplicate", `{"name":"write","name":"read","arguments":{"path":"marker"}}`, "stop"},
		{"invalid JSON", readCall + " trailing text", "stop"},
		{"multiple calls", readCall + readCall, "stop"},
		{"length", readCall, "length"},
		{"gRPC failure", readCall, "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url := responsesURL(t, &controller{tools: true, generate: func(req *meshv1.InferenceRequest, out grpc.ServerStreamingServer[meshv1.InferenceEvent]) error {
				end := completed(10, 3)
				if tc.finish == "length" {
					end.GetCompleted().FinishReason = "length"
				}
				if err := send(out, started(req), text("MICA_CALL "+tc.output), end); err != nil {
					return err
				}
				if tc.finish == "error" {
					return status.Error(codes.Internal, "private")
				}
				return nil
			}})
			stream := events(t, post(t, url, responseInput+`,"stream":true,`+readTool+`}`))
			if len(stream) != 3 || stream[2].Type != "response.failed" || stream[2].Response.Error == nil || len(stream[2].Response.Output) != 0 {
				t.Fatalf("unsafe output: %+v", stream)
			}
		})
	}
}

func TestResponsesRejectUnsupportedBeforeDispatch(t *testing.T) {
	c := &controller{generate: answer}
	url := responsesURL(t, c)
	for _, body := range []string{
		responseInput + `,` + readTool + `}`, responseInput + `,"store":true}`, responseInput + `,"previous_response_id":"r"}`,
		responseInput + `,"tools":[{"type":"web_search"}]}`, responseInput + `,"max_output_tokens":513}`,
		`{"model":"test-model","input":[{"role":"user","content":[{"type":"input_image","image_url":"image"}]}]}`,
		`{"model":"test-model","input":[{"type":"function_call_output","call_id":"a","output":"value"}]}`,
		`{"model":"test-model","input":[{"type":"function_call","name":"read","arguments":"{}","call_id":"a"},{"type":"function_call_output","call_id":"b","output":"value"}]}`,
	} {
		if r := post(t, url, body); r.StatusCode != http.StatusBadRequest {
			t.Errorf("got %s for %s", r.Status, body)
		}
	}
	if c.calls.Load() != 0 {
		t.Fatal("dispatched an unsupported request")
	}
}

func TestResponsesStreamAndCancelBeforeCompletion(t *testing.T) {
	canceled := make(chan struct{})
	url := responsesURL(t, &controller{tools: true, generate: func(req *meshv1.InferenceRequest, out grpc.ServerStreamingServer[meshv1.InferenceEvent]) error {
		if err := send(out, started(req), text("M"), text("esh")); err != nil {
			return err
		}
		<-out.Context().Done()
		close(canceled)
		return out.Context().Err()
	}})
	r := post(t, url, responseInput+`,"stream":true,`+readTool+`}`)
	scanner := bufio.NewScanner(r.Body)
	for scanner.Scan() && !strings.Contains(scanner.Text(), `"delta":"Mesh"`) {
	}
	if scanner.Text() == "" {
		t.Fatalf("missing live text: %v", scanner.Err())
	}
	r.Body.Close()
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("HTTP disconnect did not cancel the mesh request")
	}
}
