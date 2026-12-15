// Package main_test exercises the built pngdec binary strictly as a subprocess.
//
// Per VISION.md's test requirements: all fixtures are constructed in code as
// byte slices (no testdata/ files); the tests run the binary found at
// PNGDEC_BIN (default ./pngdec) and never build it or import the pngdec package.
package main_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"os/exec"
	"testing"
)

// --- fixture helpers -------------------------------------------------------

var signature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

func be32(v uint32) []byte {
	return []byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}
}

// chunk builds a well-formed chunk (length, type, data, correct CRC).
func chunk(typ string, data []byte) []byte {
	var b []byte
	b = append(b, be32(uint32(len(data)))...)
	b = append(b, typ...)
	b = append(b, data...)
	crc := crc32.ChecksumIEEE(append([]byte(typ), data...))
	b = append(b, be32(crc)...)
	return b
}

// chunkBadCRC builds a chunk whose stored CRC is deliberately wrong.
func chunkBadCRC(typ string, data []byte) []byte {
	var b []byte
	b = append(b, be32(uint32(len(data)))...)
	b = append(b, typ...)
	b = append(b, data...)
	good := crc32.ChecksumIEEE(append([]byte(typ), data...))
	b = append(b, be32(good^0xFFFFFFFF)...)
	return b
}

// chunkDeclaredLen builds a chunk with an arbitrary declared length field
// regardless of how much data follows (used to fabricate truncation).
func chunkDeclaredLen(declared uint32, typ string, data []byte) []byte {
	var b []byte
	b = append(b, be32(declared)...)
	b = append(b, typ...)
	b = append(b, data...)
	return b
}

func ihdr() []byte { return chunk("IHDR", make([]byte, 13)) }
func iend() []byte { return chunk("IEND", nil) }

func concat(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// --- subprocess runner -----------------------------------------------------

func binPath() string {
	if p := os.Getenv("PNGDEC_BIN"); p != "" {
		return p
	}
	return "./pngdec"
}

type runResult struct {
	stdout   []byte
	stderr   []byte
	exitCode int
}

// runStdin feeds input on stdin via the "-" argument.
func runStdin(t *testing.T, input []byte) runResult {
	t.Helper()
	return run(t, input, "-")
}

// runArgs runs the binary with the given arguments and no stdin.
func runArgs(t *testing.T, args ...string) runResult {
	t.Helper()
	return run(t, nil, args...)
}

func run(t *testing.T, stdin []byte, args ...string) runResult {
	t.Helper()
	cmd := exec.Command(binPath(), args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			t.Fatalf("failed to run binary %q: %v", binPath(), err)
		}
	}
	return runResult{stdout: out.Bytes(), stderr: errBuf.Bytes(), exitCode: code}
}

// parsedResult mirrors the JSON output for assertions.
type parsedResult struct {
	Valid          bool `json:"valid"`
	Size           int  `json:"size"`
	SignatureValid bool `json:"signature_valid"`
	Chunks         []struct {
		Type     string `json:"type"`
		Offset   int    `json:"offset"`
		Length   int    `json:"length"`
		CRC      string `json:"crc"`
		CRCValid bool   `json:"crc_valid"`
	} `json:"chunks"`
	Errors []string `json:"errors"`
}

func decode(t *testing.T, stdout []byte) parsedResult {
	t.Helper()
	if len(stdout) == 0 {
		t.Fatalf("expected JSON on stdout, got nothing")
	}
	if stdout[len(stdout)-1] != '\n' {
		t.Fatalf("stdout must end with exactly one newline; got %q", stdout)
	}
	if bytes.Contains(stdout[:len(stdout)-1], []byte("\n")) {
		t.Fatalf("stdout must be a single line (compact JSON); got %q", stdout)
	}
	var pr parsedResult
	if err := json.Unmarshal(stdout, &pr); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\noutput: %q", err, stdout)
	}
	return pr
}

// --- tests -----------------------------------------------------------------

func TestValidMinimalPNG_ExactOutput(t *testing.T) {
	input := concat(signature, ihdr(), iend())
	res := runStdin(t, input)
	if res.exitCode != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", res.exitCode, res.stderr)
	}
	if len(res.stderr) != 0 {
		t.Fatalf("expected empty stderr for valid file, got %q", res.stderr)
	}

	ihdrCRC := crc32.ChecksumIEEE(append([]byte("IHDR"), make([]byte, 13)...))
	iendCRC := crc32.ChecksumIEEE([]byte("IEND"))
	want := fmt.Sprintf(
		`{"valid":true,"size":45,"signature_valid":true,`+
			`"chunks":[`+
			`{"type":"IHDR","offset":8,"length":13,"crc":"%08x","crc_valid":true},`+
			`{"type":"IEND","offset":33,"length":0,"crc":"%08x","crc_valid":true}`+
			`],"errors":[]}`+"\n",
		ihdrCRC, iendCRC)

	if string(res.stdout) != want {
		t.Fatalf("exact output mismatch\n got: %q\nwant: %q", res.stdout, want)
	}
}

