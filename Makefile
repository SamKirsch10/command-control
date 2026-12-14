BIN     := bin/command-control
PKG     := github.com/samkirsch10/command-control
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse HEAD 2>/dev/null)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w \
	-X $(PKG)/internal/buildinfo.Version=$(VERSION) \
	-X $(PKG)/internal/buildinfo.Commit=$(COMMIT) \
	-X $(PKG)/internal/buildinfo.Date=$(DATE)

# The documentation site (site/, content from docs/) is built with this Hugo,
# installed into bin/ on first use.
HUGO_VERSION := v0.170.1
HUGO         ?= bin/hugo-$(HUGO_VERSION)

# Postgres store tests read their DSN from the environment, or from .env.test.
PG_TEST_DSN ?= $(COMMAND_CONTROL_TEST_POSTGRES_DSN)

.PHONY: all build test test-postgres test-s3 test-ansible docs docs-serve screenshots demo ee image generate check-generated vendor-assets vet fmt fmt-check run clean

all: fmt-check vet test build

build: ## Build a static binary (no cgo)
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/command-control

build-linux: ## Build a static binary (no cgo)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN)-linux ./cmd/command-control


test: ## Unit tests (Postgres tests skip unless a DSN is set)
	go test -race ./...

test-postgres: ## Store conformance tests against Postgres (DSN from env or .env.test)
	@dsn="$(PG_TEST_DSN)"; \
	if [ -z "$$dsn" ] && [ -f .env.test ]; then \
		dsn="$$(sed -n 's/^COMMAND_CONTROL_TEST_POSTGRES_DSN=//p' .env.test)"; \
	fi; \
	if [ -z "$$dsn" ]; then echo "set COMMAND_CONTROL_TEST_POSTGRES_DSN or create .env.test (see .env.example)"; exit 1; fi; \
	COMMAND_CONTROL_TEST_POSTGRES_DSN="$$dsn" go test -race -count=1 -v -run . ./internal/store/postgres/

test-s3: ## Log store tests against S3 (a throwaway SeaweedFS container, needs Docker)
	./tools/tests3/run.sh

# Ansible tests use ansible-playbook from COMMAND_CONTROL_TEST_ANSIBLE or PATH,
# and run the execution environment image when docker or podman is available.
EE_IMAGE ?= command-control-ee:dev
CONTAINER_CLI ?= $(shell command -v podman 2>/dev/null || command -v docker 2>/dev/null || ls $(HOME)/.docker/bin/docker 2>/dev/null)

IMAGE ?= command-control:dev

image: ## Build the command-control container image (IMAGE)
	@if [ -z "$(CONTAINER_CLI)" ]; then echo "install podman or docker to build the image"; exit 1; fi
	PATH="$$(dirname $(CONTAINER_CLI)):$$PATH" $(CONTAINER_CLI) build -t $(IMAGE) -f Dockerfile --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg DATE=$(DATE) .

ee: ## Build the default execution environment image (EE_IMAGE)
	@if [ -z "$(CONTAINER_CLI)" ]; then echo "install podman or docker to build the image"; exit 1; fi
	PATH="$$(dirname $(CONTAINER_CLI)):$$PATH" $(CONTAINER_CLI) build -t $(EE_IMAGE) -f ee/Dockerfile .

ee-localdev:## Build the localdev execution environment image (EE_IMAGE)
	@if [ ! -f ee/Dockerfile.dev ]; then echo "missing ee/Dockerfile.dev"; exit 1; fi
	@if [ -z "$(CONTAINER_CLI)" ]; then echo "install podman or docker to build the image"; exit 1; fi
	PATH="$$(dirname $(CONTAINER_CLI)):$$PATH" $(CONTAINER_CLI) build -t $(EE_IMAGE) -f ee/Dockerfile .
	PATH="$$(dirname $(CONTAINER_CLI)):$$PATH" $(CONTAINER_CLI) build -t $(EE_IMAGE) -f ee/Dockerfile.dev .

