// Package config loads shared defaults and validates configuration after CLI overrides.
package config

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/AbhinavSingh95/mica-mesh/internal/runtime"
	"golang.org/x/sys/unix"
)

// Config contains command settings, with roles supplied separately by start flags.
// Timeout's file representation is a duration string, decoded by Load.
type Config struct {
	AgentModels       bool          `json:"-"` // Local/LAN Controller accepts the release models advertised by Agents.
	MainsOnly         bool          `json:"mains_only,omitempty"`
	PauseOnUse        bool          `json:"pause_on_use,omitempty"`
	ControllerAddress string        `json:"controller_address"`
	ControllerListen  string        `json:"controller_listen"`
	WorkerListen      string        `json:"worker_listen"`
	HTTPListen        string        `json:"http_listen"` // Controller application API.
	AdvertiseAddress  string        `json:"advertise_address"`
	RuntimeBinary     string        `json:"runtime_binary"`
	ModelPath         string        `json:"model_path"`
	Model             string        `json:"model"`
	RuntimePort       int           `json:"runtime_port"`
	MaxOutputTokens   int           `json:"max_output_tokens"`
	Timeout           time.Duration `json:"-"`
	ContextTokens     int           `json:"-"` // Agent override. Zero selects automatically.
	ModelDescriptor   runtime.Model `json:"model_descriptor"`
}

// Role is a set of process roles. Client commands use RoleNone; start requires a role.
type Role uint8

const (
	RoleNone       Role = 0
	RoleController Role = 1 << 0
	RoleWorker     Role = 1 << 1
)

// Default returns independent defaults for the demo model.
func Default() Config {
	model := ReleaseModels()[0].Model
	return Config{
		ControllerListen: "0.0.0.0:50051", WorkerListen: "0.0.0.0:50052", HTTPListen: "127.0.0.1:8081",
		RuntimePort: 8080, Model: model.ID,
		MaxOutputTokens: 128, Timeout: 300 * time.Second,
		ModelDescriptor: model,
	}
}

// LocalDefaults selects the standard connection settings for a same-Mac session.
// Explicit CLI flags can override these settings before ValidateLocal.
func (c *Config) LocalDefaults(role Role) {
	c.ControllerListen = "127.0.0.1:50051"
	c.WorkerListen = "127.0.0.1:50052"
	c.HTTPListen = "127.0.0.1:8081"
	c.AdvertiseAddress = ""
	c.ControllerAddress = ""
	if role == RoleWorker {
		c.ControllerAddress = c.ControllerListen
	}
}

// This fixed schema needs little space; bound input before parsing to 64 KiB.
const maxConfigBytes = 64 * 1024

// AssetFields records explicit asset settings, including empty values.
type AssetFields struct{ RuntimeBinary, ModelPath bool }

// Loaded distinguishes explicit settings from defaults that depend on the role.
type Loaded struct {
	Config              Config
	Assets              AssetFields
	ControllerListenSet bool
	ModelSet            bool
}

