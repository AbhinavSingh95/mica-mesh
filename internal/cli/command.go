package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/AbhinavSingh95/mica-mesh/internal/client"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/discovery"
	"github.com/AbhinavSingh95/mica-mesh/internal/doctor"
	"github.com/AbhinavSingh95/mica-mesh/internal/protocol"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"github.com/google/uuid"
)

type command struct {
	name, prompt        string
	baseURL, appName    string
	connectModel        string
	remoteDir           string
	sessionListen       string
	remoteAgent, login  bool
	rotate, revoke      bool
	cfg                 config.Config
	roles               config.Role
	assets              config.AssetFields
	yes, probe, verbose bool
	local, plain        bool
	doctorRole          doctor.Role
}

func parse(args []string) (command, error) {
	c := command{name: args[0]}
	if !slices.Contains([]string{"controller", "agent", "connect", "start", "status", "run", "setup", "doctor", "owner-key", "app-key", "invite", "revoke", "enrol", "usage"}, c.name) {
		return c, unknownCommand(c.name)
	}
	f := flag.NewFlagSet(c.name, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	if agentAction(args) == "background" {
		f.BoolVar(&c.login, "login", false, "start at login")
		args = append([]string{"agent"}, args[2:]...)
	}
	if c.name == "connect" {
		f.StringVar(&c.baseURL, "base-url", "", "Controller app base URL")
		test := f.String("test", "", "test one model ID")
		f.StringVar(&c.appName, "app", "", "preview client setup")
		f.StringVar(&c.connectModel, "model", "", "exact model ID for the app")
		if err := f.Parse(args[1:]); err != nil {
			return c, err
		}
		if f.NArg() != 0 {
			return c, errors.New("use --base-url for the app URL. See mica-mesh connect --help")
		}
		var empty string
		f.Visit(func(v *flag.Flag) {
			if v.Value.String() == "" {
				empty = v.Name
			}
		})
		if empty != "" {
			return c, fmt.Errorf("provide a value for --%s", empty)
		}
		if c.appName == "" && c.connectModel == "" {
			c.connectModel = *test
		} else if *test != "" || c.connectModel == "" || !slices.Contains([]string{"llm", "aider", "chat", "curl", "codex"}, c.appName) {
			return c, errors.New("use --app codex, llm, aider, chat or curl with --model ID. Run --test separately")
		}
		return c, nil
	}
	if c.name == "invite" || c.name == "revoke" || c.name == "enrol" {
		if err := f.Parse(args[1:]); err != nil {
			return c, err
		}
		if c.name == "enrol" && f.NArg() == 1 {
			c.prompt = f.Arg(0)
			return c, nil
		}
		if c.name != "enrol" && f.NArg() == 2 {
			c.remoteDir, c.prompt = f.Arg(0), f.Arg(1)
			return c, nil
		}
		return c, fmt.Errorf("see mica-mesh %s --help", c.name)
	}
	if c.name == "app-key" {
		f.BoolVar(&c.revoke, "revoke", false, "revoke a named app key")
		if err := f.Parse(args[1:]); err != nil {
			return c, err
		}
		if f.Arg(0) == "" || f.NArg() > 2 || (c.revoke || f.NArg() == 2) && f.Arg(1) == "" {
			return c, errors.New("see mica-mesh app-key --help")
		}
		c.remoteDir, c.appName = f.Arg(0), f.Arg(1)
		return c, nil
	}
	if c.name == "owner-key" || c.name == "usage" {
		if c.name == "owner-key" {
			f.BoolVar(&c.rotate, "rotate", false, "replace the owner key")
		}
		if err := f.Parse(args[1:]); err != nil {
			return c, err
		}
		if f.NArg() != 1 || f.Arg(0) == "" {
			return c, fmt.Errorf("see mica-mesh %s --help", c.name)
		}
		c.remoteDir = f.Arg(0)
		return c, nil
	}
	if c.name == "setup" {
		f.StringVar(&c.cfg.Model, "model", config.Default().Model, "release model ID")
		f.BoolVar(&c.yes, "yes", false, "prepare files without asking")
		if err := f.Parse(args[1:]); err != nil {
			return c, fmt.Errorf("%w; see mica-mesh setup --help", err)
		}
		if f.NArg() != 0 {
			return c, fmt.Errorf("unexpected argument %q; see mica-mesh setup --help", f.Arg(0))
		}
		return c, nil
	}
	values := config.Default()
	var path string
	var controllerRole, workerRole bool
	var doctorRole string
	f.StringVar(&path, "config", "", "configuration file")
	f.StringVar(&values.ControllerAddress, "controller-address", values.ControllerAddress, "controller HOST:PORT")
	f.StringVar(&values.ControllerListen, "controller-listen", values.ControllerListen, "controller bind address")
	f.StringVar(&values.WorkerListen, "worker-listen", values.WorkerListen, "worker bind address")
	f.StringVar(&values.HTTPListen, "http-listen", values.HTTPListen, "Controller application API address")
	f.StringVar(&values.AdvertiseAddress, "advertise-address", values.AdvertiseAddress, "local IPv4 address")
	f.StringVar(&values.RuntimeBinary, "runtime-binary", values.RuntimeBinary, "absolute llama-server path")
	f.StringVar(&values.ModelPath, "model-path", values.ModelPath, "absolute GGUF path")
	f.StringVar(&values.Model, "model", values.Model, "model ID")
	if c.name == "agent" || c.name == "start" || c.name == "doctor" {
		f.Func("context-tokens", "Agent context window", func(value string) error {
			tokens, err := strconv.Atoi(value)
			if err != nil || tokens <= 0 {
				return errors.New("use a positive token count or omit the flag for automatic selection")
			}
			values.ContextTokens = tokens
			return nil
		})
	}
	f.IntVar(&values.RuntimePort, "runtime-port", values.RuntimePort, "loopback runtime port")
	f.IntVar(&values.MaxOutputTokens, "max-output-tokens", values.MaxOutputTokens, "output limit")
	f.DurationVar(&values.Timeout, "timeout", values.Timeout, "total request budget")
	if c.name == "agent" {
		f.BoolVar(&values.MainsOnly, "mains-only", false, "serve only on mains power")
		f.BoolVar(&values.PauseOnUse, "pause-on-use", false, "serve after five idle minutes")
		f.BoolVar(&c.remoteAgent, "remote", false, "connect to the enrolled Controller")
	}
	if c.name == "controller" {
		f.StringVar(&c.sessionListen, "session-listen", "", "remote Agent session address")
		f.Func("remote", "serve HTTPS with credentials from DIR", func(dir string) error {
			if dir == "" {
				return errors.New("supply a Controller credential directory")
			}
			c.remoteDir = dir
			return nil
		})
	}
	if c.name == "doctor" {
		f.StringVar(&doctorRole, "role", "agent", "agent, controller, or client")
		f.BoolVar(&c.probe, "probe", false, "start and stop the Agent runtime")
		f.BoolVar(&c.verbose, "verbose", false, "show diagnostic details")
	}
	if c.name == "controller" || c.name == "agent" {
		f.BoolVar(&c.local, "local", false, "use loopback connections on this device")
		f.BoolVar(&c.plain, "plain", false, "run foreground services without prompts")
		controllerRole = c.name == "controller"
		workerRole = c.name == "agent"
	}
	if c.name == "start" {
		f.BoolVar(&controllerRole, "controller", false, "controller role")
		f.BoolVar(&workerRole, "worker", false, "worker role")
	}
	if err := f.Parse(args[1:]); err != nil {
		return c, fmt.Errorf("%w; see mica-mesh %s --help", err, c.name)
	}
	if c.name == "doctor" {
		c.doctorRole = doctor.Role(doctorRole)
		if c.doctorRole != doctor.Agent && c.doctorRole != doctor.Controller && c.doctorRole != doctor.Client {
			return c, errors.New("doctor --role must be agent, controller, or client")
		}
		if c.probe && c.doctorRole != doctor.Agent {
			return c, errors.New("doctor --probe requires --role agent")
		}
	}
	if c.name == "run" {
		if f.NArg() != 1 {
			return c, errors.New("run requires exactly one quoted prompt")
		}
		c.prompt = f.Arg(0)
	} else if f.NArg() != 0 {
		return c, fmt.Errorf("unexpected argument %q; see mica-mesh %s --help", f.Arg(0), c.name)
	}
	if controllerRole {
		c.roles |= config.RoleController
	}
	if workerRole {
		c.roles |= config.RoleWorker
	}
	if c.name == "start" && c.roles == 0 {
		return c, errors.New("start requires --controller or --worker")
	}
	required := false
	var lanFlag string
	f.Visit(func(v *flag.Flag) {
		switch v.Name {
		case "config":
			required = true
		case "controller-address", "worker-listen", "advertise-address":
			lanFlag = v.Name
		}
	})
	if c.remoteAgent && lanFlag != "" {
		return c, fmt.Errorf("--%s cannot be used with --remote. The Agent connects out to the Controller saved by /enrol", lanFlag)
	}
	if !required {
		home, err := os.UserHomeDir()
		if err != nil {
			return c, fmt.Errorf("find configuration home: %w", err)
		}
		path = filepath.Join(home, ".config", "mica-mesh", "config.json")
	}
	loaded, err := config.Load(path, required)
	if err != nil {
		return c, err
	}
	cfg := loaded.Config
	if values.ContextTokens != 0 && !workerRole && c.doctorRole != doctor.Agent {
		return c, errors.New("--context-tokens requires the Agent role")
	}
	if c.local {
		cfg.LocalDefaults(c.roles)
	}
	if c.sessionListen != "" && c.remoteDir == "" {
		return c, errors.New("--session-listen requires --remote DIR")
	}
	if c.remoteAgent {
		c.remoteDir, err = (setup.Layout{}).ManagedDataRoot()
		if err != nil {
			return c, err
		}
	}
	if c.remoteDir != "" && c.local {
		return c, errors.New("choose either --local or --remote")
	}
	if c.name == "controller" && c.remoteDir != "" && !loaded.ControllerListenSet {
		cfg.ControllerListen = "127.0.0.1:50051"
	}
	controllerTargetVisited := false
	f.Visit(func(v *flag.Flag) {
		switch v.Name {
		case "mains-only":
			cfg.MainsOnly = values.MainsOnly
		case "pause-on-use":
			cfg.PauseOnUse = values.PauseOnUse
		case "controller-address":
			controllerTargetVisited = true
			cfg.ControllerAddress = values.ControllerAddress
		case "controller-listen":
			cfg.ControllerListen = values.ControllerListen
		case "worker-listen":
			cfg.WorkerListen = values.WorkerListen
		case "http-listen":
			cfg.HTTPListen = values.HTTPListen
		case "advertise-address":
			cfg.AdvertiseAddress = values.AdvertiseAddress
		case "runtime-binary":
			loaded.Assets.RuntimeBinary = true
			cfg.RuntimeBinary = values.RuntimeBinary
		case "model-path":
			loaded.Assets.ModelPath = true
			cfg.ModelPath = values.ModelPath
		case "model":
			loaded.ModelSet = true
			cfg.Model = values.Model
			cfg.ContextTokens = 0
			if model, ok := config.LookupModel(cfg.Model); ok {
				cfg.ModelDescriptor = model.Model
			}
		case "runtime-port":
			cfg.RuntimePort = values.RuntimePort
		case "max-output-tokens":
			cfg.MaxOutputTokens = values.MaxOutputTokens
		case "timeout":
			cfg.Timeout = values.Timeout
		}
	})
	if values.ContextTokens != 0 {
		cfg.ContextTokens = values.ContextTokens
	}
	if c.local && c.roles == config.RoleWorker && cfg.ControllerAddress == "" {
		return c, errors.New("local Agent needs --controller-address 127.0.0.1:PORT")
	}
	if c.name == "controller" && controllerTargetVisited {
		return c, errors.New("Controller cannot use --controller-address; use it with Agent")
	}
	// The role picker can open a Controller even after starting in Agent.
	cfg.AgentModels = !loaded.ModelSet && (c.roles == config.RoleController || c.name == "agent")
	c.cfg = cfg
	c.assets = loaded.Assets
	// Worker asset validation follows managed resolution in Main.
	if c.name == "doctor" {
		return c, nil
	}
	return c, c.validate(cfg, c.roles&^config.RoleWorker)
}

func (c command) validate(cfg config.Config, roles config.Role) error {
	if c.local {
		return config.ValidateLocal(cfg, roles)
	}
	return config.Validate(cfg, roles)
}

// resolveWorkerConfig owns local managed resolution after argument parsing.
func resolveWorkerConfig(ctx context.Context, c command) (config.Config, error) {
	// Complete manual settings and explicit invalid paths need no bundle discovery.
	if c.assets.RuntimeBinary && c.assets.ModelPath ||
		c.assets.RuntimeBinary && !filepath.IsAbs(c.cfg.RuntimeBinary) ||
		c.assets.ModelPath && !filepath.IsAbs(c.cfg.ModelPath) {
		return c.cfg, c.validate(c.cfg, c.roles)
	}
	layout, err := (setup.Layout{}).Resolve(!c.assets.ModelPath)
	if err != nil {
		return c.cfg, err // Each Resolve error names its own recovery step.
	}
	cfg, _, err := setup.ResolveManaged(ctx, c.cfg, c.assets, layout)
	if err != nil {
		return cfg, err
	}
	return cfg, c.validate(cfg, c.roles)
}

// unknownCommand suggests the nearest command when the name looks like a typo.
func unknownCommand(name string) error {
	best, distance := "", 3 // Suggest only one or two edits away.
	for _, known := range []string{"controller", "agent", "connect", "setup", "doctor", "start", "status", "run", "version"} {
		if d := editDistance(name, known); d < distance {
			best, distance = known, d
		}
	}
	if best != "" {
		return fmt.Errorf("unknown command %q; did you mean %q? Use --help for usage", name, best)
	}
	return fmt.Errorf("unknown command %q; use --help for usage", name)
}

// editDistance counts single-byte insertions, deletions, substitutions and
// swaps of adjacent bytes, so "stauts" is one edit from "status".
func editDistance(a, b string) int {
	d := make([][]int, len(a)+1)
	for i := range d {
		d[i] = make([]int, len(b)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(a)][len(b)]
}

// explainController adds a recovery step when no Controller answered. Errors
// that the Controller sent keep their own text.
func explainController(err error) error {
	var unreachable *client.UnreachableError
	if !errors.As(err, &unreachable) {
		return err
	}
	next := "Check that the Controller runs, or set --controller-address HOST:PORT"
	if host, _, splitErr := net.SplitHostPort(unreachable.Address); splitErr == nil && !net.ParseIP(host).IsLoopback() {
		next += ". On another device, check LAN access and firewall settings"
	}
	return fmt.Errorf("%w. %s", err, next)
}

func resolveController(address string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) { return discovery.Resolve(ctx, address) }
}

func runInference(ctx context.Context, cfg config.Config, prompt string, stdout, stderr io.Writer, resolve func(context.Context) (string, error)) (err error) {
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	release, err := bindOutput(ctx, stdout, stderr)
	if err != nil {
		return err
	}
	id := uuid.NewString()
	begin := time.Now()
	firstText := "unknown"
	// On one terminal, or with 2>&1, the summary would continue the last line
	// of an answer without a final newline. Start it on a new line instead;
	// stdout keeps only the model text.
	shared, openLine := sharedOutput(stdout, stderr), false
	summaryPrefix := func() string {
		if shared && openLine {
			return "\n"
		}
		return ""
	}
	defer func() {
		cancel()
		release()
		err = explainController(err)
		if err != nil {
			finalDiagnostic(ctx, stderr, "%srequest_id=%s time_to_first_text=%s duration=%s error=%v\n", summaryPrefix(), id, firstText, time.Since(begin), err)
		}
	}()
	if len(prompt) > client.MaxPromptBytes {
		return fmt.Errorf("prompt exceeds %d bytes. Shorten it or use the application API", client.MaxPromptBytes)
	}
	req := client.PromptRequest(id, cfg.Model, prompt, cfg.MaxOutputTokens)
	if _, err := protocol.ValidateRequest(req, cfg.Model); err != nil {
		return err
	}
	target, err := resolve(ctx)
	if err != nil {
		return err
	}
	mesh, err := client.New(target)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, mesh.Close()) }()
	var finishReason, tokens string
	if err := mesh.Generate(ctx, req, func(event *meshv1.InferenceEvent) error {
		switch p := event.Payload.(type) {
		case *meshv1.InferenceEvent_Started:
			s := p.Started
			if _, err := fmt.Fprintf(stderr, "request_id=%s worker_id=%s worker_hostname=%q\n", id, s.WorkerId, s.WorkerHostname); err != nil {
				return fmt.Errorf("write diagnostics: %w", err)
			}
		case *meshv1.InferenceEvent_TextDelta:
			text := p.TextDelta.Text
			n, err := io.WriteString(stdout, text)
			if err != nil {
				return fmt.Errorf("write generated text: %w", err)
			}
			if n != len(text) {
				return io.ErrShortWrite
			}
			if text != "" {
				openLine = !strings.HasSuffix(text, "\n")
			}
			if firstText == "unknown" {
				firstText = time.Since(begin).String()
			}
		case *meshv1.InferenceEvent_Completed:
			// Keep only the value needed after final transport success.
			finishReason = p.Completed.FinishReason
			if n := p.Completed.OutputTokens; n != nil {
				tokens = fmt.Sprintf(" output_tokens=%d", *n)
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(stderr, "%srequest_id=%s time_to_first_text=%s duration=%s finish_reason=%s%s\n", summaryPrefix(), id, firstText, time.Since(begin), finishReason, tokens); err != nil {
		return fmt.Errorf("write completion diagnostics: %w", err)
	}
	return nil
}

// sharedOutput reports whether stdout and stderr reach the same file, such as
// one terminal.
func sharedOutput(stdout, stderr io.Writer) bool {
	out, ok := stdout.(*os.File)
	if !ok {
		return false
	}
	diag, ok := stderr.(*os.File)
	if !ok {
		return false
	}
	outInfo, err := out.Stat()
	if err != nil {
		return false
	}
	diagInfo, err := diag.Stat()
	return err == nil && os.SameFile(outInfo, diagInfo)
}

// bindOutput gives each invocation exclusive write/deadline ownership of supplied
// files. Caller writers must return promptly or cooperate with cancellation.
// Regular filesystem writes remain synchronous and cannot be hard-interrupted.
func bindOutput(ctx context.Context, writers ...io.Writer) (func(), error) {
	var files []*os.File
	for _, w := range writers {
		file, ok := w.(*os.File)
		if !ok {
			continue
		}
		info, err := file.Stat()
		if err != nil {
			return nil, err
		}
		if info.Mode().IsRegular() || isNullFile(info) {
			continue
		}
		if err := file.SetWriteDeadline(time.Time{}); err != nil {
			return nil, fmt.Errorf("output does not support cancellation: %w", err)
		}
		files = append(files, file)
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		for _, file := range files {
			_ = file.SetWriteDeadline(time.Now())
		}
	})
	return func() {
		if !stop() {
			<-done
		}
		for _, file := range files {
			_ = file.SetWriteDeadline(time.Time{})
		}
	}, nil
}

func clusterStatus(ctx context.Context, address string, stdout io.Writer) (err error) {
	return clusterStatusWithResolver(ctx, stdout, resolveController(address))
}
func clusterStatusWithResolver(ctx context.Context, stdout io.Writer, resolve func(context.Context) (string, error)) (err error) {
	target, err := resolve(ctx)
	if err != nil {
		return err
	}
	mesh, err := client.New(target)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, mesh.Close()) }()
	rpc, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	response, err := mesh.Status(rpc)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(stdout, "controller_id=%s\n", response.ControllerId); err != nil {
		return err
	}
	for _, row := range response.Workers {
		state := row.GetState()
		switch state {
		case meshv1.WorkerState_WORKER_STATE_STARTING, meshv1.WorkerState_WORKER_STATE_READY, meshv1.WorkerState_WORKER_STATE_BUSY, meshv1.WorkerState_WORKER_STATE_UNHEALTHY, meshv1.WorkerState_WORKER_STATE_UNAVAILABLE, meshv1.WorkerState_WORKER_STATE_PAUSED:
		default:
			state = meshv1.WorkerState_WORKER_STATE_UNAVAILABLE
		}
		if _, err := fmt.Fprintf(stdout, "worker_id=%q %s endpoint=%q state=%s runtime_state=%s active=%t active_request_id=%q reserved_request_id=%q capacity=%d model_id=%q context_tokens=%d runtime_version=%q heartbeat_age_ms=%d pause_reason=%q error=%q\n", row.GetWorkerId(), hardwareStatus(row.GetHardware()), row.GetEndpoint(), state, row.GetReport().GetRuntimeState(), row.GetReport().GetActive(), row.GetReport().GetActiveRequestId(), row.GetReservedRequestId(), row.GetCapacity(), row.GetModel().GetId(), row.GetModel().GetContextTokens(), row.GetRuntimeVersion(), row.GetHeartbeatAgeMilliseconds(), row.GetReport().GetPauseReason(), row.GetLastError()); err != nil {
			return err
		}
	}
	return nil
}

