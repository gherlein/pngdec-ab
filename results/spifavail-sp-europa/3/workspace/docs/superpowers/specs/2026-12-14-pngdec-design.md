# pngdec — design (short)

Intent: implement VISION.md exactly — a structural PNG chunk reporter, scored by an
external frozen acceptance suite. Correctness is all observable via stdout/stderr/exit.

## Approaches considered
1. **Read whole input into memory, single-pass parser over `[]byte` (chosen).** Simple;
   `size` is trivially `len(buf)`; absurd lengths are compared against `len(buf)-pos`
   so nothing is allocated per chunk (slices only).
2. Streaming parser over `io.Reader`. Avoids holding the file, but complicates "bytes
   remaining" checks and `size` accounting. Not worth it for this tool.
3. Separate library package + thin main. Spec mandates a single `main` package; rejected.

## Structure
- `main.go`: arg handling, input reading, exit codes, JSON + stderr output.
- `parse.go`: `parse([]byte) result` — pure function.
- `pngdec_test.go`: subprocess tests via `PNGDEC_BIN` (default `./pngdec`), fixtures
  built in code.
- `Makefile`: `build` → `go build -o pngdec .`; `test` → `go test ./...` (depends on build).
- JSON via `encoding/json` on structs with ordered fields; nil slices forced to `[]`.

## Decisions made autonomously (no human available) — with reasons
- **Bad signature:** error at offset 0; if ≥8 bytes, still parse chunks from offset 8
  (partial results principle; spec says "never emit an empty array merely because the
  file is bad"). If <8 bytes, stop: no chunks.
- **Truncation:** stop parsing at the first structural failure. Offsets: incomplete
  length/type header → chunk offset; length exceeding bytes remaining after type →
  chunk offset (the length field); missing/short CRC → offset of CRC field.
- **Invalid type (not 4 ASCII letters):** treated as a parse failure: error at
  chunk offset+4, chunk excluded, parsing stops (avoids emitting non-UTF-8 strings;
  a garbage type means the structure can't be trusted).
- **CRC mismatch:** chunk included with `crc_valid:false`, error at the CRC field's
  offset, parsing continues.
- **First chunk not IHDR / IHDR length≠13:** error at first chunk's offset; continue.
- **IEND:** parsing stops after the first IEND. Nonzero IEND length → error at its
  offset. Bytes after IEND's CRC → error at the offset just past the CRC.
- **No IEND** (and parsing ended cleanly at EOF): error at offset `size`. If parsing
  ended on a structural failure, no extra IEND error is added (first problem already
  reported). Valid signature but zero chunks: errors "missing IHDR" and "missing IEND"
  at offset 8.
- Errors are emitted in detection order, which is nondecreasing offset; stderr gets
  `pngdec: ` + the first error.
- I/O / usage errors: exit 1, nothing on stdout.