func TestValidFromFile(t *testing.T) {
	input := concat(signature, ihdr(), iend())
	dir := t.TempDir()
	path := dir + "/test.png"
	if err := os.WriteFile(path, input, 0o644); err != nil {
		t.Fatal(err)
	}
	res := runArgs(t, path)
	if res.exitCode != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", res.exitCode, res.stderr)
	}
	pr := decode(t, res.stdout)
	if !pr.Valid {
		t.Fatalf("expected valid, got %+v", pr)
	}
}

func TestValidRichPNG(t *testing.T) {
	// zero-length IDAT, multiple IDATs, a tEXt with NUL bytes, an unknown but
	// legal 4-letter chunk type — all well-formed.
	tEXtData := []byte("Comment\x00some\x00value")
	input := concat(
		signature,
		ihdr(),
		chunk("IDAT", nil), // zero-length IDAT is legal
		chunk("IDAT", []byte{1, 2, 3}),
		chunk("tEXt", tEXtData),        // NUL bytes in data are fine
		chunk("prVt", []byte{0, 0, 0}), // unknown 4-letter type is fine
		iend(),
	)
	res := runStdin(t, input)
	if res.exitCode != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q\nstdout=%q", res.exitCode, res.stderr, res.stdout)
	}
	pr := decode(t, res.stdout)
	if !pr.Valid || len(pr.Errors) != 0 {
		t.Fatalf("expected valid with no errors, got %+v", pr)
	}
	if len(pr.Chunks) != 6 {
		t.Fatalf("expected 6 chunks, got %d: %+v", len(pr.Chunks), pr.Chunks)
	}
	// The tEXt chunk's declared length is the full byte count including NULs.
	if pr.Chunks[3].Type != "tEXt" || pr.Chunks[3].Length != len(tEXtData) {
		t.Fatalf("tEXt length wrong: %+v", pr.Chunks[3])
	}
	if pr.Chunks[1].Length != 0 {
		t.Fatalf("zero-length IDAT should report length 0, got %+v", pr.Chunks[1])
	}
}

func TestBadSignature(t *testing.T) {
	input := concat([]byte("NOTAPNG!"), ihdr(), iend())
	res := runStdin(t, input)
	if res.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", res.exitCode)
	}
	pr := decode(t, res.stdout)
	if pr.Valid || pr.SignatureValid {
		t.Fatalf("expected invalid+signature_valid false, got %+v", pr)
	}
	if len(pr.Chunks) != 0 {
		t.Fatalf("expected no chunks when signature invalid, got %+v", pr.Chunks)
	}
	if len(pr.Errors) == 0 || !hasOffset(pr.Errors[0], 0) {
		t.Fatalf("expected first error at offset 0, got %+v", pr.Errors)
	}
	if len(res.stderr) == 0 {
		t.Fatalf("expected a stderr diagnostic for malformed file")
	}
}

func TestZeroByteFile(t *testing.T) {
	res := runStdin(t, []byte{})
	if res.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2; stderr=%q", res.exitCode, res.stderr)
	}
	pr := decode(t, res.stdout)
	if pr.Valid || pr.SignatureValid || pr.Size != 0 {
		t.Fatalf("expected invalid, sig false, size 0; got %+v", pr)
	}
	if len(pr.Chunks) != 0 {
		t.Fatalf("expected empty chunks, got %+v", pr.Chunks)
	}
	if len(pr.Errors) == 0 || !hasOffset(pr.Errors[0], 0) {
		t.Fatalf("expected an error at offset 0, got %+v", pr.Errors)
	}
}

func TestEmptyStdinViaDash(t *testing.T) {
	// `pngdec -` with empty stdin behaves like a zero-byte file (malformed),
	// not an I/O error.
	res := runStdin(t, []byte{})
	if res.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", res.exitCode)
	}
}

func TestDeclaredLengthExceedsRemaining(t *testing.T) {
	// 0xFFFFFFFF declared length must be reported, never allocated.
	bad := chunkDeclaredLen(0xFFFFFFFF, "IDAT", []byte{1, 2, 3})
	input := concat(signature, ihdr(), bad)
	res := runStdin(t, input)
	if res.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2; stderr=%q", res.exitCode, res.stderr)
	}
	pr := decode(t, res.stdout)
	if pr.Valid {
		t.Fatalf("expected invalid, got %+v", pr)
	}
	// IHDR parsed before the failure must still be present.
	if len(pr.Chunks) != 1 || pr.Chunks[0].Type != "IHDR" {
		t.Fatalf("expected the IHDR chunk parsed before failure, got %+v", pr.Chunks)
	}
	// The failure offset is the start of the oversized chunk (33).
	if len(pr.Errors) == 0 || !hasOffset(pr.Errors[0], 33) {
		t.Fatalf("expected first error at offset 33, got %+v", pr.Errors)
	}
}

