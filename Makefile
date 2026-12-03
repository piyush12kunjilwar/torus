VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
IMAGE ?= ghcr.io/hyperboliclabs/torus-server
BINARY ?= torus-server

.PHONY: build build-server build-linux test lint image snapshot

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/torus ./cmd/torus

build-server:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/torus-server ./cmd/torus-server

build-linux:
	for arch in amd64 arm64; do \
		GOOS=linux GOARCH=$$arch CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/torus_linux_$$arch ./cmd/torus; \
	done

test:
	go test ./...

lint:
	go vet ./...
	test -z "$$(gofmt -l .)"

# Container image for one command (default: the server) for the local
# platform. CI builds the multi-arch image; see docs/release.md.
image:
	docker build --build-arg BINARY=$(BINARY) --build-arg VERSION=$(VERSION) -t $(IMAGE):dev .

# The release's CLI assets in dist/, unsigned and unpublished.
snapshot:
	go run github.com/goreleaser/goreleaser/v2@v2.20.3 release --snapshot --clean --skip=sign