// Load overlays strictly typed JSON onto defaults. Only a missing optional file
// is ignored. Semantic validation is deferred until explicitly visited CLI flags
// have been applied, so typed file values (including zero) can be overridden.
func Load(path string, required bool) (Loaded, error) {
	cfg := Default()
	// Nonblocking open lets descriptor validation reject FIFOs without waiting
	// for another process. Inspect the opened file to avoid a path-check race.
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		if !required && errors.Is(err, os.ErrNotExist) {
			return Loaded{Config: cfg}, nil
		}
		return Loaded{}, fmt.Errorf("read configuration %q: %w", path, err)
	}
	info, readErr := file.Stat()
	if readErr == nil && !info.Mode().IsRegular() {
		readErr = errors.New("configuration must be a regular file; select a JSON file")
	}
	var data []byte
	if readErr == nil {
		data, readErr = io.ReadAll(io.LimitReader(file, maxConfigBytes+1))
	}
	if err := errors.Join(readErr, file.Close()); err != nil {
		return Loaded{}, fmt.Errorf("read configuration %q: %w", path, err)
	}
	if len(data) > maxConfigBytes {
		return Loaded{}, fmt.Errorf("configuration %q exceeds the 64 KiB input limit", path)
	}
	// encoding/json accepts null for scalar fields without changing their value;
	// reject it explicitly so a mistyped setting cannot silently retain a default.
	var loaded Loaded
	var hasDescriptor bool
	if err := scanConfig(data, &loaded, &hasDescriptor); err != nil {
		return Loaded{}, fmt.Errorf("decode configuration %q: %w", path, err)
	}
	decoded := struct {
		*Config
		Timeout string `json:"timeout"`
	}{Config: &cfg, Timeout: cfg.Timeout.String()}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decoded); err != nil {
		return Loaded{}, fmt.Errorf("decode configuration %q: %w", path, err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		if err == nil {
			err = errors.New("trailing JSON value")
		}
		return Loaded{}, fmt.Errorf("decode configuration %q: %w", path, err)
	}
	if entry, ok := LookupModel(cfg.Model); ok {
		if !hasDescriptor {
			cfg.ModelDescriptor = entry.Model
		} else if cfg.ModelDescriptor == entry.Model && len(entry.LargerContexts) > 0 {
			// A supplied descriptor pins its window even when it matches the base size.
			cfg.ContextTokens = entry.ContextTokens
		}
	}
	cfg.Timeout, err = time.ParseDuration(decoded.Timeout)
	if err != nil {
		return Loaded{}, fmt.Errorf("decode configuration %q timeout: %w", path, err)
	}
	loaded.Config = cfg
	return loaded, nil
}

// Scan tokens for top-level presence and null values. A map would discard null
// in an earlier duplicate member. Nested keys must not mark asset presence.
func scanConfig(data []byte, loaded *Loaded, hasDescriptor *bool) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	if token != json.Delim('{') {
		return errors.New("configuration must be an object")
	}
	depth, key := 1, true
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if token == nil {
			return errors.New("configuration values must not be null")
		}
		if depth == 1 && key {
			if name, ok := token.(string); ok {
				// Match encoding/json's accepted case variants at the top level.
				switch {
				case strings.EqualFold(name, "controller_listen"):
					loaded.ControllerListenSet = true
				case strings.EqualFold(name, "runtime_binary"):
					loaded.Assets.RuntimeBinary = true
				case strings.EqualFold(name, "model"):
					loaded.ModelSet = true
				case strings.EqualFold(name, "model_descriptor"):
					loaded.ModelSet = true
					*hasDescriptor = true
				case strings.EqualFold(name, "model_path"):
					loaded.Assets.ModelPath = true
				}
				key = false
				continue
			}
		}
		if delimiter, ok := token.(json.Delim); ok {
			switch delimiter {
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 1 {
					key = true
				}
			}
		} else if depth == 1 {
			key = true
		}
	}
}

// Validate checks product constraints and role conflicts after overrides. It
// does not inspect local files or bind ports: worker startup owns those checks,
// so missing artifacts can produce a visible unhealthy worker.
func Validate(cfg Config, roles Role) error {
	return validate(cfg, roles, false)
}

// ValidateLocal applies loopback policy. Only listener ports may be zero.
// As in Validate, zero roles checks common settings before asset resolution.
func ValidateLocal(cfg Config, roles Role) error {
	if roles != 0 && roles != RoleController && roles != RoleWorker {
		return errors.New("local mode requires one Controller or Agent role")
	}
	return validate(cfg, roles, true)
}