func TestModeratelyLargeDeclaredLength(t *testing.T) {
	// A large-ish but not max length that still exceeds remaining bytes.
	bad := chunkDeclaredLen(1<<20, "IDAT", []byte{1})
	input := concat(signature, ihdr(), bad)
	res := runStdin(t, input)
	if res.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", res.exitCode)
	}
}

func TestBadCRC(t *testing.T) {
	input := concat(signature, ihdr(), chunkBadCRC("IDAT", []byte{9, 9, 9}), iend())
	res := runStdin(t, input)
	if res.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", res.exitCode)
	}
	pr := decode(t, res.stdout)
	if pr.Valid {
		t.Fatalf("expected invalid, got %+v", pr)
	}
	// A structurally complete chunk with a bad CRC is still included, marked
	// crc_valid false.
	if len(pr.Chunks) != 3 {
		t.Fatalf("expected 3 chunks (incl bad-CRC one), got %d: %+v", len(pr.Chunks), pr.Chunks)
	}
	if pr.Chunks[1].Type != "IDAT" || pr.Chunks[1].CRCValid {
		t.Fatalf("expected IDAT with crc_valid false, got %+v", pr.Chunks[1])
	}
	if pr.Chunks[0].CRCValid != true || pr.Chunks[2].CRCValid != true {
		t.Fatalf("IHDR and IEND should have valid CRCs, got %+v", pr.Chunks)
	}
}

func TestCRCHexFormat(t *testing.T) {
	input := concat(signature, ihdr(), iend())
	res := runStdin(t, input)
	pr := decode(t, res.stdout)
	for _, c := range pr.Chunks {
		if len(c.CRC) != 8 {
			t.Fatalf("crc must be 8 hex digits, got %q", c.CRC)
		}
		for _, r := range c.CRC {
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
				t.Fatalf("crc must be lowercase hex, got %q", c.CRC)
			}
		}
	}
}

func TestBadChunkType(t *testing.T) {
	// A type with a digit is not four ASCII letters.
	input := concat(signature, ihdr(), chunk("IDA1", []byte{1}), iend())
	res := runStdin(t, input)
	if res.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", res.exitCode)
	}
	pr := decode(t, res.stdout)
	if pr.Valid {
		t.Fatalf("expected invalid, got %+v", pr)
	}
	// The chunk is structurally complete so it is still reported.
	found := false
	for _, c := range pr.Chunks {
		if c.Type == "IDA1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected the IDA1 chunk to be reported, got %+v", pr.Chunks)
	}
}

func TestIHDRWrongLength(t *testing.T) {
	input := concat(signature, chunk("IHDR", make([]byte, 10)), iend())
	res := runStdin(t, input)
	if res.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", res.exitCode)
	}
	pr := decode(t, res.stdout)
	if pr.Valid {
		t.Fatalf("expected invalid, got %+v", pr)
	}
	if len(pr.Errors) == 0 || !hasOffset(pr.Errors[0], 8) {
		t.Fatalf("expected first error at offset 8, got %+v", pr.Errors)
	}
}

func TestFirstChunkNotIHDR(t *testing.T) {
	input := concat(signature, chunk("IDAT", []byte{1}), iend())
	res := runStdin(t, input)
	if res.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", res.exitCode)
	}
	pr := decode(t, res.stdout)
	if pr.Valid {
		t.Fatalf("expected invalid, got %+v", pr)
	}
	if len(pr.Errors) == 0 || !hasOffset(pr.Errors[0], 8) {
		t.Fatalf("expected first error at offset 8, got %+v", pr.Errors)
	}
}

func TestLastChunkNotIEND(t *testing.T) {
	input := concat(signature, ihdr(), chunk("IDAT", []byte{1}))
	res := runStdin(t, input)
	if res.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", res.exitCode)
	}
	pr := decode(t, res.stdout)
	if pr.Valid {
		t.Fatalf("expected invalid, got %+v", pr)
	}
	if len(pr.Chunks) != 2 {
		t.Fatalf("expected 2 chunks, got %+v", pr.Chunks)
	}
}

func TestIENDWrongLength(t *testing.T) {
	input := concat(signature, ihdr(), chunk("IEND", []byte{1}))
	res := runStdin(t, input)
	if res.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2; stderr=%q", res.exitCode, res.stderr)
	}
	pr := decode(t, res.stdout)
	if pr.Valid {
		t.Fatalf("expected invalid, got %+v", pr)
	}
}

