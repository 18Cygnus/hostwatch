GO          ?= go
VERSION     ?= dev
PKG         := $(shell $(GO) list -m)
LDFLAGS     := -s -w -X $(PKG)/internal/version.Version=$(VERSION)
STATICCHECK := honnef.co/go/tools/cmd/staticcheck@v0.8.2
OFFLINE     ?= unshare -rn sh -c 'ip link set lo up && exec "$$@"' --

.PHONY: check fmt vet staticcheck test build build-all

check: fmt vet staticcheck test build-all

fmt:
	@out="$$(gofmt -l .)"; \
	if [ -n "$$out" ]; then echo "gofmt needed on:"; echo "$$out"; exit 1; fi

vet:
	$(GO) vet ./...

staticcheck:
	$(GO) run $(STATICCHECK) ./...

test:
	$(GO) mod download
	$(OFFLINE) $(GO) test -race -count=1 ./...

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/hostwatch ./cmd/hostwatch

build-all:
	@for arch in amd64 arm64; do \
		echo "build linux/$$arch"; \
		CGO_ENABLED=0 GOOS=linux GOARCH=$$arch $(GO) build -trimpath -ldflags '$(LDFLAGS)' \
			-o dist/hostwatch-linux-$$arch ./cmd/hostwatch || exit 1; \
	done
