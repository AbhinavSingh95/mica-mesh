package connect

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestLLMUsesControllerSpecificAliases(t *testing.T) {
	guide := func(base string) []Step {
		t.Helper()
		steps, err := Guide("llm", base, Model{ID: "coder-7b"})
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
		steps, err := Guide("aider", base, Model{ID: "qwen2.5-7b_q4"})
		if err != nil {
			t.Fatal(err)
		}
		remote := strings.HasPrefix(base, "https")
		if remote {
			if steps[0].Copy != "read -rs MICA_MESH_API_KEY" {
				t.Fatal("missing hidden key prompt")
			}
			steps = steps[1:]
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
	for _, app := range []string{"llm", "aider", "chat", "curl", "codex"} {
		for _, tc := range [][2]string{
			{LocalURL, "--help"}, {LocalURL, "a;b"}, {LocalURL, "$(whoami)"}, {LocalURL, "a\nkey: x"},
			{LocalURL, "a'quote"}, {LocalURL, "provider/model"}, {"https://a'b.example", "safe"},
			{"https://mesh.example/v1#secret", "safe"}, {"https://secret@mesh.example", "safe"},
		} {
			steps, err := Guide(app, tc[0], Model{ID: tc[1], Context: 2048, InputBytes: 16384, Output: 512})
			if err == nil || steps != nil || strings.Contains(err.Error(), "secret") {
				t.Fatalf("unsafe guide for %q: %v %v", tc, steps, err)
			}
		}
	}
}

func TestChatAppFieldsUseTheSelectedLimits(t *testing.T) {
	for _, tc := range []struct {
		base                               string
		model                              Model
		key, input, output, context, bytes string
	}{
		{LocalURL, Model{ID: "small", Context: 2048, InputBytes: 16384, Output: 512}, "blank", "1536", "512", "2048", "16384"},
		{"https://mesh.example/v1", Model{ID: "coder", Context: 32768, InputBytes: 131072, Output: 256, Capacity: &Capacity{Ready: 1, ReadyContext: 8192}}, "owner", "32512", "256", "32768", "131072"},
	} {
		steps, err := Guide("chat", tc.base, tc.model)
		if err != nil {
			t.Fatal(err)
		}
		fields := map[string]Step{}
		for _, step := range steps {
			fields[step.Title] = step
		}
		if fields["Base URL"].Copy != tc.base || !strings.Contains(fields["Base URL"].Hint, tc.key) ||
			fields["Full endpoint"].Copy != tc.base+"/chat/completions" || fields["Model ID"].Copy != tc.model.ID ||
			fields["Context tokens"].Copy != tc.context || fields["Input tokens"].Copy != tc.input ||
			!strings.Contains(fields["Input tokens"].Hint, tc.bytes) || fields["Output tokens"].Copy != tc.output {
			t.Fatalf("wrong app settings: %+v", steps)
		}
	}
	if _, err := Guide("chat", LocalURL, Model{ID: "broken", Context: 128, Output: 512, InputBytes: 16384}); err == nil {
		t.Fatal("impossible token split produced settings")
	}
}

func TestCurlUsesTheSelectedEndpointAndPromptsOnlyForHTTPS(t *testing.T) {
	for _, base := range []string{LocalURL, "http://[::1]:8081/v1", "https://mesh.example/v1"} {
		steps, err := Guide("curl", base, Model{ID: "coder-7b"})
		if err != nil || len(steps) != 1 {
			t.Fatalf("steps=%v err=%v", steps, err)
		}
		command := steps[0].Copy
		if !strings.Contains(command, "'"+base+"/chat/completions'") || !strings.Contains(command, `"model":"coder-7b"`) || strings.Count(command, "curl ") != 1 {
			t.Fatalf("wrong request: %s", command)
		}
		https := strings.HasPrefix(base, "https:")
		for _, part := range []string{"read -rs", "Authorization: Bearer", "-H @-"} {
			if strings.Contains(command, part) != https {
				t.Fatalf("unexpected key handling: %s", command)
			}
		}
		if strings.Contains(command, "MICA_MESH_API_KEY") || strings.Contains(command, "-H 'Authorization") {
			t.Fatal("curl must not inherit a key or put it in arguments")
		}
	}
}

func TestSavedAppProfiles(t *testing.T) {
	for _, app := range []string{"aider", "llm"} {
		for _, base := range []string{LocalURL, "https://mesh.example/v1"} {
			p := Profile{App: app, Base: base, Model: "coder"}
			data, err := p.Content()
			if err != nil || !strings.Contains(data, base) || !strings.Contains(data, p.Model) {
				t.Fatalf("profile: %s, %v", data, err)
			}
			if got, err := ParseProfile(app, data); err != nil || got != p {
				t.Fatalf("round trip: %+v, %v", got, err)
			}
			if _, err := ParseProfile(app, data+"# changed"); err == nil {
				t.Fatal("accepted edits")
			}
			steps := p.LaunchSteps()
			if (len(steps) == 2) != (app == "llm" && base != LocalURL) {
				t.Fatalf("wrong key instructions: %+v", steps)
			}
			launch := steps[len(steps)-1].Copy
			if !strings.Contains(launch, "/Apps/"+app) {
				t.Fatalf("missing dedicated directory: %s", launch)
			}
			switch app {
			case "llm":
				if !strings.Contains(data, "model_name: 'coder'") || !strings.Contains(launch, "LLM_USER_PATH=") || !strings.Contains(launch, "chat -m "+llmName(base)+"-coder") {
					t.Fatal(launch)
				}
			case "aider":
				if !strings.Contains(data, "AIDER_EDIT_FORMAT=ask") || !strings.Contains(launch, "--openai-api-base '"+base+"'") || !strings.Contains(launch, p.Filename()) || strings.Contains(launch, "read -rs mica_key") != (base != LocalURL) {
					t.Fatal(launch)
				}
			}
		}
	}
	for _, p := range []Profile{{"../llm", LocalURL, "coder", 0}, {"llm", "https://user:key@mesh.example/v1", "coder", 0}, {"aider", LocalURL, "$(echo unsafe)", 0}, {"llm", LocalURL, "a\\nb", 0}} {
		if _, err := p.Content(); err == nil {
			t.Fatalf("accepted %+v", p)
		}
	}
}

func TestCodexGuideRequiresCompatibleModelAndIsolatedProfile(t *testing.T) {
	const id = "qwen2.5-coder-7b-instruct-q4_k_m"
	for _, m := range []Model{
		{ID: id, Context: 32768},
		{ID: "other", Context: 32768, ResponseTools: true},
		{ID: id, Context: 99999, ResponseTools: true},
	} {
		if _, err := Guide("codex", LocalURL, m); err == nil {
			t.Fatal("offered unsupported model", m)
		}
	}
	for _, base := range []string{LocalURL, "https://mesh.example/v1"} {
		m := Model{ID: id, Context: 16384, ResponseTools: true}
		steps, err := Guide("codex", base+"/responses", m)
		if err != nil || len(steps) != 3 {
			t.Fatalf("steps: %+v, %v", steps, err)
		}
		p, err := ParseProfile("codex", steps[0].Copy)
		if err != nil || p.Model != id || p.Base != base || p.Context != m.Context {
			t.Fatalf("profile: %+v, %v", p, err)
		}
		config, catalog, command := steps[0].Copy, steps[1].Copy, steps[2].Copy
		firstRun := config + "\n[tui]\nscreen_reader_detection_done = true\n"
		if got, err := ParseProfile("codex", firstRun); err != nil || got != p {
			t.Fatalf("Codex first run prevented reconnect: %v", err)
		}
		if _, err := ParseProfile("codex", firstRun+"animations = false\n"); err == nil {
			t.Fatal("accepted a customized Codex profile")
		}
		if !json.Valid([]byte(catalog)) || !strings.Contains(catalog, `"context_window": 16384`) || !strings.Contains(catalog, id) || !strings.Contains(config, `wire_api = "responses"`) || !strings.Contains(config, `sandbox_mode = "read-only"`) || command != "mica-mesh open codex" {
			t.Fatal("missing profile, model or launch settings")
		}
		remote := strings.HasPrefix(base, "https:")
		if strings.Contains(config, `env_key = "MICA_MESH_API_KEY"`) != remote {
			t.Fatal("incorrect key handling")
		}
	}
}

func TestCodexLaunchRequiresMatchingReadyCapacity(t *testing.T) {
	p := Profile{App: "codex", Model: "qwen2.5-coder-7b-instruct-q4_k_m", Context: 16384}
	for _, tc := range []struct {
		model Model
		want  string
	}{
		{Model{ID: "different", ResponseTools: true, Context: 32768, Capacity: &Capacity{Ready: 1, ReadyContext: 32768}}, "offline"},
		{Model{ID: p.Model, Context: 32768}, "function calls"},
		{Model{ID: p.Model, ResponseTools: true, Context: 8192}, "16K"},
		{Model{ID: p.Model, ResponseTools: true, Context: 32768}, "availability"},
		{Model{ID: p.Model, ResponseTools: true, Context: 32768, Capacity: &Capacity{Ready: 1, Busy: 1, ReadyContext: 8192}}, "busy"},
		{Model{ID: p.Model, ResponseTools: true, Context: 32768, Capacity: &Capacity{Ready: 1, ReadyContext: 16384}}, ""},
	} {
		err := p.CheckCodex([]Model{tc.model})
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Fatalf("want %q, got %v", tc.want, err)
		}
	}
}
