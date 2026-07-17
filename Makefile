.PHONY: build test

VERSION ?= dev
GOOS ?= $(shell go env GOOS)
GOARCH ?= $(shell go env GOARCH)

ifeq ($(GOOS),windows)
OUTPUT_EXT := .exe
endif

OUTPUT ?= mortar-$(GOOS)-$(GOARCH)$(OUTPUT_EXT)

build:
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) go build \
		-trimpath \
		-ldflags "-X main.version=$(VERSION)" \
		-o $(OUTPUT) ./cmd/mortar

test:
	go test ./...
