CARGO ?= cargo

.PHONY: check fmt state deny clippy test build rows inventory states refs node_modules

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

inventory: node_modules
	@mkdir -p target
	node compare/collect.mjs target/collected.json
	node compare/inventory.mjs
	bash compare/mutate.sh

states: node_modules
	node compare/record.mjs '$(STATES)'

refs: node_modules
	flock /tmp/hw-browser.lock node compare/refs.mjs '$(STATES)'

node_modules:
	test -d ../web/tools/node_modules || npm ci --prefix ../web/tools

rows:
	$(CARGO) test --locked -p hw-state --test states -- --include-ignored
