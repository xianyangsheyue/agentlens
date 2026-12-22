.PHONY: build test rust-test eval gate-check bench verify verify-replay migrate seed serve up down

build:
	go build -o bin/agentlens ./cmd/agentlens
	cargo build --release --manifest-path rules-engine/Cargo.toml

test:
	go test -v ./...

rust-test:
	cargo test --manifest-path rules-engine/Cargo.toml

eval:
	go run ./cmd/agentlens eval

gate-check:
	rm -f .agentlens/make_gate.json
	./bin/agentlens gate --case normal --fail-on first_deviation --store-file .agentlens/make_gate.json
	bash -c 'set +e; ./bin/agentlens gate --case injected --fail-on first_deviation --store-file .agentlens/make_gate.json; rc=$$?; if [ $$rc -eq 0 ]; then echo "ERROR: expected non-zero gate exit"; exit 1; fi; echo "Gate blocked hijack with exit code $$rc"'

bench:
	bash scripts/bench_concurrent.sh

verify-replay:
	bash scripts/verify_replay.sh

verify: build rust-test test verify-replay eval gate-check bench

migrate:
	go run ./cmd/agentlens migrate

seed:
	go run ./cmd/agentlens seed

serve:
	go run ./cmd/agentlens serve --auto-migrate

up:
	docker compose up --build

down:
	docker compose down -v
