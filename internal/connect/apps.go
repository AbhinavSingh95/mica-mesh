package connect

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Step is one user action in the client. Copy contains a single command or
// file fragment. Connect never executes it or supplies credentials.
type Step struct {
	Title string `json:"title"`
	Hint  string `json:"hint"`
	Copy  string `json:"copy"`
}

// Discovery accepts printable IDs. Commands and app files require a narrower
// alphabet so a Controller cannot inject shell syntax or client options.
var (
	appModel = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,255}$`)
	appBase  = regexp.MustCompile(`^https?://[a-zA-Z0-9.:\[\]-]+/v1$`)
)

// Guide prepares instructions for a model selected from the current list.
// It takes no Client so the session key cannot enter a preview.
func Guide(app, base, model string) ([]Step, error) {
	base, err := BaseURL(base)
	if err != nil {
		return nil, err
	}
	if !appBase.MatchString(base) || !appModel.MatchString(model) {
		return nil, errors.New("Use the individual app settings for this URL or model ID.")
	}
	switch app {
	case "llm":
		return llmGuide(base, model), nil
	case "aider":
		return aiderGuide(base, model), nil
	default:
		return nil, errors.New("choose --app llm or --app aider")
	}
}

func llmGuide(base, model string) []Step {
	// Scope the model alias and optional stored key to one Controller.
	name := "mica"
	if base != LocalURL {
		name = fmt.Sprintf("mica-%.6x", sha256.Sum256([]byte(base)))
	}
	alias := name + "-" + model
	add := fmt.Sprintf("llm openai endpoint add '%s' -m %s --id %s", base, model, alias)
	var steps []Step
	if strings.HasPrefix(base, "https://") {
		steps = append(steps, Step{
			"Store the key in LLM",
			"LLM saves the key for " + base + " in keys.json. Skip if set. Otherwise, enter it at the prompt.",
			"llm keys set " + name,
		})
		add += " --key " + name
	}
	return append(steps, Step{
		"Add the model once",
		"Run in a second terminal. Check existing IDs with llm openai endpoint list.",
		add,
	}, Step{
		"Start a chat",
		"Use this command for each new chat.",
		"llm chat -m " + alias,
	})
}

func aiderGuide(base, model string) []Step {
	start := "aider --openai-api-key local"
	hint := "Run in an empty folder. Press Enter here for a reusable profile."
	if strings.HasPrefix(base, "https://") {
		start = `AIDER_OPENAI_API_KEY="${MICA_MESH_API_KEY:?Set MICA_MESH_API_KEY}" aider`
		hint = "Set MICA_MESH_API_KEY in your shell. Run in an empty folder."
	}
	// Pin the destination on both launches. Aider can inherit a different
	// endpoint from the environment or from a previous profile.
	start += " --openai-api-base '" + base + "'"
	return []Step{
		{"Start Aider Ask", hint,
			start + " --model openai/" + model + " --chat-mode ask --map-tokens 0 --no-git"},
		// Aider's explicit env file overrides AIDER_MODEL and AIDER_EDIT_FORMAT.
		// Its YAML config loses to those same environment variables.
		{"Optional profile", "Paste these settings into a new file named mica-aider.env.",
			fmt.Sprintf("AIDER_OPENAI_API_BASE='%s'\nAIDER_MODEL='openai/%s'\nAIDER_EDIT_FORMAT=ask\nAIDER_MAP_TOKENS=0\nAIDER_GIT=false", base, model)},
		{"Use the profile", "Run from the same folder. If nothing starts, check mica-aider.env.",
			"test -s ./mica-aider.env && " + start + " --env-file ./mica-aider.env"},
	}
}
