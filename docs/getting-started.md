# Get started

This guide is for operators who want to run Mica Mesh on their own Macs. It shows how to install the package, run both roles on one Mac, and then run them on two Macs on a LAN. For each command, option and key, see the [command reference](cli.md). If a step fails, see [troubleshooting](troubleshooting.md).

## Current status

Mica Mesh is a release candidate. The latest candidate is `0.1.0-rc.15`.

- The package is unsigned. Signed distribution is pending.
- Packages are not published for download yet. A maintainer gives you the package and its checksum.
- A two-Mac test passed with an Intel Controller and two Agents on one Apple silicon Mac. A test with Agents on two separate Apple silicon Macs and a trial by a new operator are pending.

## What you need

| Item | Requirement |
| --- | --- |
| Agent Mac | A Mac with Apple silicon. The packaged runtime targets macOS 26.4 or later. |
| Controller Mac | A Mac with Apple silicon when you use the package. The Controller needs no model. |
| Disk space | Allow space for the [selected model](cli.md#release-models) plus 64 MiB. The default download is 491.4 MB. |
| Internet | Needed to download each new model. Prepared models work offline on a LAN. |
| Network | For two Macs: a trusted LAN that allows multicast discovery and direct TCP connections in both directions. |
| Permissions | An administrator password to install the package. |

An Intel Mac (macOS 12 or later) can run the Controller with a plain CLI built from source. CI checks this build on an Intel runner, and it passed the two-Mac test as the Controller. See [development](development.md) to build it and the [two-Mac test](two-mac-test.md) to use it.

Use Private LAN in the development build to connect two trusted devices. For an Agent on another network, follow the [remote Controller setup](api.md#remote-controller).

## Install the package

1. Get the `.pkg` file and its SHA-256 checksum from the maintainer.
2. Calculate the checksum of the file. Compare it with the checksum from the maintainer. Do not continue if they differ.

   ```sh
   shasum -a 256 PATH-TO-PACKAGE.pkg
   ```

3. Open the package and follow Installer. Enter an administrator password when Installer asks for it.
4. The package is unsigned, so macOS can refuse to open it. If this occurs, ask the maintainer how to open it. Do not turn off Gatekeeper.
5. Open a new terminal window. Check the installed version:

   ```sh
   mica-mesh version
   ```

   The output names the product version and the mesh protocol major, for example `mica-mesh 0.1.0-rc.15 (protocol 3)`.

The package contains the `mica-mesh` command and its llama.cpp runtime. It does not contain the model. The Agent downloads the model during setup, and only after you approve it.

Use the same release on every Mac. A Controller and an Agent work together only when their protocol majors match. Run `mica-mesh version` on each Mac to compare them.

## The two roles

| Role | What it does |
| --- | --- |
| Controller | Receives inference requests and sends each one to an available Agent. It shows Agent health, models and request counts. Applications use its OpenAI-compatible API at `http://127.0.0.1:8081/v1` by default. |
| Agent | Owns a local llama.cpp runtime that uses Metal on Apple silicon. It prepares the model and serves one request at a time. |

Run each role in its own terminal. Either role can start first. An Agent waits for a Controller, and a Controller waits for Agents. The mesh has no request queue: when all Agents are busy, the mesh rejects a new request at once.

If you already have an invitation, go to [Join a remote Controller](#join-a-remote-controller).

## First run on one Mac

Use two terminal windows on the same Mac. The `--local` option makes both roles use loopback addresses (`127.0.0.1`) and skip LAN discovery.

### Start the Controller

1. In the first terminal, run:

   ```sh
   mica-mesh
   ```

2. The role picker opens. **Controller** is selected. Press **Enter**.
3. At **Controller access**, press **Enter** on **This device only**.
4. When you see **Waiting for Agents**, open a second terminal. Type `/agents` in the Controller if you need the Agent command.

You can also start the Controller directly with `mica-mesh controller --local`.

### Prepare and start the Agent

1. In the second terminal, run:

   ```sh
   mica-mesh agent --local
   ```

2. The Agent opens in its workspace. It is stopped. It does not download files or start the runtime until you tell it to.
3. Press **Enter** to check the model files (`/setup`).
4. If the files need preparation, the Agent shows the model, size, source and storage path. Press **Y** to prepare the files, or **N** to go back. The Agent reuses a verified model file if one is present. Otherwise it downloads about 491 MB over HTTPS and verifies it.
5. When setup is complete, the Agent stays stopped. Press **S** to start serving (`/start`).
6. The Agent loads the model and connects to the Controller. When it is ready and connected, the Agent card shows `● Serving`.

To close the Agent terminal while you work, choose **B** at **Prepared** and press **Enter**. Reopen its controls with `mica-mesh agent`. See [Background Agent](cli.md#background-agent) for pause, stop and start at login.

### Check the connection

1. Wait for **1 ready** on the Controller. Keep both roles running.
2. Open another terminal and run `mica-mesh connect`. Press **Enter** on **This device**. For a different port, paste the base URL from `/api`.
3. Press **M** for models. If several appear, choose one and press **Enter**. Press **T** to send one short test. **Stream verified** shows the time to first text and the total time.
4. Press **Ctrl-C** to exit Connect. The Controller and Agent keep running.

During a test, **Esc** or **Ctrl-C** cancels only the test. Wait for an Agent to become ready before testing again. Connect never repeats a test on its own.

### Start the Agent first

You can also start with the Agent:

1. Run `mica-mesh`, select **Agent**, and press **Enter**.
2. At **Choose a model**, highlight a model with **Up** or **Down**. Qwen2.5 0.5B is the smallest download. Press **P** for an optional [memory estimate](cli.md#release-models) for each model. Press **Enter** to choose.
3. At **Where is the Controller?**, choose **This device only**. Press **Esc** to go back if you want to change your model.
4. At **Review setup**, check the model and connection. If you see **Prepare model**, press **D** for file details, **Esc** to return and **Y** to approve.
5. To test the model first, press **V**. The runtime warms up and stops on this Mac. Press **S** to start serving.
6. In a second terminal, run `mica-mesh controller --local`. The Controller detects the Agent's model.

### Try the application API

In the development build, run `mica-mesh open llm` for chat or `mica-mesh open aider` for Aider Ask. For [Codex CLI](cli.md#codex-cli), start an Agent with Qwen2.5 Coder 7B. Run `mica-mesh open codex` in a trusted project.

Choose the Controller. Review the model and URL. Press **S** to [save a separate profile](cli.md#save-a-profile), then **O** to open the app in this terminal. Use the same command next time. For other apps, run [`mica-mesh connect`](cli.md#connect).

Choose **Chat apps** to copy individual settings or **curl** for a test command. Press **C** to copy the selected value or command.

For manual setup, select **OpenAI-compatible Chat Completions** in your app. From **Applications**, press **M**. Choose a model if prompted. Use these shortcuts on the model settings screen.

1. Press **B** to copy the base URL ending in `/v1`. If the app asks for a full endpoint, press **C** to copy the URL ending in `/v1/chat/completions`.
2. For local use, leave the API key blank. If the app requires a value, enter `local`. For a remote Controller, use the HTTPS URL and an app key.
3. Refresh the app's model list. If the app needs a model ID, press **M** in Connect and paste the ID into the app.
4. Select text chat. Leave tools and vision off. Set the output limit to 512 tokens or less. Send a short prompt.

The [copy shortcuts](cli.md#keyboard-controls) need a build with this feature and a compatible terminal. You can also select and copy the displayed values.

To test the local endpoint separately, use the model ID from `/api`. This example uses the default model.

```sh
curl http://127.0.0.1:8081/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"qwen2.5-0.5b-instruct-q4_k_m","messages":[{"role":"user","content":"Name a fruit."}]}'
```

See the [application API](api.md) for the fields, streaming and errors.

### Send a prompt from a script

`mica-mesh run` sends one prompt and writes the answer to stdout. LAN discovery does not find a Controller that runs with `--local`, so give the address:

```sh
mica-mesh run --controller-address 127.0.0.1:50051 "Name three colours."
```

## Stop and restart

| Action | How |
| --- | --- |
| Stop serving and keep the Agent workspace open | Type `/stop` in the Agent |
| Exit a role | Type `/quit`. Or press **Ctrl-C**; a running role asks you to press it again within 3 seconds |
| Return to the role picker | Type `/roles`, or press **F3** |

Stopping the Controller does not stop the Agent. The Agent keeps its runtime ready and joins again when a Controller returns. Stopping an Agent stops only its own runtime.

To reuse prepared files, press **S** at **Review setup** or in the workspace. The Agent checks the files before it starts.

## Join a remote Controller

Use a build with remote support. The earlier `0.1.0-rc.15` package does not have these controls. The Controller runs on the owner's Linux server. You only need the Agent terminal on this Mac.

1. Run `mica-mesh` and choose **Agent**. Select the model your app will request. Press **Enter**.
2. At **Where is the Controller?**, choose **Private LAN or remote** or press **R**. The Agent checks for a saved credential on this Mac.
3. At **Review setup**, check the Controller address. If you see **Join a Controller**, ask the owner for a fresh invitation file. Press **Enter**, drag the file into the terminal and press **Enter** again. You can also paste the file path. The invitation works once and expires after ten minutes.
4. The Agent checks its local files. **Prepared** means you can go straight to step 5. **Local copy found** means this version needs to verify your copy. **Download needed** means the model is missing. Press **D** for the source, exact size and destination. Press **Esc** to return, then **Y** to approve preparation.
5. Press **S** to serve in this terminal, or **B** then **Enter** to [run in the background](cli.md#background-agent). The Agent connects out to the Controller. Wait for **Serving**.
6. In a new terminal, run `mica-mesh connect`. On the enrolled Mac, press **R** for **Remote Controller**. On another device, paste the **Base URL** from the Agent’s **A** menu. The **Agent link** uses a separate port.
7. Check the HTTPS address. Enter the API key or press **Ctrl-K** if a [private key file](cli.md#connect) is available. The invitation only enrols the Agent.
8. Select your app for [setup instructions](cli.md#app-guides). To test the connection, press **M** from **Applications**, choose a model if prompted and press **T**.

If an older connection lacks the app URL, ask the owner for the HTTPS base URL ending in `/v1`.

Send a short prompt from your app. Check `/status` for the last request ID on this Mac. If several Agents serve the same model, another Agent can receive the request. See [Test a remote request](api.md#test-a-remote-request) for a command-line check.

Use `/stop` to stop serving. Next time, run `mica-mesh agent --remote` to open the remote workspace directly. Check the model and Controller before pressing **S**. Use **M** to change the model or `/enrol` to change the Controller while stopped.

## Use two Macs on a LAN

Use the development build on both devices. Choose a trusted Agent. It can read the requests it serves. Run your app on the Controller device.

1. Run `mica-mesh controller`. Choose **Private LAN**. Check the private IPv4 address and press **L** to start.
2. Press **P** for **Pairing**, then **I** to invite one Agent. Press **C** to copy the file path. In Finder, use **Shift-Command-G** and paste the path to locate the file.
3. Send only the `.mica` file to the Agent through a trusted private channel. It works once for ten minutes. Keep the Controller running.
4. On the Agent, run `mica-mesh agent`. Choose a model and **Private LAN or remote**. Press **Enter** to join. If you already have a saved Controller, press **E** to change it. Drag in the file and press **Enter**. Successful pairing replaces the saved connection.
5. Review any download, then press **S** to serve. On the Controller, press **R** in **Pairing** to refresh. Compare the first eight characters of the enrolment ID with `/status` on the Agent.
6. Run `mica-mesh connect` on the Controller device. Choose **This device**. Use **P** in **Applications** to see how your data travels.

The Controller accepts invitations on TCP 8443 and encrypted Agent sessions on TCP 5443. It keeps app and control access on loopback. If the address changes, issue a fresh invitation. To withdraw an invitation or remove a device, press **P** on the Controller, select its ID with **←/→**, then press **X** and confirm with **Y**.

## Open LAN for compatibility

Open LAN allows unverified devices and sends requests without encryption. Use it only on a trusted network with non-sensitive data. See the [two-Mac test](two-mac-test.md) for the original discovery checks.

### Start the Controller

1. On the Controller Mac, run:

   ```sh
   mica-mesh controller
   ```

2. At **Controller access**, choose **Open LAN · unencrypted**.
3. At **LAN access**, check the listener and app API addresses. Select the interface that connects the two Macs.
4. Use a trusted LAN. Mesh traffic is unencrypted. Press **L** to start on the LAN.
5. Type `/agents` in the Controller for the Agent command with the selected address. Use `/status` to see the **Controller endpoint**.

### Start the Agent

1. On the Agent Mac, run:

   ```sh
   mica-mesh agent
   ```

2. Choose the model to serve. Select **Open LAN · unencrypted**.
3. At **Review setup**, confirm the model and connection. If preparation is needed, press **D** for file details, **Esc** to return and **Y** to approve.
4. Press **S** to start. At **Network access**, select the interface that connects the two Macs. Press **L** to confirm LAN access.
5. The Agent starts its runtime and looks for a Controller on the LAN.
   - If it finds one Controller, it connects to it.
   - If it finds several Controllers, select one with **Up** and **Down**, then press **Enter**.
   - If it finds none, type `/controller` (or press **F4**). Enter the Controller endpoint from the Controller's `/status`, for example `192.168.1.10:50051`.

You can skip discovery. Give the address when you start the Agent:

```sh
mica-mesh agent --controller-address 192.168.1.10:50051
```

### Allow network access

- The first time a role uses the LAN, macOS asks whether your terminal app may find and connect to devices on your local network. Select **Allow** on both Macs. If you blocked it, see [troubleshooting](troubleshooting.md).
- Each Agent connects to the Controller, and the Controller also connects back to each Agent. Both directions must work. The default ports are TCP 50051 on the Controller Mac and TCP 50052 on the Agent Mac.
- Discovery uses multicast DNS (Bonjour). Networks with client isolation, such as many guest Wi-Fi networks, block discovery and direct connections.

### Serve applications on other Macs

The application API listens on `127.0.0.1:8081` by default, so only applications on the Controller Mac can use it. To serve applications on other Macs, start the Controller with a LAN address for the API:

```sh
mica-mesh controller --http-listen 192.168.1.10:8081
```

Do this only on a trusted LAN. The LAN API accepts requests from anyone who can reach it.

## Where files live

| Location | Contents | Owner |
| --- | --- | --- |
| `/Library/Application Support/Mica Mesh/VERSION/` | The installed release: `bin/mica-mesh`, the runtime, licence notices and `release.json`. Each installed version has its own folder. | Installer |
| `/usr/local/bin/mica-mesh` | A link to the active version of the command | Installer |
| `~/Library/Application Support/Mica Mesh/` | Agent data: the model, setup records and the optional hardware profile | Agent |
| `~/Library/Application Support/Mica Mesh/Apps/` | Optional profiles. LLM can also store its own key and history here. | Connect and your apps |
| `~/.config/mica-mesh/config.json` | Optional configuration file. Mica Mesh reads it but never writes it. | You |

The Agent data folder has this layout:

```text
~/Library/Application Support/Mica Mesh/
  hardware-profile.json                  optional saved profile
  models/SHA256/model.gguf               the verified model
  installations/VERSION-ARCH.json        default model record
  installations/VERSION-ARCH-ID.json     other model records
  setup.lock                             prevents two setups at once
  staging/                               temporary download files
```

Type `/status` in the Agent to see the folder path. All Agents of the same user on one Mac share the verified files. The folder must belong to you, with no access for other users.

Logs stay in memory. Use `/logs` in a guided role. Plain commands write logs to stderr. Mica Mesh does not write a log file.

## Remove Mica Mesh

The package does not include an uninstaller yet. No removal procedure is defined. Ask the maintainer before you delete installed files.

## Next steps

- [Command reference](cli.md): all commands, options, slash commands and keys
- [Troubleshooting](troubleshooting.md): diagnosis tools and recovery steps
- [Application API](api.md): connect an application to the Controller
- [Architecture](architecture.md): how the Controller and Agents work together
