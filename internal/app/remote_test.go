package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbhinavSingh95/mica-mesh/internal/client"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/connect"
	"github.com/AbhinavSingh95/mica-mesh/internal/remote"
	mesh "github.com/AbhinavSingh95/mica-mesh/internal/runtime"
	"github.com/AbhinavSingh95/mica-mesh/internal/testutil/fakeruntime"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
)

// Isolate the test root pool. Both shipping TLS clients must verify certificates
// in the same way as they would on the owner's machine.
func withRemoteMesh(t *testing.T, test func(*remoteMesh)) {
	t.Helper()
	if os.Getenv("MICA_TEST_PRIVATE_ROOT") != "1" {
		ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
		cmd.Env = append(os.Environ(), "MICA_TEST_PRIVATE_ROOT=1", "GODEBUG=x509usefallbackroots=1")
		if data, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, data)
		}
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
	defer cancel()
	dir := filepath.Join(t.TempDir(), "controller")
	key, err := remote.IssueOwnerKey(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	fixture := httptest.NewTLSServer(nil)
	pair := fixture.TLS.Certificates[0]
	roots := x509.NewCertPool()
	roots.AddCert(fixture.Certificate())
	x509.SetFallbackRoots(roots)
	fixture.Close()
	der, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	for name, block := range map[string]*pem.Block{"server.crt": {Type: "CERTIFICATE", Bytes: pair.Certificate[0]}, "server.key": {Type: "PRIVATE KEY", Bytes: der}} {
		if err := os.WriteFile(filepath.Join(dir, name), pem.EncodeToMemory(block), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := localConfig()
	m := &remoteMesh{t: t, ctx: ctx, dir: dir, key: key, cfg: cfg}
	m.startController("127.0.0.1:0")
	test(m)
}

type remoteMesh struct {
	t          *testing.T
	ctx        context.Context
	dir, key   string
	cfg        config.Config
	controller *Process
}

func (m *remoteMesh) startController(sessionAddress string) {
	t := m.t
	t.Helper()
	cl := localListener(t, "127.0.0.1:0")
	hl := localListener(t, "127.0.0.1:0")
	controller, err := startWithDiscovery(m.ctx, m.cfg, config.RoleController, nil, cl, nil, hl, Options{Network: Remote, RemoteDir: m.dir, SessionListen: sessionAddress}, testDiscovery())
	if err != nil {
		t.Fatal(err)
	}
	m.controller = controller
	t.Cleanup(func() {
		if err := controller.Close(); err != nil {
			t.Error(err)
		}
	})
}

func (m *remoteMesh) enrol() (string, string) {
	t, ctx := m.t, m.ctx
	t.Helper()
	mac := filepath.Join(t.TempDir(), "agent")
	token, id, err := remote.Invite(m.dir)
	if err != nil {
		t.Fatal(err)
	}
	invite := strings.TrimSuffix(m.controller.APIBaseURL(), "/v1") + "#" + token
	if err := remote.Enrol(ctx, invite, mac); err != nil {
		t.Fatal(err)
	}
	if err := remote.Enrol(ctx, invite, mac); err == nil || !strings.Contains(err.Error(), "already used") || strings.Contains(err.Error(), token) {
		t.Fatal("spent invitation needs a safe recovery message")
	}
	info, _, err := remote.AgentIdentity(mac)
	if err != nil || info.APIBaseURL != m.controller.APIBaseURL() || info.EnrolmentID != id || info.ExpiresAt.IsZero() {
		t.Fatalf("wrong saved Controller details: %+v (%v)", info, err)
	}
	return mac, id
}

func (m *remoteMesh) post(ctx context.Context, model string, stream bool) (*http.Response, error) {
	return m.postText(ctx, model, stream, "test")
}

func (m *remoteMesh) postText(ctx context.Context, model string, stream bool, text string) (*http.Response, error) {
	body := fmt.Sprintf(`{"model":%q,"stream":%t,"messages":[{"role":"user","content":%q}]}`, model, stream, text)
	req, err := http.NewRequestWithContext(ctx, "POST", m.controller.APIBaseURL()+"/chat/completions", strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+m.key)
	req.Header.Set("Content-Type", "application/json")
	return http.DefaultClient.Do(req)
}

func (m *remoteMesh) startAgent(dir string, model mesh.Model, rt *fakeruntime.Runtime) *Process {
	cfg := m.cfg
	cfg.Model, cfg.ModelDescriptor = model.ID, model
	proc, err := startWithDiscovery(m.ctx, cfg, config.RoleWorker, rt, nil, nil, nil, Options{Network: Remote, RemoteDir: dir}, testDiscovery())
	if err != nil {
		m.t.Fatal(err)
	}
	m.t.Cleanup(func() {
		if err := proc.Close(); err != nil {
			m.t.Error(err)
		}
	})
	return proc
}

func (m *remoteMesh) waitState(match func([]*meshv1.WorkerInfo) bool) {
	t, ctx := m.t, m.ctx
	t.Helper()
	control, err := client.New(m.controller.ControllerAddress())
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	for {
		rows, err := control.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if match(rows.Workers) {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (m *remoteMesh) waitReady(agent *Process, previousEndpoint string) string {
	m.t.Helper()
	var endpoint string
	m.waitState(func(rows []*meshv1.WorkerInfo) bool {
		for _, row := range rows {
			if row.WorkerId == agent.workerID && row.Endpoint != previousEndpoint && row.State == meshv1.WorkerState_WORKER_STATE_READY {
				endpoint = row.Endpoint
				return true
			}
		}
		return false
	})
	return endpoint
}

func (m *remoteMesh) waitOffline(agent *Process) {
	m.t.Helper()
	m.waitState(func(rows []*meshv1.WorkerInfo) bool {
		for _, row := range rows {
			if row.WorkerId == agent.workerID {
				return row.State == meshv1.WorkerState_WORKER_STATE_UNAVAILABLE
			}
		}
		return true
	})
}

func TestRemoteSession(t *testing.T) {
	withRemoteMesh(t, func(m *remoteMesh) {
		ctx := m.ctx
		post := func(ctx context.Context, stream bool) (*http.Response, error) {
			return m.post(ctx, m.cfg.Model, stream)
		}
		mac, id := m.enrol()
		runtime := fakeruntime.New()
		runtime.Events = []mesh.Event{{Kind: mesh.EventStarted}}
		for range 25 {
			runtime.Events = append(runtime.Events, mesh.Event{Kind: mesh.EventTextDelta, Text: "red "})
		}
		runtime.Events = append(runtime.Events, mesh.Event{Kind: mesh.EventCompleted, FinishReason: "stop"})
		gate := make(chan struct{})
		runtime.CleanupGate = gate
		links := interceptAgentLink(t, mac)
		agent := m.startAgent(mac, m.cfg.ModelDescriptor, runtime)
		waitForReadyAgent(t, m.controller)
		streamCtx, stop := context.WithCancel(ctx)
		resp, err := post(streamCtx, true)
		if err != nil {
			stop()
			t.Fatal(err)
		}
		if resp.StatusCode != 200 {
			stop()
			resp.Body.Close()
			t.Fatalf("stream status %d", resp.StatusCode)
		}
		stop()
		resp.Body.Close()
		select {
		case <-runtime.Cleaning:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		resp, err = post(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 429 {
			t.Errorf("while cleanup held, status %d", resp.StatusCode)
		}
		checkAPIModels(t, m.controller.APIBaseURL(), m.key, m.cfg.Model)
		close(gate)
		waitForReadyAgent(t, m.controller)
		resp, err = post(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || bytes.Count(data, []byte("red ")) != 25 || !bytes.Contains(data, []byte("[DONE]")) {
			t.Fatalf("incomplete SSE: %s (%v)", data, err)
		}
		// The first session already finished these requests. Start a fresh
		// generation and interrupt its network path with a second Agent ready.
		originalLink := <-links
		hold := make(chan struct{})
		runtime.FirstEventGate = hold
		waitForReadyAgent(t, m.controller)
		state, _ := agent.AgentStatus()
		if r := state.Requests; r.Finished != 2 || r.Succeeded != 1 || r.LastID == "" || r.LastID != resp.Header.Get("X-Request-Id") || r.LastEnd.IsZero() {
			t.Fatalf("local summary after cancellation, busy rejection and streamed response: %+v", r)
		}
		otherMac, _ := m.enrol()
		otherRuntime := fakeruntime.New()
		otherLinks := interceptAgentLink(t, otherMac)
		otherRuntime.Events = []mesh.Event{{Kind: mesh.EventStarted}, {Kind: mesh.EventTextDelta, Text: "blue "}, {Kind: mesh.EventCompleted, FinishReason: "stop"}}
		other := m.startAgent(otherMac, m.cfg.ModelDescriptor, otherRuntime)
		waitAgent(t, other, func(a AgentStatus) bool { return a.Membership.Registered })
		// Registration order is stable. The first Agent was the sole Agent on
		// the previous turn of the round-robin scheduler.
		select {
		case <-runtime.Admitted:
		default:
		}
		failed := make(chan error, 1)
		go func() {
			r, err := post(ctx, false)
			if err == nil {
				body, readErr := io.ReadAll(r.Body)
				r.Body.Close()
				if readErr != nil || r.StatusCode != 503 || !bytes.Contains(body, []byte(`"mesh_unavailable"`)) ||
					!bytes.Contains(body, []byte("new request")) {
					err = fmt.Errorf("link loss with another Agent ready: %d %s (%v)", r.StatusCode, body, readErr)
				}
			}
			failed <- err
		}()
		select {
		case <-runtime.Admitted:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		m.waitReady(other, "")
		checkAPIModels(t, m.controller.APIBaseURL(), m.key, m.cfg.Model)
		originalLink.Close()
		if err := <-failed; err != nil {
			t.Fatal(err)
		}
		close(hold)
		var reconnected net.Conn
		select {
		case reconnected = <-links:
		case <-ctx.Done():
			t.Fatal("Agent did not reconnect")
		}
		m.waitReady(agent, "")
		if len(otherRuntime.Received()) != 0 {
			t.Fatal("ambiguous dispatch was replayed on second Agent")
		}
		// Hold completion until the client has read text. Cut the actual serving
		// link with both Agents ready and check the SSE terminal contract.
		generationDone := make(chan struct{})
		otherRuntime.CleanupGate = generationDone
		runtime.CleanupGate = generationDone
		resp, err = post(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		reader := bufio.NewReader(resp.Body)
		var serving *Process
		var remaining *fakeruntime.Runtime
		for serving == nil {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatalf("read first text: %v", err)
			}
			switch {
			case strings.Contains(line, "red "):
				serving, remaining = agent, otherRuntime
				reconnected.Close()
			case strings.Contains(line, "blue "):
				serving, remaining = other, runtime
				(<-otherLinks).Close()
			}
		}
		tail, err := io.ReadAll(reader)
		resp.Body.Close()
		if err != nil || bytes.Count(tail, []byte(`"error"`)) != 1 || bytes.Contains(tail, []byte("[DONE]")) ||
			!bytes.Contains(tail, []byte(`"mesh_unavailable"`)) || !bytes.Contains(tail, []byte("incomplete")) ||
			!bytes.Contains(tail, []byte("new request")) {
			close(generationDone)
			t.Fatalf("interrupted SSE terminal: %s, %v", tail, err)
		}
		// Keep the disconnected Agent in cleanup until the other Agent starts
		// a new stream. It must receive only the new request.
		before := len(remaining.Received())
		fresh, err := post(ctx, true)
		close(generationDone)
		if err != nil {
			t.Fatal(err)
		}
		freshData, err := io.ReadAll(fresh.Body)
		fresh.Body.Close()
		if err != nil || fresh.StatusCode != 200 || bytes.Count(freshData, []byte("[DONE]")) != 1 {
			t.Fatalf("fresh stream: %d %s (%v)", fresh.StatusCode, freshData, err)
		}
		got := remaining.Received()
		freshID := fresh.Header.Get("X-Request-Id")
		if len(got) != before+1 || got[before].ID != freshID || freshID == resp.Header.Get("X-Request-Id") {
			t.Fatalf("expected only fresh request %s on remaining Agent, got %d new requests", freshID, len(got)-before)
		}
		m.waitReady(serving, "")
		if len(runtime.Received())+len(otherRuntime.Received()) != 5 {
			t.Fatal("partial stream replayed")
		}
		if err := other.Close(); err != nil {
			t.Fatal(err)
		}
		m.waitOffline(other)
		resp, err = post(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("fresh request after reconnect: %d", resp.StatusCode)
		}
		if err := remote.Revoke(m.dir, id); err != nil {
			t.Fatal(err)
		}
		waitAgent(t, agent, func(a AgentStatus) bool { return !a.Membership.Registered })
		m.waitOffline(agent)
		checkAPIModels(t, m.controller.APIBaseURL(), m.key)
		if len(runtime.Received())+len(otherRuntime.Received()) != 6 || runtime.Counters().Peak != 1 || otherRuntime.Counters().Peak != 1 {
			t.Fatalf("received %d, counters %+v", len(runtime.Received()), runtime.Counters())
		}
	})
}

// A network change can leave the local socket open with no replies.
func TestRemoteReconnectAfterSilentLinkLoss(t *testing.T) {
	withRemoteMesh(t, func(m *remoteMesh) {
		mac, _ := m.enrol()
		links := interceptAgentLink(t, mac)
		rt := fakeruntime.New()
		agent := m.startAgent(mac, m.cfg.ModelDescriptor, rt)
		original := m.waitReady(agent, "")
		select {
		case link := <-links:
			link.dropReplies.Store(true)
		case <-m.ctx.Done():
			t.Fatal(m.ctx.Err())
		}

		select {
		case <-links:
		case <-time.After(16 * time.Second):
			t.Fatal("Agent did not open a new connection after session expiry")
		}
		m.waitReady(agent, original)
		checkAPIModels(t, m.controller.APIBaseURL(), m.key, m.cfg.Model)
		resp, err := m.post(m.ctx, m.cfg.Model, false)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 || rt.Counters().Starts != 1 {
			t.Fatalf("status %d after reconnect, counters %+v", resp.StatusCode, rt.Counters())
		}
	})
}

type agentLink struct {
	net.Conn
	dropReplies atomic.Bool
}

func (l *agentLink) Write(p []byte) (int, error) {
	if l.dropReplies.Load() {
		return len(p), nil
	}
	return l.Conn.Write(p)
}

// The proxy forwards TLS bytes without terminating TLS.
func interceptAgentLink(t *testing.T, dir string) <-chan *agentLink {
	t.Helper()
	path := filepath.Join(dir, remote.AgentFile)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var credential map[string]json.RawMessage
	if err := json.Unmarshal(data, &credential); err != nil {
		t.Fatal(err)
	}
	var target string
	if err := json.Unmarshal(credential["Address"], &target); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	credential["Address"], err = json.Marshal(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	data, err = json.Marshal(credential)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	links := make(chan *agentLink, 4)
	ctx, cancel := context.WithCancel(t.Context())
	var tasks sync.WaitGroup
	tasks.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			down := &agentLink{Conn: conn}
			up, err := net.DialTimeout("tcp", target, time.Second)
			if err != nil {
				down.Close()
				return
			}
			tasks.Go(func() {
				defer up.Close()
				defer down.Close()
				stop := context.AfterFunc(ctx, func() { up.Close(); down.Close() })
				defer stop()
				select {
				case links <- down:
				case <-ctx.Done():
					return
				}
				done := make(chan struct{})
				go func() { io.Copy(up, down); up.Close(); close(done) }()
				io.Copy(down, up)
				down.Close()
				<-done
			})
		}
	})
	t.Cleanup(func() { cancel(); listener.Close(); tasks.Wait() })
	return links
}

func TestRemoteModelChangeRequiresVerifiedRuntime(t *testing.T) {
	withRemoteMesh(t, func(m *remoteMesh) {
		mac, _ := m.enrol()
		models := config.ReleaseModels()
		original, next := models[1].Model, models[0].Model
		checkModel := func(id string, want int) {
			t.Helper()
			req, err := http.NewRequestWithContext(m.ctx, http.MethodGet, m.controller.APIBaseURL()+"/models/"+id, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+m.key)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != want {
				t.Errorf("model %s returned HTTP %d, want %d", id, resp.StatusCode, want)
			}
		}
		checkAPIModels(t, m.controller.APIBaseURL(), m.key)
		checkModel(m.cfg.Model, 404)
		first := m.startAgent(mac, original, fakeruntime.New())
		waitForReadyAgent(t, m.controller)
		checkModel(original.ID, 200)
		if err := first.Close(); err != nil {
			t.Fatal(err)
		}
		m.waitOffline(first)
		checkAPIModels(t, m.controller.APIBaseURL(), m.key)

		unknown := next
		unknown.ID = "future-model"
		rejected := m.startAgent(mac, unknown, fakeruntime.New())
		waitAgent(t, rejected, func(s AgentStatus) bool {
			return strings.Contains(s.Membership.Problem, "does not support this model")
		})
		checkModel(original.ID, 404)
		checkModel(unknown.ID, 404)
		if err := rejected.Close(); err != nil {
			t.Fatal(err)
		}

		rt := fakeruntime.New()
		rt.StartError = mesh.ErrInvalidInput
		failed := m.startAgent(mac, next, rt)
		waitAgent(t, failed, func(s AgentStatus) bool {
			return s.Membership.Registered && s.Report.GetRuntimeState() == meshv1.RuntimeState_RUNTIME_STATE_UNHEALTHY
		})
		checkModel(original.ID, 404)
		checkModel(next.ID, 404)
		if err := failed.Close(); err != nil {
			t.Fatal(err)
		}

		replacement := m.startAgent(mac, next, fakeruntime.New())
		m.waitReady(replacement, "")
		checkModel(next.ID, 200)
		checkModel(original.ID, 404)
	})
}

func TestRemoteLargeContext(t *testing.T) {
	withRemoteMesh(t, func(m *remoteMesh) {
		mac, _ := m.enrol()
		rt := fakeruntime.New()
		rt.Events = []mesh.Event{{Kind: mesh.EventStarted}, {Kind: mesh.EventTextDelta, Text: "ready"}, {Kind: mesh.EventCompleted, FinishReason: "stop"}}
		coder := config.ReleaseModels()[2]
		m.cfg.ContextTokens = 32768
		agent := m.startAgent(mac, coder.Model, rt)
		m.waitState(func(rows []*meshv1.WorkerInfo) bool {
			return len(rows) == 1 && rows[0].State == meshv1.WorkerState_WORKER_STATE_READY
		})
		if s, ok := agent.AgentStatus(); !ok || s.ContextTokens != 32768 {
			t.Fatalf("Agent context = %d", s.ContextTokens)
		}
		text := strings.Repeat("é", mesh.MaxInputBytes/2)
		for _, extra := range []string{"x", ""} {
			resp, err := m.postText(m.ctx, coder.ID, false, text+extra)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			want := http.StatusOK
			if extra != "" {
				want = http.StatusBadRequest
			}
			if resp.StatusCode != want {
				t.Fatalf("%d bytes: HTTP %d, want %d", len(text+extra), resp.StatusCode, want)
			}
		}
		if got := rt.Received(); len(got) != 1 || len(got[0].Messages) != 1 || got[0].Messages[0].Content != text {
			t.Fatal("remote dispatch lost, truncated or duplicated message content")
		}
		c, err := connect.New(m.controller.APIBaseURL(), m.key)
		if err != nil {
			t.Fatal(err)
		}
		m.waitReady(agent, "")
		models, link, err := c.Models(m.ctx)
		if link != connect.MutualTLS {
			t.Fatalf("remote Agent link = %q, %v", link, err)
		}
		if err != nil || len(models) != 1 || models[0].ID != coder.ID || models[0].Context != 32768 || models[0].InputBytes != mesh.MaxInputBytes {
			t.Fatalf("remote app settings: %+v, %v", models, err)
		}
		if got := models[0].Capacity; got == nil || *got != (connect.Capacity{Ready: 1, ReadyContext: 32768}) {
			t.Fatalf("remote capacity = %+v", got)
		}
		if result, err := c.Test(m.ctx, coder.ID); err != nil || result.RequestID == "" || len(rt.Received()) != 2 {
			t.Fatalf("remote stream check: %+v, %v", result, err)
		}
	})
}

func TestRemoteModelRoutingAndRestart(t *testing.T) {
	withRemoteMesh(t, func(m *remoteMesh) {
		// Overlap two requests with different context budgets.
		release := config.ReleaseModels()
		models := [2]config.ReleaseModel{release[0], release[2]}
		var macs [2]string
		var agents [2]*Process
		var runtimes [2]*fakeruntime.Runtime
		var gates [2]chan struct{}
		for i, model := range models {
			macs[i], _ = m.enrol()
			gates[i] = make(chan struct{})
			runtimes[i] = fakeruntime.New()
			runtimes[i].ReleaseGate = gates[i]
			agents[i] = m.startAgent(macs[i], model.Model, runtimes[i])
		}
		m.waitState(func(rows []*meshv1.WorkerInfo) bool {
			return len(rows) == 2 && rows[0].State == meshv1.WorkerState_WORKER_STATE_READY && rows[1].State == meshv1.WorkerState_WORKER_STATE_READY
		})
		post := func(ctx context.Context, id string, stream bool, want int) *http.Response {
			t.Helper()
			resp, err := m.post(ctx, id, stream)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != want {
				resp.Body.Close()
				t.Fatalf("%s: status %d, want %d", id, resp.StatusCode, want)
			}
			return resp
		}
		firstCtx, cancel := context.WithCancel(m.ctx)
		defer cancel()
		first := post(firstCtx, models[0].ID, true, 200)
		second := post(m.ctx, models[1].ID, true, 200)
		c, err := connect.New(m.controller.APIBaseURL(), m.key)
		if err != nil {
			t.Fatal(err)
		}
		list, _, err := c.Models(m.ctx)
		if err != nil || len(list) != 2 {
			t.Fatalf("busy model list = %+v, %v", list, err)
		}
		for i, item := range list {
			if item.ID != models[i].ID || item.Capacity == nil || *item.Capacity != (connect.Capacity{Busy: 1}) {
				t.Fatalf("busy model = %+v, capacity = %+v", item, item.Capacity)
			}
		}
		post(m.ctx, models[0].ID, false, 429).Body.Close()
		post(m.ctx, "unassigned", false, 404).Body.Close()
		if counts := m.controller.ControllerRequests(); counts.Active != 2 || counts.Peak != 2 || counts.Failed != 0 {
			t.Fatalf("admitted streams after busy and unknown-model rejections: %+v", counts)
		}
		cancel()
		first.Body.Close()
		close(gates[0])
		close(gates[1])
		answer, err := io.ReadAll(second.Body)
		second.Body.Close()
		if err != nil || !bytes.Contains(answer, []byte("[DONE]")) {
			t.Fatalf("second stream: %v, %s", err, answer)
		}
		for i, rt := range runtimes {
			received := rt.Received()
			if len(received) != 1 || received[0].ModelID != models[i].ID {
				t.Fatalf("model %s routed incorrectly", models[i].ID)
			}
		}
		// Keep one Agent offline while the other reconnects to the restarted Controller.
		info, _, err := remote.AgentIdentity(macs[0])
		if err != nil {
			t.Fatal(err)
		}
		if err := agents[0].Close(); err != nil {
			t.Fatal(err)
		}
		if err := m.controller.Close(); err != nil {
			t.Fatal(err)
		}
		m.startController(info.Address)
		waitForReadyAgent(t, m.controller)
		checkAPIModels(t, m.controller.APIBaseURL(), m.key, models[1].ID)
		post(m.ctx, models[0].ID, false, 503).Body.Close()
		if counts := m.controller.ControllerRequests(); counts.Peak != 0 || counts.Failed != 0 {
			t.Fatalf("restart retained session counts or counted a rejection: %+v", counts)
		}
		data, err := remote.UsageReport(m.dir)
		if err != nil {
			t.Fatal(err)
		}
		var counts struct {
			Requests map[string]int `json:"requests_by_model"`
			Peak     int            `json:"peak_concurrent"`
		}
		if err := json.Unmarshal(data, &counts); err != nil || len(counts.Requests) != 2 || counts.Requests[models[0].ID] != 1 || counts.Requests[models[1].ID] != 1 || counts.Peak != 2 {
			t.Fatalf("counts after restart: %s, %v", data, err)
		}
		post(m.ctx, models[1].ID, false, 200).Body.Close()
		if len(runtimes[1].Received()) != 2 {
			t.Fatal("offline model dispatched to another Agent")
		}
	})
}

func TestRemoteTrustBoundaries(t *testing.T) {
	withRemoteMesh(t, func(m *remoteMesh) {
		var requests atomic.Int32
		destination := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
		defer destination.Close()
		redirect := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, destination.URL, http.StatusTemporaryRedirect)
		}))
		defer redirect.Close()
		dir := filepath.Join(t.TempDir(), "agent")
		if err := remote.Enrol(m.ctx, redirect.URL+"#test-token", dir); err == nil {
			t.Fatal("followed an enrolment redirect")
		}
		wrongHost := strings.Replace(destination.URL, "127.0.0.1", "localhost", 1)
		if err := remote.Enrol(m.ctx, wrongHost+"#test-token", dir); err == nil {
			t.Fatal("incorrect certificate hostname accepted")
		}
		if got := requests.Load(); got != 0 {
			t.Fatalf("sent %d HTTP requests to the wrong destination", got)
		}

		valid, _ := m.enrol()
		info, _, err := remote.AgentIdentity(valid)
		if err != nil {
			t.Fatal(err)
		}
		for _, wrongCert := range []bool{false, true} {
			config := &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{"h2"}}
			if wrongCert {
				config.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
					return &destination.TLS.Certificates[0], nil
				}
			}
			dialer := tls.Dialer{Config: config}
			conn, err := dialer.DialContext(m.ctx, "tcp", info.Address)
			if err != nil {
				continue
			}
			// TLS 1.3 can deliver the server's client-auth alert after Dial returns.
			if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
			_, err = io.WriteString(conn, "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n")
			if err == nil {
				var one [1]byte
				_, err = conn.Read(one[:])
			}
			conn.Close()
			if err == nil {
				t.Fatal("unauthenticated peer received an HTTP/2 response")
			}
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				t.Fatal("expected TLS rejection, got a timeout")
			}
		}
	})
}

