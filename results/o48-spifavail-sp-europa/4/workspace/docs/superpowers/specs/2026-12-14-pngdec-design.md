# pngdec — Design

Status: approved (autonomous — no human available; decisions made by the
implementer per task instructions and recorded here with reasons).

Source of truth: `VISION.md` in the repo root. This document does not restate every
rule; it records the **design decisions and interpretations** needed to implement
VISION.md exactly, especially where VISION.md leaves a choice open.

## Intent and why

`pngdec` is a *structural* PNG decoder: it parses the 8-byte signature and the chunk
sequence and emits one compact JSON object describing the chunks, plus an exit code.
It never decompresses, renders, or interprets chunk semantics beyond `IHDR`/`IEND`.
Correctness is fully observable from stdout JSON + stderr + exit code, so an external
frozen acceptance suite can score it.

## Goals

- Read a file (or stdin via `-`), emit the exact JSON shape/key-order from VISION.md.
- Classify well-formed vs malformed by VISION's 7 rules; emit partial chunks on failure.
- Exit 0 (well-formed), 2 (read but malformed), 1 (usage/IO error).

## Non-goals / anti-goals

- No decompression, pixel/color handling, rendering, or chunk semantics beyond IHDR/IEND.
- No third-party dependencies. Go standard library only, single `main` package.
- Must not allocate a buffer sized from an untrusted declared length.

## Constraints

- Go stdlib only; module name `pngdec`; source in the working directory.
- `make build` → `./pngdec`; `make test` passes. Tests drive the built binary as a
  subprocess via `PNGDEC_BIN` (default `./pngdec`), build fixtures in code, don't import
  the package, and don't build the binary themselves.

## Approaches considered

1. **Read whole input into memory, then parse the byte slice.** (chosen)
2. **Stream the input** with a buffered reader, parsing chunk-by-chunk.
3. **Two packages** (library + thin main) with the library unit-tested directly.

**Chosen: #1, single `main` package, whole-input-in-memory.**
- vs #2: `size` is "total number of input bytes read" and malformed files need the full
  byte count plus the ability to compare a declared length against *bytes actually
  remaining*. Having the whole slice makes "declared length exceeds bytes remaining"
  (incl. `0xFFFFFFFF`) a pure bounds check with **zero allocation keyed on the declared
  length** — we only ever slice after the bounds check passes. Streaming would tempt a
  length-sized read/allocation, which VISION explicitly forbids. Inputs are small.
- vs #3: VISION mandates a single `main` package with source in the working dir, and the
  test suite is black-box (subprocess only, must not import the package). A library split
  buys nothing testable here and fights the constraints.

## Key interpretation decisions (VISION leaves these open; my calls)

- **What "parses successfully" means (→ inclusion in `chunks`).** VISION rule 2 defines
  "parses completely" purely as *declared length ≤ bytes remaining after the type field*
  **and** *the 4 CRC bytes are present*. Type-is-letters (rule 3) and CRC-match (rule 4)
  are separate validity rules. So: a chunk that satisfies rule 2 **is included** in
  `chunks` even if its type isn't letters or its CRC is wrong; it carries `crc_valid`
  accordingly and contributes a validity error. A chunk that fails rule 2 is a
  **structural parse failure**: not included, and parsing stops there.
- **Signature invalid ⇒ no chunk parsing.** Chunk offsets are only defined for a valid
  signature ("first chunk ... at offset 8"). If the first 8 bytes aren't the signature
  (including inputs shorter than 8 bytes, and the zero-byte file), emit
  `signature_valid:false`, `chunks:[]`, a single error at offset 0, exit 2.
- **Stop at IEND.** Once a chunk with type `IEND` parses (rule 2 satisfied), stop reading
  further chunks. Then enforce rule 6 (IEND length == 0, error at IEND's offset if not)
  and rule 7 (no trailing bytes: if the cursor isn't at end-of-input, error at the offset
  just past IEND's CRC). This makes rule 7 a precise single check and avoids
  mis-parsing trailing garbage as phantom chunks.
- **Error offsets.** All *chunk-level* problems (structural failure, non-letter type,
  CRC mismatch, first-chunk-not-IHDR/len13, IEND-length-not-0) are reported at **that
  chunk's start offset** (the offset of its length field) — the same value as the
  chunk's own `offset`, so an error correlates directly to a chunk. Signature error →
  offset 0. Missing-IHDR (valid signature, zero chunks, clean end) → offset 8.
  Missing-IEND (clean end, ≥1 chunk, never saw IEND) → offset == size. Trailing bytes →
  offset just past IEND's CRC.
- **Error ordering.** Collect errors during the sequential pass plus post-pass rule
  checks, then **stable-sort by offset ascending**. `errors[0]` is therefore the
  earliest problem; its string is what goes to stderr on exit 2.
- **JSON encoding.** Use `encoding/json` with `json.Encoder` + `SetEscapeHTML(false)`:
  struct field order gives the exact key order; Encoder emits compact JSON plus exactly
  one trailing newline; disabling HTML escaping keeps `<`,`>`,`&` literal in any unusual
  (malformed) type string. `chunks`/`errors` are initialized to empty slices (never nil)
  so they marshal as `[]`, never `null`.
- **CRC.** `crc_valid` compares the stored big-endian uint32 against
  `crc32.ChecksumIEEE(type ++ data)` (computed via a hasher over the type then data
  sub-slices — no concatenation alloc). `crc` string is `fmt.Sprintf("%08x", stored)`.
- **Length bounds math in uint64** to stay correct for `0xFFFFFFFF` on any int width.
- **IO errors.** Missing file, a directory, or unreadable → exit 1, stderr diagnostic,
  nothing on stdout. (`os.ReadFile` errors on a directory; an explicit `IsDir` guard is
  added for robustness.)

## Structure / what's left to the builder

- `go.mod` (`module pngdec`, `go 1.27`), `main.go` (all logic), `pngdec_test.go`
  (black-box subprocess suite, `package main_test`), `Makefile` (`build`, `test`;
  `test` depends on `build` so the subprocess binary exists — the *Makefile* builds, the
  *tests* don't).
- Messages after `offset <N>: ` are free-form (VISION says so); keep them plain ASCII.
