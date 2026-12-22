package connect

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Step previews one setting, command or file fragment. Connect never
// executes it or supplies credentials.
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
func Guide(app, base string, model Model) ([]Step, error) {
	base, err := BaseURL(base)
	if err != nil {
		return nil, err
	}
	if !appBase.MatchString(base) || !appModel.MatchString(model.ID) {
		return nil, errors.New("Use the individual app settings for this URL or model ID.")
	}
	switch app {
	case "codex":
		if !model.ResponseTools {
			return nil, errors.New("Codex needs a Controller and model with function calling.")
		}
		p := Profile{App: app, Base: base, Model: model.ID, Context: model.Context}
		body, err := p.Content()
		if err != nil {
			return nil, err
		}
		return []Step{
			{p.Filename(), "Save both files in ~/Library/Application Support/Mica Mesh/Apps/codex/.", body},
			{CodexCatalog, "Model limits and instructions. Codex runs the tools.", p.Catalog()},
			p.codexLaunch(),
		}, nil
	case "llm":
		return llmGuide(base, model.ID), nil
	case "aider":
		return aiderGuide(base, model.ID), nil
	case "chat":
		return chatGuide(base, model)
	case "curl":
		return []Step{curlExample(base, model.ID)}, nil
	default:
		return nil, errors.New("choose --app codex, llm, aider, chat or curl")
	}
}

func chatGuide(base string, model Model) ([]Step, error) {
	if model.Output <= 0 || model.Output >= model.Context || model.InputBytes <= 0 {
		return nil, errors.New("Invalid model limits. Check the Controller version.")
	}
	key := "Leave the key blank. If required, use local."
	if strings.HasPrefix(base, "https://") {
		key = "Enter the owner API key in your app."
	}
	return []Step{
		{"Base URL", "Select Chat Completions. " + key, base},
		{"Full endpoint", "Use this URL only if the app asks for a full endpoint.", base + "/chat/completions"},
		{"Model ID", "Select this ID or add it manually. Turn off tools and vision.", model.ID},
		{"Context tokens", "Use this when the app has one limit for input and output.", strconv.Itoa(model.Context)},
		{"Input tokens", fmt.Sprintf("Allow for instructions and formatting. Text has a %d-byte limit.", model.InputBytes), strconv.Itoa(model.Context - model.Output)},
		{"Output tokens", "Use this maximum for replies. Send a short message to test the app.", strconv.Itoa(model.Output)},
	}, nil
}

const keyPrompt = `  set +x
  printf 'Owner API key  ' >&2
  IFS= read -rs mica_key || exit 1
  printf '\n' >&2`

func curlExample(base, model string) Step {
	// Disable curl defaults and URL globbing so the preview sends one request.
	start := "curl -qgsS --fail-with-body --max-time 300"
	end := ""
	hint := "Run in zsh or Bash to send one text request."
	if strings.HasPrefix(base, "https://") {
		// Keep the key out of curl arguments and the parent shell.
		hint = "Run in zsh or Bash. Enter the owner key at the hidden prompt."
		start = `(
` + keyPrompt + `
  printf 'Authorization: Bearer %s\n' "$mica_key" |
  ` + start + " -H @-"
		end = "\n)"
	}
	command := fmt.Sprintf(`%s \
    '%s/chat/completions' \
    -H 'Content-Type: application/json' \
    -d '{
      "model":"%s",
      "messages":[{"role":"user","content":"Say hello."}]
    }'%s`, start, base, model, end)
	return Step{"Try curl", hint, command}
}

// Scope the model alias and optional stored key to one Controller.
func llmName(base string) string {
	if base == LocalURL {
		return "mica"
	}
	return fmt.Sprintf("mica-%.6x", sha256.Sum256([]byte(base)))
}

func llmGuide(base, model string) []Step {
	name := llmName(base)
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

func aiderEnv(base, model string) string {
	return fmt.Sprintf("AIDER_OPENAI_API_BASE='%s'\nAIDER_MODEL='openai/%s'\nAIDER_EDIT_FORMAT=ask\nAIDER_MAP_TOKENS=0\nAIDER_GIT=false", base, model)
}

func aiderStart(base string) ([]Step, string) {
	start := "aider --openai-api-key local"
	var steps []Step
	if strings.HasPrefix(base, "https://") {
		steps = append(steps, Step{
			"Set the key for this terminal",
			"Run in a second terminal. Paste the owner key at the blank line and press Enter. Input is hidden. Skip if already set.",
			"read -rs MICA_MESH_API_KEY",
		})
		start = `AIDER_OPENAI_API_KEY="${MICA_MESH_API_KEY:?}" aider`
	}
	// Pin the destination on both launches. Aider can inherit a different
	// endpoint from the environment or from a previous profile.
	start += " --openai-api-base '" + base + "'"
	return steps, start
}

func aiderGuide(base, model string) []Step {
	steps, start := aiderStart(base)
	return append(steps,
		Step{"Start Aider Ask", "Run in an empty folder. Press Enter here for a reusable profile.",
			start + " --model openai/" + model + " --chat-mode ask --map-tokens 0 --no-git"},
		// Aider's explicit env file overrides AIDER_MODEL and AIDER_EDIT_FORMAT.
		// Its YAML config loses to those same environment variables.
		Step{"Optional profile", "Paste these settings into a new file named mica-aider.env.",
			aiderEnv(base, model)},
		Step{"Use the profile", "Run from the same folder. If nothing starts, check mica-aider.env.",
			"test -s ./mica-aider.env && " + start + " --env-file ./mica-aider.env"},
	)
}
