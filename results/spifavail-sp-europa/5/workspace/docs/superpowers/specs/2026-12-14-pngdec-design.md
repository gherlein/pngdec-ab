# pngdec — design (short)

Source of truth: `VISION.md`. This doc records only the approach and the calls
VISION leaves to the builder. (Autonomous run: no human to approve; decisions are mine.)

## Intent
Structural PNG chunk reporter; correctness judged by an external frozen suite via
stdout JSON / stderr / exit code.

## Approaches considered
1. **Read whole input into memory, index-walk the byte slice (chosen).** Simple,
   `size` is trivial, length-vs-remaining check is a subtraction, never allocates
   for a declared length.
2. Streaming `io.Reader` with `bufio`: needs bounded reads to avoid huge allocs and
   still must learn total size; more code, no benefit for this tool.
3. Use `image/png`: decodes pixels, explicitly a non-goal.

## Structure
- `main.go` — arg handling, reading (file or `-` stdin), exit codes.
- `parse.go` — `parse([]byte) result` pure function; JSON built with structs
  (field order = key order) and `encoding/json` (compact, `SetEscapeHTML(false)`).
- `pngdec_test.go` — subprocess tests against `$PNGDEC_BIN` (default `./pngdec`),
  fixtures built in code. Package `main` test file that does not call package code.
- `Makefile` — `build` (`go build -o pngdec .`), `test` (`go test ./...`, depends on build).

## Builder calls (my decisions, with reasons)
- **Signature:** if input < 8 bytes or first 8 bytes wrong → error `offset 0`.
  With < 8 bytes, nothing more is parsed. With >= 8 bytes and a bad signature, chunk
  parsing still proceeds from offset 8 (VISION: emit partial results, don't empty the array).
- **Truncated length/type header** (fewer than 8 bytes left for length+type):
  error at chunk start; stop.
- **Length exceeds remaining** (after type field): error at chunk start (the
  length field); chunk not included; stop. No allocation — data is a sub-slice.
- **CRC bytes missing:** error at offset where CRC would begin; chunk not included; stop.
- **Bad type** (not 4 ASCII letters): chunk parsed structurally, so it IS included
  (rule 3 is separate from rule 2 "parses completely"); error at type field
  offset (chunk+4); continue.
- **CRC mismatch:** chunk included with `crc_valid:false`; error at CRC field offset; continue.
- **First chunk not IHDR / IHDR length != 13:** error at that chunk's offset.
- **IEND:** parsing stops after the first IEND chunk. If its length != 0 → error at
  its offset. Any bytes after it → error `offset <N>` where N is the first trailing
  byte; those bytes are not parsed as chunks.
- **No IEND reached** (input ends cleanly or with an error): if no structural error
  already stopped parsing, error "missing IEND" at offset = size.
- No chunks at all after a valid signature: errors for missing IHDR (offset 8) and
  missing IEND (offset size).
- Errors are listed in detection order; stderr gets `pngdec: <first error>` on exit 2.
- Exit 1 paths (usage, open/read failure, directory) print nothing on stdout.
