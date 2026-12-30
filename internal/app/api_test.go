package app

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AbhinavSingh95/mica-mesh/internal/client"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/connect"
	mesh "github.com/AbhinavSingh95/mica-mesh/internal/runtime"
	"github.com/AbhinavSingh95/mica-mesh/internal/testutil/fakeruntime"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
)

func postAPI(t *testing.T, url, body string) (*http.Response, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return http.DefaultClient.Do(req)
}

// startAPIMesh starts a Controller with its API and one registered Agent. It
// waits until the Controller reports the Agent ready and returns the request URL.
func startAPIMesh(t *testing.T, rt *fakeruntime.Runtime) (*Process, string) {
	t.Helper()
	controller, err := Start(context.Background(), localConfig(), config.RoleController, Options{Network: Local})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := controller.Close(); err != nil {
			t.Error(err)
		}
	})
	if !strings.HasPrefix(controller.APIBaseURL(), "http://127.0.0.1:") || strings.HasSuffix(controller.APIBaseURL(), ":0/v1") {
		t.Fatalf("API base URL = %q", controller.APIBaseURL())
	}
	agent := startLocalTest(t, config.RoleWorker, controller.ControllerAddress(), rt, localListener(t, "127.0.0.1:0"))
	waitAgent(t, agent, func(s AgentStatus) bool { return s.Membership.Registered })
	waitForReadyAgent(t, controller)
	return controller, controller.APIBaseURL() + "/chat/completions"
}

func waitForReadyAgent(t *testing.T, controller *Process) {
	t.Helper()
	waitForReadyAgents(t, controller, 1)
}

