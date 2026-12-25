package connect

import (
	"errors"
	"fmt"
	"strings"
)

// Codex reads the named profile and the catalog relative to CODEX_HOME.
// Keep both separate from its normal config, login and conversation history.
const CodexCatalog = "models.json"

func (p Profile) codexConfig() string {
	s := fmt.Sprintf(`model_catalog_json = "models.json"
model = "%s"
model_provider = "mica"
model_reasoning_summary = "none"
web_search = "disabled"
sandbox_mode = "read-only"

[shell_environment_policy]
exclude = ["MICA_MESH_API_KEY"]

[agents]
enabled = false

[features]
goals = false

[model_providers.mica]
name = "Mica Mesh"
base_url = "%s"
wire_api = "responses"
request_max_retries = 0
stream_max_retries = 0
`, p.Model, p.Base)
	if strings.HasPrefix(p.Base, "https://") {
		s += "env_key = \"MICA_MESH_API_KEY\"\n"
	}
	return s
}

// Catalog returns Codex metadata for the validated selection. Keep provider
// instructions local. The Controller supplies only the release ID and limits.
func (p Profile) Catalog() string {
	return fmt.Sprintf(`{
  "models": [{
    "slug": "%s",
    "display_name": "Mica Mesh · Qwen2.5 Coder 7B",
    "base_instructions": "You are a coding assistant. Follow user instructions and workspace rules. Use exec_command with only the cmd argument. Inspect files before editing and verify changes. Use commands for the current OS. Request one tool at a time and use the result before continuing. Do not request extra permissions. If blocked, explain why. Answer concisely and never invent results.",
    "context_window": %d,
    "input_modalities": ["text"],
    "shell_type": "shell_command",
    "visibility": "list",
    "supported_in_api": true,
    "priority": 0,
    "support_verbosity": false,
    "supports_parallel_tool_calls": false,
    "supported_reasoning_levels": [],
    "experimental_supported_tools": [],
    "truncation_policy": {"mode": "tokens", "limit": 2048}
  }]
}
`, p.Model, p.Context)
}

// CheckCodex requires the saved model and window. A different or smaller
// model must never be substituted just because an Agent became busy.
func (p Profile) CheckCodex(models []Model) error {
	for _, m := range models {
		if m.ID != p.Model {
			continue
		}
		switch {
		case !m.ResponseTools:
			return errors.New("Codex needs function calls. Check the Controller version.")
		case m.Context < p.Context:
			return fmt.Errorf("Codex needs %dK context. Start a larger Agent or update the profile in mica-mesh connect.", p.Context/1024)
		case m.Capacity == nil:
			return errors.New("Cannot check Agent availability. Update the Controller.")
		case m.Capacity.ReadyContext >= p.Context && m.Capacity.Ready > 0:
			return nil
		case m.Capacity.Busy > 0:
			return errors.New("The matching Agents are busy. Try again when one is free.")
		default:
			return fmt.Errorf("Start an Agent with Qwen2.5 Coder 7B and %dK context.", p.Context/1024)
		}
	}
	return errors.New("Qwen2.5 Coder 7B is offline. Start the Agent and try again.")
}

func (p Profile) codexLaunch() Step {
	hint := "Run in your project. Codex starts in read-only mode."
	if strings.HasPrefix(p.Base, "https://") {
		hint = "Run in your project. Use the Controller owner key when prompted."
	}
	return Step{"Start Codex", hint, "mica-mesh open codex"}
}
