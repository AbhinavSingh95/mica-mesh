# Mica Mesh

A private LAN inference service with one Controller, Agents running local models, and streamed responses. Applications send inference requests to the Controller; the mesh assigns each request to an available Agent.

The MVP runs on Apple silicon Macs; the recorded test machine is an M4 Pro MacBook Pro. It assigns complete requests to workers, with a replaceable runtime adapter and Bazel as the mesh build/test entry point.

Applications own conversation history, persistent memory, retrieval, and context selection. Mica Mesh owns inference and mesh operation. The CLI provides guided setup, status, diagnosis, and independent test prompts; building a full chat client is outside the product scope.

## Current release and first run

The last local preview package uses revision `0119306` and mesh protocol major 2. The current source uses protocol major 3, which carries ordered messages; older Agents cannot join it. Use the same release on the Controller and all Agents. The package is unsigned. Signed distribution, a physical two-Mac test, and a fresh-operator trial are pending. See the [local first-run validation record](docs/validation.md#local-first-run).

To try the local preview, follow the [two-terminal guide](docs/setup.md#use-two-terminals-on-one-mac). After installation, use the commands below.

1. Run `mica-mesh`, select **Controller**, then press **L** for **This Mac only**.
2. Open a second terminal and run the command the Controller displays. The default is `mica-mesh agent --local`.
3. In Agent, press **Enter** to check the files. Review and approve preparation if prompted, then press **S** to start.
4. When Controller shows **1 ready**, enter a prompt. Both terminals stay open while the response streams.

For two Macs, follow the [LAN instructions](docs/setup.md#use-the-lan). The [setup guide](docs/setup.md) covers installation, offline use, and recovery.

## Application API

The Controller serves an OpenAI-compatible Chat Completions endpoint. The default base URL is `http://127.0.0.1:8081/v1`. Each request is independent: send the full conversation in `messages`. The Controller gives it to one available Agent.

```sh
curl http://127.0.0.1:8081/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"qwen2.5-0.5b-instruct-q4_k_m","messages":[{"role":"user","content":"Name a fruit."}]}'
```

- Fields: `model` (the Controller model ID), `messages` (roles `system`, `developer`, `user`, `assistant`; text content or text parts; the last message from `user`), `max_completion_tokens` or `max_tokens` (1–512, default 128), `stream`, `stream_options.include_usage`, `temperature`, `top_p`, `stop`, `seed`, `n` (1 only), `response_format` (text only), and `user`. Any other field returns 400 and names the field.
- `GET /v1/models` lists the served model.
- When every Agent is busy, the API returns 429 at once. The mesh has no queue. Retry later.
- There is no authentication. The API listens on loopback by default. Use `--http-listen HOST:PORT` only on a trusted LAN.
- Compatibility is tested with `curl` and automated tests. External client SDKs are not tested yet.

The [application API contract](docs/mvp-technial-design.md#application-api) gives the full behaviour and error codes.

## Development documents

| Read | Document | Purpose |
| --- | --- | --- |
| 1 | [Agent coding standards](AGENTS.md) | Simple code, ownership, dependencies, testing, and verification rules |
| 2 | [Vision](docs/vision.md) | Purpose, scope, and the core demonstration |
| 3 | [MVP technical design](docs/mvp-technial-design.md) | Architecture, protocol, behaviour, and acceptance criteria |
| 4 | [Core implementation plan](docs/superpowers/plans/2026-10-03-mica-mesh-mvp.md) | Core implementation history and pending hardware checks |
| 5 | [Managed setup plan](docs/superpowers/plans/2026-10-04-managed-setup-and-distribution.md) | Native package, model preparation, configuration, and doctor commands |
| 6 | [Guided CLI plan](docs/superpowers/plans/2026-10-04-guided-cli-experience.md) | Controller and Agent flows, separate terminals, input, and cleanup |
| 7 | [User setup guide](docs/setup.md) | Installation, separate roles, keyboard controls, and scripts |
| 8 | [Maintainer release guide](docs/release.md) | Verified native inputs, package/signing workflow, and release evidence |

The [architecture review](docs/mvp-architecture-review.md) explains the foundation changes and the conditions for expanding the mesh. The [validation record](docs/validation.md) preserves results by source revision.

## Developer Build and Test

Use [Bazelisk 1.29.0](https://github.com/bazelbuild/bazelisk/releases/tag/v1.29.0) as `bazel` on your PATH. It reads `.bazelversion` and downloads Bazel 8.5.0. A separately installed fixed-version Bazel does not follow that pin. On macOS, install Apple's Command Line Tools with `xcode-select --install` if absent; native linking and the race detector use that C toolchain. Initial dependency/toolchain preparation needs internet access. Ordinary test actions need no network, model, GPU, or peer.

```sh
bazel build //cmd/mica-mesh:mica-mesh
bazel test //...
bazel test --config=race //internal/runtime/llamacpp:llamacpp_test
bazel run //cmd/mica-mesh:mica-mesh -- --help
```

The standalone executable is `bazel-bin/cmd/mica-mesh/mica-mesh_/mica-mesh`. The executable supports `start`, `status`, and `run`, with automatic discovery or explicit controller addresses. Prepare the external runtime/model using the [maintainer release guide](docs/release.md#manual-source-development-assets) before enabling a worker. For example:

```sh
# Controller-only: no runtime/model paths required.
bazel run //cmd/mica-mesh:mica-mesh -- start --controller
# Worker, after configuring absolute runtime_binary and model_path in the config file.
bazel run //cmd/mica-mesh:mica-mesh -- start --worker --controller-address 192.168.1.10:50051
bazel run //cmd/mica-mesh:mica-mesh -- status --controller-address 192.168.1.10:50051
bazel run //cmd/mica-mesh:mica-mesh -- run --controller-address 192.168.1.10:50051 "Explain attention simply"
```

Replace the example controller address with its reachable address. Configuration defaults to `~/.config/mica-mesh/config.json`; `--config PATH` selects another file. Generated text goes to stdout, with identity/timing/errors on stderr. Ctrl-C cooperatively stops owned work. Omit `--controller-address` to discover a unique compatible controller during a three-second browse. Multiple controllers require explicit selection. Use `--advertise-address` with a concrete local IPv4 address when interface selection is ambiguous. Physical two-Mac acceptance is still pending.

The build downloads its own Go SDK and generates Protobuf/gRPC code through Bazel. A system Go SDK or `protoc` installation is unnecessary. Generated files remain in Bazel outputs. `bazel build //protocol/mesh/v1:mesh_go_proto` compiles the mesh messages and generated service/client interfaces with both pinned generators. This replaces Task 1's temporary toolchain fixture.

| Tool or dependency | Exact version | Declared in |
| --- | --- | --- |
| Bazelisk launcher | 1.29.0 | Bootstrap prerequisite above |
| Bazel | 8.5.0 | `.bazelversion` |
| Go SDK and gofmt | 1.26.8 | `go.mod`, imported by `go_sdk.from_file` |
| rules_go | 0.64.1 | `MODULE.bazel` |
| Gazelle | 0.51.3 | `MODULE.bazel` |
| Protobuf compiler | 33.4 | `MODULE.bazel` (native prebuilt toolchain) |
| grpc-go | 1.71.0 | `go.mod` |
| Go Protobuf runtime / protoc-gen-go | 1.36.10 | `go.mod` |
| protoc-gen-go-grpc | 1.5.1 | `go.mod` |
| Buildifier | 8.5.1, wrapper 8.5.1.3 | `MODULE.bazel` |
| rules_shell | 0.6.1 | `MODULE.bazel` |

Release sources: [Bazel](https://github.com/bazelbuild/bazel/releases/tag/8.5.0), [Go](https://go.dev/doc/devel/release), [rules_go](https://github.com/bazel-contrib/rules_go/releases/tag/v0.64.1), [Gazelle](https://github.com/bazel-contrib/bazel-gazelle/releases/tag/v0.51.3), [Protobuf](https://github.com/protocolbuffers/protobuf/releases/tag/v33.4), and [Buildifier wrapper](https://github.com/keith/buildifier-prebuilt/releases/tag/8.5.1.3). The Go dependencies match the [rules_go release's module declarations](https://github.com/bazel-contrib/rules_go/blob/v0.64.1/go.mod). `go.sum` and `MODULE.bazel.lock` record checksums and the resolved dependency graph; maintain them with the pinned tools.

### Maintaining the Build

```sh
# Update Go dependency checksums using the downloaded SDK.
bazel run @rules_go//go -- mod download all
# Reconcile module imports and generated BUILD declarations.
bazel mod tidy
bazel run //:gazelle
# Format Go source and build files, then verify formatting.
bazel run @rules_go//go -- fmt ./...
bazel run @buildifier_prebuilt//:buildifier -- -mode=fix -r .
bazel test //:format_check
```

The format test uses declared source runfiles, pinned gofmt, and pinned Buildifier. When adding a package, expose its sources through a `format_srcs` filegroup and include it in the root group. `nogo` runs Go vet analyzers while compiling first-party `cmd` and `internal` packages; dependency packages and generated protocol code are excluded. These checks share the Bazel build rather than adding a second build pipeline.

### Editor Setup

For editors using `gopls`, set `GOPACKAGESDRIVER` to the absolute path of `tools/gopackagesdriver.sh`. This uses [rules_go's package driver](https://github.com/bazel-contrib/rules_go/blob/v0.64.1/docs/editors.md) so generated packages resolve through Bazel. Ensure the editor's PATH also finds Bazelisk as `bazel`. Run the build once to prepare the SDK.

For VS Code's Go extension, these workspace settings select the downloaded SDK and driver:

```json
{
  "go.goroot": "${workspaceFolder}/bazel-${workspaceFolderBasename}/external/rules_go++go_sdk+go_sdk",
  "go.toolsEnvVars": {
    "GOPACKAGESDRIVER": "${workspaceFolder}/tools/gopackagesdriver.sh"
  },
  "go.buildOnSave": "off",
  "go.vetOnSave": "off",
  "gopls": {
    "build.directoryFilters": ["-bazel-bin", "-bazel-out", "-bazel-testlogs", "-bazel-mica-mesh"],
    "build.workspaceFiles": ["**/BUILD.bazel", "**/*.bzl", "go.mod", "go.sum"],
    "ui.codelenses": {"test": false, "tidy": false, "generate": false}
  }
}
```

Use the Bazel commands above for tests and dependency maintenance. Editor UI behaviour still needs confirmation in an editor; local verification is recorded in the implementation plan's Task 1 completion note.
