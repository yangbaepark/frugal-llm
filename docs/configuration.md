# Advanced Configuration & Deployment Guide

This guide covers advanced setup options for Frugal LLM, including custom YAML configuration, Docker Compose, Windows deployment, connecting to host local models, AWS Bedrock credentials, and building from source.

---

## 1. Custom YAML Configuration

By default, Frugal LLM auto-activates any provider whose environment variable is present. If you want to customize model endpoints, cost factors (`$0`, `$`, `$$`, `$$$`, `$$$$`), retry policies, or classifier prompts:

1. Copy the reference configuration file:
   ```bash
   cp config.yaml my_custom_config.yaml
   ```
2. Edit `my_custom_config.yaml` to specify your model catalog or custom settings.
3. Run Frugal LLM pointing to your custom config:

   ```bash
   # Standalone Go binary
   export FRUGAL_LLM_CONFIG="my_custom_config.yaml"
   ./frugal-llm
   ```

### Mounting into Docker

- **macOS / Linux**:
  ```bash
  docker run -d --name frugal-llm \
    -p 8080:8080 \
    --env-file .env \
    -v $(pwd)/my_custom_config.yaml:/app/config.yaml \
    yangbaepark/frugal-llm:latest
  ```

- **Windows (PowerShell)**:
  ```powershell
  docker run -d --name frugal-llm `
    -p 8080:8080 `
    --env-file .env `
    -v ${PWD}/my_custom_config.yaml:/app/config.yaml `
    yangbaepark/frugal-llm:latest
  ```

- **Windows (Command Prompt / CMD)**:
  ```cmd
  docker run -d --name frugal-llm -p 8080:8080 --env-file .env -v %cd%/my_custom_config.yaml:/app/config.yaml yangbaepark/frugal-llm:latest
  ```

---

## 2. Docker Compose Setup

Create a `docker-compose.yaml` file in your project directory:

```yaml
services:
  frugal-llm:
    image: yangbaepark/frugal-llm:latest # or ghcr.io/yangbaepark/frugal-llm:latest
    container_name: frugal-llm
    ports:
      - "8080:8080"
    env_file:
      - .env
    # Optional: mount custom configuration
    # volumes:
    #   - ./my_custom_config.yaml:/app/config.yaml
    restart: unless-stopped
```

Start the container:
```bash
docker compose up -d
```

---

## 3. Connecting Docker to Host Local Models (Ollama / LM Studio)

When running Frugal LLM inside Docker and your local model server (Ollama, LM Studio, vLLM, llama.cpp) on the host:

### macOS & Windows (Docker Desktop / WSL2)
Use `host.docker.internal` to reach services listening on the host:
```bash
docker run -d --name frugal-llm \
  -p 8080:8080 \
  -e FRUGAL_LLM_LOCAL_BASE_URL="http://host.docker.internal:11434/v1" \
  yangbaepark/frugal-llm:latest
```

### Linux (Native Docker Engine)
Add `--add-host=host.docker.internal:host-gateway`:
```bash
docker run -d --name frugal-llm \
  -p 8080:8080 \
  --add-host=host.docker.internal:host-gateway \
  -e FRUGAL_LLM_LOCAL_BASE_URL="http://host.docker.internal:11434/v1" \
  yangbaepark/frugal-llm:latest
```

> [!TIP]
> Ensure your local engine binds to `0.0.0.0` or allows connections from Docker (e.g. for Ollama, set `OLLAMA_HOST=0.0.0.0`).

---

## 4. AWS Bedrock Configuration & Dynamic Credentials

Frugal LLM supports Amazon Bedrock's Converse API with AWS SigV4 request signing. You can authenticate using either static environment variables or your local AWS profile:

### Option A: Via Environment Variables
```bash
export FRUGAL_LLM_AWS_REGION="us-west-2"
export FRUGAL_LLM_AWS_ACCESS_KEY_ID="AKIA..."
export FRUGAL_LLM_AWS_SECRET_ACCESS_KEY="..."
export FRUGAL_LLM_AWS_SESSION_TOKEN="..." # Optional: for temporary STS tokens
```

### Option B: Via Local AWS Profile (`~/.aws`)
If you use AWS SSO, temporary credentials, or IAM Identity Center, mount your host's `~/.aws` directory into the container. Frugal LLM automatically reads credentials from `~/.aws/credentials` and region from `~/.aws/config`, and hot-reloads them when background tools refresh tokens:

```bash
docker run -d --name frugal-llm \
  -p 8080:8080 \
  -e FRUGAL_LLM_AWS_PROFILE="default" \
  -v ~/.aws:/root/.aws:ro \
  yangbaepark/frugal-llm:latest
```

---

## 5. Building and Running from Source

### Prerequisites
- Go 1.22 or newer
- (Optional) `make`

### Step 1: Export Environment Variables
Export the keys for whichever providers you wish to use:

```bash
export FRUGAL_LLM_OPENAI_API_KEY="sk-..."
export FRUGAL_LLM_ANTHROPIC_API_KEY="sk-ant-..."
export FRUGAL_LLM_GEMINI_API_KEY="AIzaSy..."
export FRUGAL_LLM_DEEPSEEK_API_KEY="sk-..."
export FRUGAL_LLM_GROQ_API_KEY="gsk_..."
export FRUGAL_LLM_LOCAL_BASE_URL="http://localhost:11434/v1"
```

### Step 2: Build & Run

- **Using `make`**:
  ```bash
  make run           # Run directly from source
  make build         # Compile binary to bin/frugal-llm
  make test          # Run test suite
  make cross-compile # Compile static binaries for Linux, macOS, and Windows
  ```

- **Using standard Go CLI**:
  ```bash
  go run cmd/proxy-server/main.go
  ```

---

## 6. Programmatic SDK Usage

Frugal LLM exposes standard OpenAI-compatible endpoints (`/v1/chat/completions`), allowing seamless integration with any OpenAI SDK or agent framework.

### Python SDK
```python
from openai import OpenAI

client = OpenAI(
    base_url="http://localhost:8080/v1",
    api_key="frugal-dummy",  # Or your configured server.api_key
)

# "auto" dynamically routes to the best model based on prompt complexity
response = client.chat.completions.create(
    model="auto",
    messages=[
        {"role": "user", "content": "Analyze and resolve the concurrency deadlock in this Go routine."}
    ],
)
print(response.choices[0].message.content)
```

### TypeScript / Node.js SDK
```typescript
import OpenAI from "openai";

const client = new OpenAI({
  baseURL: "http://localhost:8080/v1",
  apiKey: "frugal-dummy",
});

const response = await client.chat.completions.create({
  model: "auto",
  messages: [{ role: "user", content: "Write a high-performance regex for email validation." }],
});

console.log(response.choices[0].message.content);
```
