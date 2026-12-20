// Package cli implements the command-line interface.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/AbhinavSingh95/mica-mesh/internal/app"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/protocol"
	"github.com/AbhinavSingh95/mica-mesh/internal/remote"
	"github.com/AbhinavSingh95/mica-mesh/internal/setup"
)

// Main returns a process exit status. The caller owns signals and supplies their
// cancellation through ctx for the full descriptor lifetime. Consent input must
// report terminal identity through IsTerminal and support read deadlines, or be
// a prompt/cooperative test reader. Unread commands never inspect stdin. It never closes
// supplied writers. Writers must cooperate with cancellation or return promptly;
// supplied files must support deadlines unless regular or the actual null device,
// with exclusive ownership
// of writes/deadlines for the call. File deadlines are cleared before return.
func Main(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	args, _, verbose, help, commonErr := commonFlags(args)
	if commonErr != nil {
		finalDiagnostic(ctx, stderr, "mica-mesh: %v\n", commonErr)
		return 1
	}
	ctx, cancelInvocation := context.WithCancel(ctx)
	defer cancelInvocation()
	if len(args) == 0 || len(args) == 1 && help || len(args) > 0 && args[0] == "ui" && help {
		return writeText(ctx, stdout, stderr, usage)
	}
	if args[0] == "version" || args[0] == "--version" {
		if help {
			return writeText(ctx, stdout, stderr, commandHelp("version"))
		}
		if len(args) > 1 {
			finalDiagnostic(ctx, stderr, "mica-mesh: version takes no options\n")
			return 1
		}
		return writeText(ctx, stdout, stderr, versionText())
	}
	c, err := parse(args)
	c.verbose = c.verbose || verbose
	if errors.Is(err, flag.ErrHelp) {
		return writeText(ctx, stdout, stderr, commandHelp(c.name))
	}
	if err == nil && c.roles&config.RoleWorker != 0 {
		c.cfg, err = resolveWorkerConfig(ctx, c)
	}
	if err == nil && c.name == "run" {
		if err := runInference(ctx, c.cfg, c.prompt, stdout, stderr, resolveController(c.cfg.ControllerAddress)); err != nil {
			return 1
		}
		return 0
	}
	if c.name == "status" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}
	release, bindErr := bindOutput(ctx, stdout, stderr)
	if bindErr != nil {
		return 1
	}
	if err == nil {
		switch c.name {
		case "invite":
			_, err = remote.Origin(c.prompt)
			if err == nil {
				var token, id string
				token, id, err = remote.Invite(c.remoteDir)
				if err == nil {
					_, err = fmt.Fprintf(stderr, "Agent enrolment ID %s\n", id)
				}
				if err == nil {
					_, err = fmt.Fprintf(stdout, "%s#%s\n", c.prompt, token)
				}
			}
		case "revoke":
			err = remote.Revoke(c.remoteDir, c.prompt)
		case "enrol":
			var dir string
			dir, err = (setup.Layout{}).ManagedDataRoot()
			if err == nil {
				err = remote.EnrolFile(ctx, c.prompt, dir)
			}
			if err == nil {
				_, err = fmt.Fprintln(stderr, "Credential saved. Run mica-mesh agent --remote, then /setup and /start.")
			}
		case "usage":
			var data []byte
			data, err = remote.UsageReport(c.remoteDir)
			if err == nil {
				_, err = stdout.Write(data)
			}
		case "owner-key":
			var key string
			key, err = remote.IssueOwnerKey(c.remoteDir, c.rotate)
			if err == nil {
				_, err = fmt.Fprintln(stdout, key)
			}
		case "setup":
			err = runSetup(ctx, c.cfg.Model, c.yes, stdin, stderr)
		case "doctor":
			err = runDoctor(ctx, c, stderr)
		case "start":
			err = app.Run(ctx, c.cfg, c.roles)
		case "controller", "agent":
			network := app.LAN
			if c.remoteDir != "" {
				network = app.Remote
			} else if c.local {
				network = app.Local
			} else {
				listener := c.cfg.ControllerListen
				if c.roles == config.RoleWorker {
					listener = c.cfg.WorkerListen
				}
				_, err = fmt.Fprintf(stderr, "%s listens on %s. Devices on your LAN can connect.\n", c.name, listener)
			}
			if err == nil {
				var process *app.Process
				process, err = app.Start(ctx, c.cfg, c.roles, app.Options{Network: network, RemoteDir: c.remoteDir, SessionListen: c.sessionListen})
				if err == nil {
					err = process.Wait()
				}
			}
		case "status":
			err = explainController(clusterStatus(ctx, c.cfg.ControllerAddress, stdout))
		}
	}
	if err != nil {
		cancelInvocation()
	}
	release()
	if err != nil {
		finalDiagnostic(ctx, stderr, "mica-mesh: %v\n", err)
		return 1
	}
	return 0
}

