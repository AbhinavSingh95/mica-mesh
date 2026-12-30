# Application API

This page is for developers who connect an application to Mica Mesh. The Controller serves OpenAI-compatible Chat Completions and a subset of Responses. Your application sends a request to the Controller, and the Controller gives it to one available Agent. This page describes the endpoints, the request fields and limits, the responses, and every error.

To start a Controller and an Agent, see [Getting started](getting-started.md). To learn how a request moves through the mesh, see [Architecture](architecture.md).

## Summary

| Item | Value |
| --- | --- |
| Base URL | `http://127.0.0.1:8081/v1` by default |
| Endpoints | `POST /v1/chat/completions`, `POST /v1/responses`, `GET /v1/models`, `GET /v1/models/{id}` |
| Model | One model per Agent. The default ID is `qwen2.5-0.5b-instruct-q4_k_m`. |
| Streaming | Server-sent events (SSE) with `stream: true` |
| Authentication | Remote mode requires HTTPS and an app or owner key. The loopback API and Open LAN accept requests without a key. |
| State | None. Each request is independent. |
| Queue | None. When all Agents are busy, the API returns 429 at once. |

To check a connection from your app device, run [`mica-mesh connect`](cli.md#connect). Press **M** for models and select one to see its ID and limits. Press **T** to verify one stream.

## Base URL and listener

Only the Controller serves the API. An Agent does not. The Controller listens on `127.0.0.1:8081` by default, so only applications on the same device can connect.

Use [remote HTTPS](#remote-controller) for apps on other devices. Only for Open LAN tests with non-sensitive data, you can expose plain HTTP on the Controller. Use the flag `--http-listen HOST:PORT` or the configuration key `http_listen`:

```sh
mica-mesh controller --http-listen 192.168.1.20:8081
```

The `--local` flag forces a loopback address. If the port is in use, the Controller does not start, and the error tells you to choose another `--http-listen` port.

Use `/api` in the Controller to see the app settings. The base URL also appears in `/status` and the log line `application API listening`. If you listen on all interfaces (for example `0.0.0.0:8081`), the displayed URL uses `127.0.0.1`. Applications on other Macs must use the LAN address of the Controller Mac.

Private LAN keeps the HTTP API on loopback. Only paired Agents can use the encrypted session port. Open LAN uses plain HTTP and unencrypted Agent connections. For an internet-facing deployment, use the [remote Controller](#remote-controller).

## Each request is independent

The mesh does not store conversations. It keeps no messages after a request ends, and it never adds an earlier request to a new one. To continue a conversation, your application sends the complete conversation in `messages` for Chat Completions or `input` for Responses.

Your application owns conversation history, persistent memory, retrieval, and context selection. The mesh owns Agent membership, capacity, request validation, routing, inference, streaming, and cleanup.

The [selected model](cli.md#release-models) determines the context budget. This budget must hold all messages after the chat template is applied, plus the output limit that you request. Your application must select which earlier messages to send.

## Endpoints

### `GET /v1/models`

Local, LAN and remote Controllers automatically list each model once after a live Agent passes its health check. A busy Agent keeps its model listed through cleanup. A paused, unhealthy or expired Agent contributes no model. With no eligible Agents, the response is `{"object":"list","data":[]}`.

Use `context_length` for the total token budget, `max_input_bytes` for message text and `max_output_tokens` for the output cap. These Mica fields describe the largest verified window for each model. A pinned Controller lists the configured window when no Agent is available.

For Responses, offer function tools only when `responses_tools` is `true`. An absent field means the Controller or model lacks that capability. Chat Completions remains text-only.

Check `capacity` for current availability. The Controller reports Agent counts for each model ID.

| Field | Meaning |
| --- | --- |
| `ready` | Agents that can accept a request now |
| `busy` | Agents with a reservation, a running request or cleanup in progress |
| `ready_context_length` | Largest context window in tokens on a ready Agent. Zero if none are ready. |

For example, when the 32K Agent is busy and the 8K Agent is free, `context_length` is 32768 and `capacity.ready_context_length` is 8192. A pinned model with no active Agents has zero in all three capacity fields. Older Controllers can omit `capacity`. Treat availability as unknown in that case.

Discovery reserves no capacity. Another request can take the last slot before your app sends a prompt. Both model endpoints send `Cache-Control: no-store`. Refresh the model list in your app after an Agent connects or changes models. Some apps keep manually saved IDs.

Both model endpoints also return the `Mica-Agent-Link` response header. It describes the Controller's policy even when no Agents are online.

| Value | Controller to Agent |
| --- | --- |
| `loopback` | Only Agents on the Controller device |
| `mtls` | Paired Agents over mutual TLS, on Private LAN or remote |
| `open-lan` | Unencrypted connections to unverified Agents |

Treat a missing, repeated or unrecognised value as unknown. Check the app connection separately. HTTPS protects the app connection. It does not verify the Controller's report about its Agents.

The following rules apply when an Agent is offline.

- When you stop a local or LAN Agent, the Controller removes its capacity as soon as it receives the shutdown notice. If the Agent goes offline without warning, its membership expires 10 seconds after the last heartbeat. An unpinned model disappears when its last eligible Agent leaves.
- A local or LAN Controller pinned with `--model ID` or a configured model always lists that ID. Only Agents with that model can register.
- A remote Controller keeps the last verified assignment for each enrolment across restarts. A saved assignment alone stays out of discovery. A chat request for that offline model returns 503. An unknown ID returns 404. With no assignments, a chat request for the configured bootstrap model still returns 503.

Example response with one model

```json
{
  "object": "list",
  "data": [
    {
      "id": "qwen2.5-0.5b-instruct-q4_k_m",
      "object": "model",
      "created": 1765200000,
      "owned_by": "mica-mesh",
      "context_length": 2048,
      "max_input_bytes": 16384,
      "max_output_tokens": 512,
      "capacity": {"ready": 1, "busy": 0, "ready_context_length": 2048}
    }
  ]
}
```

`created` is the time when the Controller started, in Unix seconds. `GET /v1/models/{id}` returns the same model object for the served ID. Any other ID returns 404 with code `model_not_found`.

### `POST /v1/responses`

The development build supports stateless text requests. Use [Connect](cli.md#codex-cli) to set up Codex CLI. For a direct request, select an ID from `GET /v1/models`.

```sh
curl -N http://127.0.0.1:8081/v1/responses \
  -H 'Content-Type: application/json' \
  -d '{"model":"qwen2.5-coder-7b-instruct-q4_k_m","input":"Explain a Go slice in one sentence.","store":false,"stream":true}'
```

- Send `input` as a string or an array of text messages. Roles are `system`, `developer`, `user` and `assistant`. Use a content string or `input_text` and `output_text` parts. End with a user message or a tool result.
- Optional fields include `instructions`, `temperature`, `top_p`, `stream` and `max_output_tokens` (1–512, default 512). The same 256 KiB body limit, 64 message limit and [context budget](#context-budget) apply. Instructions, tool definitions and results count toward the budget.
- Omit `store` or set it to `false`. Send the full exchange each turn. There is no `previous_response_id` lookup, hosted search, image input, reasoning output or server-side conversation. Client metadata and cache hints do not persist.
- A JSON reply contains one `output` item. A stream starts with `response.created` and `response.in_progress`. Read `response.output_text.delta` for text. Check for `response.completed`, `response.incomplete` (output limit) or `response.failed`. A broken stream without a terminal event is a failed request. Responses streams have no `[DONE]` marker.

**Experimental function calls.** Qwen2.5 Coder 7B accepts non-strict `function` tools with distinct names and object schemas. Use `tool_choice` of `auto` or `none`. The model can request one function per turn, even when the client allows parallel calls. Include the returned `function_call` and a matching `function_call_output` with the same `call_id` and text output in the next input.

The Controller prompts the model to use the reserved prefix `MICA_CALL` followed by a space and one JSON object. It checks the declared name, argument object and required fields before it emits a call. A truncated or invalid call fails with `invalid_tool_call`. Plain code blocks stay text. This format depends on the model following instructions. **The client must validate the arguments, enforce permissions and run any tool.** Treat proposed commands and tool output as untrusted. Mica never executes them.

The rest of the request and response examples below use Chat Completions.

### `POST /v1/chat/completions`

This endpoint runs one inference request on one Agent. The sections below describe the request and the response. Other paths return 404 with code `not_found`. A wrong method returns 405 with code `method_not_allowed` and an `Allow` header.

## Request body

The body must be one JSON object in UTF-8, at most 256 KiB (262,144 bytes). The API does not check the `Content-Type` header. A JSON `null` value means that the field is absent. If a key occurs two times, the last value applies.

Any field that is not in the table below returns 400 with code `unsupported_parameter`. The error message names the field. This rule also applies to fields inside messages, content parts, `stream_options`, and `response_format`. The API rejects unknown fields so that your application never assumes that an option had an effect.

| Field | Type | Rules | Default |
| --- | --- | --- | --- |
| `model` | string | Use a model ID from `GET /v1/models`. | None. Required. |
| `messages` | array | 1–64 messages. See [Messages](#messages). | None. Required. |
| `max_completion_tokens` | integer | 1–512. The maximum number of output tokens. | 128 |
| `max_tokens` | integer | The older name of `max_completion_tokens`. If you send both, they must have the same value. | 128 |
| `stream` | boolean | `true` sends SSE chunks. | `false` |
| `stream_options` | object | Only `include_usage` (boolean). Requires `stream: true`. | None |
| `temperature` | number | 0–2. | 0.7 |
| `top_p` | number | 0–1. | The runtime default |
| `stop` | string or array | One string, or up to 4 strings. Each string is 1–256 bytes. | None |
| `seed` | integer | 0–4294967295. | The runtime default |
| `n` | integer | Must be 1. Send one request for each answer. | 1 |
| `response_format` | object | Only `{"type": "text"}`. | Text |
| `user` | string | Accepted for compatibility. Not used. | None |
| `frequency_penalty`, `presence_penalty` | number | Only `0`. | Off |
| `logprobs`, `store`, `parallel_tool_calls` | boolean | Only `false`. | Off |
| `tools` | array | Only `[]`. | Off |
| `tool_choice` | string | Only `"none"`. | Off |

When a stop string matches, generation ends and `finish_reason` is `stop`.

### Messages

Each message is an object with these fields:

| Field | Rules |
| --- | --- |
| `role` | `system`, `developer`, `user`, or `assistant`. The mesh sends `developer` to the model as `system`. Other roles, such as `tool`, return 400. |
| `content` | A string, or an array of text parts `{"type": "text", "text": "..."}`. The API joins text parts with a newline. Other part types, such as images, return 400. |
| `name` | Accepted for compatibility. Not used. |
| `refusal`, `annotations`, `audio`, `function_call`, `tool_calls` | Some clients include these when they send back an assistant message. Omit them or send `null`. |

The mesh applies these rules to the list:

- The list has 1–64 messages.
- The last message has the `user` role.
- Each message has non-empty content.
- The total UTF-8 size of the joined content must fit the model’s `max_input_bytes`.

Any other order of roles is accepted. If you send no system message, the model's chat template can add its own default system text.

### Context budget

The Agent applies the chat template and counts the tokens before generation. The formatted input and the full requested output must fit in `context_length`. All models allow up to 512 output tokens.

| Model | Total tokens | Message text |
| --- | ---: | ---: |
| Qwen2.5 0.5B or 1.5B | 2,048 | 16 KiB |
| Qwen2.5 Coder 7B | 8,192 | 16 KiB |
| Qwen2.5 Coder 7B | 16,384 | 64 KiB |
| Qwen2.5 Coder 7B | 32,768 | 128 KiB |

For example, a 32,768-token window with 512 output tokens leaves 32,256 tokens for **all** input. Leave room for the template, system instructions and any files your app adds. Increasing a limit in your app cannot enlarge the Agent's window. See [Agent context selection](cli.md#release-models).

When Agents serve the same model with different windows, the Controller uses the message size and requested output to select a compatible window. It can return 429 if the larger Agents are busy, even when a smaller Agent is idle. Use `/agents` on the Controller to compare each Agent's limits and availability.

If the request does not fit, the API returns 400 with code `invalid_request`. The mesh never truncates input. To fix the request, send fewer or shorter messages, or lower `max_completion_tokens`.

## Responses

Every response to `POST /v1/chat/completions` has an `X-Request-Id` header. See [Request ID](#request-id).

### JSON response

When `stream` is `false`, the API returns one JSON object with `Content-Type: application/json`. The values below are examples.

```json
{
  "id": "chatcmpl-0b8e7a52-3f0c-4f3e-9d43-7f1f0c2f9a11",
  "created": 1765200123,
  "model": "qwen2.5-0.5b-instruct-q4_k_m",
  "object": "chat.completion",
  "choices": [
    {"index": 0, "message": {"role": "assistant", "content": "Red."}, "finish_reason": "stop"}
  ],
  "usage": {"prompt_tokens": 41, "completion_tokens": 3, "total_tokens": 44}
}
```

| Field | Meaning |
| --- | --- |
| `id` | `chatcmpl-` followed by the request ID |
| `created` | The time when the Controller received the request, in Unix seconds |
| `model` | The `model` value from the request |
| `choices` | Always one choice, with `index` 0 |
| `finish_reason` | `stop` when the model stopped or a stop string matched. `length` when the output limit was reached. |
| `usage` | Token counts. See [Usage](#usage). |

The API collects at most 64 KiB of answer text for a JSON response. A longer answer returns 500 with code `response_too_large`. Use `stream: true` for long answers.

### Streaming response

When `stream` is `true`, the API sends server-sent events with `Content-Type: text/event-stream`. Each event is one `data:` line followed by a blank line.

The API sends HTTP 200 and the first chunk only when the Agent starts the request. Before that point, the mesh has admitted the request, and the Agent has checked the input and the context budget. An error before that point returns a normal HTTP error status with a JSON body, also for streaming requests.

The chunks come in this order:

1. One chunk with `"delta": {"role": "assistant"}`.
2. Zero or more chunks with `"delta": {"content": "..."}`. Chunk boundaries do not match model tokens.
3. One chunk with an empty `delta` and the `finish_reason`.
4. With `stream_options.include_usage`, one chunk with `"choices": []` and `usage`.
5. The line `data: [DONE]`.

Every chunk has the same `id`, `created`, and `model`. An example stream:

```text
data: {"id":"chatcmpl-0b8e7a52-...","created":1765200123,"model":"qwen2.5-0.5b-instruct-q4_k_m","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}

data: {"id":"chatcmpl-0b8e7a52-...","created":1765200123,"model":"qwen2.5-0.5b-instruct-q4_k_m","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"Re"},"finish_reason":null}]}

data: {"id":"chatcmpl-0b8e7a52-...","created":1765200123,"model":"qwen2.5-0.5b-instruct-q4_k_m","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"d."},"finish_reason":null}]}

data: {"id":"chatcmpl-0b8e7a52-...","created":1765200123,"model":"qwen2.5-0.5b-instruct-q4_k_m","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: [DONE]
```

The API sends the finish chunk and `[DONE]` only after the mesh confirms that the request completed. If the request fails after the first chunk, the API sends one error event and closes the stream without `[DONE]`:

```text
data: {"error":{"type":"server_error","code":"upstream_error","message":"The Agent stream failed."}}
```

**Treat any stream that ends without `[DONE]` as failed.** The text you received is incomplete. If the serving Agent becomes unavailable, the Controller sends `mesh_unavailable`. If the Controller shuts down, it sends `controller_stopping`. A broken client connection can prevent either error from reaching you.

The mesh never replays the request. If another Agent has the same model ready and enough context, you can send a new request immediately. The new reply starts from the beginning.

### Usage

`usage` has `prompt_tokens`, `completion_tokens`, and `total_tokens`. The counts come from the runtime. The mesh never estimates them. If the runtime does not report both counts, the API omits `usage`. In a stream, `usage` comes only when you set `stream_options.include_usage` to `true`.

### Request ID

The Controller assigns a UUID to each Chat Completions or Responses request that passes the access check. It returns the UUID in the `X-Request-Id` header, including on validation errors. The response `id` uses the same UUID with the prefix `chatcmpl-` for Chat Completions or `resp_` for Responses.

Look for the same `request_id` in the logs. If the Controller returns an HTTP error, its `chat request failed` entry gives the status and error code. The response contains the details. If the Controller rejected the request before dispatch, the Agent has no entry for it.

For each admitted request, the Controller and the Agent log `request finished`. Give the request ID when you report a problem. The logs do not contain prompts or answers.

## Errors

An error response has a JSON body with one `error` object:

```json
{"error":{"type":"rate_limit_error","code":"mesh_busy","message":"All eligible Agents are busy. Retry later."}}
```

Use `code` to classify an error in your application. The `message` text can change.

| HTTP | `type` | `code` | Meaning | What to do |
| --- | --- | --- | --- | --- |
| 400 | `invalid_request_error` | `invalid_request` | The body is not valid JSON, a field has the wrong type or range, the messages break a rule, or the input does not fit the context budget. The message gives the cause. | Correct the request. Do not send it again unchanged. |
| 400 | `invalid_request_error` | `unsupported_parameter` | The request has a field that the API does not support. The message names the field. | Remove the field. |
| 401 | `authentication_error` | `invalid_api_key` | The remote API requires a valid bearer key. | Check the configured key and Controller URL. |
| 404 | `invalid_request_error` | `model_not_found` | The Controller does not list the requested model. | Use an ID from `GET /v1/models`. |
| 404 | `invalid_request_error` | `not_found` | The path is not an API path. | Use `/v1/chat/completions`, `/v1/responses` or `/v1/models`. |
| 405 | `invalid_request_error` | `method_not_allowed` | The method is wrong for the path. | Use `POST` for inference and `GET` for models. |
| 413 | `invalid_request_error` | `request_too_large` | The body is larger than 256 KiB. | Send less data. |
| 429 | `rate_limit_error` | `mesh_busy` | All eligible Agents are busy. | Wait, then retry. See [Busy Agents](#busy-agents-and-retries). |
| 502 | `server_error` | `invalid_tool_call` | The model proposed an invalid or incomplete function call. In a Responses stream, check `response.failed`. | Simplify the task or disable tools. |
| 503 | `server_error` | `mesh_unavailable` | No Agent was ready for the model or the selected Agent became unavailable. | Check `/agents` or `mica-mesh status`. Send a new request when an Agent is ready for the model. |
| 503 | `server_error` | `controller_stopping` | The Controller stopped while it handled the request. | Retry when the Controller runs again. The first request can already have run. |
| 504 | `server_error` | `timeout` | The request reached the 300-second limit. | Lower `max_completion_tokens` or shorten the input. A retry is a new request. |
| 500 | `server_error` | `response_too_large` | A JSON answer was larger than 64 KiB. | Use `stream: true`. |
| 500 | `server_error` | `upstream_error` | The Agent failed, or its stream broke the mesh contract. | Check the Agent. A retry is a new request, and the first request can already have run. |

After the first streaming chunk, the same error objects arrive as an SSE event, with HTTP status 200. See [Streaming response](#streaming-response).

## Busy Agents and retries

Each Agent runs one request at a time. The mesh has no queue. If every eligible Agent is busy, the Controller rejects the request at once with 429. With two Agents, at most two requests run at the same time.

The mesh never retries a request. After the Controller sends a request to an Agent, it never sends the same request to another Agent, even if no text arrived. Your application decides what to do.

After a request finishes or you cancel it, the Agent stays busy until the Controller confirms it is idle. If you pin a model with one Agent, a new request gets 429 during cleanup. If that Agent goes offline, the Controller returns 503.

Use the status code to decide when to retry.

- For 429, wait a short time and retry. Increase the delay after each attempt, and set a maximum number of attempts. The API does not send a `Retry-After` header.
- For 400, 404, 405, and 413, do not retry. Correct the request.
- For 500, 503, and 504, check that an Agent is ready and decide if a new request is safe. The first request may have run even if you received no text.

The official OpenAI SDKs retry 429 and 5xx responses two times by default. Each retry is a new request. To use the policy above, turn off SDK retries. See [Compatibility status](#compatibility-status).

## Cancellation and time limits

To cancel a request, close the HTTP connection. The Controller cancels the mesh request, and the Agent stops generation. The Agent keeps its slot until runtime cleanup ends. Until then, it counts as busy.

The API applies these limits:

| Limit | Value |
| --- | --- |
| Total request lifetime | 300 seconds. Then the API returns 504 `timeout`, or an SSE error event. |
| Read request headers | 10 seconds |
| Read the complete request | 30 seconds |
| Write the response | 310 seconds |
| Idle keep-alive connection | 60 seconds |
| Request header size | 64 KiB |

When the Controller shuts down, it cancels all requests in progress. A request that has not started streaming gets HTTP 503 with code `controller_stopping`. An open stream gets an error event with the same code and closes without `[DONE]`.

## Examples

These examples use the default base URL and the default model.

List the model:

```sh
curl http://127.0.0.1:8081/v1/models
```

Send a conversation and get one JSON answer. The `-i` option shows the headers, including `X-Request-Id`:

```sh
curl -i http://127.0.0.1:8081/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "qwen2.5-0.5b-instruct-q4_k_m",
    "messages": [
      {"role": "system", "content": "Answer in one word."},
      {"role": "user", "content": "I chose red."},
      {"role": "assistant", "content": "Understood."},
      {"role": "user", "content": "Which colour did I choose?"}
    ],
    "max_completion_tokens": 16
  }'
```

Stream an answer with token usage. The `-N` option shows each chunk when it arrives:

```sh
curl -N http://127.0.0.1:8081/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"qwen2.5-0.5b-instruct-q4_k_m","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"Name three colours."}]}'
```

### Python with the standard library

This example uses only the Python standard library. It streams each answer, keeps the conversation in the application, and sends the full conversation with the next request.

```python
import json
import urllib.error
import urllib.request

BASE_URL = "http://127.0.0.1:8081/v1"
MODEL = "qwen2.5-0.5b-instruct-q4_k_m"


def chat(messages):
    """Stream one answer to stdout and return its full text."""
    body = json.dumps({"model": MODEL, "messages": messages, "stream": True}).encode()
    request = urllib.request.Request(
        BASE_URL + "/chat/completions",
        data=body,
        headers={"Content-Type": "application/json"},
    )
    parts = []
    try:
        with urllib.request.urlopen(request, timeout=310) as response:
            for raw in response:
                line = raw.decode("utf-8").strip()
                if not line.startswith("data: "):
                    continue
                data = line[len("data: "):]
                if data == "[DONE]":
                    print()
                    return "".join(parts)
                event = json.loads(data)
                if "error" in event:
                    raise RuntimeError(event["error"]["code"] + ": " + event["error"]["message"])
                for choice in event["choices"]:
                    text = choice["delta"].get("content", "")
                    print(text, end="", flush=True)
                    parts.append(text)
    except urllib.error.HTTPError as error:
        detail = json.load(error)["error"]
        raise RuntimeError(f"HTTP {error.code} {detail['code']}: {detail['message']}") from None
    raise RuntimeError("The stream ended without [DONE]. The answer is incomplete.")


# The application keeps the history. The mesh stores nothing between requests.
history = [{"role": "system", "content": "Answer in one short sentence."}]
history.append({"role": "user", "content": "Name a colour."})
history.append({"role": "assistant", "content": chat(history)})
history.append({"role": "user", "content": "Name another one."})
chat(history)
```

## Not supported

Chat Completions returns 400 for these features.

- Tools, function calls, and the `tool` role.
- Images, audio, and other non-text content parts.
- More than one choice (`n` other than 1).
- JSON mode and structured output (`response_format` other than text).
- Token log probabilities, nonzero presence or frequency penalties, and response storage.

Other endpoints, such as `/v1/completions` or `/v1/embeddings`, return 404.

## Compatibility status

On 17 December 2026, the following clients ran on one Apple silicon Mac. Each used both a local HTTP Controller and a remote-mode HTTPS Controller on loopback. The HTTPS test used a temporary certificate and an enrolled Agent.

| Client | Version | Verified |
| --- | --- | --- |
| [LLM](https://llm.datasette.io/en/stable/other-models.html#openai-compatible-models) | 0.38 | Live model list, saved endpoint, JSON, streaming, cancellation and a fresh prompt with Coder 7B |
| [Aider](https://aider.chat/docs/llms/openai-compat.html) | 0.86.2 | Ask mode with an explicit Coder 7B ID and the repository map off. Also tested stream cancellation and a fresh prompt over HTTPS. |
| Python `openai` | 3.72.0 | 20 checks with Qwen2.5 0.5B, including async requests, streaming, usage, errors and cancellation |
| Node `openai` | 7.77.0 | 12 checks with Qwen2.5 0.5B, including streaming, usage, errors and cancellation |

These checks cover text chat. An app may require a manual model ID or its own refresh step. Check the model picker in your app.

### Try a local client

For guided setup, run `mica-mesh connect`, choose a model and press **A** for [app guides](cli.md#app-guides).

With LLM installed, list models and send a prompt. Replace the example ID with one from the first command.

```sh
llm openai endpoint http://127.0.0.1:8081/v1 --models
llm openai endpoint http://127.0.0.1:8081/v1 -m qwen2.5-coder-7b-instruct-q4_k_m 'Name a fruit.'
```

For Aider Ask, start in an empty directory with the same model. The `openai/` prefix selects the provider in Aider.

```sh
OPENAI_API_KEY=local aider --openai-api-base http://127.0.0.1:8081/v1 \
  --model openai/qwen2.5-coder-7b-instruct-q4_k_m --chat-mode ask --map-tokens 0 --no-git
```

### Use an OpenAI SDK

For local or LAN use, set the base URL to the Controller. If your SDK requires an API key, enter `local`. For remote use, enter the app key.

```python
from openai import OpenAI

client = OpenAI(base_url="http://127.0.0.1:8081/v1", api_key="not-used", max_retries=0)
response = client.chat.completions.create(
    model="qwen2.5-0.5b-instruct-q4_k_m",
    messages=[{"role": "user", "content": "Say hello."}],
)
print(response.choices[0].message.content)
```

In Node, use `new OpenAI({ baseURL: "http://127.0.0.1:8081/v1", apiKey: "not-used", maxRetries: 0 })`.

Know these points:

- **Retries.** By default, the SDKs retry 429 and 5xx responses two times. When all Agents were busy, the request failed after three attempts in about 1.2 seconds. Set `max_retries=0` (Python) or `maxRetries: 0` (Node) to apply your own policy. See [Busy Agents](#busy-agents-and-retries).
- **Errors.** The SDK error has the `code` value from the table in [Errors](#errors). Its `param` value is always empty. For `unsupported_parameter`, the message names the field.
- **Output limit.** The default limit is 128 tokens. When an answer stops at the limit, the Python stream helper `client.chat.completions.stream()` raises `LengthFinishReasonError`. Set a higher `max_completion_tokens`, or use `create(stream=True)`.
- **Cancellation.** To close a stream early, call `close()` on it (Python) or `controller.abort()` (Node). A client timeout also cancels the request. In the test, the Agent accepted new work about 0.14 seconds later.

## Related pages

- [Getting started](getting-started.md): install the package and start the two roles.
- [CLI reference](cli.md): commands and flags, including `--http-listen`.
- [Architecture](architecture.md): how the Controller, Agents, and runtime work together.
- [Troubleshooting](troubleshooting.md): what to do when no Agent is ready.
- [Project README](../README.md)

## Remote Controller

Run the Linux x86-64 binary under a dedicated service account. Have the host administrator create `/var/lib/mica-mesh` for that account with mode 0700. The example uses HTTPS port 8443. Point the application's DNS name at the server. Have the deployment's certificate manager provision a trusted certificate chain for that name as `server.crt` and its private key as `server.key` in the service directory. Give the service account read access and restrict private key access to that account. Keep renewal enabled. On new TLS handshakes, the Controller checks for a replacement pair at most once every five minutes. If the files are incomplete or invalid, it keeps the previous pair until expiry. Your certificate manager must still renew and install the files.

```sh
# Run as the Controller service account. Save the printed key privately.
mica-mesh owner-key /var/lib/mica-mesh
mica-mesh controller --plain --remote /var/lib/mica-mesh --http-listen 0.0.0.0:8443
```

Allow incoming TCP on 8443 for HTTPS and on 5443 for Agent sessions. The Agent uses the HTTPS hostname for both. If you change the Agent port with `--session-listen`, expose that same port on the public host. The local Controller RPC listener binds to loopback. Set the application base URL to `https://YOUR-SERVER:8443/v1` and issue a separate key for each app. To replace the owner key, run `mica-mesh owner-key --rotate /var/lib/mica-mesh` and restart the Controller. Named app keys remain valid.

### App keys

Run these commands as the Controller service account. A new key appears once on stdout. Save it privately. Use a name with up to 32 lowercase letters, digits or hyphens. Start with a letter or digit.

```sh
# Issue a key for one app
mica-mesh app-key /var/lib/mica-mesh editor
# List names
mica-mesh app-key /var/lib/mica-mesh
# Revoke the key when the app no longer needs access
mica-mesh app-key --revoke /var/lib/mica-mesh editor
```

The Controller keeps only a verifier. Each key grants full inference access. Revocation applies to new requests without a restart. To rotate without downtime, issue a different name, change the key in the app and revoke the old name.

### Service setup

For a systemd deployment, install the verified Linux binary at `/usr/local/bin/mica-mesh`. Run the service as the account that owns the credentials. An example unit follows.

```ini
[Unit]
Description=Mica Mesh remote Controller
After=network.target

[Service]
User=mica-mesh
StateDirectory=mica-mesh
StateDirectoryMode=0700
ExecStart=/usr/local/bin/mica-mesh controller --plain --remote /var/lib/mica-mesh --http-listen 0.0.0.0:8443
Restart=on-failure
UMask=0077
NoNewPrivileges=true

[Install]
WantedBy=multi-user.target
```

### Enrol and start the Mac

On the Linux host, run the following as the Controller service account. Replace the example hostname. The command prints the enrolment ID on stderr. Keep that ID for revocation. Transfer the invitation file privately to the Mac within ten minutes.

```sh
umask 077
mica-mesh invite /var/lib/mica-mesh https://mesh.example.org:8443 > invitation
```

1. Open `mica-mesh agent --remote` on the Mac. Press **Enter** for `/enrol` and drag in the invitation file or paste its path. The Agent saves its credential in the existing Mica Mesh data directory and stays stopped.
2. Use `/model` to select a release model, then `/setup` to verify its files. Approve the displayed download if needed.
3. Use `/start`. The Agent opens one outbound connection. Keep the Mac’s inbound router ports closed. On a later launch, use `mica-mesh agent --remote` and `/start` to reuse its credential.
4. Run `mica-mesh status --controller-address 127.0.0.1:50051` on Linux. Wait for the Agent to reach `WORKER_STATE_READY`. Configure the application with the HTTPS base URL and app key. Use zero SDK retries when checking a single attempt.

The Controller routes each request to one ready Agent with the exact requested model. A busy matching Agent gives HTTP 429. If all matching Agents are disconnected or paused, expect 503. An unknown model gives 404. A lost session ends the request. After partial output the client receives an SSE error when still reachable. It can start a fresh request once the Agent reconnects and passes a health probe.

Run `mica-mesh revoke /var/lib/mica-mesh ENROLMENT_ID` on Linux to withdraw an invitation or revoke the credential it issued. After a lost enrolment reply or an expired Agent certificate, revoke the old ID and issue a new invitation. Client certificates are valid for one year. Keep the Controller state directory on a persistent volume with mode 0700.

### Test a remote request

Press **A** or open `/api` on the remote Agent. Copy **Model ID** and the URL your app requests. **Base URL** ends in `/v1`. **Chat completions** includes `/v1/chat/completions`. If an older enrolment lacks the HTTPS port, get the base URL from the owner.

In `/status`, the **Outbound session** address is for the Agent. The **Enrolment ID** is the value for `revoke`. The **Agent ID** changes each time the Agent starts.

The API key is the private value printed once by `mica-mesh app-key DIR NAME` on the Controller. Each holder can use the full inference API. Keep it separate from the Agent invitation. For this example, save the key alone on one line in a private file on the client. Set `KEY_FILE` to that file and change the example URL and model ID. The command passes the key through standard input.

```sh
BASE_URL='https://mesh.example.org:8443/v1'
KEY_FILE="$HOME/owner.key"
awk 'NR == 1 { print "Authorization: Bearer " $1 }' "$KEY_FILE" |
  curl -sS -i --max-time 60 "$BASE_URL/chat/completions" \
    -H @- -H 'Content-Type: application/json' \
    -d '{"model":"qwen2.5-0.5b-instruct-q4_k_m","messages":[{"role":"user","content":"Name three colours."}],"max_completion_tokens":32}'
```

Expect HTTP 200 and an answer. Match `X-Request-Id` to **Last request ID** on the serving Agent. For streaming, add `"stream":true` to the JSON object and `-N` to `curl`. A successful stream ends with `[DONE]`.

### Inspect private counts

On the Controller, `mica-mesh usage /var/lib/mica-mesh` prints the period start, reservation count by model and peak simultaneous reservations. A cancelled request counts once if it acquired a slot. Counts contain only aggregates. To make a copy for sharing, redirect the output to a file you choose. The mesh does not send that file.

If the Controller cannot save the counts, it fails the request before dispatch. It keeps the counts in memory and retries the save on the next reservation or during shutdown.
