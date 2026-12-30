// Package connect checks the same HTTP endpoints that applications use.
package connect

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// LocalURL is the default loopback application endpoint.
const LocalURL = "http://127.0.0.1:8081/v1"

// BaseURL normalizes a Controller origin, API base or inference URL.
// Never echo rejected input. It may contain an invitation or credentials.
func BaseURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "?#") ||
		u.RawPath != "" {
		return "", errors.New("Enter the Controller URL. Leave out keys and invitations.")
	}
	switch strings.TrimSuffix(u.Path, "/") {
	case "", "/v1", "/v1/chat/completions", "/v1/responses":
	default:
		return "", errors.New("Use the Controller base URL ending in /v1.")
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if strings.HasSuffix(u.Host, ":") || u.Port() != "" && (err != nil || port == 0) {
		return "", errors.New("Use a port from 1 to 65535.")
	}
	ip := net.ParseIP(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || ip.IsLoopback() || ip.IsPrivate())) {
		return "", errors.New("Use HTTPS, or HTTP on loopback or a trusted private LAN address.")
	}
	u.Path = "/v1"
	return u.String(), nil
}

// ErrAccessDenied lets guided clients request a new key without retrying inference.
var ErrAccessDenied = errors.New("Access denied. Check the API key.")

// ErrUnavailable indicates an interruption. Only model discovery may be repeated.
var ErrUnavailable = errors.New("Cannot reach the Controller. Check the URL and network.")

// Client binds a key to one validated base URL. It never follows redirects.
type Client struct {
	base, key string
	http      http.Client
}

// New accepts an API key only for a verified HTTPS connection.
func New(raw, key string) (*Client, error) {
	base, err := BaseURL(raw)
	if err != nil {
		return nil, err
	}
	if key != "" && (!strings.HasPrefix(base, "https://") || !printable(key)) {
		return nil, errors.New("Use an API key only with the HTTPS base URL.")
	}
	return &Client{base: base, key: key, http: http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// Capacity is a snapshot, not a reservation. Older Controllers omit it.
type Capacity struct {
	Ready        int `json:"ready"`
	Busy         int `json:"busy"`
	ReadyContext int `json:"ready_context_length"`
}

// Model contains the exact app settings advertised by the Controller.
type Model struct {
	ID            string    `json:"id"`
	Context       int       `json:"context_length"`
	InputBytes    int       `json:"max_input_bytes"`
	Output        int       `json:"max_output_tokens"`
	ResponseTools bool      `json:"responses_tools,omitempty"`
	Capacity      *Capacity `json:"capacity,omitempty"`
}

const responseLimit = 1 << 20

// AgentLink is the Controller's reported transport to Agents. The empty
// value means the Controller did not report a recognised policy.
type AgentLink string

const (
	Loopback  AgentLink = "loopback"
	OpenLAN   AgentLink = "open-lan"
	MutualTLS AgentLink = "mtls"
)

// Models checks capacity and the Agent link in one request, without inference.
func (c *Client) Models(ctx context.Context) ([]Model, AgentLink, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := c.do(ctx, http.MethodGet, "/models", nil)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if err := responseError(resp); err != nil {
		return nil, "", err
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, responseLimit+1))
	if err != nil {
		return nil, "", connectionError(ctx, err)
	}
	var list struct {
		Object string
		Data   []Model
	}
	if len(data) > responseLimit || json.Unmarshal(data, &list) != nil || list.Object != "list" || list.Data == nil {
		return nil, "", errors.New("Invalid model list. Check the Controller base URL.")
	}
	seen := make(map[string]bool)
	for _, m := range list.Data {
		if !printable(m.ID) || seen[m.ID] || m.Context <= 0 || m.InputBytes <= 0 || m.Output <= 0 {
			return nil, "", errors.New("Invalid model settings. Check the Controller version.")
		}
		if c := m.Capacity; c != nil {
			if c.Ready < 0 || c.Busy < 0 || c.ReadyContext < 0 || c.ReadyContext > m.Context || (c.Ready == 0) != (c.ReadyContext == 0) {
				return nil, "", errors.New("Invalid model capacity. Check the Controller version.")
			}
		}
		seen[m.ID] = true
	}
	var link AgentLink
	if values := resp.Header.Values("Mica-Agent-Link"); len(values) == 1 {
		switch candidate := AgentLink(values[0]); candidate {
		case Loopback, OpenLAN, MutualTLS:
			link = candidate
		}
	}
	return list.Data, link, nil
}

// Only visible identifiers can reach a terminal, clipboard or script.
func printable(s string) bool {
	if len(s) == 0 || len(s) > 256 {
		return false
	}
	for _, r := range s {
		if r < '!' || r > '~' {
			return false
		}
	}
	return true
}

func (c *Client) do(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, errors.New("Check the Controller base URL.")
	}
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, connectionError(ctx, err)
	}
	return resp, nil
}

