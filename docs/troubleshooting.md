# Troubleshooting

This page is for operators when a role does not start, an Agent does not connect, or a request fails. It explains the diagnosis tools first, then common problems and their recovery steps. For the commands and keys, see the [command reference](cli.md).

Start with the screen. Each guided failure shows a cause and a next step. A failed Agent step shows a line such as `✗ Model setup failed: …`, followed by the recovery step. Then use `/retry`, `/doctor` or `/roles`.

## Diagnosis tools

### Check a background Agent

Run `mica-mesh agent status` on the serving Mac or reopen `mica-mesh agent`. Match the Agent name with the Controller's **Agents** list. Send a request from your app and check the counts again.

**Requests finished** includes canceled and failed attempts. **Successful** counts completed generations on this Agent. **Last result** shows the outcome, duration and local finish time. If the Agent reports **OK** but the app received no answer, check the Controller and the client connection. These counts reset when the Agent restarts.

### mica-mesh doctor

`mica-mesh doctor` checks local configuration, files and ports. It makes no outbound connection, downloads nothing and changes nothing. Run it before you start a role, because a running role holds its ports.

```sh
mica-mesh doctor --verbose
mica-mesh doctor --role controller --verbose
mica-mesh doctor --role client
```

The default role is `agent`. Use `client` for a Mac that only runs `run` or `status`. Always add `--verbose` when a check fails. Without it, a failed check shows only its next step, not its cause.

The results go to stderr. A run with one failed check looks like this:

```text
passed: architecture
passed: configuration
failed: managed files
  Next: Use /setup in the Agent workspace or run mica-mesh setup.
passed: data folder
passed: Agent port
passed: runtime port
not checked: runtime probe
mica-mesh: doctor found a failed check; follow the listed recovery action
```

To test a full runtime start, stop your Agent, then run `mica-mesh doctor --probe`. The probe starts the runtime, waits up to 120 seconds for it to become ready, and stops it. It runs only when all other Agent checks pass.

### /doctor

Type `/doctor` or press **F2** in a guided role. It runs the same checks for the role in this terminal, with the same network rules as the session. Each check shows `✓` (passed), `✗` (failed) or `–` (not checked), with its detail and next step. While the role runs, `/doctor` does not test its ports or start a second runtime. Those checks show as not checked, and the live role status shows above them. If the checks take longer than 2 seconds, the panel says `Diagnosis timed out. Use /doctor to retry.`

### /logs

Type `/logs` to read the recent logs of this process. The view holds up to 64 KiB and starts at the newest line. **Page Up** pauses the view and scrolls back. **Page Down** moves toward newer lines. **End** resumes live logs.

