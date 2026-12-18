SHELL := /bin/bash
ROOT := $(CURDIR)
BIN_DIR := $(ROOT)/tools/bin
FRONTENDS_DIR := $(ROOT)/build/stateright-frontends
FRONTENDS_REV := 1e12dfcf3b85
export PATH := $(BIN_DIR):$(PATH)

.PHONY: all engines check-engines generate check-fidelity verify verify-matrix \
	verify-final verify-cas-fix verify-ctlstar verify-history evidence test repro-go123 \
	repro-fixed repro-80760 clean

all: check-engines check-fidelity test verify-final verify-cas-fix verify-ctlstar verify-history repro-fixed

engines: $(BIN_DIR)/stateright-engine $(BIN_DIR)/stateright-history $(BIN_DIR)/stateright-upstream $(BIN_DIR)/stateright-both

$(BIN_DIR)/stateright-engine $(BIN_DIR)/stateright-history $(BIN_DIR)/stateright-upstream $(BIN_DIR)/stateright-both:
	mkdir -p $(BIN_DIR) $(ROOT)/build
	@if [ ! -d "$(FRONTENDS_DIR)/.git" ]; then \
		git clone --filter=blob:none https://github.com/ANRGUSC/stateright-frontends.git $(FRONTENDS_DIR); \
	fi
	git -C $(FRONTENDS_DIR) fetch --depth 1 origin $(FRONTENDS_REV) || true
	git -C $(FRONTENDS_DIR) checkout $(FRONTENDS_REV)
	@RUST_MINOR=$$(rustc --version 2>/dev/null | sed -E 's/rustc [0-9]+\.([0-9]+)\..*/\1/'); \
	if [ -n "$$RUST_MINOR" ] && [ "$$RUST_MINOR" -ge 87 ]; then \
		cargo build --locked --release --manifest-path $(FRONTENDS_DIR)/engine/Cargo.toml && \
		cargo build --locked --release --manifest-path $(FRONTENDS_DIR)/engine-upstream/Cargo.toml; \
	elif command -v nix >/dev/null 2>&1; then \
		nix --extra-experimental-features "nix-command flakes" shell nixpkgs#rustc nixpkgs#cargo -c bash -c \
			'cargo build --locked --release --manifest-path $(FRONTENDS_DIR)/engine/Cargo.toml && cargo build --locked --release --manifest-path $(FRONTENDS_DIR)/engine-upstream/Cargo.toml'; \
	else \
		echo "ERROR: Rust >= 1.87 required to build stateright-frontends@$(FRONTENDS_REV) (found: $$(rustc --version 2>/dev/null || echo none))" >&2; \
		exit 1; \
	fi
	cp $(FRONTENDS_DIR)/engine/target/release/stateright-{engine,history,both} \
	   $(FRONTENDS_DIR)/engine-upstream/target/release/stateright-upstream \
	   $(BIN_DIR)/
	chmod +x $(BIN_DIR)/stateright-{engine,history,upstream,both}

check-engines: engines
	@test -x $(BIN_DIR)/stateright-engine
	@test -x $(BIN_DIR)/stateright-history
	@test -x $(BIN_DIR)/stateright-upstream
	@test -x $(BIN_DIR)/stateright-both
	@echo "Stateright engines (@$(FRONTENDS_REV), stateright-tl v0.4 CTL* + histories) ready in $(BIN_DIR)"

generate:
	python3 tools/gen_revisions.py

check-fidelity:
	python3 tools/check_fidelity.py

# Run full 5-revision x 10-scenario differential matrix (includes differential CTL AG EF).
verify-matrix: check-engines
	go run ./cmd/verify -rev all -scenario all -backend both -summary

# Run verbose verification on go1.23.0 (#69312) and cl621616 (#80760).
verify: check-engines
	go run ./cmd/verify -rev go1230 -scenario stop_race_69312,stop_race_heap_69312,reset_race_69312 -backend both
	go run ./cmd/verify -rev cl621616 -scenario seq_stop_stop_80760,seq_stop_reset_80760 -backend both

# Strict differential gate on CL 621616 for all 8 #69312/#69880/#69969 scenarios
# (excludes seq_stop_*_80760 which intentionally expose open Go 1.24-1.27 bug #80760).
verify-final: check-engines
	go run ./cmd/verify -rev cl621616 -scenario stop_race_69312,stop_race_heap_69312,reset_race_69312,stop_recv_race_3way,reset_recv_race_3way,select_unblock_heap_race,ticker_concurrent_69880,timer_reset_concurrent_69969 -backend both -strict

# Strict differential gate on proposed CL 811520 + CAS fix across ALL 12 scenarios + CTL*!
verify-cas-fix: check-engines
	go run ./cmd/verify -rev cl811520cas -scenario all -backend both -strict
	go run ./cmd/verify -rev cl811520cas -scenario all -ctlstar-only -strict

# Strict native Stateright-TL v0.4 CTL* gate on CL 621616 across all 12 scenarios.
verify-ctlstar: check-engines
	go run ./cmd/verify -rev cl621616 -scenario all -ctlstar-only -strict

