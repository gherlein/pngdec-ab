---
name: go-quality-and-diagnostics
description: "Use when auditing or measuring Go code: choosing and pinning linters and analyzers (govulncheck, gosec, staticcheck, nilaway, errcheck, revive, deadcode, golangci-lint), a make audit target or CI lint step, go install vs go run vs go tool for Go-written tools, and runtime diagnosis - benchmarks and benchstat, CPU/heap/block/mutex profiles with pprof, execution traces, race detection in deployed binaries, filing a Go bug. Triggers on - make audit, go vet, #nosec, go get -tool, tool directive, -bench, pprof -http, flame graph, go tool trace, data race."
---

# Go: Quality and Diagnostics

This skill has 3 parts:

- Go Third-Party Tools: install, run, or tool
- Go Code Quality: which tool finds what
- Go Diagnostics: benchmarks, profiles, traces, races

## Go Third-Party Tools: install, run, or tool

Go has three ways to run a Go-written tool. Pick by who needs the version to match.

| Mechanism | Command | Version lives in | Use for |
|---|---|---|---|
| `go install` | `go install golang.org/x/vuln/cmd/govulncheck@latest`, then `govulncheck ./...` | Nowhere (the binary in `GOBIN`) | General-purpose tools used across projects and editors: `gopls`, `dlv`, `hey`, `benchstat` |
| `go run pkg@version` | `go run golang.org/x/vuln/cmd/govulncheck@latest ./...` | The command line or Makefile | One-off runs, reviewing someone else's repo, solo projects where latest is fine. Never in a CI gate |
| `go tool` (Go 1.24+) | `go get -tool golang.org/x/vuln/cmd/govulncheck@latest`, then `go tool govulncheck ./...` | `go.mod` `tool` directive and `go.sum` | Every project tool that CI or a team runs. Pinned tools always live in `go.mod` |

```
Does the team or CI run it?                  -> go tool (go get -tool, pinned in go.mod)
One-off run, review, or solo throwaway?      -> go run pkg@latest, in a make target
Used across many projects, or by an editor? -> go install
```

### Details

- `go install` writes to `GOBIN`, or to `$(go env GOPATH)/bin` (default `~/go/bin`) when `GOBIN` is empty. That directory must be on `PATH` ahead of any distro-packaged copy of the same tool. If a hook refuses `go env`, ask the user to run `! go env GOBIN GOPATH` (see `go-develop-and-test`).
- `go get -tool` adds a `tool <path>` line to `go.mod` and the tool's dependencies as `// indirect` requires. Pin an explicit `@vX.Y.Z`, or `@latest` to resolve and record today's version. Several paths can be given in one call. Then run `go mod tidy` (and `go mod vendor` in vendored repos) and commit. `go tool` with no arguments lists the built-in tools and then the pinned ones. Costs and the full audit setup: the "Go Code Quality: which tool finds what" section.
- gopls is a per-developer editor tool: editors launch `gopls` from `PATH`, which a `tool` directive does not provide. Install it with `go install`. A distro package (`/usr/bin/gopls`) earlier on `PATH` may be too old to have the `mcp` subcommand; `gopls version` can print `(unknown)` for it, so check with `gopls mcp -h` and register the `go install`ed binary by absolute path (see `go-develop-and-test`).
- `go run` and `go install` run only through make targets, see `go-develop-and-test`; `go get -tool` and `go tool` do not.

```make
GO ?= go

## tools: install editor and debugging tools into GOBIN
.PHONY: tools
tools:
	$(GO) install golang.org/x/tools/gopls@latest
	$(GO) install github.com/go-delve/delve/cmd/dlv@latest
	$(GO) install github.com/rakyll/hey@latest
	$(GO) install golang.org/x/perf/cmd/benchstat@latest

## vuln: scan for known vulnerabilities your code calls (version pinned in go.mod)
.PHONY: vuln
vuln:
	$(GO) tool govulncheck ./...
```

## Go Code Quality: which tool finds what

`go vet` and `go run` run only through make targets (see `go-develop-and-test`). The linters below run as `go tool <name>` once pinned, which is not blocked.

### Tool map

Exit codes are for runs that report findings. A CI gate needs a non-zero exit.