To follow one request, paste its full [request ID](api.md#request-id) into `/logs`. You can copy it with **I** after a Connect test. The filter includes new matching lines. Press **Esc** to clear it. If there is no match, check the Controller first. Older entries can leave the buffer, and the Controller can reject a request before it reaches an Agent.

The logs belong to this terminal only. On two Macs, open `/logs` on each Mac. Logs stay in memory and do not contain prompts or answers. In plain mode, logs go to stderr. To keep them, redirect stderr to a file:

```sh
mica-mesh agent --plain 2> agent.log
```

### /status and /agents

On the Agent, `/status` shows the runtime state and the Controller connection as separate lines. It also shows the Agent listen address, runtime address, Controller address, Agent ID and data folder.

On the Controller, `/agents` shows each Agent with a state and a next action:

| State | Next action shown |
| --- | --- |
| `Ready` | None. The Agent can take a request. |
| `Busy` | Wait for the current request and its cleanup to finish. |
| `Starting` | Wait for the model to load, or for the Controller to confirm Agent health. |
| `Unhealthy` | Open `/doctor` on the Agent Mac, or follow the reason that the Controller shows. |
| `Expired` | Check the Agent process and its Controller address so it can reconnect. |
| `Unavailable` | Wait for a current Controller status, or check the model and status on the Agent Mac. |

## Agent files and setup

| Message or symptom | What to do |
| --- | --- |
| `Model files need setup. Press Enter for /setup, then S for /start.` | Press **Enter**, review the details, press **Y**, then press **S**. In plain mode, run `mica-mesh setup --model ID` with the same ID as the Agent. |
| `managed files are not prepared: …; run mica-mesh setup` | Run the setup command shown in the error, or use `/setup` in the Agent. After an upgrade, each new release needs its own setup record. Setup reuses the verified model if it is present, so no download occurs. |
| `setup needs a terminal. For scripts, add --yes` | Run setup in a terminal, or add `--yes`. |
| `setup declined. When ready, run …` | Run setup again and answer `y`. |
| `setup is active; wait for it to finish, then run setup again` | Another setup for your user is running, for example in a second Agent. Wait for it to finish. |
| `model needs 491400032 bytes plus 64 MiB: …` | Free disk space, then run setup again. |
| `download returned HTTP …`, `response headers timed out`, or `no model bytes received` | Check the internet connection and any proxy settings. Run setup again. A failed download starts again from the beginning. |
| `download size differs …` or `download SHA-256 differs …` | The downloaded file did not match the pinned model. Run setup again. If it fails again, check for a proxy that changes downloads. |
| `managed model is corrupt: …` | Stop the Agents that use the model. Move the model file aside, then run setup again. |
| `…; move it aside, then run mica-mesh setup` | A file in the data folder has the wrong size or is a link or another file type. Move the named file aside, then run setup. |
| `managed directory must belong to this user with no group or other access` | Remove access for other users, then run setup again: `chmod -R go-rwx "$HOME/Library/Application Support/Mica Mesh"` |
| `managed files require the pinned model descriptor; use manual paths for another descriptor` | Choose a [release model](cli.md#release-models). Set `model` to its ID and omit `model_descriptor` so setup uses the pinned values. |
| `check model "PATH": …` or `model checksum mismatch` | A manual `--model-path` file is missing, unreadable or a different model. Use the pinned model file, or remove the option to use the managed model. |
| `Cannot read saved profile: …` | Use `/profile` while the Agent is stopped to collect the inventory again. The profile is optional. |

## Package problems

| Message or symptom | What to do |
| --- | --- |
| `mica-mesh: command not found` | Open a new terminal window. Check that `/usr/local/bin` is in your `PATH` and that `/usr/local/bin/mica-mesh` exists. |
| `mica-mesh version` shows `development` | This is expected for a [Bazel build](development.md#run-from-source), even when the Agent uses the installed runtime. Use `doctor --role agent --verbose` to see the package path. |
| `Missing release.json` | Keep your models. Run the CLI from the complete macOS package or [run it through Bazel](development.md#run-from-source). If the installed manifest is missing, reinstall the package. |
| A message that ends with `reinstall the native package` | Reinstall the package. Do not edit files in the installed release folder. |
| `Agent package is missing; install the native package and retry` | Install the package, then use `/retry`. |

Installer errors start with `Mica Mesh installation failed:`. Do not change the ownership or permissions of system folders to force an installation. Keep the existing file and give the full message to the maintainer.

| Installer message | Cause |
| --- | --- |
| `unsafe owner, mode, or file type at …; use a root-owned directory without group or public write access` | A target folder, often `/usr/local/bin`, belongs to a user or a package manager, or others can write to it |
| `mica-mesh is an unrelated command; …` or `mica-mesh links to an unrelated location; …` | `/usr/local/bin/mica-mesh` exists and does not belong to an installed Mica Mesh release |
| `another installation is active: …` | Another installation runs. Wait for it to finish, then retry. |
| `Rosetta is unsupported; …` | The installer ran under Rosetta. Use the package for the Mac's native architecture. |
| `version … already has different or invalid contents: …` | A different build with the same version is already installed |

## Port in use

| Message | Port |
| --- | --- |
| `listen Controller: …; choose another --controller-listen port` | Controller listener, default 50051 |
| `listen application API: …; choose another --http-listen port` | Application API, default 8081 |
| `listen Agent: …; choose another --worker-listen port` | Agent listener, default 50052 |
| `runtime port unavailable: …` | Runtime port, default 8080 |

1. Find the process that uses the port, for example port 50051:

   ```sh
   lsof -nP -iTCP:50051 -sTCP:LISTEN
   ```

2. If it is an earlier Mica Mesh role, stop that role normally in its terminal.
3. If it is another program, choose a different port. Mica Mesh never stops another process to take its port.
4. For the runtime port, type `/stop` in the Agent, then `/port`, then `/start`.

To run a second Agent on the same Mac, give it its own Agent and runtime ports:

```sh
mica-mesh agent --local --worker-listen 127.0.0.1:50053 --runtime-port 8090
```

If the Controller uses a port other than 50051, start each local Agent with `--local --controller-address 127.0.0.1:PORT`.

## Controller not found or unreachable

| Message | Where |
| --- | --- |
| `Cannot reach the Controller at ADDRESS. Check that it runs at this address.` | Agent screen |
| `cannot reach the Controller at ADDRESS. Check that the Controller runs, or set --controller-address HOST:PORT` | `run` and `status` |
| `no compatible controller found; use --controller-address HOST:PORT` | Discovery found no Controller |
| `multiple controllers found (…); select --controller-address HOST:PORT` | Discovery found several Controllers |

1. Check that the Controller runs. Type `/status` on the Controller to see its **Controller endpoint**.
2. A Controller that runs with `--local` is not visible to LAN discovery. Give `run` and `status` its address, for example `--controller-address 127.0.0.1:50051`.
3. On a LAN Agent, type `/controller` or press **F4**, and enter the Controller endpoint. Use the LAN address that `/status` shows, not `0.0.0.0`. For a plain Agent, use `--controller-address`.
4. The Controller also connects back to each Agent. If `/agents` shows `Agent health check could not reach the endpoint`, first check that the Agent still runs. If it does, allow incoming TCP from the Controller on the Agent Mac. See [firewall](#firewall) and [LAN discovery and Local Network permission](#lan-discovery-and-local-network-permission).
5. If `/agents` shows `Agent health check found an identity mismatch`, another process answered at the Agent address. Compare the Agent ID and endpoint with `/status` on the Agent Mac.
6. If the Agent Mac changes networks, restart the Agent. An Agent keeps the route it chose when it joined.

## LAN discovery and Local Network permission

macOS asks whether your terminal app may find and connect to devices on the local network. If you block it, discovery and LAN connections fail. The screens then show `macOS blocked local network access. Allow your terminal app in System Settings › Privacy & Security › Local Network, then restart this role.`

1. Open **System Settings › Privacy & Security › Local Network**.
2. Turn on the terminal app that runs Mica Mesh.
3. Restart the role.
4. Do this on both Macs.

The release candidates are unsigned. macOS can ask again after you install a new build, and the first LAN start after an update can fail. Allow access, then restart the role.

If discovery still fails:

- Put both Macs on the same network segment. Multicast DNS does not cross routers.
- Use a network without client isolation. Many guest Wi-Fi networks block traffic between devices.
- Connect by address. Discovery is a convenience; an explicit address skips it.
- Check the versions. Discovery shows only Controllers with the same protocol major.
- If the Controller says `Agents cannot discover this Controller`, type `/agents` for the command to connect by address.

If a device has several network interfaces, plain commands can fail with `ambiguous LAN interface; select --advertise-address IPv4`. Set `--advertise-address` to the IPv4 address of the interface that connects the devices. In guided mode, select that interface at **LAN access** on the Controller or **Network access** on the Agent. If you want both roles on one device, choose **This device only** or use `--local`.

## Firewall

The mesh needs connections in both directions:

| Mac | Incoming TCP port | From |
| --- | --- | --- |
| Controller | 50051 (`--controller-listen`) | Each Agent |
| Agent | 50052 (`--worker-listen`) | The Controller |
| Controller | 8081 (`--http-listen`) | Applications on other Macs, only if you serve them |

The runtime port stays on loopback and needs no firewall rule. If the macOS firewall is on, macOS can ask whether `mica-mesh` may accept incoming connections. Allow it on both Macs. You can check the firewall in **System Settings › Network › Firewall**. This prompt has not been observed in a recorded test yet.

## Proxies

Mesh connections between the Controller and Agents ignore proxy settings such as `HTTPS_PROXY`. The model download uses them.

- If setup must use a proxy, set `HTTPS_PROXY` in the shell before you run `mica-mesh setup` or open the Agent.
- If an application reaches the Controller API through a proxy, exclude the Controller address from the proxy, for example with `NO_PROXY`.
- Release candidates up to `0.1.0-rc.13` sent mesh connections to the proxy. Upgrade both roles to the current release.

## Busy mesh and HTTP 429

The mesh has no request queue. Each Agent serves one request at a time. When all Agents are busy, the Controller rejects a new request at once.

| Where | What you see |
| --- | --- |
| Application API | HTTP 429 with code `mesh_busy`: `All eligible Agents are busy. Retry later.` |
| Application API, no ready Agent or a lost Agent connection | The Controller returns HTTP 503 with `mesh_unavailable`. If streaming has started, the status stays 200 and the stream carries the error. |
| `run` | An error that contains `all compatible healthy workers are occupied` or `no reachable ready worker is available` |
| Guided Controller | **Enter** does not send. The screen says why, for example `Wait for a ready Agent, then press Enter.` |

Wait, then send a new request. Add Agents to serve more requests at the same time. After a cancelled request, an Agent stays busy until its cleanup is confirmed. Your application decides whether and when to retry; the mesh never retries a request. See the [application API](api.md).

## My app cannot find a model

Run [`mica-mesh connect`](cli.md#connect) on the app device. Use the same URL and key as the app. Press **M** for models. Select one if prompted and press **T** to test the stream. If the test succeeds, press **A** and choose **Chat apps**. Compare the model ID, URL and token limits with your app. For a client under **No direct connection**, see [app compatibility](cli.md#app-guides).

1. In the Controller, check `/agents`. Wait for a ready Agent. A busy model stays listed while it finishes work.
2. In the app, select OpenAI-compatible Chat Completions. Use the Controller's base URL ending in `/v1`. For a remote connection, use the owner API key. A 401 means the Controller rejected the key.
3. Refresh the app's model list. If `GET /v1/models` shows the model and the picker is still empty, enter the exact ID from `/api` in the app's model settings. Choose text chat and turn off tools and vision.

See the [discovery rules](api.md#get-v1models) for pinned models and saved remote assignments.

## Requests that fail

If your app hides the error or reports a different status, check the Controller's `/logs` or its plain service log. Find `chat request failed` by time or [request ID](api.md#request-id). For example, a 400 with a message size limit means you need to send less text. Restarting the Agent with the same settings will not help.

- **Input too long.** Check the [context budget](api.md#context-budget) for your model. It includes the formatted prompt and the full output allowance. A request that does not fit fails with `Input plus output limit exceeds the model context on the Agent. Shorten the input or lower the output limit.` Shorten the prompt, or lower `--max-output-tokens`. A CLI prompt has a 16 KiB limit including the system message. For apps, check `context_length` and `max_input_bytes` in `GET /v1/models`. If Coder 7B starts at 8,192 under memory pressure, close unused apps and restart the Agent.
- **Partial answer.** If the Agent disconnects, check `/agents` on the Controller. You can send a new request as soon as another Agent has the same model ready and enough context. Leave the original Agent running so it can reconnect.
- **Time limit.** Connect allows up to 300 seconds to check a stream. Use `--timeout` with `run` to set a shorter limit for a scripted prompt.
- **Model not supported.** Check `/api` or `GET /v1/models` for the model ID. If the list is empty, use `/agents` to check Agent health. If you set `--model` on the Controller, check that the Agent serves that model.
- **Agent still busy after cancellation.** Check `/agents` on the Controller. Runtime cleanup can outlast the client request. Wait for a ready Agent before sending a new request. Connect never repeats the canceled request.

## Version and protocol mismatch

If the Agent says `This Controller does not support Qwen2.5 Coder 7B`, the Controller's release does not list that model. Update the Controller or use `/stop`, then `/model` to choose a model both releases support. You can keep your enrolment.

Check for a protocol mismatch if you see any of these signs.

- The Agent shows `The Controller rejected this Agent: Agent uses protocol major N. Controller requires M. Install matching releases.`
- Discovery finds no Controller, although a Controller runs on the LAN.
- `/agents` shows `Agent does not support dispatch. Use matching releases on Controller and Agent.` or `Agent health check returned an invalid report. Check that both Macs use matching releases.`

Run `mica-mesh version` on each device. Install the same release on all devices, then restart both roles.

## Runtime problems

| Message | What to do |
| --- | --- |
| `Runtime failed. Wait for Agent recovery.` | The Agent restarts the runtime by itself. It tries up to three times. |
| `Runtime recovery attempts exhausted. Restart the Agent.` | Use `/retry`, or `/stop` then `/start`. Check `/logs` for the cause. |
| `Runtime configuration or files are invalid. Check /doctor on the Agent.` | The runtime cannot start with these files or settings, for example a busy runtime port or a wrong model file. Type `/stop`, fix the cause, then `/start`. |

For a separate start test, stop the Agent and run `mica-mesh doctor --probe`.

## Terminal and display

| Message or symptom | What to do |
| --- | --- |
| `Resize to at least 40 × 12.` | Make the terminal window larger. |
| Function keys do nothing | Press **Fn** with the function key, or use the slash command. |
| `guided mode needs terminal input, output, and errors; use --plain` | Run the command in a terminal without redirection, or add `--plain`. |
| `ui needs terminal input and output; remove --plain and use TERM other than dumb` | Run `mica-mesh ui` in a normal terminal. |
| `Input rejected. …` | A paste is larger than 16 KiB. Use shorter input. |
| `restore terminal: …; reset this terminal before retrying` | Run `reset`, or open a new terminal window. |
| Colours are hard to read | Set `NO_COLOR=1` before you start the role. |

## Report a problem

Open an issue with the [bug report form](https://github.com/AbhinavSingh95/mica-mesh/issues/new/choose). For a security problem, follow the [security policy](../SECURITY.md) instead. Include:

- The output of `mica-mesh version` from each Mac
- The output of `mica-mesh doctor --verbose` for the affected role
- The text from `/logs`, or the stderr of a plain command
- The exact message on the screen, and the steps that caused it
