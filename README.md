# Frugal LLM

> **No single model excels at every workload — routing prompts to specialized engines maximizes accuracy while protecting your budget.**

**Frugal LLM** is a lightweight, high-performance LLM proxy server written in Go. It provides an **OpenAI-compatible unified interface** (`/v1/chat/completions` and `/v1/responses`) that dynamically auto-selects the optimal model architecture for every incoming prompt.

---

## Why Frugal LLM? Domain-Aware Workload Matching

Using a massive frontier model for every casual question burns budget unnecessarily, while sending complex reasoning or code architecture to lightweight models degrades accuracy.

Frugal LLM inspects incoming prompts via a lightweight classifier and routes them directly to the most suitable provider and model:

| Workload Domain | Task Examples | Target Model Architecture / Class | Budget & Latency Impact |
| :--- | :--- | :--- | :--- |
| **Casual & Conversational** | Greetings, small talk, basic Q&A, text cleanup | **Flash & High-Speed Engines** | Ultra-low cost & instant latency |
| **Code & Development** | Syntax fixes, routine scripts, CSS/HTML formatting | **Code-Optimized Models** | Balanced development cost |
| **Math & Reasoning** | Calculus, proofs, scientific calculations, logic | **Reasoning & MoE Models** | Deep analytical precision |
| **Architecture & Legal** | Concurrency debugging, compliance, contracts | **Frontier & Flagship Models** | Maximum context & accuracy |

---

## Supported Providers

Frugal LLM routes across any combination of cloud providers and local engines:

- **OpenAI** (GPT-6.2 Astra/Sol, GPT-6.1 Terra, GPT-6 Luna)
- **Google Gemini** (Gemini 4 Carbon/Argon/Hydrogen, Gemini 3.8 Flash, Gemini 3.5 Flash-Lite)
- **Anthropic Claude** (Claude Fable 5.2, Opus 5.5, Sonnet 5.5, Haiku 5.5)
- **AWS Bedrock** (Converse API with SigV4 signing & dynamic credentials)
- **Azure AI Foundry** (OpenAI-compatible deployments)
- **DeepSeek** (DeepSeek V4.1 Flash, V4 Pro)
- **Groq & Together AI** (Ultra-fast open-weight inference)
- **Local LLM Engines** (LM Studio, Ollama, vLLM, llama.cpp, Jan.ai)
- **HuggingFace Router**

---

## 2-Minute Quick Start

Frugal LLM requires **zero configuration files**. Simply pass whichever provider API keys you have, and the server automatically activates them.

### 1. Run with Docker

```bash
# Run with any keys you have (even just one):
docker run -d --name frugal-llm \
  -p 8080:8080 \
  -e FRUGAL_LLM_OPENAI_API_KEY="sk-..." \
  -e FRUGAL_LLM_ANTHROPIC_API_KEY="sk-ant-..." \
  -e FRUGAL_LLM_GEMINI_API_KEY="AIzaSy..." \
  yangbaepark/frugal-llm:latest
```

*(Or from GHCR: `ghcr.io/yangbaepark/frugal-llm:latest`)*

> [!TIP]
> **Running Local Models Only?** If you use Ollama or LM Studio, you don't need any cloud API keys:
> ```bash
> docker run -d --name frugal-llm -p 8080:8080 \
>   -e FRUGAL_LLM_LOCAL_BASE_URL="http://host.docker.internal:11434/v1" \
>   yangbaepark/frugal-llm:latest
> ```

### 2. Verify with a Request

Send a request using `"model": "auto"`. Frugal LLM will classify the prompt and route it:

```bash
curl http://localhost:8080/v1/chat/completions \
  -H "Content-Type: application/json" \
  -d '{
    "model": "auto",
    "messages": [
      {"role": "user", "content": "Write a quick Python one-liner to reverse a string."}
    ]
  }'
```

---

## Connect Your Agent or IDE

Point your existing tools to `http://localhost:8080/v1` with `"model": "auto"`. No code changes required:

| Tool / Framework | Base URL | Model | Setup |
| :--- | :--- | :--- | :--- |
| **Cursor / Cline / Roo Code** | `http://localhost:8080/v1` | `auto` | Set provider to **OpenAI Compatible** |
| **Claude Code CLI** | `http://localhost:8080` | `auto` | `export ANTHROPIC_BASE_URL="http://localhost:8080"` |
| **Codex CLI** | `http://localhost:8080/v1` | `auto` | Configure `wire_api = "responses"` ([Guide](docs/codex.md)) |
| **Aider** | `http://localhost:8080/v1` | `openai/auto` | Standard OpenAI environment variables |
| **Hermes Agent / OpenClaw** | `http://localhost:8080/v1` | `auto` | `export OPENAI_BASE_URL="http://localhost:8080/v1"` |
| **Python / TypeScript SDKs** | `http://localhost:8080/v1` | `auto` | Point standard `OpenAI()` client |

### Example: Python SDK

```python
from openai import OpenAI

client = OpenAI(base_url="http://localhost:8080/v1", api_key="dummy")

response = client.chat.completions.create(
    model="auto",
    messages=[{"role": "user", "content": "Explain raft consensus in Go."}],
)
print(response.choices[0].message.content)
```

---

## Documentation & Advanced Guides

For deep dives into architecture, advanced configurations, and integrations:

- 🧭 **[Dynamic Routing & Classification Guide](docs/classification.md)**
  - How prompt classification works
  - Customizing the prioritized classifier pipeline
  - System One / Jev non-autoregressive decision engine integration (~50-100ms)
  - Tiered prompt trimming & fair-share budget formulas
  - Session-sticky routing for multi-turn conversations
- 🤖 **[Codex CLI & Responses API Guide](docs/codex.md)**
  - OpenAI Responses API (`/v1/responses`) pass-through behavior
  - `~/.codex/config.toml` setup and daemon management
  - Provider compatibility matrix and session caching
- ⚙️ **[Advanced Configuration & Deployment Guide](docs/configuration.md)**
  - Custom YAML configuration (`config.yaml`), model catalogs, and cost factors
  - Docker Compose setups and platform-specific commands (PowerShell, Windows CMD)
  - Connecting Docker to host local models (Ollama, LM Studio)
  - AWS Bedrock IAM credentials, STS token hot-reloading, and AWS SSO profiles
  - Building and running from source (`make`, Go 1.22+)

---

## License

Frugal LLM is open-source software licensed under the [Apache License 2.0](LICENSE).