| Concern | Tool and import path | Run | Exit with findings | Gotchas |
|---|---|---|---|---|
| Known CVEs your code calls | govulncheck `golang.org/x/vuln/cmd/govulncheck` | `go tool govulncheck ./...` | non-zero (documented); **0 with `-json`, `-format sarif`, `-format openvex`** | Only reports vulnerabilities in code paths you call; fetches the vulnerability database. Run before every production deploy |
| Security smells | gosec `github.com/securego/gosec/v2/cmd/gosec` | `go tool gosec ./...` | 1 | Rule IDs such as G404, G104. False positives happen: `// #nosec G404 -- deliberate deterministic RNG` |
| High-signal correctness | go vet (built in) | `go vet ./...` via make | non-zero | Run with defaults; treat reports as real. `go tool vet help` lists the analyzers, but run vet itself with `go vet` (`go tool vet` refuses). Disable one: `-composites=false` |
| Bugs and performance, ~160 checks | staticcheck `honnef.co/go/tools/cmd/staticcheck` | `go tool staticcheck ./...` | 1 | **Not all checks run by default**: checks marked non-default are skipped, which in v0.8.2 are SA9003, ST1000, ST1003, ST1016, ST1020, ST1021, ST1022, ST1023. First pass: `-checks=all`. Exclude: `-checks=all,-ST1000,-ST1020`. Or a `staticcheck.conf` |
| Nil-pointer panics | nilaway `go.uber.org/nilaway/cmd/nilaway` | `go tool nilaway -include-pkgs=<module path> -exclude-test-files ./...` | 3 | More thorough than `nilness`. Upstream recommends `-include-pkgs` to skip dependencies. `-exclude-test-files` drops diagnostics involving tests |
| Unhandled errors | errcheck `github.com/kisielk/errcheck` | `go tool errcheck -blank ./...` | 1 | Default ignores `_ = f()`; `-blank` reports it. Allow-list with `-exclude=errcheck.exclude.txt` |
| Variable shadowing | shadow `golang.org/x/tools/go/analysis/passes/shadow/cmd/shadow` | `go tool shadow ./...` | 3 | Very noisy: skim during reviews, never gate on it |
| Style and conventions | revive `github.com/mgechev/revive` | `go tool revive -formatter=stylish -set_exit_status ./...` | **0 by default even when it prints warnings**; 1 with `-set_exit_status` | Successor to the deprecated `golang/lint`. Configure with `-config=revive.toml`. Best for multi-contributor repos |
| Unused functions | deadcode `golang.org/x/tools/cmd/deadcode` | `go tool deadcode -test ./...` | **0 even when it reports** | Always pass `-test`, or test-only helpers are reported dead. Never gate on it. More thorough than staticcheck's unused checks |
| Why is X still reachable? | deadcode | `go tool deadcode -test -whylive=example.com/internal/response.HTMLRenderer.Render ./...` | 0 if found, 1 if not found | Prints the shortest call path from `main`. Spell the function exactly as deadcode prints it, `pkg.Type.Method`, **without `(*T)` even for pointer receivers**: `(*pkg.T).Method` fails with "not found in program" |
| Returned errors not wrapped | wrapcheck `github.com/tomarrell/wrapcheck/v2/cmd/wrapcheck` | `go tool wrapcheck ./...` | 3 | Only where wrapping errors is the codebase's policy |
| Formatting | gofmt | see the gofmt gate below | non-zero | `gofmt -l` prints names and exits 0, so its output is tested |
| go.mod drift | go mod | `go mod tidy -diff` | 1 | Prints the needed changes and modifies nothing |

Not every error must be handled: `http.ResponseWriter.Write()` and `fmt.Fprint*` to stdout or stderr are conventionally ignored. Put them in the errcheck exclude file instead of adding `_ =` noise.

### The gofmt gate

```sh
unformatted=$(find . -name '*.go' -not -path './vendor/*' -not -path '*/testdata/*' -exec gofmt -l {} +) && test -z "$unformatted"
```

- `gofmt -l .` walks every directory, so it fails on unmodified vendored code and on deliberately broken `testdata/*.go`; this form skips both.
- `find -exec ... {} +` exits non-zero when gofmt does, so a file that does not parse also fails the gate. `test -z "$(gofmt -l .)"` passes silently on a syntax error.
- Inside a Makefile recipe double every `$` (see the audit target).

### Pinning the tools

