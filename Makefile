# FoxEditor Agent build file.
# All platform builds use CGO_ENABLED=0 to ensure a truly portable single-binary
# deliverable.

SHELL := /bin/sh

GO ?= go
VERSION ?= 0.1.0
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD_DATE ?= $(shell date -u +"%Y-%m-%dT%H:%M:%SZ")
LDFLAGS := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.buildDate=$(BUILD_DATE)

BINARY := foxeditor-agent
BIN_DIR := bin
DIST_DIR := dist
PREFIX ?= $(HOME)/.foxeditor/bin
CLIENT_OUTPUT ?= $(DIST_DIR)/FoxEditorAgent.xcframework
HOMEBREW_FORMULA ?= $(DIST_DIR)/foxeditor-agent.rb

PLATFORMS := darwin-arm64 darwin-amd64 linux-amd64 linux-arm64

.PHONY: help build cross dist homebrew-formula install test test-race vet fmt fmt-check check clean run client client-tools $(PLATFORMS)

help:
	@echo "FoxEditor Agent $(VERSION)"
	@echo ""
	@echo "Targets:"
	@echo "  build        Build the agent for the current platform into $(BIN_DIR)/$(BINARY)"
	@echo "  cross        Cross-compile all four targets into $(DIST_DIR)/"
	@echo "  dist         Build cross-platform release archives, checksums and the Homebrew formula"
	@echo "  homebrew-formula Render $(HOMEBREW_FORMULA) from $(DIST_DIR)/SHA256SUMS"
	@echo "  test         Run all Go tests"
	@echo "  test-race    Run tests with the race detector (current platform)"
	@echo "  vet          Run go vet"
	@echo "  fmt          Format Go sources with gofmt"
	@echo "  fmt-check    Verify formatting without modifying files"
	@echo "  check        fmt-check + vet + test"
	@echo "  client       Build the macOS/iOS Go Mobile client XCFramework into $(CLIENT_OUTPUT)"
	@echo "  client-tools Install gomobile/gobind matching mobilebuild/go.mod"
	@echo "  install      Build and install into $(PREFIX)"
	@echo "  run          Run the current-platform binary via go run"
	@echo "  clean        Remove build output and coverage files"

build: | $(BIN_DIR)
	$(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(BINARY) ./cmd/agent

$(BIN_DIR):
	mkdir -p $(BIN_DIR)

cross: $(PLATFORMS)

# Each platform target builds independently with matching GOOS/GOARCH. No CGO is
# used, so cross-compilation works from any host.
define build_platform
	@mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=$(1) GOARCH=$(2) $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST_DIR)/$(BINARY)-$(1)-$(2) ./cmd/agent
endef

darwin-arm64:
	$(call build_platform,darwin,arm64,darwin-arm64)

darwin-amd64:
	$(call build_platform,darwin,amd64,darwin-amd64)

linux-amd64:
	$(call build_platform,linux,amd64,linux-amd64)

linux-arm64:
	$(call build_platform,linux,arm64,linux-arm64)

# Generate consistently named release archives so scripts/install.sh can download
# them directly by platform. The archive root contains the foxeditor-agent
# executable.
dist: cross
	@set -e; cd $(DIST_DIR); \
	for target in $(PLATFORMS); do \
		rm -rf .pkg; mkdir -p .pkg; \
		cp "$(BINARY)-$$target" .pkg/$(BINARY); \
		chmod 755 .pkg/$(BINARY); \
		tar -czf "$(BINARY)-$$target.tar.gz" -C .pkg $(BINARY); \
		if command -v sha256sum >/dev/null 2>&1; then \
			sha256sum "$(BINARY)-$$target.tar.gz" > "$(BINARY)-$$target.tar.gz.sha256"; \
		else \
			shasum -a 256 "$(BINARY)-$$target.tar.gz" > "$(BINARY)-$$target.tar.gz.sha256"; \
		fi; \
		rm -rf .pkg; \
	done; \
	printf '%s\n' "$(VERSION)" > VERSION; \
	cat *.tar.gz.sha256 > SHA256SUMS; \
	echo "Release archives written to $(DIST_DIR)/"
	./scripts/render-homebrew-formula.sh "$(VERSION)" "$(DIST_DIR)/SHA256SUMS" > "$(HOMEBREW_FORMULA)"
	@echo "Homebrew formula written to $(HOMEBREW_FORMULA)"

homebrew-formula:
	@test -f "$(DIST_DIR)/SHA256SUMS" || { echo "error: $(DIST_DIR)/SHA256SUMS not found; run make dist first" >&2; exit 1; }
	./scripts/render-homebrew-formula.sh "$(VERSION)" "$(DIST_DIR)/SHA256SUMS" > "$(HOMEBREW_FORMULA)"
	@echo "Homebrew formula written to $(HOMEBREW_FORMULA)"

test:
	$(GO) test ./... -count=1

test-race:
	$(GO) test -race ./... -count=1

vet:
	$(GO) vet ./...

fmt:
	gofmt -w cmd internal agent mobilebuild

fmt-check:
	@files=$$(gofmt -l cmd internal agent mobilebuild); \
	if [ -n "$$files" ]; then echo "The following files are not formatted:"; echo "$$files"; exit 1; fi

check: fmt-check vet test

client:
	GO="$(GO)" FOXEDITOR_CLIENT_OUTPUT="$(CLIENT_OUTPUT)" ./scripts/build-client.sh

client-tools:
	cd mobilebuild && $(GO) install golang.org/x/mobile/cmd/gomobile golang.org/x/mobile/cmd/gobind

install: build
	mkdir -p "$(PREFIX)"
	install -m 755 $(BIN_DIR)/$(BINARY) "$(PREFIX)/$(BINARY)"
	@echo "Installed $(PREFIX)/$(BINARY)"

run:
	$(GO) run ./cmd/agent start

clean:
	rm -rf $(BIN_DIR) $(DIST_DIR) coverage.out
