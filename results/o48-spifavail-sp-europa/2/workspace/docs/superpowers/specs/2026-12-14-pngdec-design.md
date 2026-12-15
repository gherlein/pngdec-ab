# Design — pngdec

> Autonomous run: VISION.md is a frozen, complete spec scored by an external
> acceptance suite. No human is available, so design choices and ambiguity
> resolutions below are my own calls, recorded with reasons. VISION.md is the
> source of truth and is not modified.

## Intent / Why

`pngdec` reports the **chunk structure** of a PNG file as compact JSON. It is a
purely *structural* decoder: it parses the 8-byte signature and the sequence of
chunks (length / type / data / crc). It never decompresses, renders, or
interprets image semantics beyond knowing `IHDR` and `IEND`. Correctness is
entirely observable from stdout JSON, stderr, and exit code.

## Goals

- Read a PNG from a named file or stdin (`-`), emit one compact JSON object.
- Distinguish well-formed from malformed by the exact 7-rule set in VISION.md.
- Emit partial results (chunks parsed before a structural failure).
- Exact JSON shape, key order, formats, and exit codes (0 / 2 / 1).

## Non-goals / Anti-goals

- No image decoding, zlib/DEFLATE, pixel/color handling, rendering.
- No chunk semantics beyond `IHDR`/`IEND`.
- No third-party dependencies (stdlib only). A buggy impl that allocates a buffer
  for a `0xFFFFFFFF` declared length is a failure.

## Constraints

- Go, standard library only. Module `pngdec`, single `main` package, source in the
  working directory.
- Deliverables: Go source, test suite, `Makefile` with `build` (produces
  `./pngdec`) and `test` targets. Both must succeed.
- Tests: fixtures built in code as byte slices (no `testdata/`); drive the built
  binary as a subprocess via `PNGDEC_BIN` (default `./pngdec`); tests must not
  build the binary nor import/call the `pngdec` package.

## Approaches considered

- **A. Everything inline in `main()`.** Simplest, but mixes IO/arg/exit handling
  with parsing; harder to reason about.
- **B. (chosen) Single `main` package; a pure `decode([]byte) Result` function
  plus a thin `main()` for args/IO/printing/exit.** Spec mandates a single `main`
  package in the working dir, so no extra package. The pure function keeps the
  rule logic in one isolated, auditable place. Tests remain pure black-box
  (subprocess), independent of internal structure.
- **C. Separate `internal/` parser package.** Rejected: VISION.md explicitly wants
  a single `main` package, and subprocess-only tests gain nothing from it.

Chosen: **B**.

## How it works (the decided parts)

Read all input into `data []byte`; `size = len(data)`.

1. **Signature.** `signature_valid = len>=8 && data[:8]==PNG sig`. If invalid: one
   error at offset 0, empty `chunks`, do not attempt to locate chunks (offset of
   chunk 0 is only defined for a valid signature). Covers the zero-byte file
   (size 0, signature_valid false, error offset 0).
2. **Chunk walk** from `pos = 8`, while `pos < size`:
   - If `size-pos < 8` (no room for length+type): structural truncation error at
     offset `pos`; **stop**.
   - `length = BE uint32(data[pos:pos+4])`; `end = pos+8+length+4`.
   - If `end > size`: declared length exceeds remaining bytes (incl. `0xFFFFFFFF`)
     — error at offset `pos`; **stop**. No buffer is allocated; bounds are checked
     before any slice of the data region.
   - Otherwise the chunk parsed: record `{type, offset=pos, length, crc=%08x of
     stored, crc_valid}`. `crc_valid = stored == crc32.ChecksumIEEE(type‖data)`
     where the CRC covers `data[pos+4 : pos+8+length]` (type then data, never the
     length field).
   - Validity (non-structural, do **not** stop): type not four ASCII letters →
     error at `pos`; crc mismatch → error at `pos`. Chunk is still included.
   - `pos = end`. If type == `IEND`, **break** (IEND is terminal).
3. **Semantic checks** — only when the walk was **not** stopped by a structural
   failure:
   - empty chunks → error at offset 8.
   - first chunk not `IHDR` → error at 8; else IHDR length != 13 → error at 8.
   - last chunk not `IEND` (loop ended at EOF without IEND) → error at offset
     `size`; else IEND length != 0 → error at the IEND chunk's offset.
   - broke on IEND with `pos < size` (trailing bytes) → error at offset `pos`.

`valid = len(errors)==0`. Errors are collected with their offsets and
**stable-sorted by offset ascending**, so `errors[0]` is the earliest problem
(the one named on stderr).

### Ambiguity resolutions (my calls)

- **Error offset = the chunk's own offset** for all per-chunk problems
  (truncation, over-long length, bad type, bad CRC). This matches the `offset`
  field already defined as "start of this chunk". Trailing bytes → offset where
  the extra bytes start; missing IEND → `size` (detected at EOF); bad/short
  signature and zero-byte → offset 0 (spec-mandated).
- **On a structural stop, report only that error** and skip semantic checks:
  having failed to fully parse, the structural failure is the knowable first
  problem. Single-rule acceptance fixtures carry a valid prefix, so this does not
  conflict with rules 5–7.
- **Bad-type and bad-CRC chunks are "parsed successfully"** (rule 2 and rules 3/4
  are independent in VISION.md) and are therefore included in `chunks`; parsing
  continues past them using the known length.
- **Output:** `encoding/json` with `SetEscapeHTML(false)`, compact, one trailing
  newline (Encoder.Encode). `chunks`/`errors` initialized to empty slices so they
  marshal as `[]`, never `null`. Struct field order == spec key order.
- **Exit:** wrong arg count or IO error (missing file, directory, unreadable) →
  exit 1, nothing on stdout, diagnostic on stderr. Reached parser → JSON to
  stdout; valid → 0; malformed → 2 plus a stderr diagnostic naming `errors[0]`.

## Left to the builder

Exact wording of free-form error messages (only the `offset <N>: ` prefix is
contractual) and test fixture construction details.
