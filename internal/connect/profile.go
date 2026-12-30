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

// Title identifies an app with a saved profile.
func (p Profile) Title() string {
	switch p.App {
	case "codex":
		return "Codex CLI"
	case "aider":
		return "Aider Ask"
	case "llm":
		return "LLM"
	}
	return p.App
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
		name := p.LLMKeyName()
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

// LLMKeyName scopes LLM's native key alias to the saved Controller.
func (p Profile) LLMKeyName() string { return llmName(p.Base) }

// ReadyCapacity returns the matching pool. Discovery does not reserve an Agent.
func (p Profile) ReadyCapacity(models []Model) (*Capacity, error) {
	for _, m := range models {
		if m.ID != p.Model {
			continue
		}
		switch {
		case p.App == "codex" && !m.ResponseTools:
			return nil, errors.New("Codex needs function calls. Check the Controller version.")
		case m.Context < p.Context:
			return nil, fmt.Errorf("Codex needs %dK context. Start an Agent with that window.", p.Context/1024)
		case m.Capacity == nil:
			return nil, errors.New("Cannot check Agent availability. Update the Controller.")
		case m.Capacity.ReadyContext >= p.Context && m.Capacity.Ready > 0:
			return m.Capacity, nil
		case m.Capacity.Busy > 0:
			return nil, errors.New("All matching Agents are busy.")
		}
		break
	}
	return nil, errors.New("Model offline. Start an Agent with this model.")
}

// ReadyAlternatives keeps the saved app and Controller. Codex can only
// reduce its context to a supported size available on the same model.
func (p Profile) ReadyAlternatives(models []Model) []Profile {
	var options []Profile
	for _, m := range models {
		if m.Capacity == nil || m.Capacity.Ready == 0 {
			continue
		}
		next := p
		if p.App == "codex" {
			if m.ID != p.Model || !m.ResponseTools || m.Capacity.ReadyContext >= p.Context {
				continue
			}
			next.Context = m.Capacity.ReadyContext
			if _, err := next.Content(); err != nil {
				continue
			}
		} else {
			if m.ID == p.Model || !appModel.MatchString(m.ID) {
				continue
			}
			next.Model = m.ID
		}
		options = append(options, next)
	}
	return options
}
