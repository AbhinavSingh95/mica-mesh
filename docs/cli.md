# Command reference

This reference is for operators and script authors. It lists each `mica-mesh` command and option, the configuration file, the output streams and exit codes, and the guided slash commands and keys. For a first run, see [get started](getting-started.md).

## Synopsis

```text
mica-mesh                 Open the guided role picker (also: mica-mesh ui)
mica-mesh controller      Run the Controller
mica-mesh agent           Set up an Agent or manage the background Agent
mica-mesh connect         Configure apps and test models
mica-mesh open APP        Start Codex, LLM or Aider Ask
mica-mesh owner-key DIR   Issue the owner API key
mica-mesh app-key DIR     List, issue or revoke remote app keys
mica-mesh invite DIR URL  Create a private Agent invitation
mica-mesh enrol FILE      Save the remote Agent credential
mica-mesh revoke DIR ID   Withdraw an invitation or revoke an Agent
mica-mesh usage DIR       Print local aggregate usage
mica-mesh setup           Prepare the Agent model files
mica-mesh doctor          Check local files and ports
mica-mesh status          Show the Agents of a Controller
mica-mesh run "PROMPT"    Send one prompt; the answer goes to stdout
mica-mesh start           Run services without the guided screen
mica-mesh version         Show the version and protocol
```

Run `mica-mesh --help`, `mica-mesh help`, or `mica-mesh COMMAND --help` to see the help text. A mistyped command suggests the nearest command. An invalid option tells you which `--help` to read.

## Guided and plain modes

Mica Mesh runs in one of two modes:

- **Guided mode** shows a full-screen interface in the terminal. It is the main way to set up and operate a role.
- **Plain mode** writes ordinary text output. Use it for scripts, pipes and services.

Guided mode starts only when all of these conditions are true:

- The command is empty, `ui`, `controller`, `agent`, `connect` or `open APP`.
- Standard input, standard output and standard error are all terminals.
- The `TERM` environment variable is not `dumb`.
- You did not give `--plain`.

`mica-mesh ui` and `mica-mesh open APP` require an interactive terminal. Both reject `--plain`. Other commands use plain mode when the conditions above do not hold. In plain mode with no command, Mica Mesh prints help and exits with status 0.

`--plain` and `--verbose` are common switches. You can put them before or after the command name.

## Guided entry points