func waitForReadyAgents(t *testing.T, controller *Process, count int) {
	t.Helper()
	c, err := client.New(controller.ControllerAddress())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	deadline := time.Now().Add(8 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		status, err := c.Status(ctx)
		cancel()
		if err == nil && len(status.Workers) == count && !slices.ContainsFunc(status.Workers, func(w *meshv1.WorkerInfo) bool {
			return w.State != meshv1.WorkerState_WORKER_STATE_READY
		}) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("Agent not ready: %v %v", status, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func checkAPIModels(t *testing.T, base, key string, want ...string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/models", nil)
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var list struct{ Data []struct{ ID string } }
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil || resp.StatusCode != 200 || list.Data == nil {
		t.Fatalf("models = %+v, status %d, error %v", list, resp.StatusCode, err)
	}
	var got []string
	for _, entry := range list.Data {
		got = append(got, entry.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("models = %v, want %v", got, want)
	}
}

func TestControllerExplainsRejectedChatRequests(t *testing.T) {
	cfg := localConfig()
	controller, err := Start(t.Context(), cfg, config.RoleController, Options{Network: Local})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := controller.Close(); err != nil {
			t.Error(err)
		}
	}()

	// No Agent is running. Both HTTP and mesh validation can reject a request
	// before an Agent has a request ID to show.
	url := controller.APIBaseURL() + "/chat/completions"
	prompt := `{"model":"` + cfg.Model + `","messages":[{"role":"user","content":"private-text`
	for _, tc := range []struct {
		body, code, detail string
		status             int
	}{
		{prompt + strings.Repeat("x", mesh.BaseInputBytes) + `"}],"stream":true}`, "invalid_request", "16 KiB", 400},
		{prompt + `"}]}`, "mesh_unavailable", "Agent", 503},
		{prompt + `"}],"private-field":true}`, "unsupported_parameter", "unsupported field", 400},
	} {
		var logs strings.Builder
		previous := log.Writer()
		log.SetOutput(&logs)
		r, err := postAPI(t, url, tc.body)
		log.SetOutput(previous)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil || !strings.Contains(string(body), tc.detail) {
			t.Errorf("HTTP %d response missing %q", r.StatusCode, tc.detail)
		}
		id := r.Header.Get("X-Request-Id")
		got := logs.String()
		if r.StatusCode != tc.status || id == "" || strings.Count(got, id) != 1 ||
			!strings.Contains(got, fmt.Sprintf("http_status=%d", tc.status)) || !strings.Contains(got, tc.code) ||
			strings.Contains(got, tc.detail) || strings.Contains(got, "private-") {
			t.Errorf("HTTP %d, request %q, log %q", r.StatusCode, id, got)
		}
	}
}

func TestLoopbackAPIReportsAgentLink(t *testing.T) {
	for _, tc := range []struct {
		mode NetworkMode
		want connect.AgentLink
	}{{Local, connect.Loopback}, {LAN, connect.OpenLAN}} {
		t.Run(string(tc.want), func(t *testing.T) {
			cfg := localConfig()
			cfg.AgentModels = true
			p, err := startWithDiscovery(t.Context(), cfg, config.RoleController, nil,
				localListener(t, cfg.ControllerListen), nil, localListener(t, cfg.HTTPListen), Options{Network: tc.mode}, testDiscovery())
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			c, err := connect.New(p.APIBaseURL(), "")
			if err != nil {
				t.Fatal(err)
			}
			if models, link, err := c.Models(t.Context()); err != nil || link != tc.want || len(models) != 0 {
				t.Fatalf("empty mesh reported %q, %v, %v", link, models, err)
			}
		})
	}
}

func TestLocalControllerListsAndRoutesAgentModels(t *testing.T) {
	cfg := localConfig()
	cfg.AgentModels = true
	controller, err := Start(context.Background(), cfg, config.RoleController, Options{Network: Local})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := controller.Close(); err != nil {
			t.Error(err)
		}
	})
	base := controller.APIBaseURL()
	send := func(id string, want int) {
		t.Helper()
		resp, err := postAPI(t, base+"/chat/completions", `{"model":"`+id+`","messages":[{"role":"user","content":"Test"}]}`)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s returned %d, want %d", id, resp.StatusCode, want)
		}
	}
	checkAPIModels(t, base, "")
	models := config.ReleaseModels()
	var first *Process
	runtimes := make([]*fakeruntime.Runtime, len(models))
	var ids []string
	// Register the default last. It must not appear before its Agent does.
	for i := len(models) - 1; i >= 0; i-- {
		model := models[i]
		agent := localConfig()
		agent.ControllerAddress = controller.ControllerAddress()
		agent.Model, agent.ModelDescriptor = model.ID, model.Model
		rt := fakeruntime.New()
		runtimes[i] = rt
		rt.Events = []mesh.Event{{Kind: mesh.EventStarted}, {Kind: mesh.EventCompleted, FinishReason: "stop"}}
		listener := localListener(t, agent.WorkerListen)
		p, err := startWithDiscovery(context.Background(), agent, config.RoleWorker, rt, nil, listener, nil, Options{Network: Local}, testDiscovery())
		if err != nil {
			listener.Close()
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := p.Close(); err != nil {
				t.Error(err)
			}
		})
		if i == 0 {
			first = p
		}
		ids = append(ids, model.ID)
		waitForReadyAgents(t, controller, len(ids))
		slices.Sort(ids)
		checkAPIModels(t, base, "", ids...)
		if i != 0 {
			send(models[0].ID, http.StatusNotFound)
		}
	}
	for i, model := range models {
		send(model.ID, http.StatusOK)
		if got := runtimes[i].Received(); len(got) != 1 || got[0].ModelID != model.ID {
			t.Fatalf("Agent %d received %+v", i, got)
		}
	}
	// A clean exit must withdraw only this Agent before the next discovery.
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	remaining := slices.DeleteFunc(ids, func(id string) bool { return id == models[0].ID })
	checkAPIModels(t, base, "", remaining...)
	send(models[0].ID, http.StatusNotFound)
}