Pin every linter in `go.mod` with `tool` directives; CI and teams never use `@latest`. A new linter release must not turn the build red without a code change, and `@latest` runs unpinned third-party code in CI. Several paths per call work:

```sh
go get -tool honnef.co/go/tools/cmd/staticcheck go.uber.org/nilaway/cmd/nilaway github.com/kisielk/errcheck github.com/securego/gosec/v2/cmd/gosec golang.org/x/vuln/cmd/govulncheck
go mod tidy
go tool
```

- Run `go mod tidy` afterwards and commit `go.mod` and `go.sum`: straight after `go get -tool` the sums are incomplete, and `go mod tidy -diff` (the first line of the audit target) exits 1.
- `go tool` with no arguments lists the built-in tools, then the pinned ones.
- Accept the cost knowingly: every tool's dependency graph becomes indirect requires in `go.mod`. Pinning seven tools added about 60, including LLM-provider SDKs pulled in by gosec. Review them in the diff like any other dependency.
- Vendored repos: run `go mod vendor` after pinning. The tool packages are vendored too, and `go tool staticcheck ./...` then works offline from `vendor/`.
- Upgrade deliberately: `go get -tool <path>@latest`, `go mod tidy`, review the diff.
- `go run <path>@latest` is only for a one-off look at someone else's repo, from a make target, never in a gate.

### Audit target

```make
GO ?= go
# Lazy (=) so it only runs when audit needs it; GOWORK=off so a go.work cannot yield several modules
MODULE_PATH = $(shell GOWORK=off $(GO) list -m)

## audit: run the quality gate; modifies no files
.PHONY: audit
audit:
	$(GO) mod tidy -diff
	$(GO) mod verify
	unformatted=$$(find . -name '*.go' -not -path './vendor/*' -not -path '*/testdata/*' -exec gofmt -l {} +) && test -z "$$unformatted"
	$(GO) vet ./...
	$(GO) tool staticcheck -checks=all,-ST1000 ./...
	$(GO) tool nilaway -include-pkgs=$(MODULE_PATH) -exclude-test-files ./...
	$(GO) tool errcheck -blank ./...
	$(GO) tool gosec ./...
	$(GO) tool govulncheck ./...

## vendor-check: fail when the committed vendor/ differs from what go.mod and go.sum produce (rewrites vendor/)
.PHONY: vendor-check
vendor-check:
	$(GO) mod vendor
	git diff --exit-code vendor/

## review: advisory checks for humans; never fails the build
.PHONY: review
review:
	-$(GO) tool deadcode -test ./...
	-$(GO) tool shadow ./...
```

- Each gate line exits non-zero on findings (see the table), so `make audit` fails CI. Deliberate gosec findings get a `#nosec <rule> -- reason` annotation instead of dropping gosec.
- `go mod verify` checks only the module cache, never `vendor/`: a tampered vendored file still prints `all modules verified`. Vendored repos run `make audit vendor-check` in CI. `go mod verify` also needs the modules in the cache or the network, so it fails offline with an empty cache.
- In a `go.work` workspace, `./...` and `go list -m` cover only the module of the current directory, and the audit still exits 0 while sibling modules go unchecked. Run the audit in each module directory (`go list -m -f '{{.Dir}}'` from the workspace root lists them).
- `golangci-lint` (golangci-lint.run) is the alternative when the tool set is large: it wraps most of these, runs them in parallel and prints one format.

### Picking a set

- Every project: `go vet`, `staticcheck`, `govulncheck`, the gofmt gate, `go mod tidy -diff`.
- Services and production code: add `nilaway`, `errcheck -blank`, `gosec`.
- Multi-contributor repos: add `revive -set_exit_status`, and `wrapcheck` if wrapping is policy.
- Periodic cleanup and reviews only: `deadcode -test`, `shadow`.

## Go Diagnostics: benchmarks, profiles, traces, races

`go test` and `go build` run only through make targets: see `go-develop-and-test` for `bench`, `profile`, `trace`, `test-race`, `build-race`. `go tool pprof` and `go tool trace` run directly but serve HTTP until interrupted, so give the user the command instead of running it.

### Benchmarks

