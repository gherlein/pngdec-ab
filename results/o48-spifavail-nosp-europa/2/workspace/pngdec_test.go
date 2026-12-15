package main_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// -----------------------------------------------------------------------------
// Subprocess harness
// -----------------------------------------------------------------------------

func binPath() string {
	if p := os.Getenv("PNGDEC_BIN"); p != "" {
		return p
	}
	return "./pngdec"
}

type runResult struct {
	stdout string
	stderr string
	code   int
}

// runBin executes the built binary with the given arguments and stdin, and
// returns its stdout, stderr and exit code. The binary is never built here.
func runBin(t *testing.T, stdin []byte, args ...string) runResult {
	t.Helper()
	cmd := exec.Command(binPath(), args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf

	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			t.Fatalf("failed to run %s: %v", binPath(), err)
		}
	}
	return runResult{stdout: outBuf.String(), stderr: errBuf.String(), code: code}
}

// runFile writes data to a temp file and runs the binary against that path.
func runFile(t *testing.T, data []byte) runResult {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "input.png")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("writing fixture: %v", err)
	}
	return runBin(t, nil, path)
}

// -----------------------------------------------------------------------------
// Fixture builders
// -----------------------------------------------------------------------------

var signature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

// chunk builds a well-formed chunk (length, type, data, correct CRC).
func chunk(typ string, data []byte) []byte {
	var b bytes.Buffer
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], uint32(len(data)))
	b.Write(l[:])
	b.WriteString(typ)
	b.Write(data)
	var c [4]byte
	binary.BigEndian.PutUint32(c[:], crcOf(typ, data))
	b.Write(c[:])
	return b.Bytes()
}

// chunkBadCRC builds a chunk whose stored CRC is wrong on purpose.
func chunkBadCRC(typ string, data []byte) []byte {
	b := chunk(typ, data)
	// Flip the last CRC byte.
	b[len(b)-1] ^= 0xFF
	return b
}

// rawChunk builds a chunk header with an explicitly declared length that need
// not match the data provided (used for truncation / oversize fixtures).
func rawChunk(declaredLen uint32, typ string, data []byte, crc []byte) []byte {
	var b bytes.Buffer
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], declaredLen)
	b.Write(l[:])
	b.WriteString(typ)
	b.Write(data)
	b.Write(crc)
	return b.Bytes()
}

func crcOf(typ string, data []byte) uint32 {
	h := crc32.NewIEEE()
	h.Write([]byte(typ))
	h.Write(data)
	return h.Sum32()
}

func crcHex(typ string, data []byte) string {
	return fmt.Sprintf("%08x", crcOf(typ, data))
}

func ihdr() []byte { return chunk("IHDR", make([]byte, 13)) }
func iend() []byte { return chunk("IEND", nil) }

func concat(parts ...[]byte) []byte {
	var b bytes.Buffer
	for _, p := range parts {
		b.Write(p)
	}
	return b.Bytes()
}

// -----------------------------------------------------------------------------
// Assertions
// -----------------------------------------------------------------------------

func wantCode(t *testing.T, r runResult, code int) {
	t.Helper()
	if r.code != code {
		t.Fatalf("exit code = %d, want %d\nstdout: %q\nstderr: %q", r.code, code, r.stdout, r.stderr)
	}
}

func wantStdout(t *testing.T, r runResult, want string) {
	t.Helper()
	if r.stdout != want {
		t.Fatalf("stdout mismatch\n got: %q\nwant: %q", r.stdout, want)
	}
}

// -----------------------------------------------------------------------------
// Well-formed cases
// -----------------------------------------------------------------------------

func TestMinimalValid(t *testing.T) {
	data := concat(signature, ihdr(), iend())
	r := runFile(t, data)
	wantCode(t, r, 0)
	if r.stderr != "" {
		t.Fatalf("expected empty stderr, got %q", r.stderr)
	}
	// Offsets: IHDR at 8, IEND at 8+25=33. size = 45.
	want := fmt.Sprintf(
		`{"valid":true,"size":%d,"signature_valid":true,`+
			`"chunks":[`+
			`{"type":"IHDR","offset":8,"length":13,"crc":"%s","crc_valid":true},`+
			`{"type":"IEND","offset":33,"length":0,"crc":"%s","crc_valid":true}`+
			`],"errors":[]}`+"\n",
		len(data), crcHex("IHDR", make([]byte, 13)), crcHex("IEND", nil),
	)
	wantStdout(t, r, want)
}

func TestCompactSingleLine(t *testing.T) {
	data := concat(signature, ihdr(), iend())
	r := runFile(t, data)
	wantCode(t, r, 0)
	if strings.Count(r.stdout, "\n") != 1 || !strings.HasSuffix(r.stdout, "\n") {
		t.Fatalf("output must be a single compact line + newline, got %q", r.stdout)
	}
	if strings.ContainsAny(strings.TrimRight(r.stdout, "\n"), " \t") {
		t.Fatalf("output must not contain spaces/tabs, got %q", r.stdout)
	}
}

