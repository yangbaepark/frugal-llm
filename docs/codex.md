# Codex CLI & OpenAI Responses API Integration Guide

This guide details how to configure and use [Codex CLI](https://github.com/openai/codex) with Frugal LLM using the OpenAI Responses API (`POST /v1/responses`).

---

## 1. Quick Setup (`~/.codex/config.toml`)

Codex CLI requires `wire_api = "responses"` for custom LLM proxy endpoints. Add the following provider configuration to your `~/.codex/config.toml`:

```toml
# ~/.codex/config.toml
model = "auto"                       # Dynamic routing, or specify an explicit "provider/model"
model_provider = "frugal"

[model_providers.frugal]
name     = "Frugal LLM"
base_url = "http://localhost:8080/v1"
env_key  = "FRUGAL_LLM_PROXY_API_KEY"
wire_api = "responses"
```

If you configured a bearer token in Frugal LLM (`server.api_key`), export the environment variable:

```bash
export FRUGAL_LLM_PROXY_API_KEY="your-proxy-key"
```

If you leave `server.api_key` empty in `config.yaml`, any dummy value (or an empty string) will suffice.

> [!TIP]
> **Restarting the Codex Background Daemon:**
> Codex CLI connects to a shared background daemon (`app-server-daemon`). If the daemon was already running before you updated `config.toml` or exported `FRUGAL_LLM_PROXY_API_KEY`, it will not inherit your current shell environment and may fail with a missing environment key error. Restart the background daemon to apply changes:
> ```bash
> codex app-server daemon restart
> ```

---

## 2. Architecture & Pass-Through Behavior

Frugal LLM acts as a **thin pass-through router** for the Responses API:

- **Minimal Model Rewrite:** The request body is forwarded verbatim to the target provider's `{base_url}/responses`. The only modified field is `model`, which is translated from `provider/model` to the provider's native model name.
- **Preserved Fields:** All standard and vendor-specific fields are preserved without modification, including `previous_response_id`, `store`, `include`, `reasoning` items, and tool schemas.
- **Byte-for-Byte Streaming:** Responses are streamed back chunk-for-chunk with immediate flushing (`http.Flusher`). No synthetic events or line buffers are introduced.
- **Zero Retries:** The proxy never retries upstream failures. Every upstream error (4xx/5xx) is immediately relayed to Codex CLI with its original status code and body, allowing Codex's client retry policies to act.
- **No Support Detection or Probing:** Frugal LLM does not perform capability handshakes. If a configured provider lacks Responses API support, the provider's upstream error is passed directly back to Codex.

### Header Forwarding Allowlists

To prevent header leaking and maintain OpenAI Responses API compliance:

- **Upstream Forwarded Request Headers:**
  - `session_id`
  - `OpenAI-Beta`
  - `OpenAI-Organization`
  - `OpenAI-Project`
  - `X-Request-Id`
  - `Content-Type: application/json`
  - Upstream provider credentials (`Authorization` or `api-key`)
  *(All other client headers are stripped)*
- **Relayed Response Headers:**
  - `Content-Type`
  - `Retry-After`
  - `x-request-id` / `request-id`
  - Any rate-limit header prefixed with `x-ratelimit-*`
  *(All other upstream headers are stripped)*

### Local Error Semantics

Locally generated proxy errors strictly adhere to the OpenAI JSON shape `{"error":{"message":"...","type":"...","code":"..."}}`:

| Status | Code | Description |
| :--- | :--- | :--- |
| `400` | `invalid_request` | The request `input` contains no text or is empty. |
| `404` | `model_not_found` | Target model prefix does not match any configured provider. |
| `405` | `method_not_allowed` | HTTP method other than `POST` on active endpoints. |
| `413` | `request_too_large` | Request body exceeds `server.max_responses_body_bytes` (default 32 MB). |
| `501` | `unsupported_provider_type` | Target provider type (`anthropic`, `bedrock`, `ollama`, `huggingface`) lacks native `/responses` endpoint. |
| `501` | `not_implemented` | Stateful `GET` / `DELETE` operations on `/v1/responses/{id}`. |
| `502` | `upstream_unreachable` | Network failure or timeout connecting to upstream provider. |
| `503` | `routing_failed` | Dynamic classifier pipeline failed to select a target model. |

---

## 3. Provider Compatibility Matrix

> [!WARNING]
> **Provider Support Notice (Unverified):** Upstream Responses API support varies widely across vendors and local engines. The following table represents external compatibility research as of October 2026. Verify endpoint capabilities with your specific provider accounts.

| Provider | Type in config | Native `/responses` Support | Notes & Caveats |
| :--- | :---: | :---: | :--- |
| **OpenAI** | `openai` | ✅ Native | Reference implementation. Full support for `previous_response_id`, tools, and reasoning. |
| **Azure AI Foundry** | `azure` | ✅ Native | Endpoint at `.../openai/v1/responses`. Requires OpenAI-compatible deployments. |
| **OpenRouter** | `openai` | ✅ Beta | Stateless. Bridges Responses API requests to Claude, Gemini, and open models. |
| **Groq Cloud** | `openai` | ✅ Native | Fast inference. Rejects `previous_response_id`, `store:true`, and `prompt_cache_key`. |
| **DeepSeek** | `openai` | ⚠️ Reported | Reported Responses format support on direct API. Verify model catalog. |
| **HuggingFace Router** | `openai` | ✅ Beta | Available at `router.huggingface.co/v1` (configure as `type: openai`). |
| **AWS Bedrock** | `openai` | ⚠️ Limited | Supported only via OpenAI-compatible compatibility gateway endpoints. |
| **LM Studio / vLLM** | `openai` | ✅ Native | Supports local multi-turn conversations and `previous_response_id`. |
| **Ollama** | `openai` | ✅ ≥ v0.13.3 | Available via `/v1` endpoint (configure as `type: openai`). |
| **llama.cpp** | `openai` | ⚠️ Recent | Text generation supported in modern server builds. |
| **Anthropic / Bedrock (Native)** | `anthropic`, `bedrock` | ❌ Local 501 | Anthropic Messages and Bedrock Converse APIs do not support the Responses schema. |

---

## 4. Session-Sticky Routing (`auto`)

When Codex CLI is configured with `model = "auto"`, Frugal LLM binds the multi-turn session to a single `provider/model` to maintain conversational coherence:

### Session Key Precedence
The sticky session key is derived using the first available value:
1. `prompt_cache_key` provided in the JSON request body.
2. `session_id` HTTP request header sent by Codex CLI.
3. SHA-256 hash of `instructions` plus the text of the first user message (or first non-system item) in `input`.

### Session Cache & Lifecycle
- **Sliding TTL:** Every request received within an active session refreshes the session's expiration window (configurable via `dynamic_routing.session_ttl`, default `7200` seconds / 2 hours).
- **LRU Eviction:** If the number of active sessions exceeds the cache capacity (`dynamic_routing.session_max_entries`, default `10000`), the least-recently used session is evicted.
- **Fail-Safe Reclassification:** If a session expires or is evicted, the next request is reclassified. If classification fails, a 503 is returned and no session binding is saved.
- **Explicit Target Bypass:** Requests with an explicit `provider/model` (e.g. `openai/gpt-5.6-sol`) completely bypass both the classifier and the session store.

### Important Caveats
- **Encrypted Reasoning Tokens:** Providers such as OpenAI return encrypted reasoning items that can only be decrypted by the same provider. If a session is reclassified mid-conversation (e.g. following a server restart), a different provider will reject foreign encrypted items.
- **Codex Client-Side Model Flags:** When `model = "auto"` is specified, Codex CLI cannot predict the backend model family. It defaults reasoning parameters accordingly. You can set Codex environment variables (`model_reasoning_effort`, `model_supports_reasoning_summaries`) to override client defaults.

---

## 5. Classification & Prompt Trimming

When `model = "auto"` is specified, Frugal LLM parses Codex conversation items into hierarchy tiers and applies a deterministic trimming algorithm to fit `max_prompt_chars` before running the classifier.

For full architectural details on how classification works across both Chat Completions and Responses APIs—including the pluggable classifier pipeline, multi-protocol segmentation, fair-share budget splitting, and tiered trimming formulas—see the [Dynamic Routing & Prompt Classification Architecture](classification.md).
