package chatapi

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbhinavSingh95/mica-mesh/internal/client"
	meshcontroller "github.com/AbhinavSingh95/mica-mesh/internal/controller"
	"github.com/AbhinavSingh95/mica-mesh/internal/protocol"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const model = "test-model"

// controller is a controllable Controller on the real gRPC transport.
type controller struct {
	meshv1.UnimplementedControllerServiceServer
	calls    atomic.Int32
	tools    bool
	generate func(*meshv1.InferenceRequest, grpc.ServerStreamingServer[meshv1.InferenceEvent]) error
}

func (c *controller) RunInference(req *meshv1.InferenceRequest, out grpc.ServerStreamingServer[meshv1.InferenceEvent]) error {
	c.calls.Add(1)
	return c.generate(req, out)
}

// serve starts the fake Controller and the API. It returns the API URL and a
// function that cancels the API base context.
func serve(t *testing.T, c *controller) (string, context.CancelFunc) {
	t.Helper()
	grpcListener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g := grpc.NewServer(protocol.GenerationServerOption())
	meshv1.RegisterControllerServiceServer(g, c)
	go func() { _ = g.Serve(grpcListener) }()
	mesh, err := client.New(grpcListener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	httpListener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	base, cancel := context.WithCancel(context.Background())
	api := NewServer(base, mesh, "loopback", func() []meshcontroller.ModelStatus {
		return []meshcontroller.ModelStatus{{ID: model, ResponseTools: c.tools, ContextTokens: 32768, Ready: 1, Busy: 2, ReadyContextTokens: 8192}}
	})
	served := make(chan struct{})
	go func() { defer close(served); _ = api.Serve(httpListener) }()
	t.Cleanup(func() {
		cancel()
		_ = api.Close()
		<-served
		g.Stop()
		_ = mesh.Close()
	})
	return "http://" + httpListener.Addr().String() + Path, cancel
}

func started(req *meshv1.InferenceRequest) *meshv1.InferenceEvent {
	return &meshv1.InferenceEvent{Payload: &meshv1.InferenceEvent_Started{Started: &meshv1.Started{RequestId: req.RequestId, WorkerId: uuid.NewString(), WorkerHostname: "agent", ModelId: req.ModelId}}}
}
func text(s string) *meshv1.InferenceEvent {
	return &meshv1.InferenceEvent{Payload: &meshv1.InferenceEvent_TextDelta{TextDelta: &meshv1.TextDelta{Text: s}}}
}
func completed(input, output int64) *meshv1.InferenceEvent {
	return &meshv1.InferenceEvent{Payload: &meshv1.InferenceEvent_Completed{Completed: &meshv1.Completed{FinishReason: "stop", InputTokens: &input, OutputTokens: &output}}}
}
func send(out grpc.ServerStreamingServer[meshv1.InferenceEvent], events ...*meshv1.InferenceEvent) error {
	for _, e := range events {
		if err := out.Send(e); err != nil {
			return err
		}
	}
	return nil
}

// answer replies "Red" to any valid request.
func answer(req *meshv1.InferenceRequest, out grpc.ServerStreamingServer[meshv1.InferenceEvent]) error {
	return send(out, started(req), text("Re"), text("d"), completed(10, 1))
}

const conversation = `{"model":"test-model","messages":[{"role":"system","content":"Answer in one word."},{"role":"user","content":"I chose red."},{"role":"assistant","content":"Understood."},{"role":"user","content":"Which color?"}],"max_completion_tokens":8`

func post(t *testing.T, url, body string) *http.Response {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { response.Body.Close() })
	return response
}

func decodeBody(t *testing.T, r *http.Response, v any) {
	t.Helper()
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		t.Fatal(err)
	}
}

