# pngdec — Design

> Autonomous build. VISION.md is a complete, frozen spec scored by an external
> acceptance suite. There is no human to approve this doc; decisions below are made
> by me, with rationale, per the task instructions.

## Intent & why

`pngdec` is a *structural* PNG decoder: a Go CLI that reads a PNG file (or stdin) and
emits one compact JSON object describing the 8-byte signature and the sequence of
chunks. It does **not** decompress, validate pixels, or render. Its correctness is
entirely observable from stdout JSON, stderr, and exit code. It is the unit of work
for a build→test→audit pipeline, so every rule in VISION.md must be captured exactly.

## Goals

- Read a file argument or `-` (stdin); exactly one argument required.
- Emit the exact JSON shape, key order, formats, and exit codes in VISION.md.
- Distinguish well-formed from malformed by the exact rule set.
- Emit **partial** chunk results for malformed files (chunks parsed before the failure).
- Never allocate for an absurd declared length; detect and report instead.

## Non-goals / anti-goals

- No decompression (zlib/DEFLATE), pixel/color handling, or rendering.
- No chunk semantics beyond `IHDR`/`IEND`.
- No third-party dependencies (Go stdlib only).
- Failure: emitting pretty/indented JSON, wrong key order, wrong exit codes, or
  allocating a buffer sized by an attacker-controlled length.

## Constraints

- Go, standard library only. Module `pngdec`, single `main` package, source in the
  working directory. Deliverables: Go source, test suite, `Makefile` with `build`
  (produces `./pngdec`) and `test` targets, both succeeding.
- Tests: fixtures built in code as byte slices (no `testdata/`); exercise the built
  binary as a subprocess via `PNGDEC_BIN` (default `./pngdec`); tests must not build
  the binary and must not import the package or call its functions.

## Approaches considered

- **A. Single `main.go`** holding CLI + parser + JSON. Fewest files.
- **B. Two files in `package main`:** `main.go` (CLI, I/O, exit codes) + `parse.go`
  (parser + report building). Cleaner separation of the untrusted-byte parsing logic
  from process plumbing; easier to reason about each.
- **C. Separate parser package.** Rejected: VISION mandates a single `main` package.

