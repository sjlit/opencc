APP := cc
BIN := bin/$(APP)
CONFIG ?= configs/config.local.yaml

.PHONY: build
build:
	go build -o $(BIN) ./cmd/cc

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

.PHONY: ci
ci: fmt-check vet test race build

