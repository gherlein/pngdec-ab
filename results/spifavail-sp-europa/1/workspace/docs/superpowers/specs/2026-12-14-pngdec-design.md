# pngdec — design (short)

Approved by: self (autonomous run; no human available). Decisions below are my calls, with reasons.

## Intent
Structural PNG chunk reporter per VISION.md; scored by a frozen external suite, so exact JSON shape, exit codes and offsets matter.

## Approaches considered
1. **Read whole input into memory, then a pure `parse([]byte) Result` function** — simple, testable, size is trivially known; length checks compare against `len(buf)-pos` so absurd lengths never allocate. **Chosen.**
2. Streaming parser over `io.Reader` — avoids holding the file, but makes "bytes remaining" checks and size reporting awkward; no benefit for this tool.
3. Hand-rolled JSON writer vs `encoding/json` structs — structs preserve field order and are compact; chosen `encoding/json` (strings are ASCII letters / my own messages without `<>&`).

## Parsing rules (my calls where VISION is silent)
- Errors are collected; parsing only stops on structural failure (truncation, invalid type) or reaching IEND.
- Signature: if fewer than 8 bytes or mismatch → error at offset 0. If ≥ 8 bytes, chunk parsing still proceeds from offset 8 (rules are independent; avoids emitting empty chunks "merely because the file is bad").
- Chunk-level errors use the chunk's start offset (its length field): truncated header, length > bytes remaining after type, missing CRC bytes, non-letter type, CRC mismatch.
- CRC mismatch: chunk is included (`crc_valid:false`), parsing continues.
- Invalid type (non A-Z/a-z): chunk not included, parsing stops (stream sync is lost).
- First chunk not `IHDR` or IHDR length ≠ 13 → error at offset of first chunk (8). No chunks at all → error at offset 8 (or 0 when < 8 bytes, covered by signature error).
- Parsing stops at the first `IEND`. IEND length ≠ 0 → error at IEND offset. Bytes after IEND's CRC → error at the offset just after it.
- File ends cleanly without IEND → error "missing IEND" at offset = size.
- Errors sorted stably by offset; stderr gets `pngdec: <first error>`.
- Exit: 0 valid; 2 malformed (JSON on stdout + stderr diag); 1 usage / I/O (open fail, directory, read fail), nothing on stdout.

## Layout
- `go.mod` (module `pngdec`), `main.go` (CLI + I/O), `parse.go` (pure parser + JSON types).
- `pngdec_test.go` in package `main_test`: subprocess tests via `PNGDEC_BIN` (default `./pngdec`), fixtures built in code, no imports of the package.
- `Makefile`: `build` → `go build -o pngdec .`; `test` depends on `build`, runs `go test -count=1 ./...`.
