GO          ?= go
VERSION     ?= dev
PKG         := $(shell $(GO) list -m)
LDFLAGS     := -s -w -X $(PKG)/internal/version.Version=$(VERSION)
OFFLINE     ?= unshare -rn sh -c 'ip link set lo up && exec "$$@"' --
SPEC_DIR    ?= $(HOME)/Study/prototypes/vps-dashboard/spec
GOTEST      = $(if $(strip $(OFFLINE)),$(OFFLINE),scripts/test-counting-skips) $(GO) test
MAX_BINARY_BYTES := 41943040
C_AS_GO     := sqlite/lib libc memory
RACE        := -race '-gcflags=modernc.org/...=-d=checkptr=0' $(foreach p,$(C_AS_GO),'-gcflags=modernc.org/$(p)=-d=checkptr=0 -race=false')
DEV_PACKAGES := ./internal/cli ./internal/devtools ./web
PLAY_PORT   ?= 5173
CONTRACTS   := openapi.yaml schema-hostwatch.sql schema-metrics.sql
TEST_SHARD  ?=
HOMES       ?=
HOMES_       = -run '_ARY(110|152)_'
HOMES_unnamed = -run '_RandomHomesWith(outNames|ManyChecks)$$'
HOMES_rest   = $(HOMES_) -skip '_RandomHomesWith(outNames|ManyChecks)$$'
SHARD_api    = ./internal/api
SHARD_hub    = ./internal/hub ./internal/ingest
SHARD_store  = ./internal/store/...
SHARD_agent  = ./deploy ./internal/agent/... ./internal/agentapi ./internal/auth
SHARD_e2e    = ./internal/testkit/e2e
SHARD_notify = ./internal/notify
SHARD_rest   = $(filter-out $(shell $(GO) list $(SHARD_api) $(SHARD_hub) $(SHARD_store) $(SHARD_agent) $(SHARD_e2e) $(SHARD_notify)),$(shell $(GO) list ./...))
TEST_PKGS    = $(if $(TEST_SHARD),$(SHARD_$(TEST_SHARD)),./...)

.PHONY: check fmt tidy vet staticcheck vuln test offline test-race test-extra test-homes ui-diff ui-check ui-lint ui-types ui-test sec ui-e2e play benchcmp spec-sync spec-check build build-dev build-all

check: fmt tidy vet staticcheck vuln test ui-diff spec-check build-all

fmt:
	@out="$$(gofmt -l .)"; \
	if [ -n "$$out" ]; then echo "gofmt needed on:"; echo "$$out"; exit 1; fi

tidy:
	$(GO) mod tidy -diff

vet:
	$(GO) vet ./...
	$(GO) vet -tags dev $(DEV_PACKAGES)

staticcheck:
	$(GO) tool staticcheck ./...
	$(GO) tool staticcheck -tags dev $(DEV_PACKAGES)

vuln:
	$(GO) tool govulncheck ./...

test: test-race test-extra test-homes

offline:
	@$(OFFLINE) true 2>/dev/null || { echo "make: the tests run without network through 'unshare -rn', which fails here (stock Ubuntu blocks it): run 'sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0', or test with network with 'make check OFFLINE='"; exit 1; }

test-race: offline
	$(GO) mod download
	$(GOTEST) $(RACE) -timeout 20m -count=1 $(TEST_PKGS)

test-extra: offline
	$(GO) mod download
	$(GOTEST) $(RACE) -count=1 -tags dev $(DEV_PACKAGES)
	$(GOTEST) -count=1 -run '^TestFR_AUTH_05_S1_08_BurstPeakRSS$$' ./internal/auth
	HW_TIMING=1 $(GOTEST) -count=1 ./internal/alert
	HW_TIMING=1 $(GOTEST) -count=1 -p 1 -run '_Timing_|_H3_02_|_L2_02_' ./internal/api ./internal/check ./internal/hub

test-homes: offline
	$(GO) mod download
	$(GOTEST) -timeout 20m -count=1 $(HOMES_$(HOMES)) ./internal/hub

ui-diff:
	scripts/ui-diff

ui-check: ui-lint ui-types ui-test

ui-lint: web/tools/node_modules/.package-lock.json
	scripts/ui-lint

ui-types: web/tools/node_modules/.package-lock.json
	scripts/gen-api-types
	cd web/tools && npx --no-install tsc -p tsconfig.json
	scripts/ui-names

ui-test: web/tools/node_modules/.package-lock.json
	cd web/tools && node --test --test-concurrency=4 test/*.test.mjs

sec: offline web/tools/node_modules/.package-lock.json
	$(GO) mod download
	$(OFFLINE) scripts/sec-matrix

web/tools/node_modules/.package-lock.json: web/tools/package-lock.json
	cd web/tools && npm ci

play:
	node web/tools/play/serve.mjs --port $(PLAY_PORT)

ui-e2e:
	cd web/tools && npm ci && npx playwright test -c e2e $(PLAYWRIGHT_ARGS)

benchcmp:
	@test -n "$(OLD)" -a -n "$(NEW)" || { echo "usage: make benchcmp OLD=old.txt NEW=new.txt"; exit 1; }
	$(GO) tool benchstat "$(OLD)" "$(NEW)"

spec-sync:
	@for f in $(CONTRACTS); do test -f "$(SPEC_DIR)/$$f" || { echo "spec-sync: $(SPEC_DIR)/$$f not found"; exit 1; }; done
	@for f in $(CONTRACTS); do cp "$(SPEC_DIR)/$$f" "spec/$$f"; done

spec-check:
	@if [ ! -d "$(SPEC_DIR)" ]; then echo "spec-check skipped: $(SPEC_DIR) not found"; exit 0; fi; \
	status=0; \
	for f in $(CONTRACTS); do \
		cmp -s "$(SPEC_DIR)/$$f" "spec/$$f" || { echo "spec/$$f differs from $(SPEC_DIR)/$$f; run make spec-sync"; status=1; }; \
	done; \
	exit $$status

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/hw ./cmd/hw

build-dev:
	CGO_ENABLED=0 $(GO) build -tags dev -trimpath -o bin/hw-dev ./cmd/hw

build-all:
	@for arch in amd64 arm64; do \
		echo "build linux/$$arch"; \
		CGO_ENABLED=0 GOOS=linux GOARCH=$$arch $(GO) build -trimpath -ldflags '$(LDFLAGS)' \
			-o dist/hw-linux-$$arch ./cmd/hw || exit 1; \
		test $$(wc -c < dist/hw-linux-$$arch) -le $(MAX_BINARY_BYTES) || { echo "dist/hw-linux-$$arch is over 40 MiB"; exit 1; }; \
	done
