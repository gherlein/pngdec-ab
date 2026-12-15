---
name: go-develop-and-test
description: "Use for day-to-day Go work: running go build/test/vet/run/install through Makefile targets (the go-tools.mk fragment: test-one, test-race, cover, bench, profile, trace, fuzz, stress), docs, gofmt and goimports, go mod tidy, delve, go fix modernize, gopls rename and MCP, air live reload; and testing - one test or subtest, the test cache, race detector, coverage, fuzzing, flaky-test repeats, HTTP load testing. Triggers on - hook blocks go test, make test-one, go test -run, -count=1, -coverprofile, -fuzz, flaky test, gopls, dlv, $$ escaping in make."
---

# Go: Develop and Test

This skill has 3 parts:

- Running Go Commands Through Make
- Go Development Tooling
- Go Testing Tools

## Running Go Commands Through Make

The user's rule (CLAUDE.md, enforced by a hook): every project has a Makefile and `go build`, `go test`, `go vet`, `go run`, `go install` are never run directly in the shell. They run inside Makefile targets. Every other Go skill in this set refers here instead of repeating the rule.

| Run directly in the shell | Run only through a make target |
|---|---|
| `go mod`, `go work`, `go get`, `go list`, `go clean`, `go doc`, `go fix`, `go tool`, `go version`, `go bug`, `gofmt`, installed binaries (`dlv`, `hey`, `benchstat`, `gopls`) | `go build`, `go test`, `go vet`, `go run`, `go install` |

- Versioned toolchains (`go1.26.0 ...`) follow the same split: pass `GO=go1.26.0` to make instead of calling `go1.26.0 test`.
- `go env NAME` is a read-only query, but some environments install a hook that refuses shell commands mentioning `env`, including `go env GOPATH`. If `go env` is refused, ask the user to run it as `! go env GOPATH` and read the output.

### The fragment

Save as `go-tools.mk` in the project root. Put `GO ?= go` at the top of the project Makefile and `include go-tools.mk` at its END, so the first target (the default goal) stays the project's own. Always run these targets from the project root or with `make -C <project root>`: the include path and every `./...` are relative to it.

**Check for name clashes before including it.** The fragment uses plain target and variable names, so a project that already defines one of them is silently changed: make keeps the fragment's recipe for a duplicate target (printing only `warning: overriding recipe for target`), and a project variable such as `PACKAGES := ./sub` narrows every fragment target. Run this in the project root:

```sh
grep -n -E '^[[:space:]]*(test-one|test-race|cover-percent|cover|bench|profile|trace|fuzz|stress|build-race|require|require_listed)[[:space:]]*:|^[[:space:]]*(PACKAGES|PACKAGE|TEST_NAME|SUBTEST_NAME|TEST_COUNT|BENCH_NAME|BENCH_COUNT|FUZZ_NAME|FUZZ_TIME|STRESS_PROCESSES|STRESS_COUNT|SCRATCH_DIR|PROFILE_KIND|PROFILE_KINDS|OUTPUT|require|require_listed)[[:space:]]*[:?+!]?=' Makefile *.mk
```

No output means no clash. Any output: stop and ask the user which side to rename; do not include the fragment until they decide.