func TestZeroLengthIDAT(t *testing.T) {
	data := concat(signature, ihdr(), chunk("IDAT", nil), iend())
	r := runFile(t, data)
	wantCode(t, r, 0)
	if !strings.Contains(r.stdout, `"valid":true`) {
		t.Fatalf("zero-length IDAT should be valid, got %q", r.stdout)
	}
	if !strings.Contains(r.stdout, `{"type":"IDAT","offset":33,"length":0,`) {
		t.Fatalf("missing IDAT chunk, got %q", r.stdout)
	}
}

func TestMultipleIDAT(t *testing.T) {
	data := concat(signature, ihdr(),
		chunk("IDAT", []byte("aaaa")),
		chunk("IDAT", []byte("bbbb")),
		iend())
	r := runFile(t, data)
	wantCode(t, r, 0)
	if strings.Count(r.stdout, `"type":"IDAT"`) != 2 {
		t.Fatalf("expected two IDAT chunks, got %q", r.stdout)
	}
}

func TestDataWithNUL(t *testing.T) {
	payload := []byte("key\x00value\x00more")
	data := concat(signature, ihdr(), chunk("tEXt", payload), iend())
	r := runFile(t, data)
	wantCode(t, r, 0)
	wantLen := fmt.Sprintf(`"type":"tEXt","offset":33,"length":%d`, len(payload))
	if !strings.Contains(r.stdout, wantLen) {
		t.Fatalf("length must reflect full declared length including NULs, got %q", r.stdout)
	}
}

func TestUnknownChunkType(t *testing.T) {
	data := concat(signature, ihdr(), chunk("abCd", []byte("x")), iend())
	r := runFile(t, data)
	wantCode(t, r, 0)
	if !strings.Contains(r.stdout, `"valid":true`) {
		t.Fatalf("unrecognised 4-letter chunk type should be valid, got %q", r.stdout)
	}
}

func TestStdinValid(t *testing.T) {
	data := concat(signature, ihdr(), iend())
	r := runBin(t, data, "-")
	wantCode(t, r, 0)
	if !strings.Contains(r.stdout, `"valid":true`) {
		t.Fatalf("stdin input should be valid, got %q", r.stdout)
	}
}

// -----------------------------------------------------------------------------
// Malformed cases (exit 2)
// -----------------------------------------------------------------------------

func TestZeroByteFile(t *testing.T) {
	r := runFile(t, []byte{})
	wantCode(t, r, 2)
	want := `{"valid":false,"size":0,"signature_valid":false,"chunks":[],"errors":["offset 0: invalid PNG signature"]}` + "\n"
	wantStdout(t, r, want)
	if !strings.Contains(r.stderr, "offset 0") {
		t.Fatalf("stderr must name offset 0, got %q", r.stderr)
	}
}

func TestBadSignature(t *testing.T) {
	bad := make([]byte, 8)
	copy(bad, signature)
	bad[0] = 0x00
	data := concat(bad, ihdr(), iend())
	r := runFile(t, data)
	wantCode(t, r, 2)
	if !strings.Contains(r.stdout, `"signature_valid":false`) {
		t.Fatalf("signature_valid should be false, got %q", r.stdout)
	}
	if !strings.Contains(r.stdout, `"chunks":[]`) {
		t.Fatalf("no chunks should be parsed with bad signature, got %q", r.stdout)
	}
	if !strings.Contains(r.stdout, "offset 0:") {
		t.Fatalf("error should be at offset 0, got %q", r.stdout)
	}
}

func TestCRCMismatchIncludesChunk(t *testing.T) {
	data := concat(signature, ihdr(), chunkBadCRC("IDAT", []byte("zzzz")), iend())
	r := runFile(t, data)
	wantCode(t, r, 2)
	if !strings.Contains(r.stdout, `"type":"IDAT","offset":33,"length":4,`) {
		t.Fatalf("CRC-mismatched chunk must still be included, got %q", r.stdout)
	}
	if !strings.Contains(r.stdout, `"crc_valid":false`) {
		t.Fatalf("expected crc_valid false, got %q", r.stdout)
	}
	if !strings.Contains(r.stdout, `"valid":false`) {
		t.Fatalf("CRC mismatch must make the file invalid, got %q", r.stdout)
	}
}

func TestOversizeLengthNoAlloc(t *testing.T) {
	// Declared length 0xFFFFFFFF with no data present: must be reported, not
	// allocated. The chunk is not included.
	bad := rawChunk(0xFFFFFFFF, "IDAT", nil, nil)
	data := concat(signature, ihdr(), bad)
	r := runFile(t, data)
	wantCode(t, r, 2)
	if !strings.Contains(r.stdout, `"valid":false`) {
		t.Fatalf("oversize length must be invalid, got %q", r.stdout)
	}
	if strings.Contains(r.stdout, `"type":"IDAT"`) {
		t.Fatalf("oversize chunk must not be included, got %q", r.stdout)
	}
	// IHDR (offset 8) parsed fine; the error is at the bad chunk offset 33.
	if !strings.Contains(r.stdout, `"offset 33:`) {
		t.Fatalf("expected error at offset 33, got %q", r.stdout)
	}
}

