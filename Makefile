# Makefile for Cartographer

BINARY_NAME=cartographer
VERSION=$(shell git describe --tags --always 2>/dev/null || echo "dev")
COMMIT=$(shell git rev-parse --short HEAD 2>/dev/null || echo "unknown")
DATE=$(shell date -u +%Y-%m-%dT%H:%M:%SZ)
BUILD_DIR=build
IMAGE_CONTEXT=$(BUILD_DIR)/docker
IMAGE_ARCH=$(shell go env GOHOSTARCH)
# What `make scan-image` scans: by default the image that `make docker` builds
IMAGE=cartographer:latest
VERSION_PKG=github.com/HMetcalfeW/cartographer/cmd/version
LDFLAGS=-ldflags="-s -w -X $(VERSION_PKG).Version=$(VERSION) -X $(VERSION_PKG).Commit=$(COMMIT) -X $(VERSION_PKG).Date=$(DATE)"

# Minimum total statement coverage, in percent, for `make test`
COVERAGE_MIN=85

# Oldest shellcheck that `make lint-ci` accepts. ci.yml installs the version that CI uses.
SHELLCHECK_MIN=0.12.0

# Integration test settings
INTEGRATION_CLUSTER=cartographer-integration
# Every kubectl call and the test script name this context, because the current
# context can be another cluster.
INTEGRATION_CONTEXT=kind-$(INTEGRATION_CLUSTER)
INTEGRATION_NS=cartographer-test
INTEGRATION_BINARY=$(BUILD_DIR)/integration-test/$(BINARY_NAME)

# Targets
.PHONY: all deps clean lint lint-ci test coverhtml build docker docker-test vuln scan-image \
	integration-cluster-up integration-cluster-down integration-test

all: deps lint test build

deps:
	@echo "Installing dependencies..."
	@go mod tidy
	@echo "Dependencies installed."

clean:
	@rm -rf $(BUILD_DIR)
	@echo "Cleaned build artifacts."

lint:
	@golangci-lint run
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
#   make integration-cluster-up    — build binary, create cluster, deploy fixtures
#   make integration-cluster-down  — delete cluster, clean build artifacts
#   make integration-test          — all-in-one: up → test → down
integration-cluster-up:
	@echo "Setting up integration environment..."
	@mkdir -p $(dir $(INTEGRATION_BINARY))
	@go build -o $(INTEGRATION_BINARY) .
	@echo "  Binary: $(INTEGRATION_BINARY)"
	@if kind get clusters 2>/dev/null | grep -q '^$(INTEGRATION_CLUSTER)$$'; then \
		echo "  Cluster '$(INTEGRATION_CLUSTER)' already exists, reusing."; \
	else \
		echo "  Creating kind cluster '$(INTEGRATION_CLUSTER)'..."; \
		kind create cluster --name $(INTEGRATION_CLUSTER) --wait 60s; \
	fi
	@kubectl --context $(INTEGRATION_CONTEXT) create namespace $(INTEGRATION_NS) --dry-run=client -o yaml | \
		kubectl --context $(INTEGRATION_CONTEXT) apply -f -
	@kubectl --context $(INTEGRATION_CONTEXT) apply -f tests/integration/crd.yaml
	@kubectl --context $(INTEGRATION_CONTEXT) wait --for=condition=Established --timeout=60s -f tests/integration/crd.yaml
	@kubectl --context $(INTEGRATION_CONTEXT) apply -f tests/integration/fixtures.yaml
	@kubectl --context $(INTEGRATION_CONTEXT) -n $(INTEGRATION_NS) rollout status deployment/web --timeout=60s
	@echo "Integration environment ready."

integration-cluster-down:
	@echo "Tearing down integration environment..."
	@kind delete cluster --name $(INTEGRATION_CLUSTER) 2>/dev/null || true
	@rm -rf $(BUILD_DIR)/integration-test
	@echo "Integration environment destroyed."

integration-test: integration-cluster-up
	@INTEGRATION_CONTEXT=$(INTEGRATION_CONTEXT) ./tests/integration/cluster_test.sh; rc=$$?; $(MAKE) integration-cluster-down; exit $$rc

# Build Docker image for the host platform
docker:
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