```make
# Go commands run through make because running go build/test/vet/run/install
# directly in the shell is blocked in this environment.
# Include this file at the END of the project Makefile so that it does not
# become the default goal:   include go-tools.mk
# Always invoke from the project root or with make -C <project root>.
GO ?= go

# Stop before running anything when a required variable is unset, instead of
# silently running a different command
require = $(if $($(1)),,$(error $(1) is required, for example: make $@ $(1)=...))

# go test exits 0 when a pattern matches nothing, so confirm the top-level
# test, benchmark or fuzz target exists before running it
require_listed = $(GO) test -list='^$(1)$$' $(2) | grep -qxF '$(1)' || { echo "$(1) not found in $(2)" >&2; exit 1; }

PACKAGES         ?= ./...
TEST_COUNT       ?= 1
BENCH_COUNT      ?= 10
FUZZ_TIME        ?= 30s
STRESS_PROCESSES ?= 4
STRESS_COUNT     ?= 200
SCRATCH_DIR      ?= /tmp/go-tools/$(notdir $(CURDIR))
PROFILE_KINDS    := cpu mem block mutex

.PHONY: test-one test-race cover-percent cover bench profile trace fuzz stress build-race

## test-one: run one test, and optionally one subtest (TEST_COUNT repeats it serially)
test-one:
	$(call require,TEST_NAME)
	$(call require_listed,$(TEST_NAME),$(PACKAGES))
	$(GO) test -v -count=$(TEST_COUNT) -run='^$(TEST_NAME)$$$(if $(SUBTEST_NAME),/^$(SUBTEST_NAME)$$)' $(PACKAGES)

## test-race: run all tests with the race detector, bypassing the result cache
test-race:
	$(GO) test -race -count=1 $(PACKAGES)

## cover-percent: print the coverage percentage of each package
cover-percent:
	$(GO) test -cover $(PACKAGES)

## cover: print per-function coverage (profile is written to SCRATCH_DIR/cover.out)
cover:
	mkdir -p $(SCRATCH_DIR)
	$(GO) test -covermode=atomic -coverprofile=$(SCRATCH_DIR)/cover.out $(PACKAGES)
	$(GO) tool cover -func=$(SCRATCH_DIR)/cover.out

## bench: run benchmarks (BENCH_NAME optional, default all); use make -s and redirect stdout to compare runs
bench:
	$(if $(BENCH_NAME),$(call require_listed,$(BENCH_NAME),$(PACKAGES)))
	$(GO) test -run='^$$' -bench='$(if $(BENCH_NAME),^$(BENCH_NAME)$$,.)' -benchmem -count=$(BENCH_COUNT) $(PACKAGES)

## profile: profile one benchmark in one package (PROFILE_KIND is cpu, mem, block or mutex)
profile:
	$(call require,PROFILE_KIND)
	$(call require,BENCH_NAME)
	$(call require,PACKAGE)
	$(if $(filter $(PROFILE_KIND),$(PROFILE_KINDS)),,$(error PROFILE_KIND must be one of: $(PROFILE_KINDS)))
	$(call require_listed,$(BENCH_NAME),$(PACKAGE))
	mkdir -p $(SCRATCH_DIR)
	rm -f $(SCRATCH_DIR)/$(PROFILE_KIND).out
	$(GO) test -run='^$$' -bench='^$(BENCH_NAME)$$' -o=$(SCRATCH_DIR)/bench.test -$(PROFILE_KIND)profile=$(SCRATCH_DIR)/$(PROFILE_KIND).out $(PACKAGE)
	@echo "view with: $(GO) tool pprof -http=:5000 $(SCRATCH_DIR)/$(PROFILE_KIND).out"

## trace: record an execution trace of one benchmark in one package
trace:
	$(call require,BENCH_NAME)
	$(call require,PACKAGE)
	$(call require_listed,$(BENCH_NAME),$(PACKAGE))
	mkdir -p $(SCRATCH_DIR)
	rm -f $(SCRATCH_DIR)/trace.out
	$(GO) test -run='^$$' -bench='^$(BENCH_NAME)$$' -o=$(SCRATCH_DIR)/bench.test -trace=$(SCRATCH_DIR)/trace.out $(PACKAGE)
	@echo "view with: $(GO) tool trace $(SCRATCH_DIR)/trace.out"

## fuzz: fuzz one target in one package for FUZZ_TIME
fuzz:
	$(call require,FUZZ_NAME)
	$(call require,PACKAGE)
	$(call require_listed,$(FUZZ_NAME),$(PACKAGE))
	$(GO) test -run='^$$' -fuzz='^$(FUZZ_NAME)$$' -fuzztime=$(FUZZ_TIME) $(PACKAGE)

## stress: rerun one test STRESS_COUNT times in parallel processes, from the package directory
stress:
	$(call require,TEST_NAME)
	$(call require,PACKAGE)
	$(if $(filter /%,$(SCRATCH_DIR)),,$(error SCRATCH_DIR must be an absolute path))
	$(call require_listed,$(TEST_NAME),$(PACKAGE))
	mkdir -p $(SCRATCH_DIR)
	$(GO) test -c -o=$(SCRATCH_DIR)/stress.test $(PACKAGE)
	cd $(PACKAGE) && $(GO) run golang.org/x/tools/cmd/stress@latest -p=$(STRESS_PROCESSES) -count=$(STRESS_COUNT) $(SCRATCH_DIR)/stress.test -test.run='^$(TEST_NAME)$$'

## build-race: build a race-detector binary; never use it as the default build
build-race:
	$(call require,PACKAGE)
	$(call require,OUTPUT)
	$(GO) build -race -o=$(OUTPUT) $(PACKAGE)
```