func TestJSONCompletionCarriesMessagesInOrder(t *testing.T) {
	requests := make(chan *meshv1.InferenceRequest, 1)
	url, _ := serve(t, &controller{generate: func(req *meshv1.InferenceRequest, out grpc.ServerStreamingServer[meshv1.InferenceEvent]) error {
		requests <- req
		return answer(req, out)
	}})
	r := post(t, url, conversation+`}`)
	got := <-requests
	var body struct {
		ID, Object, Model string
		Created           int64
		Choices           []struct {
			Index        int
			Message      struct{ Role, Content string }
			FinishReason string `json:"finish_reason"`
		}
		Usage struct {
			PromptTokens     int64 `json:"prompt_tokens"`
			CompletionTokens int64 `json:"completion_tokens"`
			TotalTokens      int64 `json:"total_tokens"`
		}
	}
	decodeBody(t, r, &body)
	id := r.Header.Get("X-Request-Id")
	if r.StatusCode != http.StatusOK || r.Header.Get("Content-Type") != "application/json" || got.RequestId != id || body.ID != "chatcmpl-"+id {
		t.Fatalf("status=%d type=%q id=%q request=%q body=%q", r.StatusCode, r.Header.Get("Content-Type"), id, got.RequestId, body.ID)
	}
	if body.Object != "chat.completion" || body.Model != model || body.Created == 0 || len(body.Choices) != 1 {
		t.Fatalf("body = %+v", body)
	}
	if c := body.Choices[0]; c.Index != 0 || c.Message.Role != "assistant" || c.Message.Content != "Red" || c.FinishReason != "stop" {
		t.Fatalf("choice = %+v", c)
	}
	if body.Usage.PromptTokens != 10 || body.Usage.CompletionTokens != 1 || body.Usage.TotalTokens != 11 {
		t.Fatalf("usage = %+v", body.Usage)
	}
	want := []struct {
		role    meshv1.ChatRole
		content string
	}{{meshv1.ChatRole_CHAT_ROLE_SYSTEM, "Answer in one word."}, {meshv1.ChatRole_CHAT_ROLE_USER, "I chose red."}, {meshv1.ChatRole_CHAT_ROLE_ASSISTANT, "Understood."}, {meshv1.ChatRole_CHAT_ROLE_USER, "Which color?"}}
	if got.ModelId != model || got.MaxOutputTokens != 8 || len(got.Messages) != len(want) {
		t.Fatalf("mesh request = %v", got)
	}
	for i, m := range got.Messages {
		if m.Role != want[i].role || m.Content != want[i].content {
			t.Fatalf("message %d = %v", i, m)
		}
	}
}

func TestDefaultsAndNullFields(t *testing.T) {
	limits := make(chan int32, 1)
	url, _ := serve(t, &controller{generate: func(req *meshv1.InferenceRequest, out grpc.ServerStreamingServer[meshv1.InferenceEvent]) error {
		limits <- req.MaxOutputTokens
		return answer(req, out)
	}})
	r := post(t, url, `{"model":"test-model","messages":[{"role":"user","content":"Hi"}],"max_completion_tokens":null,"stream":null}`)
	if limit := <-limits; r.StatusCode != http.StatusOK || limit != defaultMaxTokens {
		t.Fatalf("status=%d limit=%d", r.StatusCode, limit)
	}
}

func TestStreamFrames(t *testing.T) {
	url, _ := serve(t, &controller{generate: answer})
	r := post(t, url, conversation+`,"stream":true}`)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	id := r.Header.Get("X-Request-Id")
	frames := strings.SplitAfter(string(data), "\n\n")
	if r.StatusCode != http.StatusOK || r.Header.Get("Content-Type") != "text/event-stream" || len(frames) != 6 || frames[5] != "" {
		t.Fatalf("status=%d type=%q frames=%q", r.StatusCode, r.Header.Get("Content-Type"), frames)
	}
	var first struct{ Created int64 }
	if err := json.Unmarshal([]byte(strings.TrimPrefix(frames[0], "data: ")), &first); err != nil {
		t.Fatal(err)
	}
	prefix := fmt.Sprintf(`data: {"id":"chatcmpl-%s","created":%d,"model":"test-model","object":"chat.completion.chunk","choices":[{"index":0,`, id, first.Created)
	want := []string{
		prefix + `"delta":{"role":"assistant"},"finish_reason":null}]}` + "\n\n",
		prefix + `"delta":{"content":"Re"},"finish_reason":null}]}` + "\n\n",
		prefix + `"delta":{"content":"d"},"finish_reason":null}]}` + "\n\n",
		prefix + `"delta":{},"finish_reason":"stop"}]}` + "\n\n",
		"data: [DONE]\n\n",
	}
	for i, w := range want {
		if frames[i] != w {
			t.Fatalf("frame %d = %q, want %q", i, frames[i], w)
		}
	}
}

