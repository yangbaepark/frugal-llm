# Go project variables
BINARY_NAME=frugal-llm
BUILD_DIR=bin
MAIN_PATH=cmd/proxy-server/main.go

# Versioning flags
VERSION?=$(shell git describe --tags --exact-match 2>/dev/null || echo "dev")
COMMIT=$(shell git rev-parse --short HEAD 2>/dev/null || echo "unknown")
BUILD_TIME=$(shell date -u +'%Y-%m-%dT%H:%M:%SZ')
LDFLAGS=-ldflags "-X main.Version=$(VERSION) -X main.Commit=$(COMMIT) -X main.BuildTime=$(BUILD_TIME) -s -w"
DOCKER_BUILD_ARGS=--build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg BUILD_TIME=$(BUILD_TIME)

# Docker registries
DOCKER_HUB_REPO?=yangbaepark/frugal-llm
GHCR_REPO?=ghcr.io/yangbaepark/frugal-llm

.PHONY: all build run clean test lint cross-compile docker-build docker-build-amd64 docker-build-multiarch docker-auth-check docker-push help

all: build

## build: Builds the Go binary for current OS/Arch into bin/
build:
	@echo "Building $(BINARY_NAME)..."
	@mkdir -p $(BUILD_DIR)
	go build $(LDFLAGS) -o $(BUILD_DIR)/$(BINARY_NAME) $(MAIN_PATH)
	@echo "Built $(BUILD_DIR)/$(BINARY_NAME)"

## run: Runs the server directly
run:
	go run $(MAIN_PATH)

## dev: Runs the server with hot-reloading (requires 'air' installed: go install github.com/air-verse/air@latest)
dev:
	air

## clean: Cleans build artifacts
clean:
	@echo "Cleaning..."
	rm -rf $(BUILD_DIR)

## test: Runs all tests
test:
	go test -v ./...

## lint: Runs golangci-lint if installed
lint:
	golangci-lint run ./...

## build-linux-amd64: Builds Linux x86_64/amd64 static binary
build-linux-amd64:
	@echo "Building Linux amd64 binary..."
	@mkdir -p $(BUILD_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(LDFLAGS) -o $(BUILD_DIR)/$(BINARY_NAME)-linux-amd64 $(MAIN_PATH)

## build-linux-arm64: Builds Linux ARM64 (aarch64) static binary
build-linux-arm64:
	@echo "Building Linux arm64 binary..."
	@mkdir -p $(BUILD_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build $(LDFLAGS) -o $(BUILD_DIR)/$(BINARY_NAME)-linux-arm64 $(MAIN_PATH)

## cross-compile: Builds lightweight static binaries for Linux, macOS (AMD64 & ARM64), and Windows
cross-compile:
	@echo "Cross-compiling binaries for all platforms..."
	@mkdir -p $(BUILD_DIR)
	# Linux amd64 (x86_64)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(LDFLAGS) -o $(BUILD_DIR)/$(BINARY_NAME)-linux-amd64 $(MAIN_PATH)
	# Linux arm64 (aarch64)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build $(LDFLAGS) -o $(BUILD_DIR)/$(BINARY_NAME)-linux-arm64 $(MAIN_PATH)
	# Darwin (macOS) amd64 (Intel)
	CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build $(LDFLAGS) -o $(BUILD_DIR)/$(BINARY_NAME)-darwin-amd64 $(MAIN_PATH)
	# Darwin (macOS) arm64 (Apple Silicon)
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build $(LDFLAGS) -o $(BUILD_DIR)/$(BINARY_NAME)-darwin-arm64 $(MAIN_PATH)
	# Windows amd64
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build $(LDFLAGS) -o $(BUILD_DIR)/$(BINARY_NAME)-windows-amd64.exe $(MAIN_PATH)
	@echo "Cross-compilation complete!"

## docker-build: Builds Docker image for current local platform
docker-build:
	docker build $(DOCKER_BUILD_ARGS) -t $(BINARY_NAME):$(VERSION) -t $(BINARY_NAME):latest .

## docker-build-amd64: Builds Docker image specifically for linux/amd64
docker-build-amd64:
	docker build --platform linux/amd64 $(DOCKER_BUILD_ARGS) -t $(BINARY_NAME):$(VERSION)-amd64 .

## docker-build-multiarch: Builds and exports multi-arch image (linux/amd64 and linux/arm64) using buildx
docker-build-multiarch:
	docker buildx build --platform linux/amd64,linux/arm64 $(DOCKER_BUILD_ARGS) -t $(BINARY_NAME):$(VERSION) -t $(BINARY_NAME):latest .

## docker-auth-check: Validates Docker daemon, Docker Hub, and GHCR authentication before pushing
docker-auth-check:
	@docker info >/dev/null 2>&1 || { echo "ERROR: Docker daemon is not running." >&2; exit 1; }
	@echo "Validating Docker Hub authentication..."
	@docker login </dev/null >/dev/null 2>&1 || { echo "ERROR: Docker Hub authentication failed. Run: docker login" >&2; exit 1; }
	@echo "Validating GHCR authentication..."
	@docker login ghcr.io </dev/null >/dev/null 2>&1 || { echo "ERROR: GHCR authentication failed. Run: docker login ghcr.io" >&2; exit 1; }
	@echo "Docker Hub and GHCR authentication verified."

# Usage for docker-push:
#   1. Ensure the Docker daemon is running (e.g., `colima start` or Docker Desktop).
#   2. Authenticate to both registries:
#        docker login
#        docker login ghcr.io
#   3. Tag the release commit and push:
#        git tag -a 0.1.0 -m "Release 0.1.0"
#        make docker-push
## docker-push: Validates version & registry auth, builds multi-arch images, and pushes to Docker Hub & GHCR (requires git tag)
docker-push: docker-auth-check
	@if [ "$(VERSION)" = "dev" ]; then \
		echo "ERROR: Refusing to push untagged 'dev' build. Tag a release (git tag <version>) or pass VERSION=<version>." >&2; \
		exit 1; \
	fi
	@GIT_TAG=$$(git describe --tags --exact-match 2>/dev/null || true); \
	if [ -n "$$GIT_TAG" ] && [ "$$GIT_TAG" != "$(VERSION)" ]; then \
		echo "ERROR: VERSION ($(VERSION)) does not match current git tag ($$GIT_TAG)." >&2; \
		exit 1; \
	fi
	@docker buildx inspect multiarch >/dev/null 2>&1 || docker buildx create --name multiarch --driver docker-container --bootstrap
	docker buildx build --builder multiarch --platform linux/amd64,linux/arm64 $(DOCKER_BUILD_ARGS) \
		-t $(DOCKER_HUB_REPO):$(VERSION) -t $(DOCKER_HUB_REPO):latest \
		-t $(GHCR_REPO):$(VERSION) -t $(GHCR_REPO):latest \
		--push .

## help: Shows available make commands
help:
	@echo "Available commands:"
	@sed -n 's/^##//p' $(MAKEFILE_LIST) | column -t -s ':' |  sed -e 's/^/ /'