### Invocations

| Goal | Command |
|---|---|
| One test | `make test-one TEST_NAME=TestFooBar PACKAGES=./internal/db` |
| One subtest | `make test-one TEST_NAME=TestFooBar SUBTEST_NAME=Baz PACKAGES=.` |
| Repeat serially (flaky hunt) | `make test-one TEST_NAME=TestFooBar TEST_COUNT=500 PACKAGES=.` |
| Race detector | `make test-race` |
| Coverage percent per package | `make cover-percent` |
| Coverage by function | `make cover` |
| Benchmarks, saved for comparison | `make -s bench BENCH_COUNT=10 > before.txt` |
| One benchmark's CPU profile | `make profile PROFILE_KIND=cpu BENCH_NAME=BenchmarkFoo PACKAGE=./internal/x` |
| Execution trace | `make trace BENCH_NAME=BenchmarkFoo PACKAGE=./internal/x` |
| Fuzz 30 seconds | `make fuzz FUZZ_NAME=FuzzSlugify PACKAGE=./cmd/web FUZZ_TIME=30s` |
| Parallel stress, 200 runs | `make stress TEST_NAME=TestFooBar PACKAGE=./internal/x` |
| Race-detector binary | `make build-race PACKAGE=./cmd/web OUTPUT=/tmp/go-tools/web-race` |
| Another Go version | `GOTOOLCHAIN=local make run-tests GO=go1.26.0` |

Behavior that is easy to get wrong:

- `TEST_NAME`, `BENCH_NAME` and `FUZZ_NAME` are top-level Go identifiers matched exactly. The target first checks the name with `go test -list` and fails with `<name> not found in <packages>`, because `go test` itself exits 0 when nothing matches.
- `SUBTEST_NAME` is a regular expression and cannot be pre-checked. Go turns spaces in subtest names into underscores; escape `.`, `+`, `(`, `)`, `[`, `]`, `*`, `?` with a backslash; quotes are not allowed. Confirm in the `-v` output that the subtest actually ran.
- `PACKAGE` (single) is required by `profile`, `trace`, `fuzz`, `stress`: Go refuses profile flags and `-fuzz` across several packages (`cannot use -fuzz flag with multiple packages`). `PACKAGES` (list, default `./...`) is for the others.
- A missing required variable stops make with a message instead of running something else.
- `SCRATCH_DIR` defaults to `/tmp/go-tools/<project directory name>`, and `profile`/`trace` delete their output file first, so a printed viewer command never opens a stale file from another run.
- `stress` runs the test binary from the package directory, so tests that read `testdata/` behave as under `go test`; it stops after `STRESS_COUNT` runs.
- `fuzz` is bounded by `FUZZ_TIME`. The `go tool pprof`, `go tool trace` and `go tool cover -html` viewers serve HTTP or open a browser: print the command for the user instead of running it.

### Escaping `$` in make

