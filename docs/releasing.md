# Releasing Mica Mesh

This guide is for maintainers who build a Mica Mesh release package. It gives the release contents, the build order, and the evidence to keep. Operators who install a package start with [getting started](getting-started.md). Developers who build from source use the [development guide](development.md).

The release tools are in `tools/release/`. The tools are the source of truth. If this guide and a tool disagree, follow the tool and correct this guide.

## Rules for every release

- Build every input of a release from one committed revision.
- Give each tool a new, absolute output directory. The tools refuse a directory that exists. Do not delete old output to make a step pass.
- Use absolute paths for all tool arguments. `bazel run` starts a tool in a different working directory, so a relative path points to the wrong place.
- Do not change a file after a tool records its hash. Build again with a new output directory.
- Keep signing and notarization credentials in your Keychain. Give the tools only identity names and a Keychain profile name. Do not put secrets in source files, scripts, or logs.
- Verify the final package before you distribute it. An unsigned fixture package is never a release.
- Stop at the first failed step. Correct the cause, then repeat the step with a new output directory.

## What a release contains

A release is one flat package: a single-file macOS installer (`.pkg`) for Apple silicon Macs. It contains these items:

| Item | Contents |
| --- | --- |
| CLI | The native arm64 `mica-mesh` command from `//cmd/mica-mesh:mica-mesh`. |
| Installer helper | `//tools/release/installer:installer`. The package scripts run it to verify and install the release. The helper itself is not installed. |
| llama.cpp runtime | `llama-server` from llama.cpp 0.5.0, commit `7fe450e19305b828c199d602c23a8337aaa1f03b`. It is a static build with an embedded Metal library. |
| Offline notices | The llama.cpp licence, its third-party notices, and the notices for the Go SDK and each linked Go module. Nothing is downloaded at install time. |
| `release.json` | The release manifest. It records the version, the full source revision, the architecture, the runtime identity, the runtime build OS and deployment target, and the size and SHA-256 of each installed file. |

The package has no payload. Its `preinstall` and `postinstall` scripts run the helper. The helper checks `release.json` against a hash in the scripts. It then copies the files to `/Library/Application Support/Mica Mesh/VERSION/` and links `/usr/local/bin/mica-mesh` to that version.

The package does not contain the model. Agent setup downloads the pinned model (`qwen2.5-0.5b-instruct-q4_k_m`, 491,400,032 bytes) only after the operator agrees. Setup verifies the SHA-256 of the model before it uses the file.

## Maintainer prerequisites

You need these items:

- An Apple silicon Mac and a native terminal. The release tools refuse Intel Macs and Rosetta.
- Apple Command Line Tools or Xcode. To install the Command Line Tools, run `xcode-select --install`.
- `git`, `curl`, and `python3`. You do not need extra Python packages.
- Bazelisk on your `PATH` as `bazel`. It reads `.bazelversion` and runs Bazel 8.5.0. Bazel downloads Go and the other build dependencies.
- CMake for the runtime build only.
- A clean llama.cpp checkout at the pinned commit.
- For a signed release only: a Developer ID Application identity, a Developer ID Installer identity, and a notarization profile in your Keychain.

| Tool | Pin | SHA-256 |
| --- | --- | --- |
| Bazelisk | 1.29.0, asset `bazelisk-darwin-arm64` | `cee851f726789227d5561004e9904a52be45c3efb56f8b38b6993d6adbaa0409` |
| CMake | 4.4.3, asset `cmake-4.4.3-macos-universal.tar.gz` | `0c5d65251c14cc884bfa16bdbed3c263ce5bffe2e21c0d0d00962cb0610464fa` |
| llama.cpp | tag `v0.5.0`, commit `7fe450e19305b828c199d602c23a8337aaa1f03b` | The runtime tool checks the commit. |

Check the Mac and the Apple toolchain. The `sysctl` command must print `0`. A `1` means that the terminal runs under Rosetta.

```sh
uname -m
sysctl -in sysctl.proc_translated
xcode-select -p
xcrun clang --version
xcrun --sdk macosx --show-sdk-path
bazel version
```