| Goal | `go test` arguments |
|---|---|
| Benchmarks + tests | `-bench=. ./...` |
| Benchmarks only | `-run=^$ -bench=. ./...` |
| One benchmark | `-run=^$ -bench=^BenchmarkFoo$ ./...` |
| Allocation stats (almost always) | add `-benchmem` |
| Minimum duration / exact iterations | `-benchtime=5s` / `-benchtime=500x` (default: at least 1s, once) |
| Repeat | `-count=3` |
| Vary GOMAXPROCS | `-cpu=1,4,8` |

The `bench` target runs `-run=^$ -benchmem -count=$(BENCH_COUNT)` and takes an optional `BENCH_NAME`.

**Before/after comparison** (`benchstat` replaces the deprecated `benchcmp`):

```sh
make -s bench BENCH_NAME=BenchmarkFoo PACKAGES=./internal/x > before.txt
# change the code, then:
make -s bench BENCH_NAME=BenchmarkFoo PACKAGES=./internal/x > after.txt
benchstat before.txt after.txt
```

Install benchstat once with `make tools` (see the "Go Third-Party Tools: install, run, or tool" section), or pin it in `go.mod` and run `go tool benchstat`. Each row shows `value ± spread` per file and, for the second file, the change with its p-value; `~ (p=0.457 n=6)` means no statistically significant difference. Use `-count=10` or more.

### Profiles

Three capture routes:

1. **Web apps:** import `_ "net/http/pprof"`. It registers `/debug/pprof/*` on `http.DefaultServeMux` (with a custom mux, register the handlers yourself). Never expose it publicly.
2. **Other programs:** `runtime/pprof` - `pprof.StartCPUProfile()` and `pprof.WriteHeapProfile()`.
3. **Benchmarks and tests:** `make profile PROFILE_KIND=cpu BENCH_NAME=BenchmarkFoo PACKAGE=./internal/x`. `PROFILE_KIND` is `cpu`, `mem`, `block` or `mutex` and maps to `-cpuprofile`, `-memprofile`, `-blockprofile`, `-mutexprofile`. `BENCH_NAME` is an exact benchmark name, checked with `go test -list` before running. Profile flags leave a `<package>.test` binary in the current directory; the target passes `-o` so it lands in the scratch directory instead, and deletes the previous profile first so a failed run never leaves a stale one behind.

View (hand these to the user; `make profile` prints the exact path, `/tmp/go-tools/<project directory name>/<kind>.out`, shown below for a project directory named `web`):

| Goal | Command |
|---|---|
| Browser UI (graph, flame graph, top and source views under VIEW) | `go tool pprof -http=:5000 /tmp/go-tools/web/cpu.out` |
| Hide nodes under 10% of samples (CPU) | `go tool pprof --nodefraction=0.1 -http=:5000 /tmp/go-tools/web/cpu.out` |
| Fetch a 30s CPU profile from a running app and open it | `go tool pprof -http=:5000 'http://localhost:4000/debug/pprof/profile?seconds=30'` (quote it: `?` is a shell glob) |

Wide flame-graph boxes are the hot spots. A representative production CPU profile can feed PGO: see `go-build-and-deps`.

### Execution tracing

Use when profiles cannot explain why: goroutines blocked, no progress, slow requests, scheduler, GC and syscall interplay.

- Capture: `make trace BENCH_NAME=BenchmarkFoo PACKAGE=./internal/x`, then give the user the `go tool trace /tmp/go-tools/<project directory name>/trace.out` command it prints.
- Other sources: `/debug/pprof/trace` via `net/http/pprof`, or `runtime/trace` in a running program. Keep captures short; traces grow fast.

### Race detection

- Tests: `make test-race`.
- Binaries: `make build-race PACKAGE=./cmd/web OUTPUT=/tmp/go-tools/web-race`. Much higher CPU and memory use; not for normal production. Uses: one canary server in a pool, or a local binary hammered by a load tool (`hey`, see `go-develop-and-test`).
- Reports go to stderr; redirect with `GORACE="log_path=/tmp/race" /tmp/go-tools/web-race`, which writes `/tmp/race.<pid>`.
- A suspected race you cannot reproduce: try static analysis with `amit-davidson/Chronos`.

### Reporting a Go bug

`go bug` opens a pre-filled GitHub issue (system information and template) in the browser. Use it only for confirmed, unreported problems in the standard library, toolchain or docs.

## Related skills

- `go-develop-and-test` - why install and run go through make
- `go-build-and-deps` - PGO builds