// writeText prints help or version text to stdout. A failed write is reported
// on stderr and fails the invocation.
func writeText(ctx context.Context, stdout, stderr io.Writer, text string) int {
	release, err := bindOutput(ctx, stdout, stderr)
	if err != nil {
		return 1
	}
	_, err = fmt.Fprint(stdout, text)
	release()
	if err != nil {
		finalDiagnostic(ctx, stderr, "mica-mesh: write help: %v\n", err)
		return 1
	}
	return 0
}

// versionText names the installed product version and the protocol major.
// Two devices can work together only when their protocol majors match.
func versionText() string {
	version := setup.InstalledVersion()
	if version == "" {
		version = "development"
	}
	return fmt.Sprintf("mica-mesh %s (protocol %d)\n", version, protocol.Major)
}

const usage = `mica-mesh — private inference mesh

Usage:
  mica-mesh                 Open the guided role picker (also: mica-mesh ui)
  mica-mesh controller      Run the Controller
  mica-mesh agent           Run an Agent
  mica-mesh owner-key DIR   Issue the remote Controller owner key
  mica-mesh invite          Create a one-time Agent invitation
  mica-mesh enrol FILE      Enrol this Agent with its Controller
  mica-mesh revoke          Withdraw an invitation or revoke an Agent
  mica-mesh usage DIR       Print private aggregate usage as JSON
  mica-mesh setup           Prepare the Agent model files
  mica-mesh doctor          Check local files and ports
  mica-mesh status          Show the Agents of a Controller
  mica-mesh run "PROMPT"    Send one prompt; the answer goes to stdout
  mica-mesh start           Run services without the guided screen
  mica-mesh version         Show the version and protocol

Run one role in each terminal. Use --plain for foreground services.
Agent opens stopped. Choose a model and a connection. Review the settings.
Press Enter for /setup and S for /start.
Each Controller prompt is a new request. History is not model context.

Try it on one device:
  mica-mesh controller --local     # terminal 1
  mica-mesh agent --local          # terminal 2

Use mica-mesh COMMAND --help for its options and examples.
`

// option is one help line and the space-separated commands it applies to.
// Every command except setup parses every configuration flag; help lists only
// the flags that change that command's behavior.
type option struct{ flag, text, commands string }

var options = []option{
	{"--local", "Use loopback addresses on this device", "controller agent"},
	{"--mains-only", "Serve only on mains power", "agent"},
	{"--pause-on-use", "Serve after five minutes without user input", "agent"},
	{"--remote", "Connect to the enrolled remote Controller", "agent"},
	{"--session-listen HOST:PORT", "Remote Agent listener (default HTTPS host, port 5443)", "controller"},
	{"--remote DIR", "Serve HTTPS with credentials from DIR (use --plain)", "controller"},
	{"--rotate", "Replace the owner key. Restart the Controller to apply", "owner-key"},
	{"--plain", "Run without the guided screen", "controller agent"},
	{"--controller", "Run the Controller service", "start"},
	{"--worker", "Run the Agent service", "start"},
	{"--controller-address HOST:PORT", "Controller to use (default: LAN discovery)", "agent start status run doctor"},
	{"--controller-listen HOST:PORT", "Controller listener (LAN 0.0.0.0:50051, local or remote 127.0.0.1:50051)", "controller start doctor"},
	{"--http-listen HOST:PORT", "Application API (default 127.0.0.1:8081)", "controller start doctor"},
	{"--worker-listen HOST:PORT", "Agent listener (default 0.0.0.0:50052)", "agent start doctor"},
	{"--advertise-address IPv4", "LAN IPv4 address to announce", "controller agent start doctor"},
	{"--runtime-binary PATH", "llama-server path (default: installed)", "agent start doctor"},
	{"--model-path PATH", "GGUF model path (default: managed)", "agent start doctor"},
	{"--context-tokens N", "Agent context in tokens (default automatic)", "agent start doctor"},
	{"--runtime-port PORT", "Loopback runtime port (default 8080)", "agent start doctor"},
	{"--model ID", "Limit local or LAN Agents to this model", "controller"},
	{"--model ID", "Model ID to serve or request", "agent start run doctor setup"},
	{"--max-output-tokens N", "Output limit, 1–512 (default 128)", "controller run"},
	{"--timeout DURATION", "Budget per prompt, up to 300s (default 300s)", "controller run"},
	{"--role agent|controller|client", "Role to check (default agent)", "doctor"},
	{"--probe", "Start and stop the Agent runtime once", "doctor"},
	{"--yes", "Prepare files without asking (scripts)", "setup"},
	{"--config PATH", "JSON config (~/.config/mica-mesh/config.json)", "controller agent start status run doctor"},
	{"--verbose", "Show check details", "doctor"},
	{"-h, --help", "Show this help", "controller agent start status run doctor setup version owner-key enrol invite revoke usage"},
}

