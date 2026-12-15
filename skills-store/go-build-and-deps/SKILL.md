---
name: go-build-and-deps
description: "Use when building Go binaries or managing Go versions and modules: build cache and stale cgo builds, cross-compiling (GOOS/GOARCH/GOARM, Raspberry Pi), -ldflags -X version stamping, stripping, -trimpath reproducible builds, PGO, go version -m; a second Go version and GOTOOLCHAIN, upgrading dependencies, go.work workspaces and replace for local forks, go mod why/graph, the module cache. Triggers on - cross-compile for arm64, go1.26.0 download, toolchain directive, go-mod-upgrade, go clean -modcache, go mod verify."
---

# Go: Build Binaries and Manage Dependencies

This skill has 2 parts:

- Building and Inspecting Go Binaries
- Go Dependency and Version Management

## Building and Inspecting Go Binaries

`go build` runs only through make targets (see `go-develop-and-test`); `go tool ...`, `go version -m`, `go clean`, `go mod verify` run directly.

### Build pipeline

```make
GO      ?= go
VERSION ?= $(shell git describe --tags --always --dirty)

## build: verify dependencies, then build ./cmd/web
.PHONY: build
build:
	$(GO) mod verify
	$(GO) build -trimpath -ldflags='-s -X main.version=$(VERSION)' -o=./bin/web ./cmd/web
```

- `go mod verify` first: confirms the module cache is unmodified since download, so the build uses the dependencies you think it does. It never checks `vendor/` (vendored repos need the `vendor-check` target in `go-quality-and-diagnostics`), and it needs the modules in the cache or the network, so it fails offline with an empty cache.
- Add `bin/` to `.gitignore`: an untracked binary in the tree makes every later build record `vcs.modified=true`.
- `-o=<path>` sets the output directory and name. Building a non-`main` package produces no binary; the result only lands in the build cache.
- `-X main.version=...` stamps a package-level `string` variable at link time (non-main packages need the full import path).

### Build cache

- Location: `go env GOCACHE`. Reused automatically.
- cgo gotcha: the cache does not detect changes to external C libraries. After changing one, build with `-a` (rebuild everything) or purge with `go clean -cache`.
- To see what the build does: `-v` prints package names, `-x` prints every command. Combine with `-a`, otherwise cached packages print nothing.

### Cross-compilation

Check the target first: `uname -m` on the device prints `aarch64` (use arm64), `armv7l` (arm, GOARM=7) or `armv6l` (arm, GOARM=6). The pairs Go supports are listed by `go tool dist list`.

```make
.PHONY: build-linux-amd64 build-linux-arm64 build-linux-armv7 build-linux-armv6 build-windows-amd64

build-linux-amd64:
	GOOS=linux GOARCH=amd64 $(GO) build -trimpath -ldflags='-s -X main.version=$(VERSION)' -o=./bin/linux_amd64/web ./cmd/web

# 64-bit Raspberry Pi OS and other aarch64 boards
build-linux-arm64:
	GOOS=linux GOARCH=arm64 $(GO) build -trimpath -ldflags='-s -X main.version=$(VERSION)' -o=./bin/linux_arm64/web ./cmd/web

# 32-bit Raspberry Pi OS and other armv7l boards
build-linux-armv7:
	GOOS=linux GOARCH=arm GOARM=7 $(GO) build -trimpath -ldflags='-s -X main.version=$(VERSION)' -o=./bin/linux_armv7/web ./cmd/web

# Raspberry Pi Zero and Pi 1 (ARMv6)
build-linux-armv6:
	GOOS=linux GOARCH=arm GOARM=6 $(GO) build -trimpath -ldflags='-s -X main.version=$(VERSION)' -o=./bin/linux_armv6/web ./cmd/web

build-windows-amd64:
	GOOS=windows GOARCH=amd64 $(GO) build -trimpath -ldflags='-s -X main.version=$(VERSION)' -o=./bin/windows_amd64/web.exe ./cmd/web
```