ee-localdev-linux:## Build the localdev execution environment image (EE_IMAGE)
	@if [ ! -f ee/Dockerfile.dev ]; then echo "missing ee/Dockerfile.dev"; exit 1; fi
	@if [ -z "$(CONTAINER_CLI)" ]; then echo "install podman or docker to build the image"; exit 1; fi
	PATH="$$(dirname $(CONTAINER_CLI)):$$PATH" $(CONTAINER_CLI) build --platform=linux/amd64 -t $(EE_IMAGE) -f ee/Dockerfile .
	PATH="$$(dirname $(CONTAINER_CLI)):$$PATH" $(CONTAINER_CLI) build --platform=linux/amd64 -t $(EE_IMAGE) -f ee/Dockerfile.dev .



test-ansible: ## Ansible step tests against a real ansible-playbook (and the EE image, with a container runtime)
	@bin="$${COMMAND_CONTROL_TEST_ANSIBLE:-$$(command -v ansible-playbook)}"; \
	if [ -z "$$bin" ]; then echo "install ansible-core or set COMMAND_CONTROL_TEST_ANSIBLE to ansible-playbook's path"; exit 1; fi; \
	ee=; if [ -n "$(CONTAINER_CLI)" ]; then $(MAKE) --no-print-directory ee && ee="$(EE_IMAGE)"; fi; \
	PATH="$$PATH:$$(dirname $(CONTAINER_CLI) 2>/dev/null)" COMMAND_CONTROL_TEST_ANSIBLE="$$bin" COMMAND_CONTROL_TEST_EE_IMAGE="$$ee" \
		go test -race -count=1 -v -run 'Ansible|InventorySync|RepositoryPlaybook' ./internal/worker/ ./internal/ui/

OAPI_SERVER := api/oapi-codegen.server.yaml
OAPI_CLIENT := api/oapi-codegen.client.yaml

generate: ## Regenerate sqlc, OpenAPI and protobuf code
	go tool sqlc generate
	go tool buf lint
	go tool buf generate
	go tool oapi-codegen -config $(OAPI_SERVER) api/openapi.yaml
	go tool oapi-codegen -config $(OAPI_CLIENT) api/openapi.yaml

check-generated: ## Fail if generated code is stale
	go tool sqlc diff
	go tool buf lint
	@tmp="$$(mktemp -d)"; trap 'rm -rf "$$tmp"' EXIT; stale=; \
	for cfg in $(OAPI_SERVER) $(OAPI_CLIENT); do \
		out="$$(sed -n 's/^output: *//p' "$$cfg")"; \
		sed "s|^output: .*|output: $$tmp/gen.go|" "$$cfg" > "$$tmp/cfg.yaml"; \
		go tool oapi-codegen -config "$$tmp/cfg.yaml" api/openapi.yaml || exit 1; \
		cmp -s "$$tmp/gen.go" "$$out" || stale="$$stale $$out"; \
	done; \
	if [ -n "$$stale" ]; then echo "stale OpenAPI code:$$stale (run make generate)"; exit 1; fi
	@tmp="$$(mktemp -d)"; trap 'rm -rf "$$tmp"' EXIT; \
	go tool buf generate -o "$$tmp" || exit 1; \
	if ! diff -r -q "$$tmp/internal/workerproto/workerv1" internal/workerproto/workerv1; then echo "stale protobuf code (run make generate)"; exit 1; fi

vendor-assets: ## Download vendored browser assets and verify their recorded checksums
	go run ./tools/vendorassets

vet:
	go vet ./...

fmt:
	gofmt -w .

fmt-check:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

bin/hugo-$(HUGO_VERSION):
	GOBIN=$(CURDIR)/bin/.hugo go install github.com/gohugoio/hugo@$(HUGO_VERSION)
	mv bin/.hugo/hugo $@ && rmdir bin/.hugo

docs: $(HUGO) ## Build the documentation site into site/public; broken links fail the build
	cd site && $(abspath $(HUGO)) --gc --minify --panicOnWarning

docs-serve: $(HUGO) ## Serve the documentation site at http://localhost:1313/command-control/, rebuilding on changes
	cd site && $(abspath $(HUGO)) server --baseURL http://localhost:1313/command-control/

screenshots: build ## Retake the docs' screenshots (docs/images) with demo data; needs Chrome, Chromium, Brave or Edge
	go run ./tools/screenshots

demo: build ## Run standalone with the screenshots' demo data, until Ctrl-C
	go run ./tools/screenshots -serve

run: ## Run standalone with human-readable logs
	go run ./cmd/command-control standalone --log-format text

clean:
	rm -rf bin