Select a work directory outside the repository. Do not use the Agent data folder, `~/Library/Application Support/Mica Mesh/`. Then get the pinned CMake. The archive is extracted only if its checksum is correct.

```sh
export MICA_WORK="$HOME/mica-release"
mkdir -p "$MICA_WORK/downloads" "$MICA_WORK/tools"
curl --fail --location --output "$MICA_WORK/downloads/cmake-4.4.3-macos-universal.tar.gz" \
  https://github.com/Kitware/CMake/releases/download/v4.4.3/cmake-4.4.3-macos-universal.tar.gz
echo "0c5d65251c14cc884bfa16bdbed3c263ce5bffe2e21c0d0d00962cb0610464fa  $MICA_WORK/downloads/cmake-4.4.3-macos-universal.tar.gz" \
  | shasum -a 256 -c - \
  && tar -xzf "$MICA_WORK/downloads/cmake-4.4.3-macos-universal.tar.gz" -C "$MICA_WORK/tools"
export MICA_CMAKE="$MICA_WORK/tools/cmake-4.4.3-macos-universal/CMake.app/Contents/bin/cmake"
"$MICA_CMAKE" --version
```

## Prepare the native runtime

`tools/release/prepare_runtime.py` builds `llama-server` from the pinned source. It does not install or publish files. Run it through Bazel from the root of a clean mesh checkout.

The deployment target is the oldest macOS version that the runtime supports. Current preparations use `26.4`. Record the value, and test the package on that macOS version.

```sh
export MICA_LLAMA_SOURCE="$MICA_WORK/llama.cpp-v0.5.0"
git clone --depth 1 --branch v0.5.0 \
  https://github.com/ggml-org/llama.cpp.git "$MICA_LLAMA_SOURCE"
export MICA_DEPLOYMENT_TARGET=26.4
export MICA_RUNTIME="$MICA_WORK/runtime-arm64-$MICA_DEPLOYMENT_TARGET"
bazel run //tools/release:prepare_runtime -- \
  --source "$MICA_LLAMA_SOURCE" \
  --cmake "$MICA_CMAKE" \
  --output "$MICA_RUNTIME" \
  --deployment-target "$MICA_DEPLOYMENT_TARGET"
```

The tool refuses a different source commit, local changes in the source, and an output directory that exists. It builds with fixed CMake settings and checks them after the build. It checks the reported version, the arm64 architecture, the embedded Metal library, and that each dynamic library comes from the system. The output contains `payload/`, `runtime-inventory.json`, `build-record.json`, and `build/`.

Keep the complete runtime directory. You can use one runtime preparation for many release candidates while the pins and deployment target stay the same. The package tool checks the runtime bytes again each time. If a build fails, the tool removes its output. If it cannot stop a build process, it keeps the output. In that case, make sure that no build process is still running before you remove the directory.

### Check model memory estimates

Remeasure the affected entries in `internal/config/models.go` when the runtime, model, context or batch settings change. Use the Agent's launch settings on Apple silicon. Run a short request and a request near the context limit. Record the chip, RAM, runtime revision and sizes in MiB.

Use the runtime allocation log for the Metal weights, context cache and compute buffers. Their sum is the Metal estimate. For the RAM estimate, take the largest of the following values and round up to whole MiB.

- The sum of host and Metal buffer sizes.
- Peak resident memory for the runtime process.
- The model file size plus peak physical footprint from `vmmap -summary`, to allow for mapped weights.

Metal shares RAM. Do not add the Metal estimate to the RAM estimate.

## Build and test the mesh

Use a fresh clone at the release revision. A fresh clone keeps uncommitted work out of the release. Set `MICA_REPO` to the repository URL or a local clone. Set `MICA_REVISION` to the full 40-character commit.

```sh
export MICA_VERSION=0.1.0-rc.N
export MICA_BUILD="$MICA_WORK/$MICA_VERSION"
mkdir "$MICA_BUILD"
git clone "$MICA_REPO" "$MICA_BUILD/source"
cd "$MICA_BUILD/source"
git checkout "$MICA_REVISION"
```