- Confirm the result: `file ./bin/linux_arm64/web` reports `ARM aarch64`; `file` on the armv7 build reports `ARM, EABI5`; `go version -m` on either shows `GOARCH` and `GOARM` (and `GOARM64=v8.0` for arm64).
- Pure-Go cross builds need nothing else. Code that uses cgo needs a C cross-compiler chosen with `CC`, for example `CGO_ENABLED=1 CC=aarch64-linux-gnu-gcc` (Debian and Ubuntu package `gcc-aarch64-linux-gnu`) or `CC=arm-linux-gnueabihf-gcc` (package `gcc-arm-linux-gnueabihf`). Otherwise build with `CGO_ENABLED=0`.

### Compiler and linker flags

- Full lists: `go tool compile -help` (`-gcflags`) and `go tool link -help` (`-ldflags`).
- Shrink by about 25%: `-ldflags="-s"` strips the symbol table and DWARF debug information, so debuggers lose symbols. Further compression: `upx` (not Go specific).

### Profile-guided optimization

- Pass a profile: `$(GO) build -pgo=/tmp/cpuprofile.out ./cmd/web` in a make target, or
- save the profile as `default.pgo` in the `main` package directory (for example `cmd/web/default.pgo`) and commit it: the default `-pgo=auto` uses it with no flag.
- Workflow: collect a representative production CPU profile, build the next release with it, refresh it periodically. How to capture one: `go-quality-and-diagnostics`.

### Inspecting a binary

| Question | Command |
|---|---|
| Go version, main module, every dependency and hash, build flags, `vcs.revision`, `vcs.time`, `vcs.modified` (dirty tree) | `go version -m /tmp/foo` |
| Build fingerprint (inputs and output) | `go tool buildid /tmp/foo` |
| Are two builds identical? | Byte for byte: `sha256sum a b`. Go's view: compare `go tool buildid` of both; identical builds give identical IDs, and differing IDs mean an input (code, toolchain, flags, paths) changed |

Reproducible builds need the same toolchain, the same flags, `-trimpath` (removes local filesystem paths), and a version stamp that does not vary: a `git describe --dirty` stamp differs between clean and dirty trees by design.

With `-trimpath`, `go version -m` shows `-trimpath=true` but omits the `-ldflags` line, so the stamped version is not visible there; print it from the binary itself (a `-version` flag).

### Race-enabled builds

`make build-race` (see `go-develop-and-test`) builds with `-race`: much more CPU and memory, never the default production build. Canary use and `GORACE`: `go-quality-and-diagnostics`.

## Go Dependency and Version Management

`go install`, `go run`, `go build`, `go test` run only through make targets (see `go-develop-and-test`); `go mod`, `go work`, `go list`, `go clean` and versioned `go1.X.Y` wrappers for non-build commands run directly. `go env` is read-only, but some environments install a hook that refuses commands mentioning `env`: if it is refused, ask the user to run `! go env NAME`.

### Multiple Go versions

Install the wrapper from a make target (`$(GO) install golang.org/dl/go1.26.0@latest`), then:

```sh
go1.26.0 download

# Run outside any module: inside one that requires a newer Go, auto-switching
# downloads and reports that newer version instead.
go1.26.0 version
```

**Toolchain switching (Go 1.21+).** With the default `GOTOOLCHAIN=auto`, every `go` command (including `go version` and `go mod edit`) run inside a module whose `go` or `toolchain` line is newer first downloads and re-executes that newer toolchain. Testing "on the old version" then silently tests on the new one.

`GOTOOLCHAIN=local` forbids switching, but only commands that load the module fail. Use one of those as the check:

```sh
GOTOOLCHAIN=local go1.26.0 list -m
```

It fails with `go.mod requires go >= X (running go 1.26.0; GOTOOLCHAIN=local)` when the module needs a newer Go. `GOTOOLCHAIN=local go1.26.0 version` always succeeds and proves nothing.