func TestAgentLossDiscardsPartialJSONAnswer(t *testing.T) {
	url, _ := serve(t, &controller{generate: func(req *meshv1.InferenceRequest, out grpc.ServerStreamingServer[meshv1.InferenceEvent]) error {
		if err := send(out, started(req), text("partial answer")); err != nil {
			return err
		}
		return status.Error(codes.Unavailable, "private detail")
	}})
	r := post(t, url, conversation+`}`)
	var body struct {
		Error   struct{ Code, Message string }
		Choices json.RawMessage
	}
	decodeBody(t, r, &body)
	if r.StatusCode != 503 || body.Choices != nil || body.Error.Code != "mesh_unavailable" ||
		!strings.Contains(body.Error.Message, "incomplete") || strings.Contains(body.Error.Message, "private detail") {
		t.Fatalf("status=%d body=%+v", r.StatusCode, body)
	}
}

func TestStreamFailureAfterDeltaHasNoDone(t *testing.T) {
	url, _ := serve(t, &controller{generate: func(req *meshv1.InferenceRequest, out grpc.ServerStreamingServer[meshv1.InferenceEvent]) error {
		if err := send(out, started(req), text("R")); err != nil {
			return err
		}
		return status.Error(codes.Internal, "worker generation failed")
	}})
	r := post(t, url, conversation+`,"stream":true}`)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	frames := strings.SplitAfter(string(data), "\n\n")
	last := `data: {"error":{"type":"server_error","code":"upstream_error","message":"The Agent stream failed."}}` + "\n\n"
	if r.StatusCode != http.StatusOK || len(frames) != 4 || frames[2] != last || strings.Contains(string(data), "[DONE]") {
		t.Fatalf("status=%d frames=%q", r.StatusCode, frames)
	}
}

// Errors before Started keep an HTTP status, also for streaming requests.
func TestMeshErrorsBeforeStart(t *testing.T) {
	for _, tc := range []struct {
		code       codes.Code
		httpStatus int
		errorCode  string
	}{
		{codes.InvalidArgument, 400, "invalid_request"},
		{codes.NotFound, 404, "model_not_found"},
		{codes.ResourceExhausted, 429, "mesh_busy"},
		{codes.Unavailable, 503, "mesh_unavailable"},
		{codes.DeadlineExceeded, 504, "timeout"},
		{codes.Internal, 500, "upstream_error"},
	} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%v/%v", tc.code, stream), func(t *testing.T) {
				url, _ := serve(t, &controller{generate: func(*meshv1.InferenceRequest, grpc.ServerStreamingServer[meshv1.InferenceEvent]) error {
					return status.Error(tc.code, "mesh detail")
				}})
				r := post(t, url, conversation+fmt.Sprintf(`,"stream":%v}`, stream))
				var body struct {
					Error struct{ Type, Code, Message string }
				}
				decodeBody(t, r, &body)
				if r.StatusCode != tc.httpStatus || r.Header.Get("Content-Type") != "application/json" || body.Error.Code != tc.errorCode || body.Error.Message == "" || body.Error.Type == "" {
					t.Fatalf("status=%d body=%+v", r.StatusCode, body)
				}
			})
		}
	}
}

