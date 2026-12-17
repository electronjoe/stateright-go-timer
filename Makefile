SHELL := /bin/bash
ROOT := $(CURDIR)
BIN_DIR := $(ROOT)/tools/bin
export PATH := $(BIN_DIR):$(PATH)

UNAME_S := $(shell uname -s)
ifeq ($(UNAME_S),Darwin)
  ENGINE_ASSET := stateright-macos-arm64.zip
else
  ENGINE_ASSET := stateright-linux-x86_64.zip
endif
ENGINE_RELEASE_URL := https://github.com/ANRGUSC/stateright-frontends/releases/download/v0.3.0/$(ENGINE_ASSET)

.PHONY: all engines check-engines generate check-fidelity verify verify-matrix \
	verify-final verify-ctl evidence test repro-go123 repro-fixed clean

all: check-engines check-fidelity test verify-final verify-ctl repro-fixed

engines: $(BIN_DIR)/stateright-engine $(BIN_DIR)/stateright-upstream $(BIN_DIR)/stateright-both

$(BIN_DIR)/stateright-engine $(BIN_DIR)/stateright-upstream $(BIN_DIR)/stateright-both:
	mkdir -p $(BIN_DIR)
	@if [ -x "$(ROOT)/../stateright-etcd-io-raft/tools/bin/stateright-engine" ]; then \
		cp $(ROOT)/../stateright-etcd-io-raft/tools/bin/stateright-{engine,upstream,both} $(BIN_DIR)/; \
	else \
		curl -fsSL -o $(BIN_DIR)/$(ENGINE_ASSET) $(ENGINE_RELEASE_URL) && \
		unzip -o $(BIN_DIR)/$(ENGINE_ASSET) -d $(BIN_DIR) && \
		rm -f $(BIN_DIR)/$(ENGINE_ASSET); \
	fi
	chmod +x $(BIN_DIR)/stateright-{engine,upstream,both}

check-engines: engines
	@test -x $(BIN_DIR)/stateright-engine
	@test -x $(BIN_DIR)/stateright-upstream
	@test -x $(BIN_DIR)/stateright-both
	@echo "Stateright v0.3.0 engines ready in $(BIN_DIR)"

generate:
	python3 tools/gen_revisions.py

check-fidelity:
	python3 tools/check_fidelity.py

# Run full 5-revision x 6-scenario differential matrix (prints compact summary table).
verify-matrix: check-engines
	go run ./cmd/verify -rev all -scenario all -backend both -summary

# Run verbose verification on go1.23.0 (reproduces #69312 counterexamples).
verify: check-engines
	go run ./cmd/verify -rev go1230 -scenario stop_race_69312,stop_race_heap_69312,reset_race_69312 -backend both

# Strict gate on final upstream fix CL 621616 across all 6 scenarios on `both`.
verify-final: check-engines
	go run ./cmd/verify -rev cl621616 -scenario all -backend both -strict

# Strict CTL AG EF recoverability gate on final upstream fix CL 621616.
verify-ctl: check-engines
	go run ./cmd/verify -rev cl621616 -scenario all -backend upstream -ctl-only -strict

# Regenerate all SR_RECORD JSON traces and self-contained interactive HTML explorers.
evidence: check-engines
	go run ./cmd/verify -rev go1230   -scenario stop_race_69312              -backend both -record-dir evidence
	go run ./cmd/verify -rev go1230   -scenario stop_race_heap_69312         -backend both -record-dir evidence
	go run ./cmd/verify -rev go1230   -scenario reset_race_69312             -backend both -record-dir evidence
	go run ./cmd/verify -rev cl611496 -scenario ticker_concurrent_69880      -backend both -record-dir evidence
	go run ./cmd/verify -rev cl620136 -scenario timer_reset_concurrent_69969 -backend both -record-dir evidence
	python3 tools/inspect_trace.py evidence/go1230__stop_race_69312.json              --html evidence/go1230_stop_race_69312.html
	python3 tools/inspect_trace.py evidence/go1230__stop_race_heap_69312.json         --html evidence/go1230_stop_race_heap_69312.html
	python3 tools/inspect_trace.py evidence/go1230__reset_race_69312.json             --html evidence/go1230_reset_race_69312.html
	python3 tools/inspect_trace.py evidence/cl611496__ticker_concurrent_69880.json    --html evidence/cl611496_ticker_69880.html
	python3 tools/inspect_trace.py evidence/cl620136__timer_reset_concurrent_69969.json --html evidence/cl620136_timer_reset_69969.html

# Race-checked Go test suite: goroutine leak test, 5-revision matrix, CTL AG EF, and negative-control mutations.
test: check-engines
	go test -race -v ./internal/...

# Standalone zero-Stateright real-runtime reproducer on unmodified Go 1.23.0 (expected to FAIL reproducing #69312).
repro-go123:
	GOTOOLCHAIN=go1.23.0 go test -v -count=1 ./tests/...

# Standalone zero-Stateright real-runtime test on fixed Go toolchain (Go 1.23.3+ / Go 1.24+; expected to PASS).
repro-fixed:
	go test -v -count=1 ./tests/...

clean:
	rm -rf $(ROOT)/build
