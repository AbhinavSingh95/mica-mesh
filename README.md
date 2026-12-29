# Mica Mesh

[![CI](https://github.com/AbhinavSingh95/mica-mesh/actions/workflows/ci.yml/badge.svg)](https://github.com/AbhinavSingh95/mica-mesh/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/license-Apache%202.0-blue.svg)](LICENSE)

Mica Mesh turns the Macs on your local network into one private inference service. A **Controller** accepts requests from applications and from the CLI. It gives each request to an available **Agent**. Each Agent runs a local model with llama.cpp on Apple silicon and streams the answer back.

Applications use Chat Completions or the experimental [Responses API](docs/api.md#post-v1responses). Local and LAN deployments keep requests on your network. In remote mode, applications send requests to your Linux Controller over HTTPS. The Mac connects out to that Controller.

> **Status: MVP.** Release candidates are unsigned and not yet published. Automated tests pass. A two-Mac test passed with an Intel Controller and two Agents on one Apple silicon Mac. Agents on two separate Apple silicon Macs, signed distribution, and a first-time user trial are pending. See [Project status](#project-status).

## How it works

```mermaid
flowchart LR
    app["Application or mica-mesh connect"] -- "Inference API (HTTP)" --> controller["Controller"]
    cli["mica-mesh run"] -- "gRPC" --> controller
    controller -- "gRPC" --> agent1["Agent on Mac 1"]
    controller -- "gRPC" --> agent2["Agent on Mac 2"]
    agent1 --> runtime1["llama.cpp with Metal"]
    agent2 --> runtime2["llama.cpp with Metal"]
```

- **Whole requests.** Each request runs from start to finish on one Agent. The mesh does not split a model across machines.
- **One request per Agent.** An Agent serves one request at a time. There is no queue: when every Agent is busy, the Controller rejects the request at once, and the API returns HTTP 429.
- **Discovery.** In Open LAN mode, Agents find the Controller with mDNS. You can also give the address.
- **Stateless requests.** The application sends the whole conversation with each request. The mesh stores no conversations, memory, or retrieval data.
- **Model selection.** Choose a [release model](docs/cli.md#release-models) for quick tests, general text or coding. Each Agent serves one model. Setup asks before downloading. The Controller routes each request by model ID.
- **Two roles, two processes.** Start the Controller and Agent in separate terminals. On macOS, you can [run the Agent in the background](docs/cli.md#background-agent) and close its terminal.

Read [architecture.md](docs/architecture.md) for the request lifecycle, capacity, membership, and failure handling.

## Requirements

| Role | Mac | macOS | Notes |
| --- | --- | --- | --- |
| Agent | Apple silicon | 26.4 or later | Runs the model with Metal. Needs internet access once, for the model download. |
| Controller | Apple silicon | 12 or later | Installs from the same package. Needs no model or runtime. |
| Controller | Intel | 12 or later | Runs a plain CLI built with `bazel build --config=intel`. Passed the two-Mac test as the Controller. |

For two devices on one network, use [Private LAN](docs/getting-started.md#use-two-macs-on-a-lan) in the development build. The Controller invites each Agent and encrypts the connection. Open LAN discovery has no encryption or authentication. For other networks, use a [remote Controller](docs/api.md#remote-controller) with HTTPS and separate app keys. Read the [security model](SECURITY.md) before sharing code.

## Quick start on one Mac

A maintainer provides the package. Install it, then open a new terminal.

1. Run `mica-mesh` and select **Controller**. Press **Enter** on **This device only**. The Controller shows **Waiting for Agents**.
2. In a second terminal, run `mica-mesh` and select **Agent**. Choose **Qwen2.5 0.5B**, then **This device only**.
3. At **Review setup**, the Agent checks for a prepared model. If it needs preparation, press **D** for file details, **Esc** to return and **Y** to approve. Press **S** to start serving.
4. When the Controller shows **1 ready**, run [`mica-mesh connect`](docs/cli.md#connect) in a new terminal. Press **Enter** on **This device**. Press **M** for models. Choose one if prompted. Press **T** to test it. **Stream verified** confirms that the app API returned a complete response.

Keep the Controller and Agent running. Connect can close after the test. Press **A** in the Controller for Agents, **U** for usage or **L** for logs.

To join a remote Controller, select **Agent**, choose a model, then select **Private LAN or remote**. See [Join a remote Controller](docs/getting-started.md#join-a-remote-controller) for the invitation and app setup steps.

## Call the API

The Controller serves the API at `http://127.0.0.1:8081/v1` by default:

```sh
curl http://127.0.0.1:8081/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"qwen2.5-0.5b-instruct-q4_k_m","messages":[{"role":"user","content":"Name a fruit."}]}'
```

To connect a chat or coding app, follow the [app setup steps](docs/getting-started.md#try-the-application-api). See the [API reference](docs/api.md) for streaming, limits and error codes.

## Documentation

| Guide | For |
| --- | --- |
| [Getting started](docs/getting-started.md) | Installing, the two roles, and the first run on one Mac or two |
| [CLI reference](docs/cli.md) | Commands, options, configuration, slash commands, and keys |
| [API reference](docs/api.md) | Chat Completions, Responses and model discovery |
| [Architecture](docs/architecture.md) | How the Controller, Agents, and runtime work together |
| [Troubleshooting](docs/troubleshooting.md) | Diagnosis and recovery steps |
| [Two-Mac test](docs/two-mac-test.md) | Running and recording the test across two Macs |
| [Development](docs/development.md) | Building, testing, tooling, and CI |
| [Releasing](docs/releasing.md) | Building the runtime, packaging, and signing |

## Project status

| Area | State |
| --- | --- |
| Guided Controller and Agent screens, plain commands for scripts | Implemented and tested |
| Managed setup: package, pinned model download after consent, `doctor` | Implemented and tested |
| [App launch](docs/cli.md#save-a-profile) | In the development build, run `mica-mesh open llm` or `mica-mesh open aider`. Choose a Controller and save your model on first use. |
| [Codex CLI](docs/cli.md#codex-cli) | Experimental in the development build. Select Codex CLI in `mica-mesh connect`. Run `mica-mesh open codex` in a project to use Qwen2.5 Coder 7B in read-only mode. |
| Chat Completions API (JSON and streaming) | Tested with `curl`, LLM, Aider Ask and the OpenAI SDKs for Python and Node. See [Compatibility status](docs/api.md#compatibility-status). |
| Cancellation, cleanup, Agent loss, and Controller restart | Implemented; automated tests and one-Mac native checks pass |
| Two-Mac test | Passed on 9 December 2026: all 11 checks with an Intel Controller and two Agents on one Apple silicon Mac. Agents on two separate Apple silicon Macs not yet tested. See the [runbook](docs/two-mac-test.md). |
| Intel Controller | CI cross-builds it and smoke-checks it on an Intel runner. Passed the two-Mac test as the Controller. |
| Remote Linux Controller and Mac Agent | Supports HTTPS requests and streaming through an outbound Agent connection. See [remote setup](docs/api.md#remote-controller). |
| Signed and notarized package | Pending |

Each request runs on one Agent. Mica Mesh does not split a model across devices.

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) for the scope and the change workflow, and the [development guide](docs/development.md) for the build. In short:

```sh
bazel build //cmd/mica-mesh:mica-mesh
bazel test //...
```

## Licence

Mica Mesh is licensed under the [Apache License 2.0](LICENSE). The package includes third-party notices for the Go dependencies and llama.cpp. The model is downloaded from its publisher under its own licence.