| Command | What opens |
| --- | --- |
| `mica-mesh` or `mica-mesh ui` | The role picker, with two choices: **Controller** and **Agent**. The picker reads only the default configuration file. |
| `mica-mesh connect` | Choose a Controller, set up an app or test a model. |
| `mica-mesh open codex` | Set up or start [Codex CLI](#codex-cli) in the current directory. |
| `mica-mesh open llm` | Start [LLM chat](#save-a-profile) with a separate history. |
| `mica-mesh open aider` | Start [Aider Ask](#save-a-profile) in a private folder with Git off. |
| `mica-mesh controller` | Choose who can connect to the Controller. |
| `mica-mesh controller --local` | Start the Controller immediately on this device. |
| `mica-mesh agent` | Open Agent setup. Choose a model, choose where the Controller runs, then review the settings. |
| `mica-mesh agent --local` | Open the stopped workspace for a Controller on this Mac. |
| `mica-mesh agent --remote` | Open the stopped [remote workspace](#remote-agent-controls). Enrol once, then use `/start` to connect out to your Controller. |

The role picker opens the same setup as each command without options. Use the arrow keys and **Enter**. Press **Esc** to go back.

At **Controller access**, press **Enter** on **This device only** to start. For [Private LAN](getting-started.md#use-two-macs-on-a-lan), select a private address and press **L**. Press **P** for pairing and **I** to invite an Agent. Open LAN is unencrypted and accepts unverified peers. Use `/privacy` to review access and `/api` for app settings.

Agents choose the models to serve. The Controller lists each verified model once. If you need a specific model, set `--model ID` or configure `model` and its descriptor. This restricts the local or LAN Controller to that model. Controller options such as `--http-listen` skip the access choice and go to LAN confirmation unless you specify `--local`.

The Controller shows the model and state of each connected Agent. Press **A** for membership details, **U** for usage or **L** for logs. Use `connect` in another terminal to test the API.

If a [background Agent](#background-agent) exists, guided Agent opens its controls. Stop that Agent before you change its settings. Otherwise, Agent options open the stopped workspace directly. Setup skips model selection if your configuration supplies a model file.

At **Review setup**, a remote Agent can ask for an invitation. Once you choose the connection and have access, the Agent checks the local setup record. It stays stopped.

| What you see | What to do |
| --- | --- |
| **Join a Controller** | Press **Enter** and provide the invitation file from the owner. |
| **Download needed** | Press **D** to review the size, source and destination. Press **Esc** to return and **Y** to approve the download. |
| **Local copy found** | Press **Y** to verify the copy for this version. The Agent downloads a model only if the file is missing. |
| **Prepared** | Press **S** to serve in this terminal, **B** to review background serving when available, or **V** to test startup. |

Both roles use the same loopback policy for **This device only** as for `--local`. On this build, only **L** confirms LAN access. **Enter** and **N** never open LAN access. Package `0.1.0-rc.15` shows **N** for **Start on LAN** and **L** for **This Mac only**. Follow the labels on your screen.

## Background Agent

On macOS, choose a managed model and **This device only** or **Private LAN or remote**. For remote use, enrol first. LAN discovery and manual file paths require a foreground session.

1. At **Prepared**, press **B**. Check the model and Controller.
2. Leave **Start at login** off to serve until you sign out. Press **L** to start the Agent each time you sign in. **Esc** cancels without making changes.
3. Press **Enter** to start. Close the terminal with **Ctrl-C**. Your Agent keeps running. A local Controller still needs its own terminal.
4. Run `mica-mesh agent` to see the model, connection and serving state. Press **P** to pause or resume. Pause lets a current request finish and keeps the model in memory. Power and activity rules still apply after you resume.
5. To stop, press **S**, then **Y**. Stop can interrupt an active request. It also turns off start at login. Your model files and enrolment stay on this Mac.

The Mac must be awake to serve. After a disconnect, the Agent tries to rejoin the Controller. Check availability in `mica-mesh connect` before sending a new request.

To [check recent activity](troubleshooting.md#check-a-background-agent), reopen the Agent or run `mica-mesh agent status`. Both show the Agent name, request counts and the last result with its duration and local finish time.

For scripts, use the following commands. The first starts one prepared Agent for the current login session. Use `--remote` for an enrolled Controller or add `--login` to enable start at login.

```sh
mica-mesh agent background --local
mica-mesh agent status
mica-mesh agent pause
mica-mesh agent resume
mica-mesh agent stop
```

Start accepts `--model ID`, `--context-tokens N`, `--mains-only` and `--pause-on-use`. A successful start means macOS accepted the job. Wait for **Serving** before testing. If the Agent is unavailable after a logout or an upgrade, run `mica-mesh agent stop` and open `mica-mesh agent` to set up again.

## Connect

In **Applications**, press **P** for **Privacy**. Check both connections. The app can reach a local Controller that sends requests to another device. Connect shows the app connection and the [Agent link reported by the Controller](api.md#get-v1models). For HTTPS, ask for a [separate key for each app](api.md#app-keys).

Run `mica-mesh connect` on the device where you use your app. Connect needs no runtime, configuration file or Agent invitation. It keeps your default app settings unchanged.

1. Select **This device** for `http://127.0.0.1:8081/v1`, a saved Controller, or **Enter a URL**. Connect lists addresses from your saved app profiles, even on a device without an Agent. **R** selects the remote Controller of an enrolled Agent.
2. For HTTPS, check the address. Paste the API key at the hidden prompt and press **Enter**. If **Ctrl-K** appears, you can use an existing private key file instead. The key stays in memory for this session unless you choose to save it.
3. Select an [app](#app-guides) and press **Enter**. Connect selects the only compatible model for review or asks you to choose one. It checks availability every five seconds on the app list, saved profile and model screens. Press **R** to check again.
4. To test a model, press **M** from **Applications**. Choose a model if prompted. Press **T** to send a short test with a limit of 16 output tokens. **Stream verified** means the model returned text, a finish reason and the end marker. Connect shows timings and the request ID when available. It discards generated text.
5. On the model screen, **B** copies the base URL, **M** the model ID and **C** the full Chat Completions URL. Copy requires terminal support for OSC 52. Press **A** to return to **Applications**.

**Enter a URL.** Paste the base URL from `/api` or a full URL ending in `/v1/chat/completions` or `/v1/responses`. Check the `/v1` address before connecting. Use HTTP only for loopback or a trusted private LAN IP address.

**Ready** and **busy** count Agents serving the selected model. If only a smaller window is free, Connect shows how many tokens are available now. **Offline** means a pinned model has no eligible Agent. **Listed** means the Controller supplied no availability data. Press **Esc** to see other models when more are available. When the same model returns on its own, Connect restores its settings. A different model needs your selection.

**Trace a test.** Press **I** to copy the [request ID](api.md#request-id) when it appears. Paste it into `/logs` on the Controller or Agent to see matching lines. Press **Esc** to clear the filter. If the Controller rejected the request, the Agent might have no record of it.

**Reconnecting.** If the Controller stops responding, Connect checks the model list again every five seconds. Press **R** to retry now or **Esc** to cancel. Connect restores your selection if the same model returns. If the Controller rejects your key, enter a new one.

**Esc** goes back. **Ctrl-C** exits Connect. During a test, either key cancels the request. Connect never repeats a test automatically.

### Saved HTTPS keys

You can give each app a [separate API key](api.md#app-keys). Connect with the key you want to save. Check the app and URL before you press **S**. Mica never chooses another saved key automatically.

| Where to save | Where Mica keeps the key | Use at the key prompt |
| --- | --- | --- |
| **K** in a saved Codex CLI or Aider Ask profile, then **S** | macOS Keychain, for this app and Controller URL | **Ctrl-A** in `mica-mesh open codex` or `mica-mesh open aider` |
| **K** in **Applications**, then **S** | macOS Keychain, for the Controller URL | **Ctrl-R** |
| **S** at the LLM key prompt | LLM's private `keys.json` file in plain text | **Ctrl-L** in `mica-mesh open llm` |

**O** in an already connected profile shares the current session key with the app. To choose a different key, use `mica-mesh open APP`. Each URL includes its port.

**Forget a key.** In a saved profile, press **K**, **F**, then **Y**. This also works offline through **P** on the Controller picker. To forget the Controller entry, use **K** in **Applications** instead. To replace a Keychain entry, connect with the new key, forget the old entry and press **S**.

Forgetting removes one local copy. It keeps the profile, other keys and the current session. To block a key on the Controller, [revoke it](api.md#app-keys).

**Optional key file.** On the enrolled Mac, **Ctrl-K** reads `~/Library/Application Support/Mica Mesh/Controllers/<host>/owner.key` for the Agent’s exact HTTPS app URL. Use the hostname or IP address without the port for `<host>`. The file must be a private regular file (mode `0600`) containing only the API key. Connect never creates it. The Agent invitation cannot replace the API key.

### App guides

Connect looks for `llm`, `aider`, `curl`, `codex` and `claude` on your terminal’s `PATH`. Detection runs no commands. It checks only executable paths and Mica’s saved profiles. Press **R** to recheck after installing an app.

- **Detected** means Connect found an executable. **Guide only** lets you preview manual steps without the app.
- **Configured** means the saved profile matches a listed model on this Controller. Connect shows when a model is busy, unavailable or on a different Controller.
- **Check files** means Connect cannot verify the saved profile. Check the indicated folder before you try again.

#### Save a profile

Run `mica-mesh open llm`, `mica-mesh open aider` or `mica-mesh open codex`. On first use, choose your Controller. You can also start in `mica-mesh connect` and select an installed app.

1. Choose a model if prompted. Review the model and Controller. Press **G** for details, **S** to save or **Esc** to go back.
2. Press **O** to open the app in this terminal. **C** copies the command to use later. If all matching Agents are busy, wait for **Open** to return.
3. Send a short message in the app. Check the request count on the Agent.

The next `open` checks the saved model and live capacity before it starts the app. This check sends no prompt and reserves no capacity. Mica never substitutes another model. Only open apps you trust. For HTTPS, verify the Controller address before giving the app your API key.

If either link crosses a network without encryption or the Agent link is unknown, Mica asks before launch. Press **Esc** to cancel or **Y** to open once. Mica checks the model and connection again. It never saves this approval. For private code, check `/privacy` on the Controller first. Use **Private LAN** for two devices on the same network.

If the model is busy or offline, leave the terminal open. Mica checks every five seconds. Checks resume automatically after a connection loss. Press **O** when the model is ready or **Esc** to cancel. A background check never starts an app.

**Use a ready model.** If **M Change model** appears while you wait, press **M** to review ready models on the same Controller. Use the arrow keys to select one. For Codex, **M Reduce context** keeps Coder 7B and shows a smaller window. Press **S** to update the saved profile or **Esc** to keep waiting with the original settings. **O** checks availability again before launch.

Profiles live under `~/Library/Application Support/Mica Mesh/Apps/`. They hold the URL and model. The app keeps its own history. Your usual app commands keep their defaults.

- **LLM** uses `llm/extra-openai-models.yaml` and a separate [LLM_USER_PATH](https://llm.datasette.io/en/stable/setup.html). For HTTPS, LLM needs its own key. **S** at the **LLM key** prompt saves or replaces the key for this URL in `llm/keys.json`. This file contains plain text and has mode `0600`. **Esc** cancels without saving. On later launches, press **Ctrl-L** at the key prompt to reuse it. Close LLM before you [forget its key](#saved-https-keys).
- **Aider Ask** uses `aider/mica-aider.env`. It starts in the private `aider` folder with a separate home, Git off and the repository map off. For HTTPS the app receives the key in its process environment. Use **G** for the manual guide if you want to run Aider elsewhere.

**Change a profile.** Connect to the Controller you want to use. Open the saved app and press **M** when a change is available. Choose a model if prompted. Review the new and previous settings. Press **S** to update or **Esc** to cancel. Restart the app with the saved profile to use the change.

**Open or disconnect.** Press **P** on **Choose a Controller** to view **Saved apps**, even offline. Select a profile and press **Enter**. Press **O** to check its Controller and start the installed app. To remove it, press **D**, check the destination and confirm with **Y**. Disconnect keeps client keys, history and running sessions. Connect refuses to replace or remove a profile edited outside Mica.

#### Codex CLI

This experimental setup requires the development build of Connect and the Controller. We tested it with Codex CLI 0.172.0. Use the [same build](development.md#run-from-source) for `connect` and `open codex`. Start an Agent with **Qwen2.5 Coder 7B**. Choose a 32K context if it fits. Tool definitions and project instructions use some of that space before your first question.

1. Run `mica-mesh connect`. Choose the Controller, then **Codex CLI**. If it is missing, check that `codex` is on your terminal’s `PATH`. If Connect says **Update the Controller**, check `responses_tools` and `capacity` in [model discovery](api.md#get-v1models).
2. Check the URL and context. **G** previews both files. **S** saves `mica.config.toml` and `models.json` under `~/Library/Application Support/Mica Mesh/Apps/codex/`.
3. In a trusted project, run `mica-mesh open codex`. For HTTPS, check the address. Enter the API key at the hidden prompt or use **Ctrl-K** if offered. **Esc** cancels. Before it starts Codex, Mica checks for a ready Agent with the saved model, function calls and enough context. This check sends no prompt and reserves no capacity.
4. Start small. For example, ask Codex to read the first line of a test file. Check the file yourself. A successful **T** test in Connect checks text streaming only.

The command sets `CODEX_HOME` for this session. For HTTPS it passes the key to Codex in `MICA_MESH_API_KEY`. Your usual `codex` command keeps its settings and login. Connect accepts the screen-reader detection flag Codex can add on first use.

Codex starts in read-only mode. It handles commands and approvals. Tool use can fail or return a proposed command as text. Review all commands and avoid giving the model access to sensitive files. A remote Controller and the serving Agent receive the text Codex sends, including file contents and command results.

#### Manual guides

Choose a guide and press **Enter**. Review each step before you use it. **C** copies the selected value or command. **Esc** goes back.

- **Chat apps**. Choose OpenAI-compatible Chat Completions in your app. Use **↑/↓** to select each field. Use the base URL unless your app asks for the full endpoint. If it has separate input and output limits, copy both token values. The input budget includes instructions, history and formatting. The [message byte limit](api.md#request-body) also applies. These settings use the model’s maximum context. A larger request can still fail if only smaller Agents are free.
- **curl**. Copy the command to zsh or Bash. It sends one short JSON request when you run it. For HTTPS, enter the API key at the hidden prompt. The command passes the header to curl on standard input.
- **[LLM](https://llm.datasette.io/en/stable/other-models.html#openai-compatible-models)** (0.38). Run the setup commands in a second terminal. For HTTPS, `llm keys set` prompts for the API key and saves it in LLM's `keys.json`. Skip this step if the key is already set. Register the model once. If the ID exists, check the URL and model with `llm openai endpoint list`. Use the last command to start each chat.
- **[Aider Ask](https://aider.chat/docs/config/dotenv.html)** (0.86.2). Start in an empty folder. For HTTPS, the first command reads the API key without echoing it. Run Aider in that same terminal. Skip the prompt if `MICA_MESH_API_KEY` is already set for this Controller. To reuse the settings, copy **Optional profile** into a new `mica-aider.env` file. Run the last command in that folder. Keep the key out of the file.

Each app manages its own history and settings. Connect lists incompatible clients separately. [Claude Code](https://code.claude.com/docs/en/llm-gateway-protocol) needs the Anthropic Messages API. Mica does not serve it.

### Connect from a script

```sh
mica-mesh connect --plain
mica-mesh connect --plain --test qwen2.5-0.5b-instruct-q4_k_m
mica-mesh connect --plain --app codex --model qwen2.5-coder-7b-instruct-q4_k_m
mica-mesh connect --plain --app chat --model qwen2.5-coder-7b-instruct-q4_k_m
mica-mesh connect --plain --app curl --model qwen2.5-0.5b-instruct-q4_k_m
mica-mesh connect --plain --app aider --model qwen2.5-coder-7b-instruct-q4_k_m
mica-mesh connect --plain --base-url https://mesh.example.org/v1
```

Plain mode lists the models and their [current capacity](api.md#get-v1models) once as a JSON array. An empty list prints `[]`. With `--test`, Connect looks up the exact ID and prints a single line with the model, stream result, timings and request ID. If the test fails, Connect exits with a nonzero status and writes the error and any available request ID to stderr. Discovery and refresh never start inference.

For `--app`, choose `codex`, `chat`, `curl`, `llm` or `aider`. Pass an exact listed model ID with `--model`. Plain mode skips local app detection. Connect prints a JSON array of steps. Each step has `title`, `hint` and `copy` fields. Review the output before use. You cannot combine `--app` with `--test`.

For HTTPS in plain mode, supply `MICA_MESH_API_KEY` through your environment. Keep the key out of command arguments. Connect checks the certificate and refuses redirects.

## Plain commands

### controller and agent

```sh
mica-mesh controller --plain [options]
mica-mesh agent --plain [options]
```

These commands run one role as a foreground service. They ask no questions and never download files. The Agent needs prepared files. If the files are missing, it exits and names `mica-mesh setup`. The plain Controller does not read prompts. Use `run` or the [application API](api.md) to send requests.

In LAN mode, the role writes one line to stderr before it starts, for example `controller listens on 0.0.0.0:50051. Devices on your LAN can connect without encryption or authentication.` A LAN Controller must find exactly one LAN IPv4 interface to advertise. If the device has several, set `--advertise-address`.

Press **Ctrl-C** or send `SIGTERM` to stop the service. The process stops its services, including the Agent runtime, and exits with status 0 after a clean shutdown.

### Release models

Use `mica-mesh setup --help` to see the models in your installed version. The Controller and Agent must both recognise the selected model.

| Model | Use | Download | Context | Model ID |
| --- | --- | --- | --- | --- |
| Qwen2.5 0.5B (default) | Quick tests | 491.4 MB | 2,048 tokens | `qwen2.5-0.5b-instruct-q4_k_m` |
| Qwen2.5 1.5B | General text | 1.12 GB | 2,048 tokens | `qwen2.5-1.5b-instruct-q4_k_m` |
| [Qwen2.5 Coder 7B](https://huggingface.co/Qwen/Qwen2.5-Coder-7B-Instruct-GGUF/tree/13fb94bfda8c8cf22497dc57b78f391a9acb426a) | Coding and review (experimental) | 4.68 GB | 8,192, 16,384 or 32,768 tokens | `qwen2.5-coder-7b-instruct-q4_k_m` |

Each model uses Q4_K_M weights. The [context budget](api.md#context-budget) includes the formatted input and the requested output. The input byte limit and output limit still apply.

**Coder 7B context** defaults to **Auto**. At startup, the Agent picks the largest tested window that leaves at least 1 GiB in both the RAM and Metal budgets. It keeps 8,192 tokens if neither upgrade fits, memory pressure is elevated, or a reading is missing. A saved profile gives a preview. The running Agent and `/status` show the actual size.

Highlight Coder 7B and press **←** or **→** to change the window. Press **Enter** to confirm. For a running Agent, use `/stop`, `/model`, then `/start`. The same model file works at all three sizes. Larger prompts take longer to process and use more memory.

For a fixed window, use `mica-mesh agent --model qwen2.5-coder-7b-instruct-q4_k_m --context-tokens 32768`. The Agent uses the requested size even under memory pressure. Update the Controller first. An older Controller can require `--context-tokens 8192`.

**Choose a model** and `/model` show **Downloaded** for a local file of the expected size. The Agent checks its contents before serving. **Download** (↓ in compact views) shows the size of a missing file. If you see **Check file**, select that model and use `/setup` for details.

Press **P** to save or refresh this Mac's hardware profile. This is optional. The Agent estimates each model separately. **All models likely fit** means you can expect to run any one of them at a time. **!** marks a model that may leave too little memory. Highlight it for advice. If an older profile shows **Fit unknown**, press **P** once to refresh it.

The estimates use measurements from the packaged runtime on an M4 Pro. They include the model, the context cache and runtime buffers. The Agent checks total RAM and the recommended Metal budget separately because they share memory. It warns if either estimate leaves less than 1 GiB. Use `/model` for the figures. A warning leaves your selection unchanged.

The Agent also checks current memory pressure when you save a profile, check or prepare files, or test startup. A warning lasts up to one minute. Close unused apps and press **P** to check again. The saved profile contains no pressure reading.

After setup, press **V** to test the selected model on this Mac. The Agent checks the files, starts the runtime, warms up the model and stops the runtime. It does not join a Controller. **Startup verified** applies to this model in this session. Large requests can still need more memory. Press **S** to start serving.

To switch, use `/stop`, then `/model`. Choose a model, use `/setup` if needed, then `/start`. Switching preserves the other model files. With direct commands, pass the same `--model ID` to `setup`, `agent` and `run`.

### setup

```sh
mica-mesh setup [--model ID] [--yes]
```

`setup` prepares the selected release model in the Agent data folder, `~/Library/Application Support/Mica Mesh/`. It needs an installed package. It does not read the configuration file and does not start the runtime.

1. Setup writes the model ID, storage path, size in bytes and HTTPS source to stderr.
2. Without `--yes`, it asks `Prepare these files? [y/N]`. Type `y` or `yes` to continue. Any other answer stops setup with status 1. Standard input must be a terminal. For scripts, use `--yes`.
3. Setup reuses a verified model file. It downloads only a missing file. If a local copy fails verification, setup preserves the file and reports how to repair it.
4. Setup writes progress lines to stderr in the form `PHASE: COMPLETED/TOTAL bytes`, one line when a phase starts and one for each further 10%. The phases are `checking`, `downloading`, `verifying`, `saving` and `complete`.
5. At the end, setup writes `Files prepared. The Agent verifies runtime readiness when it starts.`

Only one setup can run at a time for each user. A download stops after 30 minutes in total, after 15 seconds without response headers, or after 30 seconds without new bytes. Ctrl-C cancels setup and removes the partial download.

### doctor

```sh
mica-mesh doctor [--role agent|controller|client] [--probe] [--verbose] [options]
```

`doctor` checks local configuration, files and ports. It makes no outbound connection, downloads nothing and repairs nothing.

| Role | Checks |
| --- | --- |
| `agent` (default) | `architecture`, `configuration`, `managed files`, `data folder`, `runtime file`, `model file`, `Agent port`, `runtime port`, `runtime probe` |
| `controller` | `configuration`, `controller port`, `application API port` |
| `client` | `configuration`. Use this role for the `run` and `status` commands. |

Only the Agent role checks the architecture, because only the Agent runtime needs Apple silicon. The Agent checks the data folder only for the managed model, and the runtime and model files only when their paths are known. The `controller` and `client` roles also list the Agent files and the Controller connection as not checked. Doctor writes one line for each check to stderr: `passed: NAME`, `failed: NAME` or `not checked: NAME`. Each failed check is followed by `  Next: ACTION`. `--verbose` adds the detail of each check, including the cause of a failure.

A port check binds the port for a moment. If a role already runs on this Mac, the checks for its ports can fail. Use `/doctor` inside the running role instead. `doctor` has no `--local` option. It checks the addresses from the configuration file and flags.

`--probe` is valid only with `--role agent`. It runs after the other Agent checks pass. It starts the runtime once, waits up to 120 seconds for it to become ready, then stops it. Stop your running Agent before you use `--probe`.

### start

```sh
mica-mesh start --controller [--worker] [options]
mica-mesh start --worker [--controller-address HOST:PORT] [options]
```

`start` runs services in the foreground without the guided screen. Give `--controller`, `--worker`, or both. With both, the Agent registers with the Controller in the same process. `start` uses the LAN connection rules and has no `--local` option. It never downloads files. Without `--controller-address`, an Agent finds its Controller through LAN discovery and keeps trying until it connects or stops.

### status

```sh
mica-mesh status [--controller-address HOST:PORT] [--config PATH]
```

`status` prints the Controller ID and one line for each Agent to stdout. Without `--controller-address`, it searches the LAN for 3 seconds. The command stops after 5 seconds in total.

```text
controller_id=ID
worker_id="ID" hostname="HOST" architecture="ARCH" cpu="CPU" cpu_cores=N ram_bytes=N gpu="GPU" dedicated_gpu_memory_bytes=N unified_memory=BOOL endpoint="ENDPOINT" state=STATE runtime_state=STATE active=BOOL active_request_id="ID" reserved_request_id="ID" capacity=1 model_id="ID" context_tokens=N runtime_version="VERSION" heartbeat_age_ms=N pause_reason="TEXT" error="TEXT"
```

`state` is one of `WORKER_STATE_STARTING`, `WORKER_STATE_READY`, `WORKER_STATE_BUSY`, `WORKER_STATE_PAUSED`, `WORKER_STATE_UNHEALTHY` or `WORKER_STATE_UNAVAILABLE`. Unknown hardware values show as `unknown`.

### run

```sh
mica-mesh run [--controller-address HOST:PORT] [--model ID] [--max-output-tokens N] [--timeout DURATION] [--config PATH] [--] "PROMPT"
```

`run` sends one independent prompt. Give exactly one quoted prompt. Put `--` before a prompt that starts with a dash. The CLI sends the fixed system message `You are a helpful assistant.` before your prompt. The prompt and this message together must not exceed 16 KiB of UTF-8 text.

Generated text goes to stdout as it arrives, unchanged. Request details go to stderr as `key=value` lines. When both streams go to one terminal or file, and the answer does not end with a newline, the last request line starts on a new line:

```text
request_id=ID worker_id=ID worker_hostname="HOST"
request_id=ID time_to_first_text=DURATION duration=DURATION finish_reason=stop output_tokens=N
```

`finish_reason` is `stop`, or `length` when the answer reached the output limit. `output_tokens` appears when the Agent reports it. On failure, the last line is `request_id=ID time_to_first_text=DURATION duration=DURATION error=MESSAGE`, with `unknown` when no text arrived. Text that already arrived stays on stdout. `--timeout` covers discovery and generation. Ctrl-C cancels the request. `run` never retries a request.

### version

```sh
mica-mesh version
mica-mesh --version
```

This prints `mica-mesh VERSION (protocol MAJOR)` to stdout. Outside an installed package, `VERSION` is `development`. Two Macs work together only when their protocol majors match.

## Options

Write an option as `--name value` or `--name=value`.

| Option | Commands | Default | Description |
| --- | --- | --- | --- |
| `--local` | `controller`, `agent` | Off | Use loopback addresses on this device and skip LAN discovery |
| `--remote DIR` | `controller` | Off | Serve HTTPS with the credentials in `DIR`. Use `--plain`. |
| `--session-listen HOST:PORT` | `controller` | HTTPS host, port `5443` | Listen for remote Agent connections |
| `--remote` | `agent` | Off | Connect to the enrolled Controller |
| `--mains-only` | `agent` | Off | Accept new requests only on mains power |
| `--pause-on-use` | `agent` | Off | Wait for five minutes without local input before accepting new requests |
| `--plain` | `controller`, `agent`, `connect` | Off | Run without the guided screen |
| `--base-url URL` | `connect` | `http://127.0.0.1:8081/v1` | Controller application endpoint |
| `--test MODEL_ID` | `connect --plain` | Off | Verify one stream for an exact model ID |
| `--app NAME` | `connect --plain` | Off | Preview setup for `codex`, `chat`, `curl`, `llm` or `aider` |
| `--model ID` | `connect --plain --app NAME` | Required | Select an exact model from the Controller |
| `--controller` | `start` | Off | Run the Controller service |
| `--worker` | `start` | Off | Run the Agent service |
| `--controller-address HOST:PORT` | `agent`, `start`, `status`, `run`, `doctor` | LAN discovery; `127.0.0.1:50051` with `--local` | Controller to use |
| `--controller-listen HOST:PORT` | `controller`, `start`, `doctor` | `0.0.0.0:50051` on LAN, `127.0.0.1:50051` with `--local` or `--remote` | Controller listener |
| `--http-listen HOST:PORT` | `controller`, `start`, `doctor` | `127.0.0.1:8081` | Application API listener |
| `--worker-listen HOST:PORT` | `agent`, `start`, `doctor` | `0.0.0.0:50052`; `127.0.0.1:50052` with `--local` | Agent listener |
| `--advertise-address IPv4` | `controller`, `agent`, `start`, `doctor` | Selected automatically | LAN IPv4 address to announce. It must exist on a local interface. |
| `--runtime-binary PATH` | `agent`, `start`, `doctor` | Installed runtime | Absolute path to a `llama-server` file |
| `--model-path PATH` | `agent`, `start`, `doctor` | Managed model | Absolute path to the pinned GGUF model file |
| `--runtime-port PORT` | `agent`, `start`, `doctor` | `8080` | Loopback port of the runtime |
| `--model ID` | `controller`, `agent`, `setup`, `start`, `run`, `doctor` | Local and LAN Controller uses Agent models. Agent and client default to `qwen2.5-0.5b-instruct-q4_k_m`. | Limit the Controller to one model or choose the model to prepare, serve or request |
| `--context-tokens N` | `agent`, `start --worker`, `doctor --role agent` | Auto | Set one of the model’s listed context sizes for this run. |
| `--max-output-tokens N` | `run` | `128` | Output limit for test prompts, from 1 to 512 |
| `--timeout DURATION` | `run` | `300s` | Time limit for each test prompt, up to `300s` |
| `--role agent\|controller\|client` | `doctor` | `agent` | Role to check |
| `--probe` | `doctor` | Off | Start and stop the Agent runtime once |
| `--yes` | `setup` | Off | Prepare files without asking |
| `--config PATH` | `controller`, `agent`, `start`, `status`, `run`, `doctor` | `~/.config/mica-mesh/config.json` | Configuration file |
| `--verbose` | `doctor` | Off | Show the detail of each check |
| `-h`, `--help` | All | | Show help |

Rules for options:

- `--local` sets the Controller listener to `127.0.0.1:50051` and the Agent listener to `127.0.0.1:50052`. The Agent then targets `127.0.0.1:50051`. These defaults replace the listener, API, advertise and Controller address values from the configuration file. Explicit flags still apply, but each address must be an IPv4 loopback address.
- A remote Controller requires a loopback address for its local RPC listener. Use `controller_listen` in the configuration file to select a port. An explicit `--controller-listen` takes precedence.
- `controller` does not accept `--controller-address`. Use that option with an Agent.
- Manual paths must be absolute. With only `--model-path`, the Agent uses the installed runtime. The model must match the pinned SHA-256, and the Agent checks it at each start. [Bazel builds](development.md#run-from-source) can reuse the installed runtime and prepared models.
- For managed setup, use a release model ID. Use the same `--model` value for `setup` and `agent`.

## Configuration file

The default file is `~/.config/mica-mesh/config.json`. It is optional, and Mica Mesh never writes it. `--config PATH` selects another file; that file must exist. The role picker reads only the default file. `connect`, `setup`, `version` and help do not read a configuration file.

The file must contain one JSON object and be a regular file (a link to a regular file is accepted). Its size limit is 64 KiB. Unknown keys and `null` values cause an error. All keys are optional.

| Key | Type | Default | Same as |
| --- | --- | --- | --- |
| `controller_address` | `"HOST:PORT"` | Empty (LAN discovery) | `--controller-address` |
| `controller_listen` | `"HOST:PORT"` | `"0.0.0.0:50051"` on LAN, `"127.0.0.1:50051"` with `--local` or `--remote` | `--controller-listen` |
| `worker_listen` | `"HOST:PORT"` | `"0.0.0.0:50052"` | `--worker-listen` |
| `http_listen` | `"HOST:PORT"` | `"127.0.0.1:8081"` | `--http-listen` |
| `advertise_address` | `"IPv4"` | Empty (automatic) | `--advertise-address` |
| `runtime_binary` | Absolute path | Empty (installed runtime) | `--runtime-binary` |
| `model_path` | Absolute path | Empty (managed model) | `--model-path` |
| `model` | String | `"qwen2.5-0.5b-instruct-q4_k_m"` | `--model` |
| `runtime_port` | Integer | `8080` | `--runtime-port` |
| `max_output_tokens` | Integer, 1–512 | `128` | `--max-output-tokens` |
| `timeout` | Duration string | `"300s"` | `--timeout` |
| `model_descriptor` | Object | The selected release descriptor | None |
| `mains_only` | Boolean | `false` | `--mains-only` |
| `pause_on_use` | Boolean | `false` | `--pause-on-use` |

`model_descriptor` has the keys `id`, `sha256` and `context_tokens` (default `2048`). For managed setup, set `model` to a release ID and omit `model_descriptor`. The Agent uses the pinned digest and context for that ID.

A configuration from an earlier guide can contain `backend`. Remove that key. The runtime always uses Metal.

Flags override the file, and the file overrides the defaults. The exception is `--local`, described above. Example:

```json
{
  "controller_address": "192.168.1.10:50051",
  "advertise_address": "192.168.1.20",
  "runtime_port": 8090
}
```

## Output streams and exit codes

| Output | Stream |
| --- | --- |
| Generated text from `run` | stdout |
| `connect --plain` model list, app guide or test result | stdout |
| `status` lines, help text and version text | stdout |
| `run` request lines | stderr |
| `setup` information, consent question and progress | stderr |
| `doctor` results | stderr |
| Service logs in plain mode, as `key=value` lines | stderr |
| Errors, prefixed with `mica-mesh:` | stderr |

Guided mode draws its screen on the terminal. Its logs go to a 64 KiB memory buffer that `/logs` shows. Mica Mesh does not write prompts or answers to logs, and does not write log files.

| Exit status | Meaning |
| --- | --- |
| `0` | Success, including a clean stop of a service with Ctrl-C or `SIGTERM` |
| `1` | Any failure: invalid options, a failed doctor check, declined setup, or a failed, cancelled or timed-out request |

## Slash commands

In either role, type `/` to open the command menu. Type to filter the list. Use **Up** and **Down** to select, **Tab** to complete, and **Enter** to open. **Esc** returns to the previous view.

| Command | Role | Action |
| --- | --- | --- |
| `/status` | Both | Show role health, addresses and models. The Agent also shows request activity, identity and its data folder. |
| `/api` | Controller or remote Agent | Show app URLs, model IDs and limits. Only remote connections need an API key. |
| `/logs` | Both | Show recent logs from this process. Paste a request ID to filter |
| `/doctor` | Both | Check local configuration and files (same as **F2**) |
| `/help` | Both | Show commands and keys (same as **F1**) |
| `/retry` | Both | Retry the operation that failed (same as **F5**). A setup retry does not start serving. |
| `/roles` | Both | Stop this role and return to the role picker (same as **F3**) |
| `/quit` | Both | Stop this role and exit |
| `/agents` | Controller | Show each Agent's status, model, context window, input limit, endpoint and ID. Get the command to connect an Agent. |
| `/usage` | Controller | Show active, completed, canceled and failed requests since startup, plus peak concurrency. Only admitted requests count. |
| `/setup` | Agent | Check the model files and prepare them after your approval. The Agent stays stopped. |
| `/privacy` | Controller or Agent | Show the connection policy and who can read requests. |
| `/pairing` | Running private LAN Controller | Invite an Agent, check IDs or revoke access. |
| `/remote` | Stopped LAN Agent | Check the saved remote credential on this Mac. Opening the workspace does not start a connection. |
| `/enrol` | Agent | Join a remote Controller with an invitation file. A successful enrolment replaces the saved credential. |
| `/power` | Agent | Toggle mains-only serving while stopped. |
| `/activity` | Agent | Toggle the pause during local use while stopped. |
| `/start` | Agent | Check the prepared files and start serving |
| `/stop` | Agent | Stop serving. The workspace stays open and the files stay prepared. |
| `/profile` | Agent | When stopped, collect and save a hardware inventory. When serving, show the saved record. |
| `/model` | Agent | Show the model, files and context size. Choose a managed model while stopped. |
| `/cancel` | Agent | Cancel a file check, setup, profile, startup test or start in progress |
| `/controller` | Agent | On the LAN, enter a Controller address (same as **F4**). In remote mode, inspect the saved session and application addresses. With `--local`, show how to restart with another address. |
| `/port` | Agent | Change the runtime port while stopped (same as **F6**). `/start` applies it. |

The menu shows why a command is unavailable. Use `/stop` before `/setup`, `/start`, `/port` or `/enrol`. A connected LAN Agent cannot change its Controller.

## Keyboard controls

| Key | Where | Action |
| --- | --- | --- |
| **Up** / **Down**, **Enter** | Role picker, menus, lists | Select and open |
| **q** | Role picker | Exit |
| **Enter** | Controller access, **This device only** | Start on loopback |
| **P** | Running private LAN Controller | Manage pairing |
| **P** | Running private LAN Agent or Connect **Applications** | Show privacy details |
| **E** | Stopped Agent with saved access | Use another invitation |
| **A** / **U** / **L** | Running Controller | Open Agents, Usage or Logs |
| **L** | LAN review or **Network access** | Start on the LAN and announce the selected address |
| **M** | Controller setup, LAN review | Start locally, even if the LAN is unavailable |
| **R** | Agent connection choice | Choose **Private LAN or remote** |
| **Esc** | Controller or Agent setup | Go back one step. From the first step, return to the role picker. |
| **R** | Stopped LAN Agent | Open the remote workspace (`/remote`) |
| **P** | Model selection | Save or refresh the local hardware profile and memory estimates. |
| **V** | Stopped Agent with prepared files | Test startup locally and stop the runtime. |
| **M** | Stopped Agent workspace | Open `/model`. Use **Up** or **Down** and **Enter** to choose, or **Esc** to keep the current model. |
| **D** | Agent review, before approval | Show the exact model size, source and storage path. **Esc** closes the details. |
| **A** | Remote Agent review or workspace | API details (`/api`) |
| **B** / **C** | API details | Copy the base URL or the full Chat Completions URL. |
| **1**, **2**, **3** | API details | Copy the model ID beside the number. |
| **Esc** | Agent network access or workspace download choice | Return to the stopped Agent screen |
| **Enter** | LAN review, no interface found | Check the LAN again |
| **Enter** | Stopped remote Agent without a usable credential | Open the invitation file prompt (`/enrol`) |
| **Enter** | Stopped workspace with **Prepare files** | Check the files and request approval if needed (`/setup`) |
| **S** | Stopped Agent | Start serving (`/start`). If the files need setup, the Agent stays stopped and says so. |
| **Y** / **N** | Setup approval | Prepare the files, or go back |
| **Up** / **Down**, **Enter** | Running LAN Agent that found several Controllers | Select a Controller and connect |
| **Esc** | Details view or command menu | Close it and return |
| **Page Up** / **Page Down** | Dashboard and details views | Scroll |
| **Page Up** / **Page Down**, **End** | `/logs` | Pause and scroll; **End** resumes live logs |
| **F1** | Role picker and roles | Help |
| **F2** | After you choose a role | Local diagnosis (`/doctor`) |
| **F3** | In a role | Stop this role and return to the role picker |
| **F4** | Agent that is not connected | Enter a Controller address (`/controller`) |
| **F5** | After a failure | Retry (`/retry`) |
| **F6** | Stopped Agent | Change the runtime port (`/port`) |

**Ctrl-C** depends on the current state:

| State | Ctrl-C does this |
| --- | --- |
| Connect is checking the API | Cancels the check. Both roles keep running. |
| An Agent file check, setup, profile, startup test or start is in progress | Cancels it and returns to the stopped workspace after cleanup |
| The Controller runs, or the Agent serves | Shows a warning. Press Ctrl-C again within 3 seconds to exit. |
| Role picker, or stopped Agent | Exits |

After cancellation the Agent can stay busy while the runtime stops work. Check `/agents` for capacity. The dashboard counts active Controller requests separately from Agent cleanup. The session totals reset on restart. [Remote usage counts](api.md#inspect-private-counts) persist separately.

Some keyboards need **Fn** for the function keys.

In `/api`, copy shortcuts use the terminal clipboard (OSC 52). If the terminal blocks the request, select and copy the value manually. The Controller shows its [model list](api.md#get-v1models). A remote Agent shows its own selection, even before it starts. The token count beside each ID covers the input and reserved output together.

## Screen size and colour

- The terminal must be at least 40 columns wide and 12 rows high. A smaller terminal shows a resize message. Cancel and exit still work.
- At 60 columns and 24 rows or more, the screens show full panels. Smaller screens keep the main states and controls.
- Set `NO_COLOR` to any value to remove colour. State labels stay visible.
- The colours adapt to a light or dark terminal background.
- The terminal title shows `Mica Mesh · Controller`, `Mica Mesh · Agent`, `Mica Mesh · Connect` or `Mica Mesh · Open Codex`.
- For a screen reader or redirected output, use `--plain`.


## Remote Agent controls

Run `mica-mesh` and choose **Agent**. Select a model. At **Where is the Controller?**, choose **Private LAN or remote** or press **R**. You can also open `mica-mesh agent --remote` directly.

The Agent checks its saved credential on this Mac and stays stopped. If it shows **Join a Controller**, press **Enter** and drag the invitation file into the terminal. You can also paste its path. Use `/enrol` to change the Controller. Omit `--controller-address`, `--worker-listen` and `--advertise-address`.

Press **A** to open **API details**. Choose **Base URL** for an OpenAI-compatible client or **Chat completions** for a client that needs the complete Chat Completions endpoint. Copy the exact **Model ID**. Ask the Controller owner for the API key. Press **Esc** to return. The Agent keeps serving while you view these details.

Use `/model` to select a [release model](#release-models). `/setup` shows the download and asks for consent. Once the files are ready, press **S** to start.

The home screen counts requests that finished on this Agent since `/start`. A cancellation counts as a finished attempt. A rejection before admission does not. The result describes local generation. Check the client for delivery. Use `/status` to compare the last request ID with the client's `X-Request-Id` header. The summary resets on restart. [Controller usage counts](api.md#inspect-private-counts) persist separately.

While stopped, `/doctor` checks the saved credential and local runtime port. It skips the LAN listener and makes no connection. Only a live session confirms that the Controller still accepts this Mac.

While stopped, `/power` toggles mains-only serving. `/activity` toggles a pause until five minutes have passed since the last local input. Both settings apply to new admissions. A request already running keeps its slot through completion and cleanup. Read the pause reason in Agent status or on the Controller.

Guided model and power choices apply to the current workspace. For repeatable service starts, pass the model and serving flags each time. The setup receipt and remote credential persist across launches.

```sh
mica-mesh setup --model qwen2.5-1.5b-instruct-q4_k_m
mica-mesh agent --plain --remote --model qwen2.5-1.5b-instruct-q4_k_m --mains-only --pause-on-use
```

See [Remote Controller](api.md#remote-controller) for host setup, enrolment, access rotation and local usage export.