- Make consumes a `$` that is followed by any character: `^A$/^B$` reaches the shell as `^A^B$`, and `-fuzz=^F$ -fuzztime=30s` as `-fuzz=^F-fuzztime=30s`. Only a `$` at the very end of the value survives.
- So in recipes and in any command-line value, write every literal `$` as `$$`, and single-quote command-line values (inside double quotes the shell turns `$$` into its process ID).
- A shell `$(...)` in a recipe is a make variable reference unless doubled. `test -z "$(gofmt -l .)"` in a Makefile always passes; see `go-quality-and-diagnostics` for the working gofmt gate.

## Go Development Tooling

`go build|test|vet|run|install` run only through make targets (see the "Running Go Commands Through Make" section). Everything else below (`go doc`, `go mod`, `go fix`, `go tool`, `gofmt`, `dlv`) runs directly. `go env` is read-only too, but some environments install a hook that refuses commands mentioning `env`: if it is refused, ask the user to run `! go env NAME` (see the "Running Go Commands Through Make" section).

### Documentation and environment

| Goal | Command |
|---|---|
| Package summary | `go doc bytes` |
| Full package docs | `go doc -all bytes` |
| Type / function | `go doc bytes.Buffer`, `go doc bytes.Replace` |
| Source of a symbol | `go doc -src bytes.Replace` |
| Browse docs locally in a browser (Go 1.25+) | `go doc -http bytes`: downloads and runs pkgsite, serves until interrupted and opens a browser, so hand it to the user |
| All env settings | `go env` |
| Specific values | `go env GOPATH GOOS GOARCH GOBIN GOCACHE GOMODCACHE` |
| Meaning of every env var | `go help environment` |

### Formatting

| Goal | Command |
|---|---|
| Format + simplify in place, show diff | `gofmt -w -s -d .` (recurses into dirs) |
| Same, list file names instead of diffs | `gofmt -w -s -l .` |
| Wrapper (`gofmt -l -w`) | `go fmt ./...` |
| **CI check, no changes** | `unformatted=$(find . -name '*.go' -not -path './vendor/*' -not -path '*/testdata/*' -exec gofmt -l {} +) && test -z "$unformatted"` (double every `$` in a Makefile). Skips vendored code and `testdata/`, and fails on files that do not parse; details in `go-quality-and-diagnostics` |
| Format + add/remove/sort imports | `go run golang.org/x/tools/cmd/goimports@latest -w .` (make target) |

gopls normally formats and fixes imports on save; the CLI forms are for hooks and CI.

### go.mod / go.sum

| Goal | Command |
|---|---|
| Add missing / prune unused requirements | `go mod tidy` |
| **CI check, no changes** | `go mod tidy -diff` - prints diff, exits non-zero if untidy |

- Run `go mod tidy` before each commit so dependency changes land in the commit that caused them.
- `tidy` considers **all** build tags, OSes and architectures; `build`/`test`/`run` only the current one. That is why tidy sometimes adds lines you did not expect. It is correct.

### Debugging (Delve)

- Install: `go install github.com/go-delve/delve/cmd/dlv@latest` (via `make tools`).
- Preferred: editor integration (VS Code: gutter breakpoints, Run and Debug panel).
- Terminal: `dlv debug ./cmd/web` then `break`, `continue`, `next`, `step`, `print`, `stack`.

### Modernizing (`go fix`, Go 1.26+)

Since Go 1.26 `go fix` applies the `modernize` analyzers (e.g. `interface{}` -> `any`, loops -> `slices.Contains`, `wg.Add/Done` -> `wg.Go`). It **silently rewrites files in place**.

1. Start from a clean git tree.
2. Preview: `go fix -diff ./...`
3. Disable rewrites you dislike: `go fix -diff -mapsloop=false -minmax=false ./...` (`-NAME=false` disables one; `-NAME` alone runs only the named ones). An unknown analyzer name fails with "flag provided but not defined".
4. Apply without `-diff`, then `make test`.