// Malformed HTTP input never reaches the Controller.
func TestInputErrors(t *testing.T) {
	c := &controller{generate: answer}
	url, _ := serve(t, c)
	message := `"messages":[{"role":"user","content":"Hi"}]`
	for name, tc := range map[string]struct {
		method, path, body string
		status             int
	}{
		"method":         {http.MethodGet, Path, "", 405},
		"path":           {http.MethodPost, "/v1/completions", "{}", 404},
		"unknown field":  {http.MethodPost, Path, `{"model":"test-model",` + message + `,"unknown":false}`, 400},
		"missing model":  {http.MethodPost, Path, `{` + message + `}`, 400},
		"blank model":    {http.MethodPost, Path, `{"model":"  ",` + message + `}`, 400},
		"penalty type":   {http.MethodPost, Path, `{"model":"test-model",` + message + `,"frequency_penalty":"0"}`, 400},
		"extra value":    {http.MethodPost, Path, `{"model":"test-model",` + message + `} {}`, 400},
		"not an object":  {http.MethodPost, Path, `[]`, 400},
		"invalid UTF-8":  {http.MethodPost, Path, "{\"model\":\"test-model\",\"messages\":[{\"role\":\"user\",\"content\":\"\xff\"}]}", 400},
		"content type":   {http.MethodPost, Path, `{"model":"test-model","messages":[{"role":"user","content":["Hi"]}]}`, 400},
		"role":           {http.MethodPost, Path, `{"model":"test-model","messages":[{"role":"tool","content":"Hi"}]}`, 400},
		"no messages":    {http.MethodPost, Path, `{"model":"test-model","messages":[]}`, 400},
		"last assistant": {http.MethodPost, Path, `{"model":"test-model","messages":[{"role":"assistant","content":"Hi"}]}`, 400},
		"tokens":         {http.MethodPost, Path, `{"model":"test-model",` + message + `,"max_completion_tokens":4294967297}`, 400},
		"image part":     {http.MethodPost, Path, `{"model":"test-model","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"x"}}]}]}`, 400},
		"message field":  {http.MethodPost, Path, `{"model":"test-model","messages":[{"role":"user","content":"Hi","tool_calls":[{}]}]}`, 400},
		"n":              {http.MethodPost, Path, `{"model":"test-model",` + message + `,"n":2}`, 400},
		"json format":    {http.MethodPost, Path, `{"model":"test-model",` + message + `,"response_format":{"type":"json_object"}}`, 400},
		"usage no steam": {http.MethodPost, Path, `{"model":"test-model",` + message + `,"stream_options":{"include_usage":true}}`, 400},
		"seed":           {http.MethodPost, Path, `{"model":"test-model",` + message + `,"seed":-1}`, 400},
		"two limits":     {http.MethodPost, Path, `{"model":"test-model",` + message + `,"max_tokens":8,"max_completion_tokens":9}`, 400},
		"stop type":      {http.MethodPost, Path, `{"model":"test-model",` + message + `,"stop":7}`, 400},
		"temperature":    {http.MethodPost, Path, `{"model":"test-model",` + message + `,"temperature":2.5}`, 400},
		"field type":     {http.MethodPost, Path, `{"model":"test-model",` + message + `,"top_p":"high"}`, 400},
		"too large":      {http.MethodPost, Path, `{"model":"test-model",` + message + `,"x":"` + strings.Repeat("x", maxBodyBytes) + `"}`, 413},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			base := strings.TrimSuffix(url, Path)
			req, err := http.NewRequestWithContext(ctx, tc.method, base+tc.path, strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			r, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Body.Close()
			var body struct {
				Error struct{ Type, Code, Message string }
			}
			decodeBody(t, r, &body)
			if r.StatusCode != tc.status || body.Error.Message == "" {
				t.Fatalf("status=%d body=%+v", r.StatusCode, body)
			}
		})
	}
	if c.calls.Load() != 0 {
		t.Fatalf("controller calls = %d", c.calls.Load())
	}
}

// A client disconnect and API shutdown each cancel the mesh request.
func TestCancellationReachesController(t *testing.T) {
	for _, shutdown := range []bool{false, true} {
		t.Run(fmt.Sprint("shutdown=", shutdown), func(t *testing.T) {
			canceled := make(chan struct{})
			url, stop := serve(t, &controller{generate: func(req *meshv1.InferenceRequest, out grpc.ServerStreamingServer[meshv1.InferenceEvent]) error {
				if err := send(out, started(req)); err != nil {
					return err
				}
				<-out.Context().Done()
				close(canceled)
				return out.Context().Err()
			}})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(conversation+`,"stream":true}`))
			if err != nil {
				t.Fatal(err)
			}
			r, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Body.Close()
			if line, err := bufio.NewReader(r.Body).ReadString('\n'); err != nil || !strings.Contains(line, `"role":"assistant"`) {
				t.Fatalf("first frame = %q, %v", line, err)
			}
			if shutdown {
				stop()
			} else {
				cancel()
			}
			select {
			case <-canceled:
			case <-time.After(10 * time.Second):
				t.Fatal("mesh request was not canceled")
			}
		})
	}
}

