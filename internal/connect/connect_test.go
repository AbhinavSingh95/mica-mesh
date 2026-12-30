package connect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestControllerURL(t *testing.T) {
	for _, raw := range []string{"http://127.0.0.1:8081", "http://[::1]:8081", "http://192.168.1.10:8081", "https://mesh.example.org"} {
		for _, suffix := range []string{"", "/", "/v1", "/v1/", "/v1/chat/completions", "/v1/chat/completions/"} {
			if got, err := BaseURL(raw + suffix); err != nil || got != raw+"/v1" {
				t.Errorf("base=%q err=%v", got, err)
			}
		}
	}
	for _, raw := range []string{"http://mesh.example.org", "http://192.0.2.10:8081", "https://mesh:0", "https://mesh:65536", "https://mesh/v1/chat/completions/extra",
		"https://mesh/v1/chat/completions?api_key=secret", "https://mesh/v1%2Fchat/completions",
		"https://mesh/v2/chat/completions", "https://mesh/v1//", "https://mesh#secret", "https://secret@mesh", "https://mesh/?key=secret", "//mesh", ""} {
		if _, err := BaseURL(raw); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("rejected URL: %v", err)
		}
	}
	if _, err := New(LocalURL, "secret"); err == nil {
		t.Fatal("plaintext bearer token accepted")
	}
}

const list = `{"object":"list","data":[{"id":"test-model","context_length":8192,"max_input_bytes":16384,"max_output_tokens":512}]}`
const delta = "data: " + `{"model":"test-model","choices":[{"delta":{"content":"hello"}}]}` + "\n\n"
const finish = "data: " + `{"model":"test-model","choices":[{"finish_reason":"stop"}]}` + "\n\n"
const done = "data: [DONE]\n\n"

func TestAuthenticatedDiscoveryAndTest(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("missing owner key")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/models":
			io.WriteString(w, list)
		case "POST /v1/chat/completions":
			var req struct {
				Model    string
				Stream   bool
				Messages []struct{ Role, Content string }
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "test-model" || !req.Stream || len(req.Messages) != 1 || req.Messages[0].Role != "user" || req.Messages[0].Content == "" {
				t.Error("unexpected inference request")
			}
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.Header().Set("X-Request-Id", "request-1")
			io.WriteString(w, delta+finish+done)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()
	c, err := New(server.URL, "secret")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Models(t.Context()); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("untrusted certificate: %v", err)
	}
	c.http.Transport = server.Client().Transport
	models, _, err := c.Models(t.Context())
	if err != nil || len(models) != 1 || models[0] != (Model{ID: "test-model", Context: 8192, InputBytes: 16384, Output: 512}) {
		t.Fatalf("discovery=%v err=%v", models, err)
	}
	result, err := c.Test(t.Context(), models[0].ID)
	if err != nil || result.RequestID != "request-1" || result.FirstText <= 0 || result.Total < result.FirstText {
		t.Fatalf("test=%v err=%v", result, err)
	}
}

func TestUnknownAgentLinkKeepsDiscoveryUsable(t *testing.T) {
	for _, values := range [][]string{nil, {"unrecognised"}, {"loopback", "mtls"}, {"mtls, open-lan"}} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			for _, value := range values {
				w.Header().Add("Mica-Agent-Link", value)
			}
			io.WriteString(w, list)
		}))
		c, _ := New(server.URL, "")
		models, link, err := c.Models(t.Context())
		server.Close()
		if err != nil || len(models) != 1 || link != "" {
			t.Fatalf("header %q returned %q, %v, %v", values, link, models, err)
		}
	}
}

