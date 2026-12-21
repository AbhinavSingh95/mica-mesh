package connect

import (
	"strings"
	"testing"
)

func TestLLMUsesControllerSpecificAliases(t *testing.T) {
	guide := func(base string) []Step {
		t.Helper()
		steps, err := Guide("llm", base, "coder-7b")
		if err != nil {
			t.Fatal(err)
		}
		return steps
	}
	local := guide(LocalURL)
	if len(local) != 2 || strings.Contains(local[0].Copy, "--key") || !strings.Contains(local[0].Copy, "-m coder-7b --id mica-coder-7b") || local[1].Copy != "llm chat -m mica-coder-7b" {
		t.Fatalf("local steps: %+v", local)
	}
	remote := guide("https://mesh.example")
	key := strings.TrimPrefix(remote[0].Copy, "llm keys set ")
	if !strings.HasPrefix(key, "mica-") || remote[0] != guide("https://mesh.example/v1/")[0] || remote[0] == guide("https://other.example")[0] {
		t.Fatal("LLM keys must match only the selected Controller")
	}
	alias := key + "-coder-7b"
	if remote[1].Copy != "llm openai endpoint add 'https://mesh.example/v1' -m coder-7b --id "+alias+" --key "+key || remote[2].Copy != "llm chat -m "+alias {
		t.Fatalf("remote steps: %+v", remote)
	}
}

func TestAiderUsesAskAndKeepsKeysOutOfProfile(t *testing.T) {
	for _, base := range []string{LocalURL, "http://[::1]:8081/v1", "https://mesh.example/v1"} {
		steps, err := Guide("aider", base, "qwen2.5-7b_q4")
		if err != nil {
			t.Fatal(err)
		}
		command, profile := steps[0].Copy, steps[1].Copy
		if !strings.Contains(command, "--chat-mode ask --map-tokens 0 --no-git") || !strings.Contains(profile, "AIDER_EDIT_FORMAT=ask\nAIDER_MAP_TOKENS=0\nAIDER_GIT=false") {
			t.Fatalf("unexpected Aider mode: %v", steps)
		}
		for _, value := range []string{base, "openai/qwen2.5-7b_q4"} {
			if !strings.Contains(command, value) || !strings.Contains(profile, value) {
				t.Fatalf("missing %s: %v", value, steps)
			}
		}
		if !strings.Contains(steps[2].Copy, "test -s ./mica-aider.env && ") || !strings.Contains(steps[2].Copy, "--env-file ./mica-aider.env") {
			t.Fatal("missing profile must not launch Aider with default settings")
		}
		if strings.Contains(strings.ToLower(profile), "key") {
			t.Fatal("profile must not contain a key")
		}
		for _, c := range []string{command, steps[2].Copy} {
			remote := strings.HasPrefix(base, "https")
			if !strings.Contains(c, "--openai-api-base '"+base+"'") {
				t.Fatalf("launch could inherit a different endpoint: %s", c)
			}
			if strings.Contains(c, "MICA_MESH_API_KEY:?") != remote || strings.Contains(c, "--openai-api-key local") == remote {
				t.Fatalf("wrong key policy: %s", c)
			}
		}
	}
}

func TestGuideRejectsUnsafeCommandData(t *testing.T) {
	for _, app := range []string{"llm", "aider"} {
		for _, tc := range [][2]string{
			{LocalURL, "--help"}, {LocalURL, "a;b"}, {LocalURL, "$(whoami)"}, {LocalURL, "a\nkey: x"},
			{LocalURL, "a'quote"}, {LocalURL, "provider/model"}, {"https://a'b.example", "safe"},
			{"https://mesh.example/v1#secret", "safe"}, {"https://secret@mesh.example", "safe"},
		} {
			steps, err := Guide(app, tc[0], tc[1])
			if err == nil || steps != nil || strings.Contains(err.Error(), "secret") {
				t.Fatalf("unsafe guide for %q: %v %v", tc, steps, err)
			}
		}
	}
}