Build both executables and run the complete test suite. Then run the race detector on all Go packages. CI uses the same patterns. The race configuration cannot analyse the non-Go targets in `//...`, so the command names the Go folders.

```sh
bazel build //cmd/mica-mesh:mica-mesh //tools/release/installer:installer
bazel test //...
bazel test --config=race //cmd/... //internal/... //tests/... //tools/release/installer/...
```

`bazel test //...` includes the release tool tests in `//tools/release:release_test`. These tests use fixtures. They do not need a runtime, a model, or a signing identity. Save the output of each command with the release evidence. Never package a race build. The package tool refuses race and sanitizer binaries.

## Collect offline notices

Run these commands from the root of the fresh clone. The first command captures the notice inputs. The second prepares the notice bundle.

```sh
python3 tools/release/capture_notice_inputs.py --output "$MICA_BUILD/notice-inputs"
bazel run //tools/release:prepare_notices -- \
  --cli "$MICA_BUILD/notice-inputs/mica-mesh" \
  --helper "$MICA_BUILD/notice-inputs/installer" \
  --sources "$MICA_BUILD/notice-inputs/sources.json" \
  --output "$MICA_BUILD/notices"
```

The capture refuses a checkout with uncommitted or untracked code. Documentation (`*.md` and `docs/`) and `.github/` are not release code, so this check ignores them. The capture runs `bazel build --lockfile_mode=error` for both executables. It copies the two executables, their link parameters, the Go module metadata and source trees, the Go SDK notices and sources, and the project files. It writes `sources.json` and checks that the revision did not change during the capture.

The notice bundle contains `notices.txt`, `index.json`, and `offline-provenance.json`. `prepare_notices` never searches caches or downloads licence text. It stops if a linked Go module has no reviewed notice policy. In that case, review the licence of the new module. Then add the module to `ROOT_NOTICES` in `tools/release/prepare_notices.py` in a reviewed change.

Use `notice-inputs/mica-mesh` and `notice-inputs/installer` as the package inputs. The notices describe these exact bytes. Do not rebuild them. Keep the complete `notice-inputs` directory. Its manifest uses relative paths, so another maintainer can repeat the notice step from a copy.

## Assemble a package

`//tools/release:package_macos` checks all inputs before it writes a file. The notice bundle must match both executables. The runtime must match its inventory. All executables must be arm64 and use only system libraries. The tool then stages the files, adds the notices, writes `release.json`, runs the helper `verify` command, writes the install scripts, and runs `pkgbuild`.

### Unsigned fixture

An unsigned fixture is for local and test Macs only. Its file name ends in `-UNSIGNED-FIXTURE.pkg`.

```sh
bazel run //tools/release:package_macos -- \
  --cli "$MICA_BUILD/notice-inputs/mica-mesh" \
  --helper "$MICA_BUILD/notice-inputs/installer" \
  --runtime "$MICA_RUNTIME" \
  --bundle "$MICA_BUILD/notices" \
  --output "$MICA_BUILD/package" \
  --version "$MICA_VERSION" \
  --unsigned-fixture
```

The output directory contains the package, its `.sha256` file, `package-record.json`, `notice-index.json`, `runtime-build-record.json`, and the staged `scripts/` directory. To inspect the package, expand it into a new directory and check its hash:

```sh
pkgutil --expand-full \
  "$MICA_BUILD/package/mica-mesh-$MICA_VERSION-darwin-arm64-UNSIGNED-FIXTURE.pkg" \
  "$MICA_BUILD/expanded"
(cd "$MICA_BUILD/package" && shasum -a 256 -c ./*.sha256)
```

Assembly and expansion do not test installation. Install and test the package as the [two-Mac test](two-mac-test.md) describes.

### Signed candidate

A Developer ID is an Apple certificate for software that you distribute outside the Mac App Store. A Developer ID Application identity signs executables. A Developer ID Installer identity signs packages.