// API shutdown cancels requests in flight. A client that is still connected
// gets an error, never an empty success: HTTP 503 before a stream starts, and
// an error event without [DONE] after it starts.
func TestShutdownIsReportedToConnectedClient(t *testing.T) {
	const stopping = `{"error":{"type":"server_error","code":"controller_stopping","message":"The Controller is stopping. Retry when it is running again."}}`
	for _, tc := range []struct {
		name            string
		stream, started bool
	}{{"json", false, false}, {"stream before start", true, false}, {"stream after start", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			admitted := make(chan struct{})
			url, stop := serve(t, &controller{generate: func(req *meshv1.InferenceRequest, out grpc.ServerStreamingServer[meshv1.InferenceEvent]) error {
				if tc.started {
					if err := send(out, started(req)); err != nil {
						return err
					}
				}
				close(admitted)
				<-out.Context().Done()
				return out.Context().Err()
			}})
			if !tc.started {
				go func() {
					select {
					case <-admitted:
						stop()
					case <-t.Context().Done():
					}
				}()
			}
			r := post(t, url, conversation+fmt.Sprintf(`,"stream":%v}`, tc.stream))
			body := bufio.NewReader(r.Body)
			if tc.started {
				if line, err := body.ReadString('\n'); err != nil || !strings.Contains(line, `"role":"assistant"`) {
					t.Fatalf("first frame = %q, %v", line, err)
				}
				stop()
			}
			data, err := io.ReadAll(body)
			if err != nil {
				t.Fatal(err)
			}
			if tc.started {
				if r.StatusCode != http.StatusOK || !strings.HasSuffix(string(data), "data: "+stopping+"\n\n") || strings.Contains(string(data), "[DONE]") {
					t.Fatalf("status=%d rest=%q", r.StatusCode, data)
				}
				return
			}
			if r.StatusCode != http.StatusServiceUnavailable || r.Header.Get("Content-Type") != "application/json" || string(data) != stopping+"\n" {
				t.Fatalf("status=%d type=%q body=%q", r.StatusCode, r.Header.Get("Content-Type"), data)
			}
		})
	}
}

// A client disconnect while the API runs leaves nothing to report.
func TestClientDisconnectIsNotReported(t *testing.T) {
	h := &handler{base: context.Background()}
	ctx, disconnect := context.WithCancel(context.Background())
	disconnect()
	if got := h.classify(ctx, status.Error(codes.Canceled, "context canceled"), false); got != nil {
		t.Fatalf("classify = %+v, want nil", got)
	}
}

// Requests from the OpenAI SDK and common frameworks carry more than model and
// messages. Supported controls reach the mesh; compatibility fields are accepted.
func TestCommonOpenAIRequestShape(t *testing.T) {
	requests := make(chan *meshv1.InferenceRequest, 1)
	url, _ := serve(t, &controller{generate: func(req *meshv1.InferenceRequest, out grpc.ServerStreamingServer[meshv1.InferenceEvent]) error {
		requests <- req
		return answer(req, out)
	}})
	r := post(t, url, `{"model":"test-model","messages":[{"role":"developer","content":"Be brief."},{"role":"user","name":"ada","content":[{"type":"text","text":"Hello"},{"type":"text","text":"there"}]}],`+
		`"temperature":0.2,"top_p":0.9,"stop":"END","seed":42,"user":"app-user","n":1,"max_tokens":16,"response_format":{"type":"text"}}`)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", r.StatusCode)
	}
	got := <-requests
	if got.GetTemperature() != 0.2 || got.GetTopP() != 0.9 || got.GetSeed() != 42 || len(got.Stop) != 1 || got.Stop[0] != "END" || got.MaxOutputTokens != 16 {
		t.Fatalf("sampling = %v", got)
	}
	if len(got.Messages) != 2 || got.Messages[0].Role != meshv1.ChatRole_CHAT_ROLE_SYSTEM || got.Messages[1].Content != "Hello\nthere" {
		t.Fatalf("messages = %v", got.Messages)
	}
	r = post(t, url, `{"model":"test-model","messages":[{"role":"user","content":"Hi"}],"stop":["a","b"],"temperature":null,"seed":null}`)
	if got := <-requests; r.StatusCode != http.StatusOK || len(got.Stop) != 2 || got.Temperature != nil || got.Seed != nil {
		t.Fatalf("status=%d request=%v", r.StatusCode, got)
	}
}