**Chosen: B.** Same compiled result as A, but the parser logic is isolated in one
file, which matters because that is where all the subtle rules live. Test file
`pngdec_test.go` is `package main` but strictly black-box: it only spawns the binary
via `os/exec` and never references package identifiers (satisfies "must not import /
must not call").

## Output encoding

Use `encoding/json` structs so key order is fixed by field declaration order:

```
reportJSON{ Valid bool; Size int; SignatureValid bool; Chunks []chunkJSON; Errors []string }
chunkJSON { Type string; Offset int; Length int; CRC string; CRCValid bool }
```

`Chunks` and `Errors` are initialized to non-nil empty slices so they marshal as `[]`,
never `null`. Emit with a `json.Encoder` configured `SetEscapeHTML(false)`: it writes
compact JSON (no spaces/indent) plus exactly one trailing newline — matching the
contract. Error strings contain no raw newlines. CRC formatted `%08x` (8 lowercase
hex digits, zero-padded).

## Parsing algorithm

Read all input into memory (`io.ReadAll(os.Stdin)` for `-`, else `os.ReadFile`).
`size = len(bytes)`.

1. **Signature.** `signature_valid = size>=8 && bytes[0:8]==sig`. If invalid: add
   error at **offset 0**, do not parse chunks, do not run structural checks. (Covers
   the zero-byte file: size 0, signature_valid false, empty chunks, error offset 0.)

2. **Chunk loop** starting at `offset = 8`. Let `chunkStart = offset`:
   - If `offset == size`: break (ran out of chunks normally).
   - Need 4 bytes for **length**; else hard error "truncated length", stop.
   - Need 4 more for **type**; else hard error "truncated type", stop.
   - **Type must be 4 ASCII letters** (`A-Z`/`a-z`); else hard error "invalid type",
     stop, chunk excluded. (Rationale below.)
   - `length` = big-endian uint32. If `uint64(length) > uint64(size-(chunkStart+8))`:
     hard error "declared length exceeds bytes remaining", stop. This also catches
     `0xFFFFFFFF`. **Length is only ever used to slice already-read bytes after this
     bounds check — never to size an allocation.**
   - Need 4 **CRC** bytes after data; else hard error "truncated CRC", stop.
   - Compute `crc32.ChecksumIEEE(type ++ data)`, read stored CRC. Build the chunk
     entry (always, since it is structurally complete) with `crc_valid`. If CRC
     mismatches: add a **soft** error at `chunkStart` and **continue** (do not stop).
   - Advance `offset += 8 + length + 4`. If type == `IEND`: break.
   - After an `IEND` break, if `offset != size`: add error "trailing data after IEND"
     at **offset** (start of the trailing bytes).

3. **Structural post-checks** (skipped entirely if a hard error stopped parsing, and
   skipped if signature invalid):
   - If no chunks parsed: error at offset 8 ("missing IHDR").
   - First chunk must be `IHDR` with length 13; else error at its offset (8).
   - Last chunk must be `IEND` with length 0; else error at its offset.

`valid = (len(errors) == 0)`. Errors are appended in detection order (ascending
offset for single-defect files), so `errors[0]` is the first problem.

### Soft vs hard, and the type decision (deliberate interpretations)

VISION says `chunks` holds "every chunk parsed successfully … a chunk whose parse
failed is **not** included … include the chunks parsed before the failure," yet each
chunk carries a `crc_valid` field that can be `false`. Reconciliation:

- **CRC mismatch is soft:** the chunk is structurally complete (length fits, CRC bytes
  present), so it is included with `crc_valid:false`, and parsing continues. This is
  the only way an included chunk can show `crc_valid:false`, and it lets a file like
  `IHDR, badCRC IDAT, IEND` still reach `IEND` (so the only error is the CRC one).
- **Structural problems are hard:** truncation (missing length/type/data/CRC bytes),
  `length` exceeding bytes remaining, and a **non-letter type** stop parsing and
  exclude the offending chunk. A type that is not 4 ASCII letters means the chunk
  header is malformed and the framing can no longer be trusted, so we stop; this also
  avoids emitting a possibly non-UTF-8 `type` string. Chunks before it are still
  reported ("chunks parsed before the failure").

### Offset convention (deliberate)

Every chunk-structural problem is reported at **that chunk's own start offset** (its
length field) — the same value as the chunk's `offset` field. This is the one
principled, uniform rule derivable from the spec ("the first chunk … is at offset 8";
chunk `offset` = start of its length field). Applies to: truncation, length-exceeds,
invalid type, CRC mismatch, and the IHDR/first-chunk and IEND/last-chunk rules.
Trailing-data is the one exception: reported at the byte offset where the unexpected
trailing bytes begin (where that problem is actually detected). Signature failure is
offset 0 (spec-mandated for the zero-byte case).

## Exit codes & stderr

- `0` well-formed; JSON to stdout.
- `2` read but malformed; JSON to stdout, plus `errors[0]` (which names the decimal
  offset of the first problem) to stderr.
- `1` usage error (argc != 2) or I/O error (missing file, directory, unreadable):
  nothing on stdout, diagnostic on stderr. A directory or unreadable path surfaces as
  a read error → exit 1; a zero-byte file reads fine → parses → exit 2.

## Build & test

`Makefile`: `build` runs `go build -o pngdec .`; `test` depends on `build` then runs
`go test ./...` (building in the Makefile is allowed; the test *code* does not build).
`.PHONY` both. `go.mod`: `module pngdec`, Go 1.27.

Test suite (`pngdec_test.go`, black-box subprocess): helpers to assemble signature +
chunks (with correct or forced CRC, forced length) as byte slices. Cases: valid
minimal (IHDR+IEND, exact-string stdout assertion for key order/compactness/format);
valid with zero-length IDAT, multiple IDAT, unknown 4-letter type, `tEXt` with NUL
bytes; bad signature; empty input (exact-string); CRC mismatch (chunk present,
`crc_valid:false`); `0xFFFFFFFF` length; truncated length/type/data/CRC; first chunk
not IHDR / IHDR length ≠ 13; last chunk not IEND / IEND length ≠ 0; trailing data
after IEND; non-letter type; usage errors (0 and 2 args, nothing on stdout); missing
file; directory; and file-path mode (temp file) for a valid PNG.

## Left to the builder

Exact free-form error wording (spec says the text after `offset <N>: ` is free-form);
internal helper names and file split within the two files above.
