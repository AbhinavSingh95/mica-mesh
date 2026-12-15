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
| Disk space | On each Agent Mac, free space for the model (about 491 MB) plus 64 MiB. |
| Internet | Needed once per Agent Mac, for the model download. After setup, the Agent needs no internet access. |
| Network | For two Macs: a trusted LAN that allows multicast discovery and direct TCP connections in both directions. |
| Permissions | An administrator password to install the package. |

An Intel Mac (macOS 12 or later) can run the Controller with a plain CLI built from source. CI checks this build on an Intel runner, and it passed the two-Mac test as the Controller. See [development](development.md) to build it and the [two-Mac test](two-mac-test.md) to use it.

The LAN setup in this guide uses a trusted network. For an Agent on another network, follow the [remote Controller setup](api.md#remote-controller).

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
| Controller | Receives inference requests and sends each one to an available Agent. It shows connected Agents and lets you send test prompts. Applications use its OpenAI-compatible API at `http://127.0.0.1:8081/v1` by default. |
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
3. At **Network access**, press the key shown for **This Mac only**.
4. The Controller starts and shows **Waiting for an Agent**. It also shows the command to run in the second terminal. With the default ports, this command is `mica-mesh agent --local`.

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

### Send a test prompt

1. In the Controller terminal, wait until the header shows `Agents  1 ready`.
2. Type a short prompt, for example `Name three colours.`, and press **Enter**.
3. The answer streams into the Controller terminal. It ends with one outcome line, for example `✓ Complete · Agent Cedar-71a9e2b4 · First text 31 ms · Total 482 ms · 12 tokens · 281 tok/s`.

Each prompt is a new, independent request. The Controller does not send earlier prompts or answers to the model. Press **Esc** or **Ctrl-C** to cancel an answer while it streams.

### Start the Agent first

You can also start with the Agent:

1. Run `mica-mesh`, select **Agent**, and press **Enter**.
2. Press **Enter** to prepare the files, and **Y** if the Agent asks for approval. Then press **S** to start.
3. At **Network access**, press the key shown for **This Mac only**.
4. The Agent waits and shows the command for the Controller terminal: `mica-mesh controller --local`.

### Try the application API

The Controller serves an OpenAI-compatible Chat Completions API. Send the full conversation in `messages` with each request:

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

The next time you open the Agent, its prepared files are still there. Press **S** to start serving. You do not need to run `/setup` again.

## Join a remote Controller

Use a build with remote support. The earlier `0.1.0-rc.15` package does not have these controls. The Controller runs on the owner's Linux server. You only need the Agent terminal on this Mac.

1. Run `mica-mesh` and choose **Agent**. In the Agent workspace, press **R** beside **Controller**. The Agent stays stopped while it checks for a saved credential.
2. If you see **Join a Controller**, ask the owner for a fresh invitation file. Press **Enter**, drag the file into the terminal and press **Enter** again. You can also paste the file path. The invitation works once and expires after ten minutes.
3. Press **M** to review the models and download sizes. Use **Up** or **Down** and **Enter** to choose. **Esc** keeps the current model. Choose a model your app will request.
4. Press **Enter** to check the files. If the Agent asks for approval, review the source, size and destination. Press **Y** to prepare the files or **N** to go back.
5. Press **S** and wait for **Serving**. Leave this terminal open. The Agent connects out to the Controller.
6. Press **A** for **App setup**. In your app, select OpenAI-compatible Chat Completions and enter the **Base URL** and **Model ID**. Ask the owner for the private **API key**. Keep it separate from the invitation. Older credentials can lack the HTTPS port. In that case, ask the owner for the full base URL ending in `/v1`.

Send a short prompt from your app. Check `/status` for the last request ID on this Mac. If several Agents serve the same model, another Agent can receive the request. See [Test a remote request](api.md#test-a-remote-request) for a command-line check.

Use `/stop` to stop serving. Next time, choose **Agent**, press **R**, then **S** to reuse the saved credential and prepared files. To change Controller, use `/enrol` while stopped.

## Use two Macs on a LAN

In this example, the Controller runs on one Mac and the Agent runs on another Mac. Both Macs must be on the same LAN. See the [two-Mac test](two-mac-test.md) for a complete test procedure.

### Start the Controller

1. On the Controller Mac, run:

   ```sh
   mica-mesh controller
   ```

2. At **Network access**, the Controller shows its listen address, for example `0.0.0.0:50051`, and the LAN interfaces it can use.
3. If there are several interfaces, use **Up** and **Down** to select the interface that connects the two Macs.
4. Press the key shown for **Start on LAN**.
5. The Controller shows the command for the Agent Mac, for example `mica-mesh agent --controller-address 192.168.1.10:50051`. Type `/status` to see the **Controller endpoint** at any time.

### Start the Agent

1. On the Agent Mac, run:

   ```sh
   mica-mesh agent
   ```

2. Press **Enter** to prepare the files. Press **Y** if the Agent asks for approval.
3. Press **S** to start.
4. At **Network access**, select the interface that connects the two Macs, then press the key shown for **Start on LAN**.
5. The Agent starts its runtime and looks for a Controller on the LAN:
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
| `~/.config/mica-mesh/config.json` | Optional configuration file. Mica Mesh reads it but never writes it. | You |

The Agent data folder has this layout:

```text
~/Library/Application Support/Mica Mesh/
  hardware-profile.json                  saved by /profile
  models/SHA256/model.gguf               the verified model
  installations/VERSION-ARCH.json        setup record for each release
  setup.lock                             prevents two setups at once
  staging/                               temporary download files
```

Type `/status` in the Agent to see the folder path. All Agents of the same user on one Mac share the verified model. The folder must belong to you, with no access for other users.

Logs stay in memory. Use `/logs` in a guided role. Plain commands write logs to stderr. Mica Mesh does not write a log file.

## Remove Mica Mesh

The package does not include an uninstaller yet. No removal procedure is defined. Ask the maintainer before you delete installed files.

## Next steps

- [Command reference](cli.md): all commands, options, slash commands and keys
- [Troubleshooting](troubleshooting.md): diagnosis tools and recovery steps
- [Application API](api.md): connect an application to the Controller
- [Architecture](architecture.md): how the Controller and Agents work together
