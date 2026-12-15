# pngdec — Design

## Intent and why

`pngdec` is a Go CLI that reports the **chunk structure** of a PNG file as a single
compact JSON object. It is a *structural* decoder only: it parses the 8-byte signature
and the sequence of chunks (length / type / data / CRC). It never decompresses image
data, validates pixels, or renders anything. Its correctness is entirely observable from
stdout JSON, stderr, and exit code, so it can be scored by an external frozen acceptance
suite. VISION.md is the authoritative spec; this doc records the build decisions.

## Goals

- Read a PNG from a named file or stdin (`-`); emit one compact JSON object describing
  chunks, per the exact shape, key order, and formats in VISION.md.
- Distinguish well-formed from malformed by the 7-rule set; emit partial chunks for
  malformed files (those parsed before the stopping failure).
- Exit 0 (well-formed), 2 (read but malformed), 1 (usage or I/O error).

## Non-goals / anti-goals

- No decompression, pixel/color handling, rendering, or chunk semantics beyond IHDR/IEND.
- No third-party dependencies (stdlib only). Module `pngdec`, single `main` package.
- Failure: allocating a buffer for an absurd declared length (e.g. `0xFFFFFFFF`) instead
  of detecting it exceeds bytes remaining.

## Constraints

- Go stdlib only; source in working dir; `Makefile` with `build` (produces `./pngdec`)
  and `test` targets, both passing.
- Tests: fixtures built in code as byte slices (no `testdata/`); drive the built binary
  as a subprocess via `PNGDEC_BIN` (default `./pngdec`); tests must not build the binary,
  import the package, or call its functions.

## Approaches considered

1. **Read the whole input into a `[]byte`, then walk it by offset.** We must read every
   byte anyway (`size` = total bytes read), files are tiny, and "declared length exceeds
   bytes remaining" is a trivial slice-bounds check that never allocates. Partial results
   fall out naturally (append chunks as parsed; stop at the first structural failure).
2. **Streaming `io.Reader` parser.** Incremental, but buys nothing here: we still need the
   total size and must keep parsed chunks for partial output, and bounds checks are
   clumsier against an unknown-length stream.

**Chosen: approach 1.** Simplest, directly supports every rule, and structurally cannot
fall into the absurd-allocation trap (we only ever slice bytes we already hold).

## How it works (decisions)

### Input / exit 1
- Require exactly one positional arg (`os.Args[1:]` length 1); else usage error → exit 1,
  nothing on stdout, diagnostic on stderr.
- `-` → read all of stdin (`io.ReadAll`); otherwise `os.ReadFile(arg)`. Any read error
  (missing file, directory — `ReadFile` returns EISDIR, unreadable) → exit 1, stderr
  diagnostic, nothing on stdout. A zero-byte file/stdin reads successfully (empty slice,
  nil error) and goes to the parser — it is *malformed*, not an I/O error.

### Output
- Build with `encoding/json` via a struct whose field order matches the required key
  order, emitting through an `Encoder` with `SetEscapeHTML(false)` so `< > &` in free-form
  bytes are not `\u`-escaped. `Encoder.Encode` emits compact JSON + exactly one trailing
  newline — exactly the contract. `chunks` and `errors` are initialized to non-nil empty
  slices so they marshal as `[]`, never `null`.
- `valid` = `len(errors) == 0` (every rule violation produces an error, so this is
  equivalent to "all 7 rules hold").

### Parse algorithm
1. `size = len(data)`. `signature_valid = size >= 8 && data[:8] == PNG signature`.
2. **If signature invalid:** record one error at offset 0 and do **not** parse chunks
   (offsets past a broken frame are meaningless; partial chunks = empty). This subsumes
   the zero-byte case (size 0, sig false, empty chunks, error at offset 0).
3. **If signature valid:** walk chunks from `pos = 8`:
   - Need 4 bytes for `length`; else error at `pos` (truncated length), stop.
   - Read big-endian `length`. Need 4 bytes for `type`; else error at `pos`, stop.
   - `remaining = size - (pos+8)`. If `int64(length) > int64(remaining)` → error at `pos`
     (declared length exceeds bytes remaining; covers `0xFFFFFFFF`), stop. No allocation.
   - Need 4 CRC bytes after data; else error at `pos` (missing CRC), stop.
   - Chunk fully parsed → append `{type, offset=pos, length, crc=%08x, crc_valid}` where
     `crc_valid = storedCRC == crc32.ChecksumIEEE(data[pos+4:dataEnd])` (type then data).
   - Semantic errors that do **not** stop the walk, all anchored at the **chunk start
     offset** (consistent with the spec defining a chunk's `offset` as its start):
     - first chunk (index 0) not `IHDR` or length ≠ 13;
     - type not four ASCII letters (`A–Z`/`a–z`);
     - CRC mismatch.
   - If the chunk type is `IEND`: check length == 0 (else error at its offset), then
     **stop the walk** (IEND ends the stream; this makes rule 7 a clean check).
4. **After the walk:**
   - Stopped at IEND with bytes left over → error at that position ("bytes after IEND").
   - Ran out of bytes without ever seeing IEND → error at offset `size` (missing IEND).
   - Stopped on a structural failure → its error is already recorded; add nothing more.

Errors are produced in non-decreasing offset order (signature@0 < chunk errors in file
order < trailing/missing@end), so `errors[0]` is the first problem. On exit 2, the stderr
diagnostic is `errors[0]` (begins `offset <N>: `), naming the first problem's offset.

### Rationale for the two judgment calls
- **Chunk-level errors anchored at chunk start** (not the CRC-field offset): the spec
  explicitly defines a chunk's `offset` as "the start of this chunk", so "the chunk at
  offset N is bad" is the most predictable reading of "where the problem was detected".
- **Stop the walk at IEND**: directly implements rules 6–7 and yields a well-defined
  offset for trailing bytes (immediately after IEND's CRC), rather than trying to parse
  post-IEND bytes as further chunks.

## Deliverables / what's left to the builder
- `go.mod` (`module pngdec`, `go 1.27`), `main.go`, `main_test.go` (`package main`,
  subprocess-only), `Makefile` (`build`, `test`; `.PHONY`; `test` depends on `build`).
- Build via TDD; `make build` and `make test` must both pass.
