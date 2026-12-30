# Architecture

This page is for developers and operators who want to know how Mica Mesh works. It describes the two roles, the path of a request, the capacity rules, membership, discovery, the runtime, the mesh protocol, and managed setup. It ends with the repository layout and the current limits.

To use the system, start with [Getting started](getting-started.md). For the HTTP contract, see [Application API](api.md).

## Overview

Mica Mesh is a private inference service for Apple silicon Macs on one LAN. A mesh has one **Controller** and one or more **Agents**. An application sends a request to the Controller. The Controller selects one available Agent. The Agent runs the request on its local **runtime**, a `llama-server` process from llama.cpp. The answer streams back through the Controller to the application.

The user interface says "Agent". Code, logs, and the wire protocol use the older term "worker". Both terms name the same role.

```mermaid
flowchart LR
    App[Application or mica-mesh connect] -->|HTTP| API
    CLI[mica-mesh run] -->|gRPC| CS
    subgraph C[Controller process]
        API[Application API] -->|gRPC| CS[ControllerService]
    end
    subgraph A1[Agent process]
        W1[WorkerService] -->|loopback HTTP| R1[llama-server]
    end
    subgraph A2[Agent process on another Mac]
        W2[WorkerService] -->|loopback HTTP| R2[llama-server]
    end
    CS <-->|gRPC| W1
    CS <-->|gRPC| W2
```

Each request runs completely on one Agent. That Mac must hold the model and its working memory. More Agents let more requests run at the same time. They do not make one request faster.

## Roles and processes

There are exactly two roles. Each role runs in its own process: `mica-mesh controller` or `mica-mesh agent`. To use both roles on one Mac, run them in two terminals. Stopping one role does not stop the other.

| Role | Owns | Needs |
| --- | --- | --- |
| Controller | The application API, Agent membership, health checks, admission, routing, and the response stream | No model and no runtime |
| Agent | One local inference slot, its membership with one Controller, and its own `llama-server` child process | The packaged runtime and the prepared model |

The Controller keeps all state in memory. It has no database. A restarted Controller starts with an empty registry, and the Agents register again.

For scripts, `mica-mesh start --controller --worker` can also run both roles in one process. That Agent registers with its Controller over gRPC and uses the same admission and dispatch path. The guided flow does not offer this mode.

| Listener | Default address | Flag | Reachable from |
| --- | --- | --- | --- |
| Controller gRPC | `0.0.0.0:50051` | `--controller-listen` | Agents and CLI commands on the LAN |
| Application API (HTTP) | `127.0.0.1:8081` | `--http-listen` | Applications. Loopback by default. |
| Agent gRPC | `0.0.0.0:50052` | `--worker-listen` | The Controller |
| Runtime HTTP | `127.0.0.1:8080` | `--runtime-port` | Only its own Agent. Always loopback. |

With `--local`, the Controller and Agent listeners change to `127.0.0.1:50051` and `127.0.0.1:50052`, and the API stays on `127.0.0.1:8081`.

## Request lifecycle

Applications and `mica-mesh connect` use the HTTP API. It calls the Controller’s gRPC service through the shared client. `mica-mesh run` calls that service directly. Both paths share validation, admission and cleanup.

```mermaid
sequenceDiagram
    participant App as Application
    participant API as Application API
    participant C as Controller
    participant A as Agent
    participant R as llama-server
    App->>API: POST /v1/chat/completions
    API->>C: RunInference
    C->>C: Validate, reserve one ready Agent
    C->>A: Dispatch with the expected Agent ID
    A->>R: Apply template, count tokens
    A-->>C: Started
    C-->>API: Started
    API-->>App: First chunk
    R-->>A: Generated text
    A-->>C: TextDelta
    C-->>API: TextDelta
    API-->>App: Content chunk
    A-->>C: Completed, then gRPC OK
    C-->>API: Completed, then gRPC OK
    API-->>App: Finish chunk, then [DONE]
    C->>A: Health probe before reuse
```

