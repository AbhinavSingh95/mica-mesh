package protocol_test

import (
	"strings"
	"testing"

	"github.com/AbhinavSingh95/mica-mesh/internal/protocol"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Wire validation must reject bad input before either hop admits runtime work.
func TestValidateRequest(t *testing.T) {
	t.Run("nil", func(t *testing.T) {
		if _, err := protocol.ValidateRequest(nil, "demo"); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("status = %v, want InvalidArgument", err)
		}
	})
	for _, tc := range []struct {
		name, prompt, id, model string
		limit                   int32
		code                    codes.Code
	}{
		{"valid", "hello", "d47ebc8b-a613-47bb-a891-4135f9e8ac35", "demo", 128, codes.OK},
		{"empty prompt", "", "d47ebc8b-a613-47bb-a891-4135f9e8ac35", "demo", 128, codes.InvalidArgument},
		{"invalid UTF8", string([]byte{0xff}), "d47ebc8b-a613-47bb-a891-4135f9e8ac35", "demo", 128, codes.InvalidArgument},
		{"oversized prompt", strings.Repeat("a", 128*1024+1), "d47ebc8b-a613-47bb-a891-4135f9e8ac35", "demo", 128, codes.InvalidArgument},
		{"exact UTF8 boundary", strings.Repeat("é", 64*1024), "d47ebc8b-a613-47bb-a891-4135f9e8ac35", "demo", 512, codes.OK},
		{"invalid UUID", "hello", "not-a-uuid", "demo", 128, codes.InvalidArgument},
		{"invalid UUID hex", "hello", "z47ebc8b-a613-47bb-a891-4135f9e8ac35", "demo", 128, codes.InvalidArgument},
		{"unknown model", "hello", "d47ebc8b-a613-47bb-a891-4135f9e8ac35", "other", 128, codes.NotFound},
		{"zero output", "hello", "d47ebc8b-a613-47bb-a891-4135f9e8ac35", "demo", 0, codes.InvalidArgument},
		{"too much output", "hello", "d47ebc8b-a613-47bb-a891-4135f9e8ac35", "demo", 513, codes.InvalidArgument},
		{"minimum output", "hello", "d47ebc8b-a613-47bb-a891-4135f9e8ac35", "demo", 1, codes.OK},
	} {
		req := &meshv1.InferenceRequest{RequestId: tc.id, ModelId: tc.model, Messages: []*meshv1.ChatMessage{{Role: meshv1.ChatRole_CHAT_ROLE_USER, Content: tc.prompt}}, MaxOutputTokens: tc.limit}
		t.Run(tc.name, func(t *testing.T) {
			if _, err := protocol.ValidateRequest(req, "demo"); status.Code(err) != tc.code {
				t.Fatalf("status = %v, want %v", err, tc.code)
			}
		})
	}
}