The analyzer list depends on the Go version - check it with `go tool fix help` before naming one (e.g. `embedlit`, `errorsastype`, `atomictypes` are newer than 1.26). `go fix` supersedes running `golang.org/x/tools/.../modernize` directly.

### Refactoring

- Prefer gopls code actions in the editor: rename, extract function, inline call, move/remove parameter. These are type-aware across the module.
- Rename from the shell, type-aware: preview with `gopls rename -d file.go:LINE:COL NewName`, apply with `-w`.
- `gofmt -r 'pattern -> replacement' -w .` rewrites expressions syntactically, without types. Every single lowercase letter in the pattern is a wildcard that matches any expression (`a.Close() -> a.Shutdown()` hits every `.Close()` call), and `-w .` also rewrites `vendor/` and `testdata/`. Preview with `-d` first, and name files or directories instead of `.`.

### Live reload (air)

Long-running watcher: give the user the command to run; do not start it yourself.

```sh
go run github.com/air-verse/air@latest -c .air.toml
```

or flags only (watch all dirs, rebuild `./cmd/web` on `.go/.tmpl/.css/.js/.sql` changes):

```sh
go run github.com/air-verse/air@latest \
    --build.cmd "make build" \
    --build.entrypoint "./bin/web" \
    --build.delay "100" \
    --build.exclude_dir "" \
    --build.include_ext "go, tmpl, css, js, sql" \
    --misc.clean_on_exit "true" \
    --misc.startup_banner ""
```

Wrap it in a `make dev` target. `--build.cmd` should call the project's `make build` so air honors the Makefile; `--build.entrypoint` must be the binary path that target produces. Older air releases call that flag `--build.bin`.

### gopls: editors and AI assistants