To really test an older Go, on a scratch branch:

1. `GOTOOLCHAIN=local go1.26.0 mod edit -go=1.26.0 -toolchain=none` lowers the `go` line and drops any `toolchain` line (run it with `local` too, or the edit itself triggers a download).
2. If a `go.work` exists, its own `go` line also blocks the run: lower it, or set `GOWORK=off`.
3. If a dependency itself requires the newer Go, the lowered module still fails; that version cannot be tested without downgrading the dependency.
4. `GOTOOLCHAIN=local make run-tests GO=go1.26.0`. The Makefile must declare `GO ?= go` and use `$(GO)` in every recipe, or the override is silently ignored.

`go fix` follows the same rule: its analyzer set is that of whichever toolchain actually runs.

### Upgrading dependencies

- Interactive picker: `github.com/oligot/go-mod-upgrade`, run in the module root. It takes no package arguments (`./...` is ignored) and needs a terminal, so the user runs it in their own shell: `make upgrade` with the target below. `--list` prints available upgrades without prompting, `--no-major` skips major versions.
- Pin its version. `@latest` (v0.13.0) requires Go 1.26.6, so an older local Go silently downloads that toolchain to run it; v0.12.0 needs Go 1.25.1. Pinning it with `go get -tool` would raise the module's own `go` line to the tool's, so keep it out of `go.mod`.

```make
GO ?= go
GO_MOD_UPGRADE_VERSION ?= v0.12.0

## upgrade: pick dependency upgrades interactively (needs a terminal)
.PHONY: upgrade
upgrade:
	$(GO) run github.com/oligot/go-mod-upgrade@$(GO_MOD_UPGRADE_VERSION)
	$(GO) mod tidy
```

- Non-interactive: `go list -m -u all` shows available versions as `[vX.Y.Z]`; `go get example.com/mod@latest`; then `go mod tidy`.

### Local fork or co-developing modules: workspaces

Prefer a workspace to a `replace` directive: `go.mod` stays untouched.

```sh
go work init .
go work use /local/code/mydep
```

```
go 1.27.3

use (
    .
    /local/code/mydep
)
```

Two interdependent modules in `/local/code/a` and `/local/code/b` get one `go.work` in the parent directory. Pass the directory with `-C` instead of changing into it:

```sh
go work -C /local/code init ./a ./b
```

- The fork needs its own `go.mod`, and its `module` path must equal the import path your code uses.
- Do not commit `go.work` or `go.work.sum` for a temporary fork (add them to `.gitignore`).
- A leftover `go.work` changes which dependencies every build resolves, so release and CI builds should run with `GOWORK=off`.
- The older way still works: `go mod edit -replace=example.com/dep=/local/code/mydep`; remove it afterwards.

### Why is this dependency here?

- `go mod why -m golang.org/x/sys` prints the shortest import path from your module. It does not answer for every module (golang/go#27900); "main module does not need" means the entry exists only in the requirement graph.
- `go mod graph` prints the plain-text requirement graph; `go mod graph | grep <module>` finds who requires a module.
- Visual graphs: `samber/go-mod-graph`, `bayraktugrul/modview`.

### Module cache

| Goal | Command |
|---|---|
| Where it is | `GOMODCACHE`; ask the user for `! go env GOMODCACHE` (default `~/go/pkg/mod`) |
| Verify cached modules are unmodified since download | `go mod verify`, run right before the build in CI or the Makefile. It never checks `vendor/`, and fails offline when modules are missing from the cache |
| Wipe it | `go clean -modcache` |

`go clean -modcache` is a blunt instrument: it removes downloads for every project on the machine, all of which must download again (offline work breaks). Use it only when the cache is suspected corrupt or to rule it out. It does not touch the build cache (`go clean -cache`).

## Related skills

- `go-develop-and-test` - the make rules
- `go-releases-howto` - releases with GoReleaser
- `go-quality-and-diagnostics` - `tool` directives in go.mod