// Report only known errors. An HTTP error body may contain private data.
func responseError(resp *http.Response) error {
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	method := resp.Request.Method
	if method == http.MethodGet {
		switch resp.StatusCode {
		case 502, 503, 504:
			if resp.Header.Get("Retry-After") != "" {
				return errors.New("Controller unavailable. Wait before refreshing.")
			}
			return ErrUnavailable
		}
	}
	switch resp.StatusCode {
	case 401, 403:
		return ErrAccessDenied
	case 404:
		if method == http.MethodPost {
			return errors.New("Model unavailable. Refresh the model list.")
		}
		return errors.New("Model list not found. Check the base URL.")
	case 429:
		return errors.New("All matching Agents are busy. Wait, then test again.")
	case 503:
		return errors.New("No Agent available. Check the Controller and refresh.")
	case 504:
		return errors.New("Test timed out. Check the Agent.")
	default:
		return fmt.Errorf("HTTP %d. Check the base URL and Controller logs.", resp.StatusCode)
	}
}

func connectionError(ctx context.Context, err error) error {
	var cert *tls.CertificateVerificationError
	var op *net.OpError
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.As(err, &cert):
		return errors.New("Certificate check failed. Verify the HTTPS host and certificate.")
	case errors.As(err, &op), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return ErrUnavailable
	default:
		return errors.New("Connection failed. Check the Controller URL and protocol.")
	}
}

// Result contains timing and correlation data only. Generated text stays private.
type Result struct {
	RequestID        string
	FirstText, Total time.Duration
}

// Accept a single bounded identifier for display and copying. Never echo a
// credential returned in place of an ID.
var requestID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// Test sends one short, fixed prompt. A partial response cannot pass.
// On failure the result can still identify the request in Controller logs.
func (c *Client) Test(ctx context.Context, model string) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	id, err := json.Marshal(model)
	if err != nil {
		return Result{}, err
	}
	body := fmt.Appendf(nil, `{"model":%s,"messages":[{"role":"user","content":"Reply with the word ready."}],"max_tokens":16,"stream":true}`, id)
	start := time.Now()
	resp, err := c.do(ctx, http.MethodPost, "/chat/completions", bytes.NewReader(body))
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	var result Result
	ids := resp.Header.Values("X-Request-Id")
	if len(ids) == 1 && requestID.MatchString(ids[0]) && (c.key == "" || !strings.Contains(ids[0], c.key)) {
		result.RequestID = ids[0]
	}
	if err := responseError(resp); err != nil {
		return result, err
	}
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if media != "text/event-stream" {
		return result, errors.New("Expected a stream. Check the Chat Completions endpoint.")
	}
	scanner := bufio.NewScanner(io.LimitReader(resp.Body, responseLimit))
	finished := false
	for scanner.Scan() {
		if len(scanner.Bytes()) == 0 {
			continue
		}
		data, ok := bytes.CutPrefix(scanner.Bytes(), []byte("data: "))
		if !ok {
			break
		}
		// Mica sends one data line per event. An SSE reader dispatches the
		// event only after a blank line, including the final [DONE].
		if finished {
			if bytes.Equal(data, []byte("[DONE]")) && result.FirstText > 0 && scanner.Scan() && len(scanner.Bytes()) == 0 {
				result.Total = time.Since(start)
				return result, nil
			}
			break
		}
		var chunk struct {
			Model   string
			Error   json.RawMessage
			Choices []struct {
				Delta  struct{ Content string }
				Finish string `json:"finish_reason"`
			}
		}
		if json.Unmarshal(data, &chunk) != nil || chunk.Error != nil || chunk.Model != model || len(chunk.Choices) != 1 {
			break
		}
		if !scanner.Scan() || len(scanner.Bytes()) != 0 {
			break
		}
		choice := chunk.Choices[0]
		if choice.Delta.Content != "" && result.FirstText == 0 {
			result.FirstText = time.Since(start)
		}
		if choice.Finish != "" {
			if choice.Finish != "stop" && choice.Finish != "length" {
				break
			}
			finished = true
		}
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if result.FirstText > 0 {
		return result, errors.New("Stream incomplete after first text. Check the Agent.")
	}
	return result, errors.New("Stream incomplete. No valid text received. Check the Agent.")
}