var commandSummaries = map[string]string{
	"usage":     "Usage: mica-mesh usage DIR\n\nPrint aggregate counts from the Controller. Redirect stdout to export them.\n",
	"invite":    "Usage: mica-mesh invite DIR HTTPS_ORIGIN\n\nIssue a ten-minute Agent invitation. Transfer it privately.\n",
	"enrol":     "Usage: mica-mesh enrol INVITATION_FILE\n\nSave this Mac's remote Agent credential. The runtime stays stopped.\n",
	"revoke":    "Usage: mica-mesh revoke DIR ENROLMENT_ID\n\nWithdraw an invitation or invalidate an Agent credential.\n",
	"owner-key": "Usage: mica-mesh owner-key [--rotate] DIR\n\nPrint the new owner API key once. Store it privately.\n",
	"controller": `Usage: mica-mesh controller [--local] [--plain] [options]

Choose local or LAN access. Agents provide the models.
Use --local to start immediately on this device. Press L to confirm LAN access.
Use /agents for connection details and /api for app settings.
--plain runs a foreground service. Use run to send prompts.
`,
	"agent": `Usage: mica-mesh agent [--local | --remote] [--plain] [options]

Run an Agent. Guided setup starts with the Agent stopped.
Choose a model, choose where the Controller runs, then review your choices.
Use the arrow keys and Enter. Press Esc to go back.
Use --local or --remote to open the workspace directly.
For a remote Controller, use /enrol once with the owner's invitation file.
At review, press D for file details if setup needs your approval.
Y prepares the model. S starts serving.
With a remote Controller, press A for API details.
In the workspace, M changes the model. /setup prepares it. /stop keeps it.
Use /status to see the model ID and recent request activity.
At model selection, P or /profile saves a local profile to estimate memory fit.
--plain serves prepared files in the foreground. It never downloads.
`,
	"setup": `Usage: mica-mesh setup [--model ID] [--yes]

Prepare one release model in your managed data folder. Setup reuses a
verified file and downloads only a missing file.
Use the same --model ID when starting the Agent.
`,
	"doctor": `Usage: mica-mesh doctor [--role agent|controller|client] [--probe] [options]

Check local files, ports and configuration. No Controller connection is tested.
`,
	"start": `Usage: mica-mesh start --controller [--worker] [options]
       mica-mesh start --worker [--controller-address HOST:PORT] [options]

Run services in the foreground without the guided screen or prompts.
`,
	"status": `Usage: mica-mesh status [--controller-address HOST:PORT] [options]

Print the Controller ID and one key=value line per Agent to stdout.
`,
	"run": `Usage: mica-mesh run [--controller-address HOST:PORT] [options] "PROMPT"

Send one independent prompt. Generated text goes to stdout as it arrives.
Request details go to stderr as key=value lines. Use -- before a prompt
that starts with a dash.
`,
	"version": `Usage: mica-mesh version

Print the installed version and the protocol major to stdout. Two devices
work together only when their protocol majors match.
`,
}

var examples = map[string]string{
	"usage":      "mica-mesh usage /var/lib/mica-mesh > counts.json",
	"invite":     "umask 077\nmica-mesh invite /var/lib/mica-mesh https://mesh.example.org:8443 > invitation",
	"enrol":      "mica-mesh enrol invitation",
	"revoke":     "mica-mesh revoke /var/lib/mica-mesh ENROLMENT_ID",
	"owner-key":  "mica-mesh owner-key /var/lib/mica-mesh",
	"controller": "mica-mesh controller --local\nmica-mesh controller --http-listen 127.0.0.1:9000",
	"agent":      "mica-mesh agent --local\nmica-mesh agent --controller-address 192.168.1.20:50051",
	"setup":      "mica-mesh setup\nmica-mesh setup --yes",
	"doctor":     "mica-mesh doctor\nmica-mesh doctor --role controller\nmica-mesh doctor --probe",
	"start":      "mica-mesh start --worker --controller-address 192.168.1.20:50051",
	"status":     "mica-mesh status --controller-address 127.0.0.1:50051",
	"run":        "mica-mesh run \"Name three uses for a mesh.\"\nmica-mesh run --controller-address 127.0.0.1:50051 \"Hello\" > answer.txt",
	"version":    "mica-mesh version",
}

func commandHelp(name string) string {
	summary, ok := commandSummaries[name]
	if !ok {
		return usage
	}
	text := summary + "\nOptions:\n"
	for _, o := range options {
		if slices.Contains(strings.Fields(o.commands), name) {
			text += fmt.Sprintf("  %-30s  %s\n", o.flag, o.text)
		}
	}
	if name == "setup" || name == "agent" {
		text += "\nRelease models (first is the default):\n"
		for _, model := range config.ReleaseModels() {
			text += fmt.Sprintf("  %-32s  %s · %s · %d", model.ID, model.Purpose, setup.FormatModelSize(model.Size), model.ContextTokens)
			for _, size := range model.LargerContexts {
				text += fmt.Sprintf("/%d", size.Tokens)
			}
			text += " tokens\n"
		}
	}
	text += "\nExamples:\n"
	for _, line := range strings.Split(examples[name], "\n") {
		text += "  " + line + "\n"
	}
	return text
}