1. **HTTP ingress.** The API reads at most 128 KiB, checks the field names and types, and creates a request UUID. It returns this UUID in `X-Request-Id`.
2. **Validation.** The shared client checks the mesh request before it sends it. The Controller checks it again, including the model ID. The Agent checks it a third time. Each check applies the message limits (1–64 messages, the last from `user`, at most 16 KiB of content). It also checks the output limit (1–512 tokens) and the sampling ranges.
3. **Admission.** The Controller selects one ready Agent and records a reservation in one atomic operation. It uses round-robin order. If all healthy Agents are busy, it returns `RESOURCE_EXHAUSTED`. If no Agent is ready, it returns `UNAVAILABLE`. It never queues a request.
4. **Dispatch.** The Controller calls `WorkerService.Dispatch` on the selected Agent. The call carries the Agent process ID from the reservation. The Agent rejects the call if the ID is not its own. Then it takes its local one-slot guard.
5. **Input preparation.** The runtime adapter applies the chat template and counts the tokens. The input plus the requested output must fit in the selected model's context. If it does not fit, the request fails before generation starts.
6. **Generation.** The Agent sends `Started`, then streams text from the runtime as `TextDelta` events of at most 4 KiB each. Each hop sends events one at a time and waits for the next hop. A slow application therefore slows generation and does not fill a buffer.
7. **Completion.** The Agent sends `Completed` only after the runtime confirms that it is idle. The Controller holds `Completed` until the Agent stream ends with gRPC OK. The API sends the finish chunk and `[DONE]` only after that.
8. **Cleanup.** The Controller releases its reservation exactly once when the call ends. It does not reuse the Agent until a new health probe confirms that the runtime is ready and idle. The Agent sends a heartbeat at once when its slot becomes free, so this check starts quickly.

The mesh does not retry. After dispatch, a failed request is never sent to another Agent, because the first Agent may already have run it.

### Cancellation

These events cancel a request: the application closes its connection, the 300-second limit ends, a downstream write fails, or a role shuts down. The Controller also cancels a request when its Agent's membership expires. Cancellation travels the whole chain: API, Controller, Agent, and runtime.