func TestDiscoveryErrors(t *testing.T) {
	for _, tc := range []struct {
		code       int
		body, want string
	}{
		{401, "secret", "API key"}, {403, "secret", "API key"}, {429, "secret", "busy"}, {502, "secret", "Controller"}, {503, "secret", "Controller"}, {504, "secret", "Controller"}, {302, "secret", "302"},
		{200, strings.Replace(list, `"id"`, `"capacity":{"ready":1,"ready_context_length":16384},"id"`, 1), "Invalid"},
		{200, strings.Replace(list, `"id"`, `"capacity":{"busy":-1},"id"`, 1), "Invalid"},
		{200, strings.Replace(list, `"id"`, `"capacity":{"ready":1},"id"`, 1), "Invalid"},
		{200, strings.Replace(list, "test-model", `bad\u001b`, 1), "Invalid"},
		{200, list + strings.Repeat(" ", responseLimit), "Invalid"}, {200, `{"data":null}`, "Invalid"},
	} {
		t.Run(fmt.Sprint(tc.code), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/models" {
					t.Error("followed redirect")
				}
				w.Header().Set("Location", "/other")
				w.WriteHeader(tc.code)
				io.WriteString(w, tc.body)
			}))
			defer server.Close()
			c, _ := New(server.URL, "")
			_, _, err := c.Models(t.Context())
			if errors.Is(err, ErrUnavailable) != (tc.code == 502 || tc.code == 503 || tc.code == 504) {
				t.Fatalf("wrong retry decision for HTTP %d: %v", tc.code, err)
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "secret") || errors.Is(err, ErrAccessDenied) != (tc.code == 401 || tc.code == 403) {
				t.Fatalf("unsafe or unclear error: %v", err)
			}
		})
	}
}

func TestDiscoveryRetriesOnlyOutages(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	c, _ := New(server.URL, "")
	_, _, err := c.Models(t.Context())
	server.Close()
	if err == nil || errors.Is(err, ErrUnavailable) {
		t.Fatal("must not poll against a retry delay", err)
	}
	if _, _, err := c.Models(t.Context()); !errors.Is(err, ErrUnavailable) {
		t.Fatal("expected connection failure", err)
	}

	tlsServer := httptest.NewTLSServer(http.NotFoundHandler())
	defer tlsServer.Close()
	c, _ = New(tlsServer.URL, "")
	if _, _, err := c.Models(t.Context()); err == nil || errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "Certificate") {
		t.Fatal("must stop on an untrusted certificate", err)
	}
}

func TestFailedTestReportsOnlyASafeRequestID(t *testing.T) {
	for _, tc := range []struct {
		ids  []string
		want string
	}{
		{[]string{"request-123"}, "request-123"},
		{[]string{"one", "two"}, ""},
		{[]string{"unsafe;command"}, ""},
		{[]string{"echo-session-key"}, ""},
		{[]string{strings.Repeat("a", 129)}, ""},
	} {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			for _, id := range tc.ids {
				w.Header().Add("X-Request-Id", id)
			}
			http.Error(w, "private details", http.StatusServiceUnavailable)
		}))
		client, err := New(server.URL, "session-key")
		if err != nil {
			t.Fatal(err)
		}
		client.http.Transport = server.Client().Transport
		result, err := client.Test(t.Context(), "test-model")
		server.Close()
		if err == nil || !strings.Contains(err.Error(), "Agent") || strings.Contains(err.Error(), "private") ||
			result.RequestID != tc.want || result.Total != 0 {
			t.Fatalf("unexpected failure details: %+v %v", result, err)
		}
	}
}

func TestPartialStreamCannotPass(t *testing.T) {
	for name, body := range map[string]string{
		"truncated":                delta + finish,
		"unterminated end event":   delta + finish + strings.TrimSpace(done),
		"missing event boundaries": strings.ReplaceAll(delta+finish+done, "\n\n", "\n"),
		"invalid finish":           delta + strings.Replace(finish, "stop", "error", 1) + done,
		"no text":                  finish + done,
		"no finish":                delta + done,
		"wrong model":              strings.Replace(delta, "test-model", "other", 1) + finish + done,
		"interrupted":              delta + "data: " + `{"error":{"message":"secret"}}` + "\n\n" + done,
		"oversized":                strings.Repeat("x", responseLimit+1),
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, body)
			}))
			defer server.Close()
			c, _ := New(server.URL, "")
			if _, err := c.Test(t.Context(), "test-model"); err == nil || strings.Contains(err.Error(), "secret") {
				t.Errorf("bad stream result: %v", err)
			}
		})
	}
}

func TestCancellationEndsRequest(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	stopped := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, delta)
		w.(http.Flusher).Flush()
		cancel()
		select {
		case <-r.Context().Done():
			close(stopped)
		case <-time.After(2 * time.Second):
			t.Error("stream did not stop")
		}
	}))
	defer server.Close()
	c, _ := New(server.URL, "")
	if _, err := c.Test(ctx, "test-model"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("server did not observe cancellation")
	}
}
