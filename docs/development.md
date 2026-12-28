# Development

This guide is for contributors who build, test, and change Mica Mesh. Read [CONTRIBUTING.md](../CONTRIBUTING.md) for the change workflow and [architecture.md](architecture.md) for how the parts fit together.

## Prerequisites

- An Apple silicon Mac. The Intel build setting below cross-builds the Controller only.
- Apple's Command Line Tools. Install them with `xcode-select --install` if they are absent. Native linking and the race detector use this C toolchain.
- [Bazelisk 1.29.0](https://github.com/bazelbuild/bazelisk/releases/tag/v1.29.0) on your PATH as `bazel`. It reads `.bazelversion` and downloads Bazel 8.5.0. A separately installed, fixed-version Bazel does not follow that pin.

Bazel downloads its own Go SDK and generates the Protobuf and gRPC code. You do not need a system Go SDK or `protoc`. The first build needs internet access. Ordinary test actions need no network, model, GPU, or peer.

## Build and test

```sh
bazel build //cmd/mica-mesh:mica-mesh
bazel test //...
bazel run //cmd/mica-mesh:mica-mesh -- --help
```

Bazel writes the CLI to `bazel-bin/cmd/mica-mesh/mica-mesh_/mica-mesh`.

| Task | Command |
| --- | --- |
| Run one test target | `bazel test //internal/controller:controller_test` |
| Run tests that match a name | `bazel test //internal/terminal:terminal_test --test_filter=TestAgent` |
| Run the race detector | `bazel test --config=race //cmd/... //internal/... //tests/... //tools/release/installer/...` |
| Check formatting | `bazel test //:format_check` |
| Cross-build the CLI for Intel Macs | `bazel build --config=intel //cmd/mica-mesh:mica-mesh` |
| Smoke-check a built Controller | `tools/smoke_controller.sh PATH_TO_MICA_MESH` |

Run the race detector when a change touches shared state, goroutines, cancellation, or cleanup. A clean race run covers only the paths that the tests execute. Race mode cannot analyse the Gazelle targets in the root package, so run it on the Go packages, not on `//...`.

The Intel build writes to its own `darwin_amd64` output folder, so it does not replace the native CLI. The Intel CLI runs the Controller role. The Agent role needs Apple silicon, because its runtime uses Metal.

## Run from source

On an Apple silicon Mac, install the macOS package once. Run the CLI through Bazel or directly from `bazel-bin`. Each build uses the current source and model catalogue. The Agent checks the runtime from the installation selected by `/usr/local/bin/mica-mesh`. The CLI version stays `development`.

To test [Connect and Codex CLI](cli.md#codex-cli) with a development build, run these commands from the repository root after building. This sets the search path for the current shell only.

```sh
export PATH="$PWD/bazel-bin/cmd/mica-mesh/mica-mesh_:$PATH"
mica-mesh connect
```

Save the Codex profile and exit Connect. In the same terminal, change to a trusted project and run `mica-mesh open codex`. The installed CLI stays unchanged.

To run both roles locally, start a Controller in one terminal.

```sh
bazel run //cmd/mica-mesh:mica-mesh -- controller --local
```

Start the Agent in a second terminal. For an enrolled remote Agent, skip the local Controller and replace `--local` with `--remote`.

```sh
bazel run //cmd/mica-mesh:mica-mesh -- agent --local \
  --model qwen2.5-coder-7b-instruct-q4_k_m
```

Press **S** to start with prepared files. For a new model or package, use `/setup` first. Setup verifies an existing download and saves a receipt for the package and model. Rebuilding the CLI keeps that receipt.

Use `doctor` to check the selected package and test startup without joining a Controller.

```sh
bazel run //cmd/mica-mesh:mica-mesh -- doctor --role agent --probe --verbose \
  --model qwen2.5-coder-7b-instruct-q4_k_m
```

Keep the Bazel binary in its output directory. A packaged CLI always checks its own release. To run without a package, supply absolute paths for both `--runtime-binary` and `--model-path`. The [release guide](releasing.md) explains how to prepare the runtime.

The Controller needs no runtime or model:

```sh
bazel run //cmd/mica-mesh:mica-mesh -- start --controller
bazel run //cmd/mica-mesh:mica-mesh -- status --controller-address 192.168.1.10:50051
bazel run //cmd/mica-mesh:mica-mesh -- run --controller-address 192.168.1.10:50051 "Explain attention simply"
```

Replace the example address with the Controller's reachable address. The [CLI reference](cli.md) lists every command and option.

## Repository layout

| Path | Contents |
| --- | --- |
| `cmd/mica-mesh/` | The executable entry point and end-to-end tests that drive the built CLI in a terminal |
| `internal/app/` | Process composition: starts and stops the Controller and Agent services |
| `internal/chatapi/` | The OpenAI-compatible Chat Completions HTTP API on the Controller |
| `internal/cli/` | Argument parsing, help text, and the plain commands |
| `internal/client/` | The shared gRPC client for the mesh |
| `internal/config/` | Configuration defaults, the configuration file, and validation |
| `internal/controller/` | Agent registry, admission, Agent selection, and the Controller gRPC service |
| `internal/discovery/` | mDNS advertisement and browsing on the LAN |
| `internal/doctor/` | The `doctor` checks |
| `internal/hardware/` | The optional hardware profile |
| `internal/protocol/` | Wire validation and protocol compatibility |
| `internal/runtime/` | The runtime interface; `llamacpp/` adapts llama.cpp |
| `internal/setup/` | Managed package layout, model preparation, and the setup record |
| `internal/terminal/` | The guided Controller and Agent screens |
| `internal/testutil/fakeruntime/` | A controllable fake runtime for tests |
| `internal/worker/` | Agent membership and the Agent gRPC service |
| `protocol/mesh/v1/` | The mesh Protobuf schema |
| `tests/integration/` | Mesh tests across real services and the fake runtime |
| `third_party/` | Dependency patches and licence texts |
| `tools/` | Format check, editor driver, smoke check, and release tools |

## Test conventions

- Test observable behaviour and important invariants, not private call order.
- Use small real components. At external boundaries, use the fake runtime in `internal/testutil/fakeruntime/`.
- Coordinate concurrency tests with channels or barriers, not sleeps. Put a timeout around every wait.
- Use temporary files and ephemeral loopback listeners. Do not depend on a GPU, a model download, a fixed port, multicast, the public network, or another machine.
- For a bug fix, add a regression test that fails before the fix when practical.

## Formatting and static analysis

```sh
bazel run @rules_go//go -- fmt ./...
bazel run @buildifier_prebuilt//:buildifier -- -mode=fix -r .
bazel test //:format_check
```

The format check uses the pinned gofmt and Buildifier. When you add a package, expose its sources through a `format_srcs` filegroup and add it to the root group in `BUILD.bazel`. `nogo` runs the Go vet analysers while Bazel compiles first-party `cmd` and `internal` packages. Dependency packages and generated protocol code are excluded.

## Dependencies

```sh
# Update Go dependency checksums with the downloaded SDK.
bazel run @rules_go//go -- mod download all
# Reconcile module imports and generated BUILD declarations.
bazel mod tidy
bazel run //:gazelle
```

`go.sum` and `MODULE.bazel.lock` record checksums and the resolved dependency graph. Maintain them with the pinned tools. CI fails when the lockfile is out of date. Before you add a dependency, check what already exists, its maintenance, its licence, and its fit with Bazel.

| Tool or dependency | Version | Declared in |
| --- | --- | --- |
| Bazelisk | 1.29.0 | Prerequisite |
| Bazel | 8.5.0 | `.bazelversion` |
| Go SDK and gofmt | 1.26.8 | `go.mod` |
| rules_go | 0.64.1 | `MODULE.bazel` |
| Gazelle | 0.51.3 | `MODULE.bazel` |
| Protobuf compiler | 33.4 | `MODULE.bazel` |
| grpc-go | 1.71.0 | `go.mod` |
| Go Protobuf runtime and protoc-gen-go | 1.36.10 | `go.mod` |
| protoc-gen-go-grpc | 1.5.1 | `go.mod` |
| Buildifier | 8.5.1 (wrapper 8.5.1.3) | `MODULE.bazel` |
| rules_shell | 0.6.1 | `MODULE.bazel` |

## Protocol changes

`protocol/mesh/v1/mesh.proto` is a wire contract. Keep field numbers stable. Reserve the numbers and names of removed fields. An incompatible change needs a new protocol major version, and Controllers and Agents with different majors refuse to work together. Bazel generates the Go code; do not commit generated files.

## Continuous integration

GitHub Actions runs [`.github/workflows/ci.yml`](../.github/workflows/ci.yml) on every pull request and on pushes to `main`.

| Job | Runner | What it checks |
| --- | --- | --- |
| Build and test | `macos-26` (Apple silicon) | The CLI and installer helper build; `bazel test //...` passes, including the format check |
| Race detector | `macos-26` | The Go tests pass with the race detector |
| Intel Controller build | `macos-26` | The Intel CLI cross-builds; CI uploads it as the `mica-mesh-controller-darwin-amd64` artifact |
| Intel Controller smoke check | `macos-15-intel` | The Intel CLI passes `doctor --role controller`, starts a Controller, answers `status`, lists the model, and returns 503 when no Agent is ready |

CI does not run the model runtime: hosted runners have no model and no suitable GPU. Real runtime behaviour needs the native checks in the [two-Mac test](two-mac-test.md).

## Editor setup

For editors that use `gopls`, set `GOPACKAGESDRIVER` to the absolute path of `tools/gopackagesdriver.sh`. This uses [rules_go's package driver](https://github.com/bazel-contrib/rules_go/blob/v0.64.1/docs/editors.md), so generated packages resolve through Bazel. The editor's PATH must also find Bazelisk as `bazel`. Build once to prepare the SDK.

For the VS Code Go extension, use these workspace settings:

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

## Local toolchain problems

**cgo links fail with `tapi error` and `unknown architecture arm64e.x1`.** The selected Xcode linker cannot read a newer Command Line Tools SDK. Select a matching Xcode, or point Bazel at the Command Line Tools compiler with a small wrapper script:

```sh
#!/bin/sh
DEVELOPER_DIR=/Library/Developer/CommandLineTools exec /usr/bin/xcrun clang "$@"
```

Pass it with `--repo_env=CC=/absolute/path/to/wrapper` in your user `.bazelrc`, then run `bazel clean --expunge` once so Bazel regenerates its C toolchain.
