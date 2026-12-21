GO      ?= go
VERSION ?= dev
PKG     := github.com/18cygnus/hostwatch
LDFLAGS := -s -w -X $(PKG)/internal/version.Version=$(VERSION)

.PHONY: check build build-all

check:
	@out="$$(gofmt -l .)"; \
	if [ -n "$$out" ]; then echo "gofmt needed on:"; echo "$$out"; exit 1; fi
	$(GO) vet ./...
	$(GO) test ./...

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/hostwatch ./cmd/hostwatch

build-all:
	@for arch in amd64 arm64; do \
		echo "build linux/$$arch"; \
		CGO_ENABLED=0 GOOS=linux GOARCH=$$arch $(GO) build -trimpath -ldflags '$(LDFLAGS)' \
			-o dist/hostwatch-linux-$$arch ./cmd/hostwatch || exit 1; \
	done