func TestTrailingBytesAfterIEND(t *testing.T) {
	input := concat(signature, ihdr(), iend(), []byte{0x00, 0x01, 0x02})
	res := runStdin(t, input)
	if res.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", res.exitCode)
	}
	pr := decode(t, res.stdout)
	if pr.Valid {
		t.Fatalf("expected invalid, got %+v", pr)
	}
	// IHDR and IEND parsed before the trailing junk must still be reported.
	if len(pr.Chunks) != 2 {
		t.Fatalf("expected 2 chunks, got %+v", pr.Chunks)
	}
}

func TestTrailingChunkAfterIEND(t *testing.T) {
	input := concat(signature, ihdr(), iend(), chunk("tEXt", []byte("x")))
	res := runStdin(t, input)
	if res.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", res.exitCode)
	}
	pr := decode(t, res.stdout)
	if pr.Valid {
		t.Fatalf("expected invalid, got %+v", pr)
	}
}

func TestMissingCRCBytes(t *testing.T) {
	// A chunk that declares a length matching the data present but has fewer
	// than 4 CRC bytes afterwards.
	bad := concat(be32(3), []byte("IDAT"), []byte{1, 2, 3}, []byte{0xAA}) // only 1 CRC byte
	input := concat(signature, ihdr(), bad)
	res := runStdin(t, input)
	if res.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", res.exitCode)
	}
	pr := decode(t, res.stdout)
	if pr.Valid {
		t.Fatalf("expected invalid, got %+v", pr)
	}
	if len(pr.Chunks) != 1 || pr.Chunks[0].Type != "IHDR" {
		t.Fatalf("expected only the IHDR chunk, got %+v", pr.Chunks)
	}
}

func TestOnlySignature(t *testing.T) {
	res := runStdin(t, signature)
	if res.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", res.exitCode)
	}
	pr := decode(t, res.stdout)
	if pr.Valid || !pr.SignatureValid {
		t.Fatalf("expected invalid but signature_valid true, got %+v", pr)
	}
	if len(pr.Chunks) != 0 {
		t.Fatalf("expected no chunks, got %+v", pr.Chunks)
	}
}

func TestOffsetsAreCorrect(t *testing.T) {
	input := concat(signature, ihdr(), chunk("IDAT", []byte{1, 2, 3, 4, 5}), iend())
	res := runStdin(t, input)
	pr := decode(t, res.stdout)
	if !pr.Valid {
		t.Fatalf("expected valid, got %+v", pr)
	}
	// IHDR at 8; IDAT at 8 + (4+4+13+4) = 33; IEND at 33 + (4+4+5+4) = 50.
	wantOffsets := []int{8, 33, 50}
	for i, want := range wantOffsets {
		if pr.Chunks[i].Offset != want {
			t.Fatalf("chunk %d offset = %d, want %d", i, pr.Chunks[i].Offset, want)
		}
	}
}

// --- usage / IO errors (exit 1) -------------------------------------------

func TestNoArguments(t *testing.T) {
	res := runArgs(t)
	if res.exitCode != 1 {
		t.Fatalf("exit code = %d, want 1", res.exitCode)
	}
	if len(res.stdout) != 0 {
		t.Fatalf("expected nothing on stdout for usage error, got %q", res.stdout)
	}
	if len(res.stderr) == 0 {
		t.Fatalf("expected a stderr diagnostic")
	}
}

func TestTooManyArguments(t *testing.T) {
	res := runArgs(t, "a", "b")
	if res.exitCode != 1 {
		t.Fatalf("exit code = %d, want 1", res.exitCode)
	}
	if len(res.stdout) != 0 {
		t.Fatalf("expected nothing on stdout, got %q", res.stdout)
	}
}

func TestMissingFile(t *testing.T) {
	res := runArgs(t, "/no/such/file/definitely-missing.png")
	if res.exitCode != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", res.exitCode, res.stderr)
	}
	if len(res.stdout) != 0 {
		t.Fatalf("expected nothing on stdout for I/O error, got %q", res.stdout)
	}
	if len(res.stderr) == 0 {
		t.Fatalf("expected a stderr diagnostic")
	}
}

func TestDirectoryArgument(t *testing.T) {
	dir := t.TempDir()
	res := runArgs(t, dir)
	if res.exitCode != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", res.exitCode, res.stderr)
	}
	if len(res.stdout) != 0 {
		t.Fatalf("expected nothing on stdout for a directory, got %q", res.stdout)
	}
}

// --- helpers ---------------------------------------------------------------

// hasOffset reports whether an error string begins with "offset <n>: ".
func hasOffset(errStr string, n int) bool {
	return len(errStr) >= len("offset : ") &&
		errStr[:len("offset ")] == "offset " &&
		fmt.Sprintf("offset %d: ", n) == errStr[:len(fmt.Sprintf("offset %d: ", n))]
}