List your identities with `security find-identity -v`. Do not add `-p codesigning`, because that filter hides Installer identities. Set the two exact identity names, and use a new output directory:

```sh
export MICA_APPLICATION_IDENTITY='<Developer ID Application identity>'
export MICA_INSTALLER_IDENTITY='<Developer ID Installer identity>'
bazel run //tools/release:package_macos -- \
  --cli "$MICA_BUILD/notice-inputs/mica-mesh" \
  --helper "$MICA_BUILD/notice-inputs/installer" \
  --runtime "$MICA_RUNTIME" \
  --bundle "$MICA_BUILD/notices" \
  --output "$MICA_BUILD/signed-package" \
  --version "$MICA_VERSION" \
  --application-identity "$MICA_APPLICATION_IDENTITY" \
  --installer-identity "$MICA_INSTALLER_IDENTITY"
```

The tool refuses to mix `--unsigned-fixture` with identities. It also refuses a run with only one identity. If a fixture with the same version was installed on any Mac, select a new version first. See [version names](#version-names).

## Signing, notarization and stapling

Notarization is an Apple service that scans signed software and accepts or rejects it. Stapling attaches the acceptance ticket to the package. Gatekeeper, the macOS check for downloaded software, can then verify the package without a network connection. The hardened runtime is a signing option that limits what a process can do. A secure timestamp records when the signature was made.

Do the steps in this order:

1. Copy the reviewed inputs into a private assembly directory.
2. Add the complete project, Go, CLI, helper, and runtime notices.
3. Sign the CLI, the runtime, and the helper with Developer ID Application, a secure timestamp, and the hardened runtime.
4. Verify these signatures and the complete payload.
5. Write `release.json` from the final signed bytes.
6. Build the package and sign it with Developer ID Installer.
7. Submit the package for notarization, require acceptance, and read the log.
8. Staple the package, validate the staple and signature, then record the final package hash.

The package tool does steps 1 to 6. It records the status `signed-awaiting-notarization` and `"distribution_ready": false`. Its `.sha256` file and `package_sha256` value describe the package before stapling. Do not publish them as the download checksum.

Create the notarization profile once with `xcrun notarytool store-credentials`. The command stores the credentials in your Keychain. Then do steps 7 and 8. These commands contact Apple.

```sh
export MICA_PACKAGE="$MICA_BUILD/signed-package/mica-mesh-$MICA_VERSION-darwin-arm64.pkg"
export MICA_NOTARY_PROFILE='<Keychain profile name>'
export MICA_EVIDENCE="$MICA_BUILD/evidence"
mkdir "$MICA_EVIDENCE"
xcrun notarytool submit "$MICA_PACKAGE" --keychain-profile "$MICA_NOTARY_PROFILE" \
  --wait --output-format json > "$MICA_EVIDENCE/notary-submit.json"
python3 -c 'import json, sys; r = json.load(sys.stdin); print(r["status"], r["id"])' \
  < "$MICA_EVIDENCE/notary-submit.json"
```

Continue only if the status is `Accepted`. Set `MICA_SUBMISSION_ID` to the printed ID. Then run each command only after the previous one succeeds:

```sh
xcrun notarytool log "$MICA_SUBMISSION_ID" --keychain-profile "$MICA_NOTARY_PROFILE" \
  "$MICA_EVIDENCE/notary-log.json"
xcrun stapler staple "$MICA_PACKAGE"
xcrun stapler validate "$MICA_PACKAGE"
pkgutil --check-signature "$MICA_PACKAGE"
spctl --assess --type install --verbose=2 "$MICA_PACKAGE"
(cd "$(dirname "$MICA_PACKAGE")" && shasum -a 256 "$(basename "$MICA_PACKAGE")") \
  > "$MICA_EVIDENCE/final-package.sha256"
```

Save the output of each command in the evidence directory. Use the hash in `final-package.sha256` for the download. The package has scripts but no payload. Apple has not yet confirmed that notarization accepts this package shape and scans its nested executables. If Apple rejects the package, correct the package. Do not turn off a security check.

## Record release evidence

Keep a build record for each candidate. Keep the runtime, `notice-inputs`, `notices`, and package directories without changes. Record these items:

- The version, the full source revision, and the package file name.
- The package SHA-256 before stapling and the final SHA-256 after stapling.
- `release_sha256` and `notice_index_sha256` from `package-record.json`.
- The runtime build OS, deployment target, and CMake settings from `runtime-build-record.json`.
- The output of the build, test, and race commands.
- For a signed release: the notarization result and log, and the output of the staple, signature, and Gatekeeper checks.

Make one acceptance record for each test on a target Mac. Use the downloaded, stapled package. Before you install it, compare its SHA-256 with the final hash.

| Field | Value to record |
| --- | --- |
| Artifact | Version, full revision, package name, final SHA-256 |
| Mac | Model, architecture, macOS version and build |
| Installed files | CLI and runtime SHA-256, runtime commit, model ID and SHA-256 |
| Results | Date, and pass or fail for installation, guided setup, first stream, cancellation, cleanup, and an offline repeat. Link the run logs. |

A tested combination needs a passing run against that exact final hash. Add a new record for each new macOS version or package. The [two-Mac test](two-mac-test.md) describes a complete run.

## Version names

- Name release candidates `0.1.0-rc.N`. Increase `N` for each new package build, also for a rebuild of the same revision.
- The file name is `mica-mesh-VERSION-darwin-arm64.pkg` for a signed package and `mica-mesh-VERSION-darwin-arm64-UNSIGNED-FIXTURE.pkg` for a fixture.
- The package tool accepts letters, digits, dots, underscores, and hyphens. The version must start with a letter or digit and be at most 128 characters.
- Do not use one version for different bytes. The installer keeps each version in its own directory. It refuses a version that is already installed with different contents. For this reason, do not give a signed package the version of a fixture that was installed on any Mac.
- An installed CLI reads its version from `release.json`. Run `mica-mesh version` to see it.

## Intel Controller-only CLI

An Intel Mac can run the Controller role only. The Agent runtime needs Apple silicon. For an Intel Mac with macOS 12 or later, build a plain CLI from the release revision. The same revision keeps the protocol major the same on all Macs.

```sh
bazel build --config=intel //cmd/mica-mesh:mica-mesh
export MICA_INTEL="$MICA_BUILD/intel-controller"
mkdir "$MICA_INTEL"
cp "$(bazel info execution_root)/$(bazel cquery --config=intel //cmd/mica-mesh:mica-mesh --output=files)" \
  "$MICA_INTEL/mica-mesh"
chmod 755 "$MICA_INTEL/mica-mesh"
(cd "$MICA_INTEL" && shasum -a 256 mica-mesh > mica-mesh.sha256)
file "$MICA_INTEL/mica-mesh"
otool -l "$MICA_INTEL/mica-mesh" | grep -A4 LC_BUILD_VERSION
```

`file` must report `x86_64`. `otool` must report `minos 12.0`. The `intel` configuration in `.bazelrc` selects the Go `darwin_amd64` platform and keeps its output apart from the arm64 output.

The binary is not packaged, because the package tool refuses non-arm64 executables. It is not signed or notarized. The Controller needs no runtime and no model. `mica-mesh version` shows `development`, because no `release.json` is installed with the binary. The binary passed the two-Mac test as the Controller on an Intel Mac.

Copy the binary and its `.sha256` file to the Intel Mac. Check the hash there before you run `mica-mesh controller`. See the [CLI reference](cli.md) for the Controller commands.

## Current status

All packages built so far are unsigned fixtures. No package has had Developer ID signing or notarization, and no release has been published. The signing, notarization, and stapling steps in this guide are the planned procedure. The first signed release must confirm them. The Intel Controller-only CLI passed the two-Mac test as the Controller.

For help with failed steps, see [troubleshooting](troubleshooting.md). For the components and their roles, see the [architecture](architecture.md) and the [README](../README.md).
