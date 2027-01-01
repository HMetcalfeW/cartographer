# Makefile for Cartographer

# The command line and the environment, even with `make -e`, do not choose what a
# target deletes, or the folder and name of a binary that it writes: hence
# `override`. IMAGE_ARCH is a folder in one of those paths and can be chosen, for
# another platform, so `docker` refuses a value with a slash or `..` in it, or
# one that is not a single word.
override BINARY_NAME=cartographer
VERSION=$(shell git describe --tags --always 2>/dev/null || echo "dev")
COMMIT=$(shell git rev-parse --short HEAD 2>/dev/null || echo "unknown")
DATE=$(shell date -u +%Y-%m-%dT%H:%M:%SZ)
override BUILD_DIR=build
override IMAGE_CONTEXT=$(BUILD_DIR)/docker
IMAGE_ARCH=$(shell go env GOHOSTARCH)
# What `make scan-image` scans: by default the image that `make docker` builds
IMAGE=cartographer:latest
VERSION_PKG=github.com/HMetcalfeW/cartographer/cmd/version
LDFLAGS=-ldflags="-s -w -X $(VERSION_PKG).Version=$(VERSION) -X $(VERSION_PKG).Commit=$(COMMIT) -X $(VERSION_PKG).Date=$(DATE)"

# Minimum total statement coverage, in percent, for `make test`
COVERAGE_MIN=85

# Oldest shellcheck that `make lint-ci` accepts. ci.yml installs the version that CI uses.
SHELLCHECK_MIN=0.12.0

# Targets
.PHONY: all deps clean lint lint-ci test coverhtml build docker docker-test vuln scan-image \
	integration-cluster-up integration-cluster-down integration-cluster-test integration-test

all: deps lint test build

deps:
	@echo "Installing dependencies..."
	@go mod tidy
	@echo "Dependencies installed."

clean:
	@rm -rf $(BUILD_DIR)
	@echo "Cleaned build artifacts."

# Build into a temporary directory under $(BUILD_DIR) so a failed or truncated
# build never leaves an empty or partial binary at $@, and mv stays atomic.
$(BUILD_DIR)/custom-gcl: .custom-gcl.yml
	@command -v golangci-lint >/dev/null 2>&1 || { echo "lint: golangci-lint is required on PATH." >&2; exit 1; }
	@mkdir -p $(BUILD_DIR)
	@set -eu; \
	tmp=$$(mktemp -d "$(BUILD_DIR)/custom-gcl.XXXXXX"); \
	trap 'rm -rf "$$tmp"' EXIT; \
	trap 'exit 130' INT; \
	trap 'exit 143' TERM; \
	golangci-lint custom --destination "$$tmp"; \
	if [ ! -f "$$tmp/custom-gcl" ] || [ ! -s "$$tmp/custom-gcl" ] || [ ! -x "$$tmp/custom-gcl" ]; then \
		echo "lint: golangci-lint custom did not produce a non-empty executable binary." >&2; \
		exit 1; \
	fi; \
	mv -f "$$tmp/custom-gcl" "$@"

lint: $(BUILD_DIR)/custom-gcl
	@test -s ./$(BUILD_DIR)/custom-gcl || { echo "lint: $(BUILD_DIR)/custom-gcl is empty; run 'make clean' and retry." >&2; exit 1; }
	@./$(BUILD_DIR)/custom-gcl run
	@echo "Linting complete."

# The workflows, the tracked shell scripts and the tool pins that two workflows share.
# actionlint runs shellcheck on `run:` scripts, and skips them without a word when
# shellcheck is missing, so check the shellcheck version first. An older shellcheck lacks SC2337.
lint-ci:
	shellcheck --version | awk -v min=$(SHELLCHECK_MIN) '{ print } \
		/^version:/ { split($$2, v, "."); split(min, m, "."); ok = v[1] * 1000000 + v[2] * 1000 + v[3] >= m[1] * 1000000 + m[2] * 1000 + m[3] } \
		END { if (!ok) { printf "lint-ci: shellcheck %s or newer is needed.\n", min; exit 1 } }'
	go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.12
	shellcheck $$(git ls-files '*.sh')
	./tests/ci/pins.sh

