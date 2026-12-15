# Build and check the Go binaries: agent-guard-bin (PreToolUse guards) and
# agent-quality-bin (PostToolUse format/lint), registered with Claude Code,
# Factory Droid, and Antigravity, plus agent-subagents-bin, which dot runs to
# generate Droid droids and Antigravity custom agents from the shared agents.
# Stow symlinks the hooks into ~/.agents/hooks/; the sources, build tooling and
# generator are held back via .stow-local-ignore at the package root.
#
# Usage:
#   make            # build the binaries
#   make check      # the pre-commit gate: formatting, linters, tests
#   make fmt        # rewrite files with gofumpt + gci
#   make lint       # golangci-lint run (includes go vet)
#   make lint-fix   # lint, applying the fixes the linters can make themselves
#   make test       # run the test suite
#   make test-race  # run it again under the race detector
#   make cover      # test with coverage, print the per-package summary
#   make golden     # regenerate the decision corpus (review the diff!)
#   make tidy       # go mod tidy
#   make list       # print the registered rules and the settings.json matchers
#   make clean      # remove the built binaries and coverage output

BIN := agent-guard-bin
QUALITY_BIN := agent-quality-bin
SUBAGENTS_BIN := agent-subagents-bin
COVER := coverage.out
GOLANGCI ?= golangci-lint

# The binaries share internal/, so any source change rebuilds all of them.
SRC := go.mod go.sum $(shell find cmd internal -name '*.go' -not -name '*_test.go')

.PHONY: all build check fmt fmt-check lint lint-fix test test-race cover golden \
	tidy list clean require-golangci

all: build

build: $(BIN) $(QUALITY_BIN) $(SUBAGENTS_BIN)

$(BIN): $(SRC)
	@echo "==> building $@"
	go build -o $@ ./cmd/agent-guard

$(QUALITY_BIN): $(SRC)
	@echo "==> building $@"
	go build -o $@ ./cmd/agent-quality

$(SUBAGENTS_BIN): $(SRC)
	@echo "==> building $@"
	go build -o $@ ./cmd/agent-subagents

# The gate to clear before committing. fmt-check rather than fmt, so an
# unformatted tree is reported instead of being silently rewritten underfoot.
check: fmt-check lint test

fmt: require-golangci
	@echo "==> formatting"
	@$(GOLANGCI) fmt

# Exits non-zero and prints the diff when anything is unformatted.
fmt-check: require-golangci
	@echo "==> checking formatting"
	@$(GOLANGCI) fmt --diff

lint: require-golangci
	@echo "==> linting"
	@$(GOLANGCI) run

lint-fix: require-golangci
	@echo "==> linting (applying fixes)"
	@$(GOLANGCI) run --fix

test:
	@echo "==> testing"
	go test ./...

test-race:
	@echo "==> testing (race detector)"
	go test -race ./...

cover:
	@echo "==> testing with coverage"
	@go test -coverprofile=$(COVER) ./...
	@go tool cover -func=$(COVER) | tail -1
	@echo "==> full report: go tool cover -html=$(COVER)"

# Rewrites testdata/decisions.json from what the rules decide *now*. The corpus
# is what pins hook behaviour, so a diff here is a behaviour change: read it
# before staging it.
#
# The second run is not redundant. `-run TestDecisions -update` rewrites the
# file and returns early, so the corpus invariants -- every decision exercised,
# every block carrying a reason, no duplicate names -- never see what was just
# written. Without it a regression that flattened every rule to allow would let
# this target report success.
golden:
	@echo "==> regenerating the decision corpus"
	go test ./internal/rules -run TestDecisions -update -count=1
	@echo "==> checking the regenerated corpus"
	@go test ./internal/rules -count=1
	@git --no-pager diff -- internal/rules/testdata/decisions.json

tidy:
	@echo "==> tidying modules"
	go mod tidy

# The matchers printed here are what the single PreToolUse entry in
# .claude/settings.base.json ("matcher") and .factory/settings.base.json
# ("droid matcher") must be registered with, or a rule silently stops running.
list: $(BIN)
	@./$(BIN) list

# The binaries this removes are the live ones: ~/.agents/hooks/ holds stow
# symlinks to them, so the hooks are unregistered until the next `make build`.
clean:
	@rm -f $(BIN) $(QUALITY_BIN) $(SUBAGENTS_BIN) $(COVER)
	@echo "==> cleaned -- run \`make build\` to restore the guards"

# golangci-lint supplies both the linters and the formatters. Without this
# check, a missing binary would fail with a bare "command not found" -- or,
# worse, `make check` would look like it had verified something.
require-golangci:
	@command -v $(GOLANGCI) >/dev/null 2>&1 || { \
		echo "==> $(GOLANGCI) not found"; \
		echo "    It runs the linters and the formatters configured in .golangci.yml."; \
		echo "    Install it with: brew install golangci-lint"; \
		exit 1; \
	}