- Install: `go install golang.org/x/tools/gopls@latest` (via `make tools`). Distro packages (`/usr/bin/gopls`) are often too old to have the `mcp` subcommand, and `gopls version` can print `(unknown)` for them: check with `~/go/bin/gopls mcp -h`.
- Editors: Zed/Helix auto-detect; VS Code needs the `golang.go` extension (lightning bolt next to Go version in status bar = running); Vim/Neovim/Emacs/Sublime follow go.dev/gopls/editor/*.
- AI assistants: gopls has an experimental MCP server (`gopls mcp`, stdio). Register it with the assistant per go.dev/gopls/features/mcp, by absolute path so an older distro `/usr/bin/gopls` earlier on `PATH` is not picked up. Claude Code with the default install location: `claude mcp add gopls -- ~/go/bin/gopls mcp`. If `GOBIN` or `GOPATH` is set, ask the user for `! go env GOBIN GOPATH` and use that directory. Generate usage instructions for the assistant with the same binary: `mkdir -p agents/instructions && ~/go/bin/gopls mcp -instructions > agents/instructions/gopls.md`.
- `github.com/mrjoshuak/godoc-mcp` - MCP server for package docs; cheaper in tokens than reading source.

## Go Testing Tools

`go test` runs only through make targets: see the "Running Go Commands Through Make" section for the targets used below and for the `$` escaping rule. The `go test` arguments in the tables are what those targets (or a project-specific target) pass.

### Running and selecting

| Goal | Make target | `go test` arguments |
|---|---|---|
| Everything | `make run-tests` (the project's own) | `./...` |
| One test | `make test-one TEST_NAME=TestFooBar PACKAGES=.` | `-v -run=^TestFooBar$ .` |
| One subtest | `make test-one TEST_NAME=TestFooBar SUBTEST_NAME=Baz PACKAGES=.` | `-v -run=^TestFooBar$/^Baz$ .` |
| Tests by prefix | project-specific target | `-v -run=^TestFoo .` |
| Race detector (concurrent or `t.Parallel` tests) | `make test-race` | `-race ./...` |
| Tests reading VCS info from `debug.BuildInfo` | project-specific target | `-buildvcs ./...` |
| Stop a package after its first failure | project-specific target | `-failfast ./...` (other packages still run) |
| Bypass the result cache | `test-one` and `test-race` already pass `-count=1` | `-count=1 ./...` |

- `TEST_NAME` is an exact top-level test name: the target checks it with `go test -list` and fails on a typo, because `go test -run` exits 0 when nothing matches. `SUBTEST_NAME` is a regular expression (spaces become underscores, escape metacharacters); confirm in the `-v` output that it ran.
- Results are cached per package and shown as `(cached)`. Expire all: `go clean -testcache` (runs directly). The cache lives in `GOCACHE`.
- Nicer output: `gotestsum` (`github.com/gotestyourself/gotestsum`) wraps `go test`.

### Coverage

| Goal | Command |
|---|---|
| Percent per package | `make cover-percent` |
| Per-function table | `make cover` (writes the profile to `/tmp/go-tools/<project directory name>/cover.out`) |
| Browser view (green covered, red not) | after `make cover`, hand the user `go tool cover -html=/tmp/go-tools/<project directory name>/cover.out` |
| Hit counts (shade = frequency) | `make cover` uses `-covermode=atomic` (concurrency-safe counts, the default when `-race` is set); `-covermode=count` is cheaper in a project-specific target |

### Repeating tests (flaky or intermittent)

- Serial: `make test-one TEST_NAME=TestFooBar TEST_COUNT=500 PACKAGES=.` - repetitions never overlap, even with `t.Parallel()`.
- Parallel processes: `make stress TEST_NAME=TestFooBar PACKAGE=./internal/x` builds the test binary (`go test -c`) and runs `golang.org/x/tools/cmd/stress` on it from the package directory, so `testdata/` resolves as under `go test`. `STRESS_PROCESSES` (default 4) caps parallel processes and `STRESS_COUNT` (default 200) stops it after that many runs; flags for the test binary take the `-test.` prefix.

### Fuzzing (Go 1.18+)

```go
func FuzzSlugify(f *testing.F) {
    f.Add("Hello World")
    f.Add(" Hello World ")
    f.Fuzz(func(t *testing.T, input string) {
        slug := Slugify(input)
        if strings.ContainsAny(slug, " \t\n\r") {
            t.Errorf("slug contains whitespace: %q", slug)
        }
    })
}
```

- `f.Add` seeds the corpus. A plain test run executes only the seeds - no fuzzing.
- Fuzz: `make fuzz FUZZ_NAME=FuzzSlugify PACKAGE=./cmd/web FUZZ_TIME=30s`. Without a time limit (`-fuzztime`) it runs until failure or Ctrl+C; stop when "new interesting" plateaus.
- `-fuzz` must match exactly one fuzz test (else `-fuzz matches more than one fuzz test`) and the package argument must be a single package. `./...` fails with `cannot use -fuzz flag with multiple packages` even when only one package contains a fuzz test.
- A failing input is written to `testdata/fuzz/FuzzSlugify/<hash>` in the package and replayed by every later test run as a regression seed - commit it.

### Load testing HTTP

- Install once (`go install github.com/rakyll/hey@latest`, see `go-quality-and-diagnostics`), then run it directly: `hey -n 10000 -c 100 http://localhost:5051`. `-n` is total requests, `-c` concurrency; it reports requests per second, latency distribution and status-code counts; `hey -help` lists the rest.
- Richer: `tsenart/vegeta`, `grafana/k6` (scenarios in JavaScript).
- To hunt races under load, aim the load tool at a race-detector binary (`make build-race`, see `go-quality-and-diagnostics`).

## Related skills

- CLAUDE.md - every project Makefile has `build`, `test`, `clean`, `run-tests`, and running `make` with no target prints the target list
- `go-quality-and-diagnostics` - installing tools (install vs run vs tool), the audit target, benchmarks, profiles, traces
- `go-build-and-deps` - builds, cross-compiling, PGO, Go versions and modules
- `refactoring` - process for safe refactors
- `test-as-guardrails` - what to test