// The application API takes the Controller admission path. Supplied messages
// reach the Agent runtime unchanged, and each request stands alone.
func TestApplicationAPIUsesMeshPath(t *testing.T) {
	rt := fakeruntime.New()
	rt.Events = []mesh.Event{{Kind: mesh.EventStarted}, {Kind: mesh.EventTextDelta, Text: "Red"}, {Kind: mesh.EventCompleted, FinishReason: "stop"}}
	controller, url := startAPIMesh(t, rt)
	model := localConfig().Model
	r, err := postAPI(t, url, `{"model":"`+model+`","max_completion_tokens":8,"messages":[{"role":"system","content":"Answer in one word."},{"role":"user","content":"I chose red."},{"role":"assistant","content":"Understood."},{"role":"user","content":"Which color?"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Choices []struct{ Message struct{ Content string } }
	}
	err = json.NewDecoder(r.Body).Decode(&body)
	r.Body.Close()
	if err != nil || r.StatusCode != http.StatusOK || len(body.Choices) != 1 || body.Choices[0].Message.Content != "Red" {
		t.Fatalf("status=%d body=%+v error=%v", r.StatusCode, body, err)
	}
	// The Controller checks the Agent is idle after each dispatch.
	waitForReadyAgent(t, controller)
	if r, err = postAPI(t, url, `{"model":"`+model+`","messages":[{"role":"user","content":"Name a fruit."}]}`); err != nil || r.StatusCode != http.StatusOK {
		t.Fatalf("second request: %v %v", r, err)
	}
	r.Body.Close()
	received := rt.Received()
	want := [][]mesh.Message{
		{{Role: mesh.RoleSystem, Content: "Answer in one word."}, {Role: mesh.RoleUser, Content: "I chose red."}, {Role: mesh.RoleAssistant, Content: "Understood."}, {Role: mesh.RoleUser, Content: "Which color?"}},
		{{Role: mesh.RoleUser, Content: "Name a fruit."}},
	}
	if len(received) != 2 || !slices.Equal(received[0].Messages, want[0]) || !slices.Equal(received[1].Messages, want[1]) {
		t.Fatalf("runtime requests = %+v", received)
	}
	if received[0].MaxOutputTokens != 8 || received[1].MaxOutputTokens != 128 {
		t.Fatalf("output limits = %d, %d", received[0].MaxOutputTokens, received[1].MaxOutputTokens)
	}
}

// Controller shutdown ends an open stream without a success terminator and
// releases the Agent's runtime work.
func TestControllerShutdownEndsAPIStream(t *testing.T) {
	rt := fakeruntime.New()
	release := make(chan struct{})
	defer close(release)
	rt.ReleaseGate = release
	controller, url := startAPIMesh(t, rt)
	r, err := postAPI(t, url, `{"model":"`+localConfig().Model+`","stream":true,"messages":[{"role":"user","content":"Wait."}]}`)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	stream := bufio.NewReader(r.Body)
	if line, err := stream.ReadString('\n'); err != nil || !strings.Contains(line, `"role":"assistant"`) {
		t.Fatalf("first frame = %q, %v", line, err)
	}
	if err := controller.Close(); err != nil {
		t.Fatal(err)
	}
	if rest, _ := io.ReadAll(stream); strings.Contains(string(rest), "[DONE]") {
		t.Fatalf("stream completed after shutdown: %q", rest)
	}
	select {
	case <-rt.Released:
	case <-time.After(8 * time.Second):
		t.Fatal("runtime work was not released")
	}
}

// An occupied API port fails startup and releases the Controller listener.
func TestOccupiedAPIPortReleasesController(t *testing.T) {
	busy := localListener(t, "127.0.0.1:0")
	defer busy.Close()
	free := localListener(t, "127.0.0.1:0")
	address := free.Addr().String()
	free.Close()
	cfg := localConfig()
	cfg.ControllerListen = address
	cfg.HTTPListen = busy.Addr().String()
	if _, err := Start(context.Background(), cfg, config.RoleController, Options{Network: Local}); err == nil || !strings.Contains(err.Error(), "--http-listen") {
		t.Fatalf("occupied API port: %v", err)
	}
	again, err := net.Listen("tcp4", address)
	if err != nil {
		t.Fatalf("Controller listener not released: %v", err)
	}
	again.Close()
}
