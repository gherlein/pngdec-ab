# pngdec — design (short)

Intent: implement VISION.md exactly — a structural PNG chunk reporter scored by an external frozen suite.
No human available; decisions below are my calls, with reasons.

## Approaches considered
1. **Read whole input into memory, then parse a byte slice (chosen).** `size` must equal total bytes read anyway, and
   bounds checks against `len(buf)` make the "absurd length" rule trivial (no allocation per chunk; slices only).
2. Streaming parse with `io.Reader`: needs to drain the rest to report `size`, and length checks need remaining-byte
   knowledge — more code, no benefit for this tool.
3. Use `image/png`: decodes pixels, violates non-goals.

## Structure
- `main.go`: arg handling, reading (file or `-` stdin), exit codes, stderr.
- `parse.go`: `parse([]byte) result` — pure function; `result` marshalled with structs so key order is fixed.
- `pngdec_test.go`: subprocess tests via `PNGDEC_BIN` (default `./pngdec`), fixtures built in code.
- `Makefile`: `build` → `go build -o pngdec .`; `test` → build then `go test` (the tests themselves never build).

## Parsing rules (my calls on the ambiguous parts)
- Signature: if the first 8 bytes don't match → error at offset 0. If at least 8 bytes exist, chunk parsing still
  continues from offset 8 (VISION: never emit empty chunks merely because the file is bad). If fewer than 8 bytes,
  no chunk parsing.
- Per chunk at offset `o`: need 8 header bytes, a 4-letter ASCII type, `length <= remaining after type`, and 4 CRC
  bytes. Any failure → error at offset `o`, chunk not included, parsing stops (cannot locate the next chunk / an
  invalid type is treated as a failed parse, also avoiding non-UTF-8 strings in JSON).
- CRC mismatch: chunk included with `crc_valid:false`, error at `o`, parsing continues.
- First chunk must be IHDR with length 13, else error at that chunk's offset.
- Parsing stops after an `IEND` chunk. IEND length ≠ 0 → error at its offset. Bytes after IEND's CRC → error at
  the first trailing byte's offset.
- No IEND reached (and no earlier fatal parse error) → error "missing IEND" at offset = size (where EOF was hit).
  No chunks at all after a valid signature → "missing IHDR" at offset 8 as well.
- Errors are stably sorted by offset; stderr gets `pngdec: <first error>`.
- Empty file: size 0, signature_valid false, chunks [], error at offset 0, exit 2.

## Exit codes
0 valid; 2 malformed (JSON on stdout + stderr diagnostic); 1 usage or I/O error (nothing on stdout).
