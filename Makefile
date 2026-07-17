.PHONY: build test

build:
	CGO_ENABLED=0 go build -o mortar ./cmd/mortar

test:
	go test ./...