test:
	@echo "Running tests with coverage..."
	@go test -race -coverprofile=coverage.out ./...
	@go tool cover -func=coverage.out | awk -v min=$(COVERAGE_MIN) '{ print } /^total:/ { total = $$3 + 0; found = 1 } \
		END { if (!found || total < min) { printf "Total coverage %.1f%% is under %s%%.\n", total, min; exit 1 } }'
	@echo "Tests passed."

coverhtml: test
	@echo "Generating HTML coverage report..."
	@go tool cover -html=coverage.out -o coverage.html
	@echo "HTML coverage report generated at coverage.html"

# Build for Linux and Mac ARM
build:
	@mkdir -p $(BUILD_DIR)/linux
	@mkdir -p $(BUILD_DIR)/darwin_arm64
	GOOS=linux GOARCH=amd64 go build $(LDFLAGS) -o $(BUILD_DIR)/linux/$(BINARY_NAME) .
	GOOS=darwin GOARCH=arm64 go build $(LDFLAGS) -o $(BUILD_DIR)/darwin_arm64/$(BINARY_NAME) .
	@echo "Build complete."

# Integration test: spins up a kind cluster, deploys fixtures, validates --cluster mode.
# Requires: kind, kubectl
#   make integration-cluster-up    — build binary, create or reuse cluster, deploy fixtures
#   make integration-cluster-test  — run the test script against that cluster
#   make integration-cluster-down  — delete the cluster if up created it, clean build artifacts
#   make integration-test          — all-in-one: up → test → down, also after a failure
# No variable names the cluster, its kubeconfig or a folder: see cluster.sh.
integration-cluster-up:
	@echo "Setting up integration environment..."
	@./tests/integration/cluster.sh up
	@echo "Integration environment ready."

integration-cluster-down:
	@echo "Tearing down integration environment..."
	@./tests/integration/cluster.sh down
	@echo "Integration teardown complete."

integration-cluster-test:
	@INTEGRATION_CONTEXT=kind-cartographer-integration ./tests/integration/cluster_test.sh

# One sub-make each, so that teardown also follows a failed setup, and so that
# `make -n` runs nothing.
integration-test:
	@rc=0; { $(MAKE) integration-cluster-up && $(MAKE) integration-cluster-test; } || rc=$$?; \
		$(MAKE) integration-cluster-down || [ $$rc -ne 0 ] || rc=1; exit $$rc

# Build Docker image for the host platform
docker:
	$(if $(or $(filter-out 1,$(words $(IMAGE_ARCH))),$(findstring /,$(IMAGE_ARCH)),$(findstring ..,$(IMAGE_ARCH))),\
		$(error IMAGE_ARCH must be one architecture, such as amd64, not '$(IMAGE_ARCH)'))
	@rm -rf $(IMAGE_CONTEXT)
	@mkdir -p $(IMAGE_CONTEXT)/linux/$(IMAGE_ARCH)
	@install -m 0644 LICENSE NOTICE $(IMAGE_CONTEXT)/
	CGO_ENABLED=0 GOOS=linux GOARCH=$(IMAGE_ARCH) go build $(LDFLAGS) -o $(IMAGE_CONTEXT)/linux/$(IMAGE_ARCH)/$(BINARY_NAME) .
	docker build \
		--platform linux/$(IMAGE_ARCH) \
		-f Dockerfile \
		-t cartographer:$(VERSION) \
		-t cartographer:latest $(IMAGE_CONTEXT)

# Build the image and check that it works. Nothing is pushed.
docker-test: docker
	./tests/image/smoke.sh cartographer:$(VERSION) $(VERSION)

# Known vulnerabilities in the Go code that is called
vuln:
	go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...

# Known vulnerabilities in the Alpine packages of an image, which is pulled if it is not there.
# The Go modules are left to `make vuln`: this scanner also reports code that is never called.
scan-image:
	go run github.com/google/osv-scanner/v2/cmd/osv-scanner@v2.8.0 scan image \
		--x-no-default-plugins --x-plugins os/apk $(IMAGE)