func isNullFile(info os.FileInfo) bool {
	if info.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	null, err := os.Stat("/dev/null")
	return err == nil && os.SameFile(info, null)
}

const finalDiagnosticBudget = 250 * time.Millisecond

// finalDiagnostic runs only after work cancellation and the original output
// callback have been joined. This detached cleanup writes once under a strict
// bound; a full/broken diagnostic destination never replaces the primary error.
// As with Main, regular filesystem writes and arbitrary writers must cooperate.
func finalDiagnostic(ctx context.Context, stderr io.Writer, format string, args ...any) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), finalDiagnosticBudget)
	defer cancel()
	release, err := bindOutput(cleanup, stderr)
	if err != nil {
		return
	}
	defer release()
	_, _ = fmt.Fprintf(stderr, format, args...)
}

func hardwareStatus(h *meshv1.HardwareInfo) string {
	if h == nil {
		h = &meshv1.HardwareInfo{}
	}
	cpu, gpu, cores, ram, vram, unified := "unknown", "unknown", "unknown", "unknown", "unknown", "unknown"
	if h.Cpu != nil {
		cpu = *h.Cpu
	}
	if h.Gpu != nil {
		gpu = *h.Gpu
	}
	if h.CpuCores != nil {
		cores = strconv.FormatUint(uint64(*h.CpuCores), 10)
	}
	if h.RamBytes != nil {
		ram = strconv.FormatUint(*h.RamBytes, 10)
	}
	if h.GpuMemoryBytes != nil {
		vram = strconv.FormatUint(*h.GpuMemoryBytes, 10)
	}
	if h.UnifiedMemory != nil {
		unified = strconv.FormatBool(*h.UnifiedMemory)
	}
	return fmt.Sprintf("hostname=%q architecture=%q cpu=%q cpu_cores=%s ram_bytes=%s gpu=%q dedicated_gpu_memory_bytes=%s unified_memory=%s", h.Hostname, h.Architecture, cpu, cores, ram, gpu, vram, unified)
}