func TestTextClientDefaults(t *testing.T) {
	c := &controller{generate: answer}
	url, _ := serve(t, c)
	// Clients can return a serialized assistant message with unused optional fields.
	r := post(t, url, `{"model":"test-model","messages":[
		{"role":"user","content":"Hi"},
		{"role":"assistant","content":"Hello","refusal":null,"annotations":null,"audio":null,"function_call":null,"tool_calls":null},
		{"role":"user","content":"Again"}],
		"frequency_penalty":0.0,"presence_penalty":0,"store":false,"logprobs":false,
		"tools":[],"tool_choice":"none","parallel_tool_calls":false}`)
	r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatalf("text conversation returned %d", r.StatusCode)
	}
	for field, value := range map[string]string{
		"tools": `[{"type":"function"}]`, "tool_choice": `"auto"`, "parallel_tool_calls": "true",
		"logprobs": "true", "store": "true", "presence_penalty": "-0.5", "frequency_penalty": "0.3",
	} {
		r := post(t, url, conversation+fmt.Sprintf(`,%q:%s}`, field, value))
		var body struct {
			Error struct{ Code, Message string }
		}
		decodeBody(t, r, &body)
		if r.StatusCode != 400 || body.Error.Code != "unsupported_parameter" || !strings.Contains(body.Error.Message, field) {
			t.Errorf("field %s: status=%d error=%+v", field, r.StatusCode, body.Error)
		}
	}
	if c.calls.Load() != 1 {
		t.Fatal("unsupported option reached the Controller")
	}
}

func TestStreamIncludeUsage(t *testing.T) {
	url, _ := serve(t, &controller{generate: answer})
	r := post(t, url, conversation+`,"stream":true,"stream_options":{"include_usage":true}}`)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	frames := strings.SplitAfter(string(data), "\n\n")
	if r.StatusCode != http.StatusOK || len(frames) != 7 || frames[5] != "data: [DONE]\n\n" {
		t.Fatalf("status=%d frames=%q", r.StatusCode, frames)
	}
	var usageChunk struct {
		Object  string
		Choices []any
		Usage   struct {
			PromptTokens     int64 `json:"prompt_tokens"`
			CompletionTokens int64 `json:"completion_tokens"`
			TotalTokens      int64 `json:"total_tokens"`
		}
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(frames[4], "data: ")), &usageChunk); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(frames[4], `"choices":[]`) || usageChunk.Object != "chat.completion.chunk" || usageChunk.Usage.TotalTokens != 11 || usageChunk.Usage.PromptTokens != 10 {
		t.Fatalf("usage frame = %q", frames[4])
	}
}

// Many tools list models to check a base URL before the first request.
func TestModels(t *testing.T) {
	c := &controller{generate: answer}
	url, _ := serve(t, c)
	base := strings.TrimSuffix(url, Path)
	get := func(path string) (*http.Response, string) {
		r, err := http.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		if r.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("cacheable model response for %s", path)
		}
		return r, string(data)
	}
	r, body := get(ModelsPath)
	var list struct {
		Object string
		Data   []struct {
			ID, Object string
			Created    int64
			OwnedBy    string `json:"owned_by"`
			Context    int    `json:"context_length"`
			InputBytes int    `json:"max_input_bytes"`
			Output     int    `json:"max_output_tokens"`
		}
	}
	if err := json.Unmarshal([]byte(body), &list); err != nil || r.StatusCode != 200 || list.Object != "list" || len(list.Data) != 1 || list.Data[0].ID != model || list.Data[0].Object != "model" || list.Data[0].Created == 0 {
		t.Fatalf("status=%d body=%s", r.StatusCode, body)
	}
	if m := list.Data[0]; m.Context != 32768 || m.InputBytes != 128*1024 || m.Output != 512 {
		t.Fatalf("model limits = %+v", m)
	}
	r, body = get(ModelsPath + "/" + model)
	var item struct {
		ID       string
		Capacity struct {
			Ready, Busy int
			Context     int `json:"ready_context_length"`
		}
	}
	if json.Unmarshal([]byte(body), &item) != nil || r.StatusCode != 200 || item.ID != model || item.Capacity.Ready != 1 || item.Capacity.Busy != 2 || item.Capacity.Context != 8192 {
		t.Fatalf("model: status=%d body=%s", r.StatusCode, body)
	}
	if r, body := get(ModelsPath + "/other"); r.StatusCode != 404 || !strings.Contains(body, "model_not_found") {
		t.Fatalf("other: status=%d body=%s", r.StatusCode, body)
	}
	if r := post(t, base+ModelsPath, "{}"); r.StatusCode != 405 || r.Header.Get("Allow") != http.MethodGet {
		t.Fatalf("POST models: status=%d", r.StatusCode)
	}
	if c.calls.Load() != 0 {
		t.Fatal("listing models reached the Controller")
	}
}