func TestTruncatedCRC(t *testing.T) {
	// A chunk declaring 4 data bytes but with only 2 CRC bytes present.
	bad := rawChunk(4, "IDAT", []byte("data"), []byte{0x00, 0x00})
	data := concat(signature, ihdr(), bad)
	r := runFile(t, data)
	wantCode(t, r, 2)
	if strings.Contains(r.stdout, `"type":"IDAT"`) {
		t.Fatalf("truncated chunk must not be included, got %q", r.stdout)
	}
}

func TestInvalidChunkType(t *testing.T) {
	// Type contains a digit -> not four ASCII letters.
	bad := chunk("IH0R", []byte("x"))
	data := concat(signature, bad, iend())
	r := runFile(t, data)
	wantCode(t, r, 2)
	if !strings.Contains(r.stdout, `"valid":false`) {
		t.Fatalf("invalid type must be invalid, got %q", r.stdout)
	}
	if strings.Contains(r.stdout, `"type":"IH0R"`) {
		t.Fatalf("invalid-type chunk must not be included, got %q", r.stdout)
	}
}

func TestFirstChunkNotIHDR(t *testing.T) {
	data := concat(signature, chunk("IDAT", []byte("x")), iend())
	r := runFile(t, data)
	wantCode(t, r, 2)
	if !strings.Contains(r.stdout, "first chunk must be IHDR") {
		t.Fatalf("expected first-chunk error, got %q", r.stdout)
	}
}

func TestIHDRWrongLength(t *testing.T) {
	data := concat(signature, chunk("IHDR", make([]byte, 12)), iend())
	r := runFile(t, data)
	wantCode(t, r, 2)
	if !strings.Contains(r.stdout, `"valid":false`) {
		t.Fatalf("IHDR with wrong length must be invalid, got %q", r.stdout)
	}
}

func TestMissingIEND(t *testing.T) {
	data := concat(signature, ihdr(), chunk("IDAT", []byte("x")))
	r := runFile(t, data)
	wantCode(t, r, 2)
	if !strings.Contains(r.stdout, "missing IEND") {
		t.Fatalf("expected missing-IEND error, got %q", r.stdout)
	}
	// Partial results: the chunks before the failure must be present.
	if strings.Count(r.stdout, `"type":`) != 2 {
		t.Fatalf("expected IHDR and IDAT in partial chunks, got %q", r.stdout)
	}
}

func TestIENDWrongLength(t *testing.T) {
	data := concat(signature, ihdr(), chunk("IEND", []byte("x")))
	r := runFile(t, data)
	wantCode(t, r, 2)
	if !strings.Contains(r.stdout, "IEND chunk must have length 0") {
		t.Fatalf("expected IEND-length error, got %q", r.stdout)
	}
}

func TestTrailingBytesAfterIEND(t *testing.T) {
	data := concat(signature, ihdr(), iend(), []byte{0xDE, 0xAD})
	r := runFile(t, data)
	wantCode(t, r, 2)
	if !strings.Contains(r.stdout, "bytes after IEND") {
		t.Fatalf("expected trailing-bytes error, got %q", r.stdout)
	}
	// Both real chunks parsed.
	if strings.Count(r.stdout, `"type":`) != 2 {
		t.Fatalf("expected IHDR and IEND present, got %q", r.stdout)
	}
}

// -----------------------------------------------------------------------------
// Usage / I/O errors (exit 1)
// -----------------------------------------------------------------------------

func TestNoArgs(t *testing.T) {
	r := runBin(t, nil)
	wantCode(t, r, 1)
	if r.stdout != "" {
		t.Fatalf("usage error must write nothing to stdout, got %q", r.stdout)
	}
	if r.stderr == "" {
		t.Fatalf("usage error must write a diagnostic to stderr")
	}
}

func TestTooManyArgs(t *testing.T) {
	r := runBin(t, nil, "a", "b")
	wantCode(t, r, 1)
	if r.stdout != "" {
		t.Fatalf("usage error must write nothing to stdout, got %q", r.stdout)
	}
}

func TestMissingFile(t *testing.T) {
	dir := t.TempDir()
	r := runBin(t, nil, filepath.Join(dir, "does-not-exist.png"))
	wantCode(t, r, 1)
	if r.stdout != "" {
		t.Fatalf("I/O error must write nothing to stdout, got %q", r.stdout)
	}
	if r.stderr == "" {
		t.Fatalf("I/O error must write a diagnostic to stderr")
	}
}

func TestDirectoryAsFile(t *testing.T) {
	dir := t.TempDir()
	r := runBin(t, nil, dir)
	wantCode(t, r, 1)
	if r.stdout != "" {
		t.Fatalf("reading a directory must write nothing to stdout, got %q", r.stdout)
	}
}
