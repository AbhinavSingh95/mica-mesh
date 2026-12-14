# Two-Mac test

This runbook tests the mesh across a real network: a Controller on one Mac and Agents on another. Use it to run the test and record what you see.

The planned acceptance test uses two Apple silicon Macs. When only one Apple silicon Mac is available, this runbook puts the Controller on an Intel Mac and both Agents on the Apple silicon Mac. The Controller needs no model runtime, so an Intel Mac can run it.

**Result, 9 December 2026:** all 11 checks passed with this set-up: an Intel Controller and two Agents on one M4 Pro Mac. A run with Agents on two separate Apple silicon Macs is still pending.

## What this test proves

| Proved | Not proved |
| --- | --- |
| Controller and Agent on different Macs, with requests sent over the LAN | A model runtime on a second machine: only the Apple silicon Mac runs inference |
| LAN discovery from Agent to Controller, and explicit addresses when discovery fails | Two Agents on two machines: both Agents share one GPU |
| Streaming, cancellation, and deadlines across the network | Package installation and Agent setup on a second, fresh Mac |
| Two Agents serving overlapping requests, and immediate rejection when both are busy | A native build and the test suite on the second Mac |
| Recovery after an Agent stops or the Controller restarts | Signed installation: the inputs are unsigned test builds |

Record the test as a substitute for the planned two-Mac acceptance test, not as that test.

## What you need

| Mac | Role | Input | Requirement |
| --- | --- | --- | --- |
| Apple silicon Mac | Agent 1 and Agent 2 | The release candidate package, for example `mica-mesh-0.1.0-rc.15-darwin-arm64-UNSIGNED-FIXTURE.pkg` | macOS 26.4 or later; internet access for the first model download (about 491 MB) |
| Intel Mac | Controller | The Intel CLI, `mica-mesh`, built from the same source revision | macOS 12 or later |

Both Macs must be on the same LAN. The network must allow multicast discovery and direct TCP connections in both directions. Guest Wi-Fi often isolates clients; do not use it.

Both builds must report the same protocol. Mesh protocol major 3 is current.

### Get the inputs

A maintainer builds the package with the [release guide](releasing.md). Build the Intel CLI from the same revision:

```sh
bazel build --config=intel //cmd/mica-mesh:mica-mesh
```

CI also builds it. Download the `mica-mesh-controller-darwin-amd64` artifact from a CI run of the same commit. The artifact includes `mica-mesh.sha256`.

Copy the Intel CLI with `scp`, a USB drive, or a file share. AirDrop and browser downloads mark files as quarantined, and macOS then blocks the unsigned binary. If that happens, check the checksum first, then remove the mark:

```sh
shasum -a 256 -c mica-mesh.sha256
xattr -d com.apple.quarantine mica-mesh
```

## Set up

### Apple silicon Mac

1. Install the package. A package that you built on this Mac is not quarantined: open it in Finder, or run:

   ```sh
   sudo installer -pkg mica-mesh-0.1.0-rc.15-darwin-arm64-UNSIGNED-FIXTURE.pkg -target /
   ```

2. Open a new terminal and check the version:

   ```sh
   mica-mesh version
   ```

   Expect `mica-mesh 0.1.0-rc.15 (protocol 3)`.

### Intel Mac

1. Make the CLI executable and check it:

   ```sh
   chmod +x mica-mesh
   ./mica-mesh version
   ```

   Expect `mica-mesh development (protocol 3)`. The plain binary has no package next to it, so it shows `development` as its version.

2. Check the Controller role on this Mac:

   ```sh
   ./mica-mesh doctor --role controller
   ```

   Each check shows `passed` or `not checked`. The last line starts with `Local checks complete.` If a check fails, do its `Next:` step.

3. Find the Intel Mac's LAN address. You need it for the API and for explicit addresses.

   ```sh
   ipconfig getifaddr en0
   ```

   Use `en1` or another interface if `en0` prints nothing. This runbook calls the address `CONTROLLER_IP`.

## Run the test

### 1. Start the Controller on the Intel Mac

```sh
./mica-mesh controller --http-listen CONTROLLER_IP:8081
```

The `--http-listen` option makes the application API reachable from the Apple silicon Mac. The API has no authentication. Use it only on a trusted LAN.

Select the interface that connects the two Macs, then press the key shown for **Start on LAN**. Allow incoming connections if macOS asks. The Controller shows `0 ready` and the command for its Agents.

### 2. Start Agent 1 on the Apple silicon Mac

```sh
mica-mesh agent
```

1. Press **Enter** to check the files. Review the download and press **Y** to prepare the model.
2. When the workspace shows `Model  Prepared`, press **S** to start serving.
3. Select the LAN interface and press the key shown for **Start on LAN**. Allow local network access if macOS asks.

Expect `Runtime  Ready` and `● Serving` on the Agent card. The Controller then shows `1 ready`.

If the Agent keeps waiting for a Controller, use `/controller` on the Agent screen and enter `CONTROLLER_IP:50051`.

### 3. Start Agent 2 in a second terminal on the Apple silicon Mac

The second Agent needs its own listener and runtime ports:

```sh
mica-mesh agent --worker-listen 0.0.0.0:50053 --runtime-port 8090
```

Press **S** to start; the model is already prepared. Select the LAN interface and press the key shown for **Start on LAN**. The Controller then shows `2 ready`.

## Checks

Run each check and record the result. The commands run on the Apple silicon Mac unless a check says otherwise.

