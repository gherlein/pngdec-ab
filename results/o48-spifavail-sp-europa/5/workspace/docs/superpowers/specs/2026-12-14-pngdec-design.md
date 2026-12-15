# pngdec — Design

> Status: approved (autonomous — no human available; decisions below are my calls,
> with reasons, per the task instructions). Derived from VISION.md, which is frozen
> and must not be modified.

## Intent / why

`pngdec` is a *structural* PNG decoder: a Go CLI that reads a PNG file (or stdin) and
emits one compact JSON object describing the 8-byte signature and the sequence of
chunks. It does **not** decompress, validate pixels, or render. Its whole point is to
be exactly specified so an external frozen acceptance suite can score it from the
outside (stdout JSON, stderr, exit code).

## Goals

- Read a PNG from a named file or stdin (`-`).
- Emit exactly the specified compact JSON object with keys in the specified order.
- Distinguish well-formed from malformed by the exact rule set in VISION.md.
- Emit partial results for malformed files (chunks parsed before the failure).
- Use the specified exit codes (0 well-formed, 2 malformed, 1 usage/IO).

## Non-goals / anti-goals

- No decompression, pixel/color handling, rendering, or chunk semantics beyond
  `IHDR`/`IEND`.
- No third-party dependencies (stdlib only).
- Do not allocate for an absurd declared length (e.g. `0xFFFFFFFF`) — detect and report.

## Constraints

- Go, stdlib only. Module name `pngdec`, single `main` package, source in working dir.
- Deliverables: Go source, test suite, `Makefile` with `build` (produces `./pngdec`)
  and `test` targets; both must succeed.

## Approach (chosen)

Split into one `main` package across files:
- `main.go` — arg validation, read file/stdin, map result to exit code + stderr.
- `parse.go` — pure `parse(buf []byte) result` with no I/O; produces the structured
  result (chunks + errors + flags).
- `output.go` — marshal the result to the exact compact JSON (struct field order gives
  key order; empty slices initialised so they marshal as `[]` not `null`).

Rejected: everything inline in `main.go` (mixes concerns, harder to keep the JSON
contract and parser invariants isolated).

## Resolved ambiguities (my calls, with reasons)

1. **Invalid signature ⇒ no chunk parsing.** If the first 8 bytes are not the
   signature, emit one error at `offset 0` and parse **no** chunks (empty array).
   Reason: chunk offsets are only defined "for a file with a valid signature"; the
   zero-byte example in VISION.md requires exactly this (size 0, empty chunks, one
   error at offset 0). Generalises cleanly to any bad/short signature.

2. **A chunk is "parsed successfully" (and thus included) iff it is *structurally
   complete and has a valid 4-letter type*.** Structural completeness = length field
   present, type field present, declared length ≤ bytes remaining after the type, and
   4 CRC bytes present. These parse failures are reported and **stop** parsing (chunk
   not included):
   - truncated length field, truncated type field, declared length exceeds remaining
     (covers `0xFFFFFFFF` — compared as `uint64`, never allocated), truncated CRC,
   - **invalid chunk type** (not four ASCII letters A–Z/a–z).
   Treating a bad type as a parse failure keeps a clean invariant: every emitted
   chunk has a clean ASCII `type` string, so JSON never has to render arbitrary bytes.

3. **CRC mismatch does NOT stop parsing and does NOT exclude the chunk.** The chunk is
   structurally complete, so it is included with `crc_valid:false`, an error is
   recorded, and parsing continues. Reason: `crc_valid` is a per-chunk bool that must
   be able to be `false` in emitted output — so bad-CRC chunks are included.
   Continuing yields the fullest possible chunks array (e.g. a later IEND is still
   reported).

4. **Stop at the first IEND.** After successfully parsing an `IEND` chunk, stop the
   loop. Then if input bytes remain, that is rule 7 (trailing bytes after IEND),
   reported at the offset of the first trailing byte. This gives rule 7 its own
   precise "detected at" offset rather than mis-attributing it.

5. **Structural rules 5/6/7 are checked only if parsing was not stopped by a parse
   failure** (a structurally broken file is already malformed; adding ordering noise
   helps no one). When checked:
   - rule 5: first chunk must be `IHDR` with length 13 (error at first chunk offset);
     if signature valid but there are zero chunks, error at offset 8.
   - rule 6: last chunk must be `IEND` with length 0 (error at last chunk offset).
   - rule 7: no bytes after IEND's CRC (error at first trailing byte offset).

6. **Error offsets.** `offset <N>: ` prefix is exact; the rest is free-form (VISION
   permits this). Chunk-level problems are reported at the chunk's start offset `p`
   (consistent with the `offset` field's definition, "start of this chunk / its length
   field"); signature at 0; trailing bytes at the first trailing byte; rules 5/6 at
   the relevant chunk's offset.

7. **`valid` = (no errors)**, which given rule 1 implies signature valid. Guarantees
   "errors empty iff valid is true".

8. **I/O vs malformed.** A zero-byte file is readable ⇒ malformed (exit 2), not an I/O
   error. Only wrong arg count, missing file, directory, or unreadable file are exit 1
   (nothing on stdout, diagnostic on stderr). For exit 2, stdout gets the JSON and
   stderr gets the first error string (which names the offset).

## Output

Structs with json tags give exact key order; `json.Marshal` is compact by default.
`chunks`/`errors` initialised as empty (non-nil) slices. Output = marshalled bytes +
one `\n`. Error messages avoid `<`, `>`, `&` so default HTML-escaping never triggers.

## Testing (per VISION "Test requirements")

Black-box only: tests build fixtures as in-code byte slices, run the built binary as a
subprocess via `PNGDEC_BIN` (default `./pngdec`), and assert stdout/stderr/exit code.
Tests never build the binary, never import the package, never call its functions. One
independent CRC anchor: the empty-`IEND` CRC is the well-known `0xae426082`
(`"ae426082"`), used to verify CRC computation and hex formatting without relying on
the implementation's own crc call. `make test` depends on `make build` so the binary
exists; the test code itself does no building.

## Left to the builder

Exact free-form wording of error messages (offsets and format are fixed above).
