# Mica Mesh

[![CI](https://github.com/AbhinavSingh95/mica-mesh/actions/workflows/ci.yml/badge.svg)](https://github.com/AbhinavSingh95/mica-mesh/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/license-Apache%202.0-blue.svg)](LICENSE)

Mica Mesh turns the Macs on your local network into one private inference service. A **Controller** accepts requests from applications and from the CLI. It gives each request to an available **Agent**. Each Agent runs a local model with llama.cpp on Apple silicon and streams the answer back.

Applications use an OpenAI-compatible Chat Completions API. Local and LAN deployments keep requests on your network. In remote mode, applications send requests to your Linux Controller over HTTPS. The Mac connects out to that Controller.

> **Status: MVP.** Release candidates are unsigned and not yet published. Automated tests pass. A two-Mac test passed with an Intel Controller and two Agents on one Apple silicon Mac. Agents on two separate Apple silicon Macs, signed distribution, and a first-time user trial are pending. See [Project status](#project-status).

## How it works

```mermaid
flowchart LR
    app["Application"] -- "Chat Completions (HTTP)" --> controller["Controller"]
    cli["mica-mesh CLI"] -- "gRPC" --> controller
    controller -- "gRPC" --> agent1["Agent on Mac 1"]
    controller -- "gRPC" --> agent2["Agent on Mac 2"]
    agent1 --> runtime1["llama.cpp with Metal"]
    agent2 --> runtime2["llama.cpp with Metal"]
```

- **Whole requests.** Each request runs from start to finish on one Agent. The mesh does not split a model across machines.
- **One request per Agent.** An Agent serves one request at a time. There is no queue: when every Agent is busy, the Controller rejects the request at once, and the API returns HTTP 429.
- **Discovery.** Agents find the Controller with mDNS on the LAN. You can also give the address.
- **Stateless requests.** The application sends the whole conversation with each request. The mesh stores no conversations, memory, or retrieval data.
- **Model selection.** Each Agent serves one release model. The default is Qwen2.5 0.5B Instruct (491 MB). The remote Controller also routes the 1.5B model (1.12 GB). Agent setup asks before downloading.
- **Two roles, two processes.** Controller and Agent each run in their own process and terminal, also on one Mac.

Read [architecture.md](docs/architecture.md) for the request lifecycle, capacity, membership, and failure handling.

## Requirements

| Role | Mac | macOS | Notes |
| --- | --- | --- | --- |
| Agent | Apple silicon | 26.4 or later | Runs the model with Metal. Needs internet access once, for the model download. |
| Controller | Apple silicon | 12 or later | Installs from the same package. Needs no model or runtime. |
| Controller | Intel | 12 or later | Runs a plain CLI built with `bazel build --config=intel`. Passed the two-Mac test as the Controller. |

LAN mode uses a trusted network with multicast discovery and TCP in both directions. Remote mode uses an owner API key and enrolled Agents. See the [remote setup](docs/api.md#remote-controller) and [security model](SECURITY.md).

## Quick start on one Mac

A maintainer provides the package. Install it, then open a new terminal.

1. Run `mica-mesh`, select **Controller**, then press the key shown for **This Mac only**.
2. Open a second terminal and run the command that the Controller shows. The default is `mica-mesh agent --local`.
3. In the Agent workspace, press **Enter** to check the model files. Review the download and press **Y** to prepare them. Then press **S** to start serving.
4. When the Controller shows **1 ready**, type a prompt and press **Enter**. The answer streams in the Controller terminal.

Keep both terminals open while you work. Type `/api` in the Controller to see the settings for your app.

Already have a remote Controller? In a build with remote support, run `mica-mesh`, choose **Agent** and press **R**. See [Join a remote Controller](docs/getting-started.md#join-a-remote-controller) for the invitation and app setup steps.

## Call the API

The Controller serves the API at `http://127.0.0.1:8081/v1` by default:

```sh
curl http://127.0.0.1:8081/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"qwen2.5-0.5b-instruct-q4_k_m","messages":[{"role":"user","content":"Name a fruit."}]}'
```

Streaming, limits, and error codes are in the [API reference](docs/api.md).

## Documentation

| Guide | For |
| --- | --- |
| [Getting started](docs/getting-started.md) | Installing, the two roles, and the first run on one Mac or two |
| [CLI reference](docs/cli.md) | Commands, options, configuration, slash commands, and keys |
| [API reference](docs/api.md) | The Chat Completions API for applications |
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
| Chat Completions API (JSON and streaming) | Implemented; tested with `curl`, automated tests, and the official OpenAI SDKs for Python and Node. See [Compatibility status](docs/api.md#compatibility-status). |
| Cancellation, cleanup, Agent loss, and Controller restart | Implemented; automated tests and one-Mac native checks pass |
| Two-Mac test | Passed on 9 December 2026: all 11 checks with an Intel Controller and two Agents on one Apple silicon Mac. Agents on two separate Apple silicon Macs not yet tested. See the [runbook](docs/two-mac-test.md). |
| Intel Controller | CI cross-builds it and smoke-checks it on an Intel runner. Passed the two-Mac test as the Controller. |
| Remote Linux Controller and Mac Agent | A public Linux x86-64 Controller routed JSON and streaming requests to an M4 Pro. A separate client also confirmed a successful request. Cancellation and recovery after a simulated Agent stall passed. A physical network change remains to be tested. |
| Signed and notarized package | Pending |

The Stage 2 checkpoint also requires two physical Apple silicon Agents and four weeks of outside use.

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) for the scope and the change workflow, and the [development guide](docs/development.md) for the build. In short:

```sh
bazel build //cmd/mica-mesh:mica-mesh
bazel test //...
```

## Licence

Mica Mesh is licensed under the [Apache License 2.0](LICENSE). The package includes third-party notices for the Go dependencies and llama.cpp. The model is downloaded from its publisher under its own licence.