func TestPrivateLANPairing(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	dir := filepath.Join(t.TempDir(), "controller")
	cfg := localConfig()
	p, err := startWithDiscovery(ctx, cfg, config.RoleController, nil, localListener(t, cfg.ControllerListen), nil, localListener(t, cfg.HTTPListen), Options{
		Network: PrivateLAN, RemoteDir: dir, PairListen: "127.0.0.1:0", SessionListen: "127.0.0.1:0",
	}, discoveryEffects{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Error(err)
		}
	})
	address := p.AdvertisedControllerAddress()
	authority := p.Pairing()
	path, err := authority.InviteLAN(address)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte("PRIVATE KEY")) {
		t.Fatal("missing or unsafe invitation")
	}
	other, err := remote.OpenAuthority(filepath.Join(t.TempDir(), "other"))
	if err != nil {
		t.Fatal(err)
	}
	wrong, err := other.InviteLAN(address)
	if err != nil {
		t.Fatal(err)
	}
	mac := filepath.Join(t.TempDir(), "agent")
	if err := remote.EnrolFile(ctx, wrong, mac); err == nil || !strings.Contains(err.Error(), "verify the private Controller") {
		t.Fatalf("wrong issuer: %v", err)
	}
	if err := remote.EnrolFile(ctx, path, mac); err != nil {
		t.Fatal(err)
	}
	if err := remote.EnrolFile(ctx, path, mac); err == nil || !strings.Contains(err.Error(), "already used") {
		t.Fatal("reused invitation")
	}
	info, identity, err := remote.AgentIdentity(mac)
	if err != nil || !info.PrivateLAN || info.APIBaseURL != "" || identity.RootCAs == nil {
		t.Fatalf("saved identity: %+v (%v)", info, err)
	}
	access, err := authority.Access()
	if err != nil || len(access) != 1 || access[0].ID != info.EnrolmentID || access[0].Invitation != "" {
		t.Fatal("pairing did not show up in access list")
	}
	identity.Certificates = nil
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp", info.Address, identity)
	if err == nil {
		defer conn.Close()
		if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Read(make([]byte, 1)); err == nil || !strings.Contains(err.Error(), "certificate required") {
			t.Fatalf("session without certificate: %v", err)
		}
	}
	transport := &http.Transport{TLSClientConfig: identity}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	res, err := client.Get("https://" + address + "/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound || res.TLS.Version != tls.VersionTLS13 {
		t.Fatal("LAN exposed the application API or used weak TLS")
	}
	appClient, err := connect.New(p.APIBaseURL(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, link, err := appClient.Models(ctx); err != nil || link != connect.MutualTLS {
		t.Fatalf("private LAN Agent link = %q, %v", link, err)
	}
	m := remoteMesh{t: t, ctx: ctx, dir: dir, cfg: cfg, controller: p}
	rt := fakeruntime.New()
	rt.Events = []mesh.Event{{Kind: mesh.EventStarted}, {Kind: mesh.EventTextDelta, Text: "paired"}, {Kind: mesh.EventCompleted, FinishReason: "stop"}}
	agent := m.startAgent(mac, cfg.ModelDescriptor, rt)
	m.waitReady(agent, "")
	resp, err := m.post(ctx, cfg.Model, false)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != 200 || !bytes.Contains(body, []byte("paired")) {
		t.Fatalf("inference: %d %s %v", resp.StatusCode, body, err)
	}
	if err := remote.Revoke(dir, info.EnrolmentID); err != nil {
		t.Fatal(err)
	}
	m.waitOffline(agent)
}

func TestPrivateLANRejectsExposedListeners(t *testing.T) {
	for _, field := range []string{"API", "control", "pairing", "sessions"} {
		cfg := localConfig()
		opt := Options{Network: PrivateLAN, RemoteDir: t.TempDir(), PairListen: "192.168.1.1:8443"}
		switch field {
		case "API":
			cfg.HTTPListen = "0.0.0.0:0"
		case "control":
			cfg.ControllerListen = "0.0.0.0:0"
		case "pairing":
			opt.PairListen = "0.0.0.0:0"
		case "sessions":
			opt.SessionListen = "0.0.0.0:0"
		}
		if p, err := Start(t.Context(), cfg, config.RoleController, opt); err == nil {
			p.Close()
			t.Errorf("allowed exposed %s", field)
		}
	}
}

func TestLiveAppKeyRevocation(t *testing.T) {
	withRemoteMesh(t, func(m *remoteMesh) {
		issue := func(name string) string {
			key, err := remote.IssueAppKey(m.dir, name)
			if err != nil {
				t.Fatal(err)
			}
			return key
		}
		check := func(key string, want int) {
			t.Helper()
			req, err := http.NewRequestWithContext(m.ctx, "GET", m.controller.APIBaseURL()+"/models", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+key)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil || resp.StatusCode != want || strings.Contains(string(body), key) {
				t.Fatalf("status %d, want %d and no credential disclosure", resp.StatusCode, want)
			}
		}
		editor, chat := issue("editor"), issue("chat")
		check(editor, 200)
		check(strings.Replace(editor, "editor", "chat", 1), 401)
		if err := remote.RevokeAppKey(m.dir, "editor"); err != nil {
			t.Fatal(err)
		}
		check(editor, 401)
		check(chat, 200)
		check(m.key, 200)
		check(issue("editor"), 200)
		check(editor, 401)
	})
}

func TestControllerCertificateRenewal(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "controller")
	authority, err := remote.OpenAuthority(dir)
	if err != nil {
		t.Fatal(err)
	}
	identity := serverIdentity{dir: dir}
	install := func() {
		pair, err := authority.LANCertificate(net.IPv4(127, 0, 0, 1))
		if err != nil {
			t.Fatal(err)
		}
		der, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
		if err != nil {
			t.Fatal(err)
		}
		for name, block := range map[string]*pem.Block{"server.crt": {Type: "CERTIFICATE", Bytes: pair.Certificate[0]}, "server.key": {Type: "PRIVATE KEY", Bytes: der}} {
			if err := os.WriteFile(filepath.Join(dir, name), pem.EncodeToMemory(block), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	install()
	now := time.Now()
	first, err := identity.current(now)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "server.key"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := identity.current(now.Add(time.Hour)); err != nil || got != first {
		t.Fatal("partial renewal replaced valid pair")
	}
	install()
	second, err := identity.current(now.Add(2 * time.Hour))
	if err != nil || first.Leaf.Equal(second.Leaf) {
		t.Fatal("new certificate not picked up")
	}
	if _, err := identity.current(second.Leaf.NotAfter); err == nil {
		t.Fatal("served expired certificate")
	}
}
