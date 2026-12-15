# pngdec — design

## Intent
Structural PNG chunk reporter per VISION.md (the authoritative spec). Scored by an
external frozen suite, so the output contract must be exact.

## Approaches
1. **Read whole input into memory, parse a byte slice (chosen).** Simple, offsets are
   trivial, absurd lengths are caught by comparing to `len(buf)-pos` before slicing, so
   nothing is ever allocated from a declared length.
2. Streaming parse with `io.Reader` — no benefit; `size` needs the total anyway, and
   bounds checks get harder.
3. Split into a library package + main — VISION requires a single `main` package and
   forbids tests importing it, so no.

## Structure
- `main.go`: arg handling, reading (file or `-` = stdin), exit codes, stderr.
- `parse.go`: `parse([]byte) result` — pure function, no I/O.
- `output.go`: JSON via structs with ordered fields, `json.Encoder` with
  `SetEscapeHTML(false)` (compact, one trailing newline).
- `pngdec_test.go`: subprocess tests against `$PNGDEC_BIN` (default `./pngdec`),
  fixtures built in code.
- `Makefile`: `build` (`go build -o pngdec .`), `test` (build then `go test`).

## Parse rules (calls made where VISION is silent — marked CALL)
- Input < 8 bytes: error `offset 0`, signature_valid false, no chunks, stop.
- 8+ bytes but bad signature: error `offset 0`; **CALL:** keep parsing chunks from
  offset 8 anyway ("never emit an empty array merely because the file is bad").
- Chunk loop at `pos`:
  - fewer than 8 bytes for length+type → error at `pos` (truncated header), stop.
  - length > bytes remaining after type → error at `pos`, stop (no allocation).
  - fewer than 4 CRC bytes after data → error at `pos` (**CALL:** chunk start, for
    consistency with the length error), stop.
  - otherwise the chunk is "parsed" and appended. Non-letter type → error at `pos`,
    continue. CRC mismatch → `crc_valid:false`, error at `pos`, continue.
  - First chunk not `IHDR` / length≠13 → error at its offset.
  - On `IEND`: if length≠0 error at its offset; stop the loop. If bytes remain after
    its CRC → error at that offset (trailing data).
- Loop reached EOF without IEND → error at `offset <size>` (missing IEND).
  Signature-only file additionally errors that IHDR is missing at offset 8.
- Errors are recorded in detection order; stderr gets `pngdec: <first error>`.
- `valid` = no errors.

## Exit codes
0 valid; 2 malformed (JSON on stdout, diagnostic on stderr); 1 usage/I/O (nothing on
stdout). Zero-byte file → exit 2.

## Left to builder
Error message wording after the `offset N: ` prefix.
