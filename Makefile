APP := cc
BIN := bin/$(APP)
CONFIG ?= configs/config.local.yaml
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
BUILD_DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w \
	-X github.com/sjlit/opencc/internal/version.Version=$(VERSION) \
	-X github.com/sjlit/opencc/internal/version.BuildDate=$(BUILD_DATE)
# node_modules can contain unrelated Go packages shipped by npm dependencies;
# keep them out of Go test/vet runs.
GO_PACKAGES := $(shell go list ./... 2>/dev/null | grep -v '/node_modules/')

.PHONY: build
build:
	go build -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/cc

.PHONY: run
run:
	OPENCC_CONFIG=$(CONFIG) go run ./cmd/cc

.PHONY: test
test:
	go test $(GO_PACKAGES)

.PHONY: race
race:
	go test -race $(GO_PACKAGES)

.PHONY: vet
vet:
	go vet $(GO_PACKAGES)

.PHONY: fmt
fmt:
	gofmt -w $$(find . -name '*.go' \
		-not -path './vendor/*' \
		-not -path './web/node_modules/*' \
		-not -path './web/dist/*')

.PHONY: fmt-check
fmt-check:
	@test -z "$$(gofmt -l $$(find . -name '*.go' \
		-not -path './vendor/*' \
		-not -path './web/node_modules/*' \
		-not -path './web/dist/*'))"

.PHONY: tidy
tidy:
	go mod tidy

.PHONY: loadtest
loadtest:
	go test -tags load -count=1 -run P217 -v ./test/load

.PHONY: cdr-loadtest
cdr-loadtest:
	go test -tags load -count=1 -run P316 -v ./test/load

.PHONY: sipp
sipp:
	./scripts/run-sipp.sh

.PHONY: sipp-gateway
sipp-gateway:
	./scripts/run-sipp-gateway.sh

.PHONY: sipp-gateway-reject
sipp-gateway-reject:
	./scripts/run-sipp-gateway-reject.sh

.PHONY: sipp-fleet
sipp-fleet:
	./scripts/run-sipp-device-fleet.sh

.PHONY: sipp-agent-register
sipp-agent-register:
	./scripts/run-sipp-agent-register-fleet.sh

.PHONY: sipp-agent-uas
sipp-agent-uas:
	./scripts/run-sipp-agent-uas-fleet.sh

.PHONY: sipp-caller
sipp-caller:
	./scripts/run-sipp-caller-queue.sh

.PHONY: web-dev
web-dev:
	cd web && npm run dev

.PHONY: web-build
web-build:
	cd web && npm ci && npm run build && npm run check:bundle

.PHONY: generate
generate:
	go generate ./internal/authz

.PHONY: generate-check
generate-check:
	./scripts/check-authz-generated.sh

.PHONY: web-check
web-check: generate-check
	cd web && npm run lint && npm run type-check && npm run test:unit

.PHONY: web-e2e
web-e2e:
	cd web && npm run test:e2e

.PHONY: web-e2e-install
web-e2e-install:
	cd web && npm run test:e2e:install

.PHONY: smoke-console
smoke-console:
	./scripts/run-console-smoke.sh

.PHONY: release
release: web-build
	go build -tags console -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/cc

.PHONY: ci-go
ci-go: fmt-check vet test race build

.PHONY: ci
ci: ci-go web-check

