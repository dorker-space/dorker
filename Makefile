.PHONY: lint fmt mocks test test-integration

GO_BIN := $(shell go env GOROOT)/bin

lint:
	PATH="$(GO_BIN):$$PATH" GOTOOLCHAIN=local golangci-lint run --config .golangci.yml ./...

fmt:
	gofmt -s -w .
	PATH="$(GO_BIN):$$PATH" GOTOOLCHAIN=local golangci-lint run --fix --config .golangci.yml ./...

mocks:
	go run github.com/vektra/mockery/v3@v3.9.1

test:
	go test -v ./...

test-integration:
	go test -tags=integration -v ./...