| # | Check | How | Expected result |
| --- | --- | --- | --- |
| 1 | Remote execution | Enter a prompt on the Controller screen | The answer streams, and the outcome line names one Agent |
| 2 | Status from another Mac | `mica-mesh status --controller-address CONTROLLER_IP:50051` | The Controller ID, then one line per Agent |
| 3 | Streaming to stdout | `mica-mesh run --controller-address CONTROLLER_IP:50051 "Count from 1 to 20."` | Text arrives in parts; request details go to stderr |
| 4 | Application API | The `curl` command under [API requests](#api-requests) | HTTP 200 with a chat completion |
| 5 | Two Agents, overlapping requests | The script under [Overlapping requests](#overlapping-requests) | The first two requests return 200 from different Agents |
| 6 | No queue | The same script, third request | HTTP 429 with `mesh_busy` while both Agents are busy |
| 7 | Cancellation | Start a long prompt on the Controller, then press **Esc** | The outcome line shows `Canceled` and `cleanup confirmed`; the Agent returns to ready |
| 8 | Controller restart | Press Ctrl-C twice on the Intel Mac, then start the Controller again with the same command | Both Agents register again within 15 seconds, with no Agent restart |
| 9 | Agent loss | Start a long prompt, then press Ctrl-C twice in Agent 1's terminal | The request fails and keeps its partial answer; the Controller then shows `1 ready` |
| 10 | Explicit address | Start Agent 1 again with `mica-mesh agent --controller-address CONTROLLER_IP:50051` | The Agent joins without discovery |
| 11 | Clean exit | Exit every role | No `llama-server` process remains: `pgrep -l llama-server` prints nothing |

### API requests

```sh
curl http://CONTROLLER_IP:8081/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"qwen2.5-0.5b-instruct-q4_k_m","messages":[{"role":"user","content":"Name a fruit."}]}'
```

### Overlapping requests

The small model answers quickly. Ask for long answers so the requests overlap:

```sh
body='{"model":"qwen2.5-0.5b-instruct-q4_k_m","max_tokens":512,"messages":[{"role":"user","content":"Write a long story about a lighthouse."}]}'
for i in 1 2 3; do
  curl -s -o "answer-$i.json" -w "request $i: %{http_code}\n" \
    http://CONTROLLER_IP:8081/v1/chat/completions \
    -H 'Content-Type: application/json' -d "$body" &
  sleep 0.2
done
wait
```

Requests 1 and 2 should return `200`. Request 3 should return `429`. The Controller screen and `/agents` show which Agent served each request. If request 3 also returns 200, the first answers finished too soon: run the script again.

## Record the results

Add one record per run:

- Date, source revision, package version, and the Intel CLI checksum.
- For each Mac: model, chip, memory, and macOS version (`sw_vers -productVersion`).
- The network: Wi-Fi or Ethernet, and whether discovery worked without an explicit address.
- The result of each check, with the Agent names and times that the screens showed.
- Any failure, with the `/logs` output and `mica-mesh doctor --verbose` output from the affected Mac.

Do not report speed as a mesh property. Two Agents on one Mac share its GPU.

## If something fails

The [troubleshooting guide](troubleshooting.md) covers discovery, permissions, ports, and setup problems. Check these first:

- **The Agent cannot find the Controller.** Use `/controller` with `CONTROLLER_IP:50051`. Check macOS local network access for your terminal app on both Macs.
- **The Controller cannot reach the Agent.** Check that the Apple silicon Mac allows incoming connections, and that the network does not isolate clients.
- **Registration reports a protocol mismatch.** Build both inputs from the same source revision.

## Stage 2 remote checkpoint

Use a Linux x86-64 Controller with a trusted certificate for its public hostname or IP address, an Apple silicon Agent on the home network and a client on a mobile hotspot. The Mac needs outbound TCP to the Controller. Record host roles, architecture, release or commit, request IDs and outcomes. Omit keys, invitations and request content. Follow [Remote Controller](api.md#remote-controller) for setup and [test a remote request](api.md#test-a-remote-request) to match client and Agent IDs.

1. Before enrolment, list the models with the owner key. A completion for the bootstrap model returns 503. Check that a missing key and a wrong key both return 401. The private usage count stays at zero.
2. Enrol the Agent, then try the same invitation again. The second use must fail. Start the prepared Agent. On the Linux host, confirm its model, process ID and ready state with `mica-mesh status --controller-address 127.0.0.1:50051`.
3. From the hotspot, request a JSON answer and a streamed answer with SDK retries disabled. Record the first text before the stream ends. While streaming a longer answer, disconnect the Mac. The client must report interruption. Reconnect the Mac on a working network. Wait for the ready state and send a fresh request.
4. Cancel another stream after the first text. Wait for the serving Agent to report ready, then complete another request. Check the local usage export for reservation totals and concurrency.
5. For the two-Agent check, enrol a second physical Apple silicon Mac with its own invitation. Send overlapping requests. Record a completed request from each Mac with its hostname, process ID and model. Change the selected model on one stopped Agent, prepare it, and repeat with both model IDs.
6. On a laptop, enable mains-only serving. Unplug during a request. Confirm that it finishes and the next admission pauses. Reconnect power. With the activity rule enabled, use the laptop, read the pause reason on both roles, then leave it idle for five minutes and confirm a fresh request succeeds.

For the outside pilot, each owner retains their own counts. If they choose to share them, record the period, model totals and peak alongside their observation of work a single device could not serve. The exit check requires five outside owners over four weeks.