# Bounded linearizability history check via tools/histories.py + stateright-history:
#   - cl621616: expects exit code 1 (detects open #80760 linearizability violation)
#   - cl811520cas: expects exit code 0 (233/233 linearizable paths, 0 violations)
verify-history: check-engines
	mkdir -p $(ROOT)/build/hist
	rm -f $(ROOT)/build/hist/cl621616__seq_stop_stop_80760.json $(ROOT)/build/hist/cl811520cas__seq_stop_stop_80760.json
	go run ./cmd/verify -rev cl621616 -scenario seq_stop_stop_80760 -backend both -record-dir $(ROOT)/build/hist
	@python3 tools/histories.py $(ROOT)/build/hist/cl621616__seq_stop_stop_80760.json tools/seq_stop_stop_events.json --max-paths 2000 --check $(BIN_DIR)/stateright-history >/dev/null; \
	rc=$$?; \
	if [ $$rc -eq 1 ]; then \
		echo "OK: stateright-history independently detected linearizability violation (open golang/go#80760 on cl621616)"; \
	else \
		echo "FAIL: expected stateright-history exit 1 on cl621616, got $$rc" >&2; exit 1; \
	fi
	go run ./cmd/verify -rev cl811520cas -scenario seq_stop_stop_80760 -backend both -record-dir $(ROOT)/build/hist -strict
	python3 tools/histories.py $(ROOT)/build/hist/cl811520cas__seq_stop_stop_80760.json tools/seq_stop_stop_events.json --max-paths 2000 --check $(BIN_DIR)/stateright-history >/dev/null
	@echo "OK: stateright-history verified 100% linearizability (0 violations) on cl811520cas"

# Regenerate all SR_RECORD JSON traces and interactive HTML explorers (verified by tools/evidence.py).
evidence: check-engines
	rm -f evidence/*.json evidence/*.html
	go run ./cmd/verify -rev go1230   -scenario stop_race_69312                     -backend both -record-dir evidence
	go run ./cmd/verify -rev go1230   -scenario stop_race_heap_69312                -backend both -record-dir evidence
	go run ./cmd/verify -rev go1230   -scenario reset_race_69312                    -backend both -record-dir evidence
	go run ./cmd/verify -rev cl611496 -scenario ticker_concurrent_69880             -backend both -record-dir evidence
	go run ./cmd/verify -rev cl620136 -scenario timer_reset_concurrent_69969        -backend both -record-dir evidence
	go run ./cmd/verify -rev cl621616 -scenario seq_stop_stop_80760                 -backend both -record-dir evidence
	go run ./cmd/verify -rev cl621616 -scenario seq_stop_reset_80760                -backend both -record-dir evidence
	go run ./cmd/verify -rev cl811520 -scenario cl811520_multifire_stop_after_recv  -backend both -record-dir evidence
	go run ./cmd/verify -rev cl811520 -scenario cl811520_multifire_reset_after_recv -backend both -record-dir evidence
	python3 tools/inspect_trace.py evidence/go1230__stop_race_69312.json                       --html evidence/go1230_stop_race_69312.html
	python3 tools/inspect_trace.py evidence/go1230__stop_race_heap_69312.json                  --html evidence/go1230_stop_race_heap_69312.html
	python3 tools/inspect_trace.py evidence/go1230__reset_race_69312.json                      --html evidence/go1230_reset_race_69312.html
	python3 tools/inspect_trace.py evidence/cl611496__ticker_concurrent_69880.json             --html evidence/cl611496_ticker_69880.html
	python3 tools/inspect_trace.py evidence/cl620136__timer_reset_concurrent_69969.json        --html evidence/cl620136_timer_reset_69969.html
	python3 tools/inspect_trace.py evidence/cl621616__seq_stop_stop_80760.json                 --html evidence/cl621616_seq_stop_stop_80760.html
	python3 tools/inspect_trace.py evidence/cl621616__seq_stop_reset_80760.json                --html evidence/cl621616_seq_stop_reset_80760.html
	python3 tools/inspect_trace.py evidence/cl811520__cl811520_multifire_stop_after_recv.json  --html evidence/cl811520_multifire_stop_after_recv.html
	python3 tools/inspect_trace.py evidence/cl811520__cl811520_multifire_reset_after_recv.json --html evidence/cl811520_multifire_reset_after_recv.html

# Race-checked Go test suite: leaks, 5-revision x 10-scenario matrix (both + CTL*),
# symmetry bisimulation audit, stateright-history oracle, and negative-control mutations.
test: check-engines
	go test -race -v ./internal/...

# Standalone zero-Stateright real-runtime reproducer on unmodified Go 1.23.0 (expected to FAIL reproducing #69312).
repro-go123:
	GOTOOLCHAIN=go1.23.0 go test -v -count=1 -run 'TestRealRuntime(Stop|Reset)69312' ./tests/...

# Standalone zero-Stateright real-runtime test on fixed Go toolchain (Go 1.23.3+ / Go 1.24+; expected to PASS for #69312).
repro-fixed:
	go test -v -count=1 -run 'TestRealRuntime(Stop|Reset)69312' ./tests/...

# Standalone zero-Stateright real-runtime reproducer for OPEN golang/go#80760 on unmodified Go 1.24+ (expected to FAIL).
repro-80760:
	RUN_REPRO_80760=1 go test -v -count=1 -run TestRealRuntimeSeqStopReset80760 ./tests/...

clean:
	rm -rf $(ROOT)/build
