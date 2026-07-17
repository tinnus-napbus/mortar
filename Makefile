.PHONY: build test

build:
	CGO_ENABLED=0 go build -ldflags "-X main.version=v0.1.0" -o mortar ./cmd/mortar

test:
	go test ./...
