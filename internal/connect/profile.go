package connect

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/AbhinavSingh95/mica-mesh/internal/config"
)

// Profile is the complete non-secret selection for one app. The app reads
// its native file only when launched with the displayed command.
type Profile struct {
	App, Base, Model string
	Context          int // Codex stores the advertised window in its local catalog.
}

// Filename is empty for apps that only support a guide.
func (p Profile) Filename() string {
	switch p.App {
	case "aider":
		return "mica-aider.env"
	case "llm":
		return "extra-openai-models.yaml"
	case "codex":
		return "mica.config.toml"
	}
	return ""
}

func (p Profile) header() string {
	s := "# Mica Mesh v1 " + p.Base + " " + p.Model
	if p.Context != 0 {
		s += " " + strconv.Itoa(p.Context)
	}
	return s
}

// Content is also the ownership check for disconnect. The comment lets us
// reconstruct the exact file without parsing arbitrary app files.
func (p Profile) Content() (string, error) {
	base, err := BaseURL(p.Base)
	if err != nil || base != p.Base || !appBase.MatchString(base) || !appModel.MatchString(p.Model) {
		return "", errors.New("Check the Controller URL and model ID.")
	}
	if p.App != "codex" && p.Context != 0 {
		return "", errors.New("Only Codex profiles specify a context size.")
	}
	header := p.header() + "\n"
	switch p.App {
	case "codex":
		model, ok := config.LookupModel(p.Model)
		if !ok || p.Model != config.CoderID {
			return "", errors.New("Choose Qwen2.5 Coder 7B for Codex.")
		}
		if _, ok = model.Context(p.Context); !ok {
			return "", errors.New("Check the Codex context size.")
		}
		return header + p.codexConfig(), nil
	case "aider":
		return header + aiderEnv(base, p.Model) + "\n", nil
	case "llm":
		name := llmName(base)
		body := fmt.Sprintf("- model_id: '%s-%s'\n  model_name: '%s'\n  api_base: '%s'\n", name, p.Model, p.Model, base)
		if strings.HasPrefix(base, "https://") {
			body += "  api_key_name: '" + name + "'\n"
		}
		return header + body, nil
	default:
		return "", errors.New("No profile for this app.")
	}
}

// ParseProfile accepts only unchanged Mica files. Never echo foreign data.
func ParseProfile(app, content string) (Profile, error) {
	line, _, _ := strings.Cut(content, "\n")
	base, model, _ := strings.Cut(strings.TrimPrefix(line, "# Mica Mesh v1 "), " ")
	model, window, _ := strings.Cut(model, " ")
	p := Profile{App: app, Base: base, Model: model}
	if app == "codex" {
		tokens, err := strconv.Atoi(window)
		if err != nil {
			return Profile{}, errors.New("Invalid Codex context size. Check mica.config.toml.")
		}
		p.Context = tokens
		// The interactive CLI appends this one-time detection marker.
		// Other client preferences and manual edits must block removal.
		content = strings.TrimSuffix(content, "\n[tui]\nscreen_reader_detection_done = true\n")
	}
	if expected, err := p.Content(); err != nil || expected != content {
		return Profile{}, errors.New("Profile changed outside Mica. Move it aside or use the guide.")
	}
	return p, nil
}

// LaunchSteps prepares instructions for a validated, saved profile.
// No client receives the key used to connect to the Controller.
func (p Profile) LaunchSteps() []Step {
	const apps = `"$HOME/Library/Application Support/Mica Mesh/Apps/`
	if p.App == "codex" {
		return []Step{p.codexLaunch()}
	}
	if p.App == "llm" {
		prefix := "LLM_USER_PATH=" + apps + `llm" llm `
		name := llmName(p.Base)
		var steps []Step
		if strings.HasPrefix(p.Base, "https://") {
			steps = append(steps, Step{"Set the key once", "LLM stores the owner key in its dedicated keys.json. Skip if set.", prefix + "keys set " + name})
		}
		return append(steps, Step{"Start a chat", "Run in another terminal. LLM keeps its own history in this profile.", prefix + "chat -m " + name + "-" + p.Model})
	}
	// Recheck the selection so a copied launch command cannot silently
	// pick up a replacement profile. Keep the key in the subshell.
	hint := "Paste in zsh or Bash in an empty folder."
	start := "  aider --openai-api-key local"
	if strings.HasPrefix(p.Base, "https://") {
		hint += " Enter the owner key at the hidden prompt."
		start = keyPrompt + `
  AIDER_OPENAI_API_KEY="${mica_key:?}" aider`
	}
	command := fmt.Sprintf(`(
  file=%saider/mica-aider.env"
  grep -Fqx '%s' "$file" || exit 1
%s \
    --openai-api-base '%s' --env-file "$file"
)`, apps, p.header(), start, p.Base)
	return []Step{{"Start Aider Ask", hint, command}}
}