// Message order and roles reach the runtime unchanged; malformed lists fail
// before admission.
func TestValidateRequestMessages(t *testing.T) {
	msg := func(role meshv1.ChatRole, content string) *meshv1.ChatMessage {
		return &meshv1.ChatMessage{Role: role, Content: content}
	}
	system, user, assistant := meshv1.ChatRole_CHAT_ROLE_SYSTEM, meshv1.ChatRole_CHAT_ROLE_USER, meshv1.ChatRole_CHAT_ROLE_ASSISTANT
	many := make([]*meshv1.ChatMessage, 65)
	for i := range many {
		many[i] = msg(user, "x")
	}
	for _, tc := range []struct {
		name     string
		messages []*meshv1.ChatMessage
		code     codes.Code
	}{
		{"conversation", []*meshv1.ChatMessage{msg(system, "s"), msg(user, "u1"), msg(assistant, "a1"), msg(user, "u2")}, codes.OK},
		{"repeated roles", []*meshv1.ChatMessage{msg(system, "s1"), msg(system, "s2"), msg(user, "u1"), msg(user, "u2")}, codes.OK},
		{"none", nil, codes.InvalidArgument},
		{"too many", many, codes.InvalidArgument},
		{"last assistant", []*meshv1.ChatMessage{msg(user, "u"), msg(assistant, "a")}, codes.InvalidArgument},
		{"unspecified role", []*meshv1.ChatMessage{msg(meshv1.ChatRole_CHAT_ROLE_UNSPECIFIED, "x"), msg(user, "u")}, codes.InvalidArgument},
		{"unknown role", []*meshv1.ChatMessage{msg(meshv1.ChatRole(99), "x"), msg(user, "u")}, codes.InvalidArgument},
		{"total size", []*meshv1.ChatMessage{msg(system, strings.Repeat("s", 64*1024)), msg(user, strings.Repeat("u", 64*1024+1))}, codes.InvalidArgument},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := &meshv1.InferenceRequest{RequestId: "d47ebc8b-a613-47bb-a891-4135f9e8ac35", ModelId: "demo", Messages: tc.messages, MaxOutputTokens: 16}
			got, err := protocol.ValidateRequest(req, "demo")
			if status.Code(err) != tc.code {
				t.Fatalf("status = %v, want %v", err, tc.code)
			}
			if err != nil {
				return
			}
			if len(got.Messages) != len(tc.messages) || got.ID != req.RequestId || got.MaxOutputTokens != 16 {
				t.Fatalf("request = %+v", got)
			}
			for i, m := range got.Messages {
				if m.Content != tc.messages[i].Content || string(m.Role) != strings.TrimPrefix(strings.ToLower(tc.messages[i].Role.String()), "chat_role_") {
					t.Fatalf("message %d = %+v, want %v", i, m, tc.messages[i])
				}
			}
		})
	}
}

func TestValidateRequestSampling(t *testing.T) {
	number := func(v float64) *float64 { return &v }
	seed := uint32(7)
	long := strings.Repeat("s", 257)
	for _, tc := range []struct {
		name string
		edit func(*meshv1.InferenceRequest)
		code codes.Code
	}{
		{"defaults", func(*meshv1.InferenceRequest) {}, codes.OK},
		{"all set", func(r *meshv1.InferenceRequest) {
			r.Temperature, r.TopP, r.Seed, r.Stop = number(0), number(1), &seed, []string{"a", "b", "c", "\n\n"}
		}, codes.OK},
		{"hot", func(r *meshv1.InferenceRequest) { r.Temperature = number(2.01) }, codes.InvalidArgument},
		{"negative top_p", func(r *meshv1.InferenceRequest) { r.TopP = number(-0.1) }, codes.InvalidArgument},
		{"five stops", func(r *meshv1.InferenceRequest) { r.Stop = []string{"a", "b", "c", "d", "e"} }, codes.InvalidArgument},
		{"empty stop", func(r *meshv1.InferenceRequest) { r.Stop = []string{""} }, codes.InvalidArgument},
		{"long stop", func(r *meshv1.InferenceRequest) { r.Stop = []string{long} }, codes.InvalidArgument},
		{"invalid stop", func(r *meshv1.InferenceRequest) { r.Stop = []string{"\xff"} }, codes.InvalidArgument},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := &meshv1.InferenceRequest{RequestId: "d47ebc8b-a613-47bb-a891-4135f9e8ac35", ModelId: "demo", Messages: []*meshv1.ChatMessage{{Role: meshv1.ChatRole_CHAT_ROLE_USER, Content: "u"}}, MaxOutputTokens: 16}
			tc.edit(req)
			got, err := protocol.ValidateRequest(req, "demo")
			if status.Code(err) != tc.code {
				t.Fatalf("status = %v, want %v", err, tc.code)
			}
			if err == nil && (got.Sampling.Temperature != req.Temperature || got.Sampling.TopP != req.TopP || got.Sampling.Seed != req.Seed || len(got.Sampling.Stop) != len(req.Stop)) {
				t.Fatalf("sampling = %+v", got.Sampling)
			}
		})
	}
}