The runtime adapter closes its HTTP stream to `llama-server`. Then it polls the runtime slot every 25 ms for up to 2 seconds until the slot is idle. If the slot does not become idle, the adapter marks the runtime unhealthy and stops the child process. It sends `SIGTERM`, then `SIGKILL` after 2 seconds, and allows 1 more second to reap the child. The Agent keeps its slot busy until this cleanup ends. A forced stop starts the [runtime recovery](#runtime-adapter) process.

## Capacity model

Each Agent has a capacity of one active generation. The runtime runs with one slot (`--parallel 1`), and the Controller rejects a registration with any other capacity. The slot stays busy through input preparation, generation, and cleanup.

Two guards protect the slot:

- The Controller reservation prevents two concurrent requests from selecting the same Agent.
- The Agent's local guard rejects overlapping work with `RESOURCE_EXHAUSTED`, even if the Controller state is stale.

There is no queue, no weighting by hardware, and no least-load algorithm. With capacity one, round-robin order among ready Agents is enough. A faster Mac can serve more requests because it becomes free sooner.

## Membership

An Agent joins one Controller at a time. Membership uses both connection directions, so both must work on the network:

- **Agent to Controller:** `RegisterWorker` and `Heartbeat`.
- **Controller to Agent:** `Health` probes and `Dispatch`.

At registration, the Agent sends a random process UUID (`worker_id`), its endpoint, protocol major, hardware summary, runtime version, model descriptor, capacity, and runtime report. The Controller rejects a different protocol major, an invalid model descriptor, or a capacity other than one with `FAILED_PRECONDITION`. The hardware summary is for display only. It does not affect scheduling.

By default, a local or LAN Controller checks each model ID, digest and context size against the release list. An explicit Controller model restricts registration to that descriptor. The Controller routes requests only to Agents serving the requested ID. See [model discovery](api.md#get-v1models) for the listing rules in each mode.

After registration and each regular heartbeat, the Controller probes the Agent's `Health` RPC at the registered endpoint. The probe checks that the same process answers. If the runtime was still loading at registration, the probe also supplies its version. The Agent stays registered throughout startup. An Agent can receive requests only after a probe confirms that its runtime is ready and idle. If the probe fails, the Agent stays visible as unhealthy, with a reason in the status view.

| Agent state | Meaning |
| --- | --- |
| Starting | The runtime is loading, or a probe has not yet confirmed that the Agent is ready and idle |
| Ready | The runtime is ready, the probe passed, the heartbeat is fresh, and no work is active |
| Busy | A reservation, generation, or cleanup occupies the slot |
| Unhealthy | The runtime failed, or the reverse probe failed |
| Unavailable | The Agent left or its membership expired |

`mica-mesh status` prints these states as `WORKER_STATE_STARTING`, `WORKER_STATE_READY`, and so on.

| Timing | Value |
| --- | --- |
| Heartbeat interval | 2 seconds, and at once when a request ends |
| Registration and regular heartbeat RPC deadline | 2 seconds |
| Final heartbeat on shutdown | One attempt with a 1-second deadline |
| Health probe deadline | 1 second |
| Membership expiry | 10 seconds after the last heartbeat, measured on the Controller clock |
| Registry sweep | Every second |
| Removal of an unavailable Agent | 60 seconds after expiry |
| Agent reconnect delay | 1 second, doubling to 10 seconds, with up to 50% added jitter (capped at 10 seconds) |

**Agent shutdown.** A local or LAN Agent sends its registered endpoint in a final heartbeat. The Controller matches the process ID and endpoint, then marks the Agent unavailable. This leaves any reservation with its original request for cleanup. If the notice fails, the normal expiry rule applies. Older Controllers ignore the new field and receive an unhealthy runtime report.

**Controller restart.** A restarted Controller has a new identity and an empty registry. It answers heartbeats with `NOT_FOUND`. The Agent then registers again at once. While the Controller cannot be reached, the Agent retries with the reconnect delay. The Agent keeps its runtime ready during this time. Requests that were in progress are not replayed.

A restarted Agent gets a new process UUID. Its old entry expires normally. The Controller rejects a new endpoint for an existing process UUID; restart the Agent to change its endpoint.

## Discovery

An Agent, `mica-mesh status`, and `mica-mesh run` find the Controller in one of three ways.

**LAN discovery (default).** The Controller advertises the service `_mica-mesh._tcp.local.` with multicast DNS (mDNS, also called Bonjour). The advertisement contains its LAN IPv4 address, its port, a `controller_id`, and its `protocol_major`. A client browses for 3 seconds, reads at most 256 entries, and ignores Controllers with a different protocol major.

- One compatible Controller: the client uses it.
- No Controller: the client reports an error that names `--controller-address`. An Agent keeps retrying.
- More than one: the client lists their addresses and requires an explicit choice.

The Agent registers the local IPv4 address on its route to the Controller, with its own listener port. `--advertise-address` overrides this address. In LAN mode, a separate Agent cannot register a loopback address. If the Controller Mac has more than one suitable interface, select one with `--advertise-address`. The guided screen asks you to choose.

mDNS works only on one network segment. Client isolation on the network blocks both discovery and the direct TCP connections. On macOS, Local Network privacy can block multicast. The error then names the System Settings page. If advertising fails, the Controller still runs, and Agents can join by address.

**Explicit address.** `--controller-address HOST:PORT` skips discovery. A client with an explicit address never falls back to discovery.

**Loopback (`--local`).** Both roles use loopback listeners. The Agent targets `127.0.0.1:50051`. There is no mDNS and no LAN interface selection. This mode is for two roles on one Mac.

## Runtime adapter

The Agent talks to the runtime through a small interface in `internal/runtime`: `Start`, `Stop`, `Health`, `Capabilities`, and `Generate`. The llama.cpp details stay in `internal/runtime/llamacpp`. Tests use a controllable fake runtime with the same interface.

**Process ownership.** The Agent starts `llama-server` as its own child process, with an argument array and no shell. The child listens only on `127.0.0.1` at the runtime port. The adapter sets one slot, the selected context size, and the Metal device `MTL0` with all layers on the GPU. It also sets offline mode, no context shift, and no idle sleep. It removes `LLAMA_ARG_*` variables from the child environment and sends the child output to the null device. The Agent stops and reaps only its own child. It never stops another process to free a port.

**Readiness.** A running process or an open port is not proof of readiness. `Start` does these checks in order, within 120 seconds:

1. Check the paths and compute the SHA-256 of the complete model file.
2. Check that the runtime reports version `0.5.0` and lists the Metal device `MTL0`.
3. Check that the runtime port is free, then start the child.
4. Poll `/health` every second until it is `ok`.
5. Check `/props` and `/slots`: the configured model, one awake slot, the expected context size, and no active work.
6. Generate one token as a warm-up, then confirm that the slot is idle again.

**Health.** While the runtime is ready, the Agent checks `/health` and `/slots` every second. Each HTTP call has a 1-second limit.

**Recovery.** If the runtime crashes, fails a health check, or fails to start, the Agent marks it unhealthy and stops it. Then it tries up to three recovery starts, after 1, 2, and 4 seconds. If these fail, the Agent stays unhealthy with the message "Runtime recovery attempts exhausted. Restart the Agent." The allowance resets after 60 seconds of healthy operation. Invalid files or configuration do not start recovery. Examples are a wrong checksum, a missing Metal device, or a runtime port in use. The Agent then reports "Runtime configuration or files are invalid. Check /doctor on the Agent."

The Agent sends only a short public message to the Controller. Detailed runtime errors stay in the Agent's local status view.

## Mesh protocol

The mesh uses gRPC over plaintext HTTP/2. The schema is `protocol/mesh/v1/mesh.proto`, package `mica.mesh.v1`.

| RPC | Type | Purpose |
| --- | --- | --- |
| `ControllerService.RegisterWorker` | Unary | Register or refresh an Agent; return the Controller ID and timing |
| `ControllerService.Heartbeat` | Unary | Report runtime state, activity, and the last error |
| `ControllerService.GetClusterStatus` | Unary | Return the Controller ID and a snapshot of each Agent |
| `ControllerService.RunInference` | Server stream | Validate, admit, dispatch, and proxy one request |
| `WorkerService.Dispatch` | Server stream | Check the expected Agent ID, take the slot, and run the request |
| `WorkerService.Health` | Unary | Return the Agent ID, runtime readiness, and activity |

A successful stream has one `Started`, zero or more `TextDelta`, one `Completed`, and then gRPC OK. A failed stream has no `Completed` and ends with a non-OK status. `Completed` alone does not prove success. Generation and control messages are limited to 64 KiB, and status responses to 1 MiB.

**Protocol major 3.** The current protocol major is 3. Major 3 replaced the single prompt with an ordered list of messages. `mica-mesh version` shows the protocol major.

**Compatibility rule.** The Controller accepts only Agents with the same protocol major. Discovery ignores Controllers with a different major. There is no negotiation between majors. Use the same release on the Controller and on all Agents. To upgrade, finish active requests, stop the old roles, and then start the new release on every Mac. Within a major, field numbers stay stable, and removed fields are reserved.

| gRPC status | Meaning | API result |
| --- | --- | --- |
| `INVALID_ARGUMENT` | Invalid input or context overflow | 400 `invalid_request` |
| `NOT_FOUND` | Unknown model. For a heartbeat: unknown membership, so register again. | 404 `model_not_found` |
| `RESOURCE_EXHAUSTED` | All healthy Agents are busy | 429 `mesh_busy` |
| `UNAVAILABLE` | No ready Agent, or the selected Agent cannot serve | 503 `mesh_unavailable` |
| `FAILED_PRECONDITION` | Registration rejected: protocol, model, capacity, or endpoint | Not applicable |
| `DEADLINE_EXCEEDED` | The 300-second limit ended | 504 `timeout` |
| `CANCELLED` | The caller cancelled | No response |
| `INTERNAL` | Runtime failure or a broken stream contract | 500 `upstream_error` |

## Managed setup

**Package.** A release is one macOS installer package, `mica-mesh-<version>-darwin-arm64.pkg`. It installs each version under `/Library/Application Support/Mica Mesh/<version>/` and links `/usr/local/bin/mica-mesh` to that version. The version folder holds `bin/mica-mesh`, `runtime/arm64/llama-server`, licence notices, and `release.json`. The manifest lists the size and SHA-256 of each file. The CLI verifies the files against it before it uses the runtime. The runtime is llama.cpp version `0.5.0`, built from a pinned commit with Metal embedded.

**Release models.** Each Agent serves one of the [release models](cli.md#release-models). The Controller checks the model ID, SHA-256 and context size at registration. The [release list](../internal/config/models.go) defines the exact files. The table describes the default model.

| Field | Value |
| --- | --- |
| Model ID | `qwen2.5-0.5b-instruct-q4_k_m` (Qwen2.5 0.5B Instruct, Q4_K_M) |
| Source | Hugging Face `Qwen/Qwen2.5-0.5B-Instruct-GGUF`, at a pinned revision |
| Size | 491,400,032 bytes |
| SHA-256 | `74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db` |
| Context | 2,048 tokens, input and output together |
| Output limit | Default 128, maximum 512 tokens |

**Setup.** `mica-mesh setup`, or `/setup` in the guided Agent, prepares the model. It verifies the installed package and asks for consent. Then it takes a lock, reuses a model file that still verifies, and checks for free space (the model plus 64 MiB). It downloads over HTTPS into a staging folder, checks the size and SHA-256, and moves the file into place. Last, it writes a setup receipt. The download has a 30-minute limit and no automatic retry. After setup, the Agent works without internet access.

**Data directory.** The Agent keeps all managed data in `~/Library/Application Support/Mica Mesh/`:

| Path | Content |
| --- | --- |
| `models/<sha256>/model.gguf` | The verified model, stored by its digest |
| `installations/<version>-arm64.json` | The default model receipt for this release |
| `installations/<version>-arm64-<model-id>.json` | A separate receipt for each other model |
| `staging/` | Temporary download files |
| `setup.lock` | The lock that allows one setup at a time |
| `hardware-profile.json` | The optional hardware profile from `/profile` |

The receipt is a record of verified files. It is not a security identity. The Agent still computes the model SHA-256 each time it starts the runtime. Manual paths from `--runtime-binary` and `--model-path` stay under operator control. The optional configuration file `~/.config/mica-mesh/config.json` belongs to the operator; the Agent never writes it. A Controller needs no model, receipt, or runtime.

## Boundaries

| Owner | Responsibilities |
| --- | --- |
| Application | User interface, conversation history, persistent memory, retrieval, context selection, workflows, and retry policy |
| Controller | Application API, Agent membership and health, request validation, admission, routing, response delivery, and cancellation |
| Agent and runtime | Model loading, local admission, template and token checks, inference, streaming, runtime caches, and cleanup |
| CLI | Guided setup, role operation, status, diagnosis, app settings and stream checks |

The mesh does not store conversations. Each request carries the context that the application selected. `run` sends one prompt with a fixed system message. Connect uses a fixed test message only when you request a test.

## Repository layout

| Path | Purpose |
| --- | --- |
| `cmd/mica-mesh/` | Executable entry point; selects guided or plain mode and owns the terminal and signals |
| `internal/app/` | Starts the services of a role process (Controller, API, Agent, discovery) and owns their shutdown |
| `internal/chatapi/` | OpenAI-compatible HTTP API on the Controller |
| `internal/cli/` | Command parsing, help text, and the plain commands |
| `internal/client/` | Shared gRPC client that validates the inference stream |
| `internal/config/` | Defaults, configuration file loading, and validation |
| `internal/connect/` | HTTP model discovery, streaming checks and app setup instructions |
| `internal/controller/` | Registry, admission, health probes, and the request proxy |
| `internal/discovery/` | mDNS advertisement and Controller resolution |
| `internal/doctor/` | Local checks without repairs or outbound connections |
| `internal/hardware/` | Best-effort hardware profile for display |
| `internal/protocol/` | Shared validation of wire requests and events, and transport limits |
| `internal/runtime/` | Runtime interface and request limits |
| `internal/runtime/llamacpp/` | Adapter that owns the `llama-server` child, with a model-free test server |
| `internal/setup/` | Release verification, model download, setup receipt, and saved profile |
| `internal/terminal/` | Guided terminal interface for both roles and Connect |
| `internal/testutil/fakeruntime/` | Controllable fake runtime for tests |
| `internal/worker/` | Agent slot, dispatch, membership, and runtime supervision |
| `protocol/mesh/v1/` | Protobuf schema for the mesh protocol |
| `tools/` | Format check, editor package driver, and the Controller smoke check |
| `tools/release/` | Maintainer scripts that build the runtime, collect notices, and assemble the package |
| `tools/release/installer/` | Helper that the package runs to install a version and its command link |
| `tests/integration/` | Tests over real gRPC transports with the fake runtime; no model or LAN |
| `third_party/licenses/` | Licence notices for the terminal interface dependencies |
| `third_party/patches/` | Patches to pinned Go dependencies (terminal and mDNS libraries) |

For build and test commands, see [Development](development.md). For packaging, see [Releasing](releasing.md).

## Current limits

- **Platform.** An Agent needs an Apple silicon Mac, because the runtime uses Metal. The current packaged runtime is built for macOS 26.4 or later. A Controller needs no runtime. A Controller-only build for Intel Macs can be produced from source. It passed the two-Mac test as the Controller. No Intel package exists.
- **One model per Agent.** Agents can serve different models. Each request can generate at most 512 tokens.
- **One Controller.** There is no failover, no leader election, and no persistent state. A Controller restart drops requests in progress.
- **No queue.** Each Agent runs one request. Excess requests get 429 at once.
- **Trusted LAN.** Local and LAN modes use plain HTTP and gRPC. Discovery identifies reachable endpoints.
- **IPv4 only.** mDNS discovery works only on one network segment.
- **Text only.** No tools, images, audio, or structured output.
- **Not yet tested.** Agents on two separate Apple silicon Macs, and a signed package installation. The [two-Mac test](two-mac-test.md) passed with an Intel Controller and two Agents on one Apple silicon Mac. The official OpenAI SDKs for Python and Node passed a check on one Mac. See [Compatibility status](api.md#compatibility-status).

See also the [project README](../README.md) and [Troubleshooting](troubleshooting.md).


## Remote sessions

In remote mode the Linux Controller serves HTTPS to applications and enrolment clients. A Mac opens a separate mutual TLS connection to the same host. The Agent registers its process and model, answers probes, and receives assignments on that connection. The local administration listener stays on loopback.

The scheduler selects an idle Agent with an exact release descriptor for the requested model. Each dispatch has a session-bound assignment ID and the remaining request budget. A bounded credit window lets health and cancellation pass while the client reads text slowly. Loss of the session ends the assignment and triggers Agent cleanup. The Controller waits for a fresh health probe before admitting work after reconnect. The application owns any decision to submit a new request. See the [remote setup](api.md#remote-controller).
