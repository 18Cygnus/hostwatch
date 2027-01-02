CARGO ?= cargo

.PHONY: check fmt state deny clippy test build rows

check: fmt state deny clippy test build

fmt:
	$(CARGO) fmt --all --check

state:
	$(CARGO) check --locked -p hw-state --target wasm32v1-none

deny:
	$(CARGO) deny --locked check

clippy:
	$(CARGO) clippy --locked --workspace --all-targets -- -D warnings

test:
	$(CARGO) test --locked --workspace

build:
	$(CARGO) build --locked --workspace

rows:
	$(CARGO) test --locked -p hw-state --test states -- --include-ignored