func validate(cfg Config, roles Role, local bool) error {
	for _, setting := range []struct {
		name, address string
	}{
		{"controller_listen", cfg.ControllerListen},
		{"worker_listen", cfg.WorkerListen},
		{"http_listen", cfg.HTTPListen},
	} {
		var err error
		if local {
			err = validateLoopback(setting.address, true)
		} else {
			err = validateAddress(setting.address, false)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", setting.name, err)
		}
	}
	if local && roles == RoleWorker && cfg.ControllerAddress == "" {
		return errors.New("local Agent needs --controller-address 127.0.0.1:PORT")
	}
	if cfg.ControllerAddress != "" {
		var err error
		if local {
			err = validateLoopback(cfg.ControllerAddress, false)
		} else {
			err = validateAddress(cfg.ControllerAddress, true)
		}
		if err != nil {
			return fmt.Errorf("controller_address: %w", err)
		}
	}
	if cfg.AdvertiseAddress != "" {
		ip := net.ParseIP(cfg.AdvertiseAddress)
		if local && (ip.To4() == nil || !ip.IsLoopback()) {
			return errors.New("--local requires a concrete loopback advertise address; use 127.0.0.1")
		}
		if ip == nil || ip.To4() == nil || ip.IsUnspecified() || ip.IsMulticast() {
			return errors.New("advertise_address must be a concrete IPv4 address")
		}
	}
	if cfg.RuntimePort < 1 || cfg.RuntimePort > 65535 {
		return errors.New("runtime_port must be between 1 and 65535")
	}
	if cfg.Model == "" {
		return errors.New("model must not be empty")
	}
	if cfg.MaxOutputTokens < 1 || cfg.MaxOutputTokens > runtime.MaxOutputTokens {
		return fmt.Errorf("max_output_tokens must be between 1 and %d", runtime.MaxOutputTokens)
	}
	if cfg.Timeout <= 0 || cfg.Timeout > 300*time.Second {
		return errors.New("timeout must be positive and at most 300s")
	}
	if cfg.ModelDescriptor.ID == "" {
		return errors.New("model_descriptor.id must not be empty")
	}
	digest, err := hex.DecodeString(cfg.ModelDescriptor.SHA256)
	if err != nil || len(digest) != 32 {
		return errors.New("model_descriptor.sha256 must be a 64-digit hexadecimal SHA-256 digest")
	}
	// The wire descriptor uses uint32: reject narrowing instead of truncating.
	if cfg.ModelDescriptor.ContextTokens < 1 || uint64(cfg.ModelDescriptor.ContextTokens) > 1<<32-1 {
		return errors.New("model_descriptor.context_tokens must be between 1 and 4294967295")
	}
	if cfg.ContextTokens != 0 {
		entry, ok := LookupModel(cfg.Model)
		if !ok || entry.Model != cfg.ModelDescriptor {
			return errors.New("--context-tokens requires a release model. Set the context in the manual descriptor instead")
		}
		if _, ok := entry.Context(cfg.ContextTokens); !ok {
			return fmt.Errorf("%s does not support %d context tokens. Omit --context-tokens for automatic selection", entry.Name, cfg.ContextTokens)
		}
	}
	if roles&RoleController != 0 && cfg.ControllerAddress != "" {
		return errors.New("controller role cannot use controller_address")
	}
	if roles&RoleWorker != 0 {
		if !filepath.IsAbs(cfg.RuntimeBinary) {
			return errors.New("worker runtime_binary must be an absolute path")
		}
		if !filepath.IsAbs(cfg.ModelPath) {
			return errors.New("worker model_path must be an absolute path")
		}
	}
	return nil
}

func validateAddress(address string, requireHost bool) error {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("must be HOST:PORT: %w", err)
	}
	if requireHost && host == "" {
		return errors.New("host must not be empty")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return errors.New("port must be between 1 and 65535")
	}
	return nil
}

func validateLoopback(address string, listener bool) error {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("--local requires IPv4 loopback HOST:PORT: %w", err)
	}
	ip := net.ParseIP(host)
	if ip.To4() == nil || !ip.IsLoopback() {
		return errors.New("--local requires a concrete IPv4 loopback address; use 127.0.0.1")
	}
	port, err := strconv.Atoi(portText)
	minimum := 1
	if listener {
		minimum = 0
	}
	if err != nil || port < minimum || port > 65535 {
		return fmt.Errorf("port must be between %d and 65535", minimum)
	}
	return nil
}
