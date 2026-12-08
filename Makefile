APP := cc
BIN := bin/$(APP)
CONFIG ?= configs/config.local.yaml
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
BUILD_DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w \
	-X github.com/sjlit/opencc/internal/version.Version=$(VERSION) \
	-X github.com/sjlit/opencc/internal/version.BuildDate=$(BUILD_DATE)

.PHONY: build
build:
	go build -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/cc

.PHONY: run
run:
	OPENCC_CONFIG=$(CONFIG) go run ./cmd/cc

.PHONY: test
test:
	go test ./...

.PHONY: race
race:
	go test -race ./...

.PHONY: vet
vet:
	go vet ./...

.PHONY: fmt
fmt:
	gofmt -w $$(find . -name '*.go' -not -path './vendor/*')

.PHONY: fmt-check
fmt-check:
	@test -z "$$(gofmt -l $$(find . -name '*.go' -not -path './vendor/*'))"

.PHONY: tidy
tidy:
	go mod tidy

.PHONY: loadtest
loadtest:
	go test -tags load -count=1 -run P217 -v ./test/load

.PHONY: cdr-loadtest
cdr-loadtest:
	go test -tags load -count=1 -run P316 -v ./test/load

.PHONY: ci
ci: fmt-check vet test race build

