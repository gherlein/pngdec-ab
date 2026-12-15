package main_test

// Black-box acceptance suite. Per VISION.md "Test requirements":
//   - all fixtures are constructed in code as byte slices (no testdata/),
//   - the suite exercises the built binary as a subprocess via PNGDEC_BIN
//     (default ./pngdec),
//   - it never builds the binary, never imports the pngdec package, and never
//     calls its functions: everything is observed through stdout/stderr/exit code.

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var pngSignature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

func binPath() string {
	if b := os.Getenv("PNGDEC_BIN"); b != "" {
		return b
	}
	return "./pngdec"
}

// run executes the binary with the given stdin and args, returning stdout,
// stderr and the process exit code.
func run(t *testing.T, stdin []byte, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(binPath(), args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatalf("failed to run %s: %v", binPath(), err)
		}
	}
	return out.String(), errb.String(), code
}

// runStdin feeds the fixture on stdin (arg "-").
func runStdin(t *testing.T, data []byte) (string, string, int) {
	return run(t, data, "-")
}

// --- fixture builders ---

func mkChunk(typ string, data []byte) []byte {
	b := make([]byte, 0, 8+len(data)+4)
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], uint32(len(data)))
	b = append(b, l[:]...)
	b = append(b, []byte(typ)...)
	b = append(b, data...)
	crc := crc32.ChecksumIEEE(append([]byte(typ), data...))
	var c [4]byte
	binary.BigEndian.PutUint32(c[:], crc)
	b = append(b, c[:]...)
	return b
}

func mkChunkBadCRC(typ string, data []byte) []byte {
	b := mkChunk(typ, data)
	b[len(b)-1] ^= 0xFF
	return b
}

func mkChunkRawLen(declared uint32, typ string, data []byte) []byte {
	b := make([]byte, 0, 8+len(data)+4)
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], declared)
	b = append(b, l[:]...)
	b = append(b, []byte(typ)...)
	b = append(b, data...)
	crc := crc32.ChecksumIEEE(append([]byte(typ), data...))
	var c [4]byte
	binary.BigEndian.PutUint32(c[:], crc)
	b = append(b, c[:]...)
	return b
}

func assemble(chunks ...[]byte) []byte {
	out := append([]byte{}, pngSignature...)
	for _, c := range chunks {
		out = append(out, c...)
	}
	return out
}

func ihdr() []byte { return mkChunk("IHDR", make([]byte, 13)) }
func iend() []byte { return mkChunk("IEND", nil) }

// --- decoded-output helpers ---

type chunkOut struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int    `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}
type resultOut struct {
	Valid          bool       `json:"valid"`
	Size           int        `json:"size"`
	SignatureValid bool       `json:"signature_valid"`
	Chunks         []chunkOut `json:"chunks"`
	Errors         []string   `json:"errors"`
}

func decode(t *testing.T, stdout string) resultOut {
	t.Helper()
	if !strings.HasSuffix(stdout, "\n") {
		t.Fatalf("stdout must end with a newline: %q", stdout)
	}
	if strings.Count(stdout, "\n") != 1 {
		t.Fatalf("stdout must contain exactly one newline: %q", stdout)
	}
	var r resultOut
	if err := json.Unmarshal([]byte(stdout), &r); err != nil {
		t.Fatalf("stdout is not valid JSON (%v): %q", err, stdout)
	}
	return r
}

// --- tests ---

func TestValidMinimal(t *testing.T) {
	stdout, stderr, code := runStdin(t, assemble(ihdr(), iend()))
	if code != 0 {
		t.Fatalf("want exit 0, got %d (stderr=%q)", code, stderr)
	}
	// Exact top-level key order and compactness, plus independent IEND CRC anchor.
	if !strings.HasPrefix(stdout, `{"valid":true,"size":`) {
		t.Fatalf("bad key order/prefix: %q", stdout)
	}
	if !strings.Contains(stdout, `"signature_valid":true,"chunks":[{"type":"IHDR","offset":8,"length":13,"crc":"`) {
		t.Fatalf("bad chunk encoding: %q", stdout)
	}
	if !strings.Contains(stdout, `"crc":"ae426082","crc_valid":true}],"errors":[]}`) {
		t.Fatalf("bad IEND/errors encoding: %q", stdout)
	}
	r := decode(t, stdout)
	if !r.Valid || !r.SignatureValid || len(r.Chunks) != 2 || len(r.Errors) != 0 {
		t.Fatalf("unexpected result: %+v", r)
	}
}

func TestZeroByteStdin(t *testing.T) {
	stdout, stderr, code := runStdin(t, []byte{})
	if code != 2 {
		t.Fatalf("want exit 2, got %d", code)
	}
	r := decode(t, stdout)
	if r.Valid || r.SignatureValid || r.Size != 0 || len(r.Chunks) != 0 {
		t.Fatalf("unexpected: %+v", r)
	}
	if len(r.Errors) != 1 || !strings.HasPrefix(r.Errors[0], "offset 0: ") {
		t.Fatalf("want one error at offset 0: %v", r.Errors)
	}
	if strings.TrimSpace(stderr) == "" {
		t.Fatalf("want non-empty stderr for malformed")
	}
}

func TestZeroByteFile(t *testing.T) {
	// A readable, empty file is malformed (exit 2), NOT an I/O error (exit 1).
	f := filepath.Join(t.TempDir(), "empty.png")
	if err := os.WriteFile(f, []byte{}, 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, _, code := run(t, nil, f)
	if code != 2 {
		t.Fatalf("want exit 2 for empty file, got %d", code)
	}
	r := decode(t, stdout)
	if r.Size != 0 || r.SignatureValid {
		t.Fatalf("unexpected: %+v", r)
	}
}

func TestBadSignature(t *testing.T) {
	buf := append([]byte("notapng!"), ihdr()...)
	stdout, _, code := runStdin(t, buf)
	if code != 2 {
		t.Fatalf("want exit 2, got %d", code)
	}
	r := decode(t, stdout)
	if r.SignatureValid || len(r.Chunks) != 0 {
		t.Fatalf("unexpected: %+v", r)
	}
	if !strings.HasPrefix(r.Errors[0], "offset 0: ") {
		t.Fatalf("want error offset 0: %v", r.Errors)
	}
}

func TestTruncatedLength(t *testing.T) {
	buf := append(append([]byte{}, pngSignature...), 0x00, 0x00)
	stdout, _, code := runStdin(t, buf)
	if code != 2 {
		t.Fatalf("want exit 2, got %d", code)
	}
	r := decode(t, stdout)
	if len(r.Chunks) != 0 || !strings.HasPrefix(r.Errors[0], "offset 8: ") {
		t.Fatalf("unexpected: %+v", r)
	}
}

func TestBadCRC(t *testing.T) {
	stdout, _, code := runStdin(t, assemble(mkChunkBadCRC("IHDR", make([]byte, 13)), iend()))
	if code != 2 {
		t.Fatalf("want exit 2, got %d", code)
	}
	r := decode(t, stdout)
	if len(r.Chunks) != 2 {
		t.Fatalf("want 2 chunks (bad-CRC chunk still included), got %d", len(r.Chunks))
	}
	if r.Chunks[0].CRCValid {
		t.Fatalf("want IHDR crc_valid false")
	}
	if !r.Chunks[1].CRCValid {
		t.Fatalf("want IEND crc_valid true")
	}
}

func TestLengthExceedsNoAllocate(t *testing.T) {
	// 0xFFFFFFFF declared length must be reported, not allocated.
	buf := assemble(mkChunkRawLen(0xFFFFFFFF, "IHDR", []byte{1, 2, 3}))
	stdout, _, code := runStdin(t, buf)
	if code != 2 {
		t.Fatalf("want exit 2, got %d", code)
	}
	r := decode(t, stdout)
	if len(r.Chunks) != 0 || !strings.HasPrefix(r.Errors[0], "offset 8: ") {
		t.Fatalf("unexpected: %+v", r)
	}
}

func TestInvalidType(t *testing.T) {
	stdout, _, code := runStdin(t, assemble(mkChunk("IH0R", make([]byte, 13)), iend()))
	if code != 2 {
		t.Fatalf("want exit 2, got %d", code)
	}
	r := decode(t, stdout)
	if len(r.Chunks) != 0 || !strings.HasPrefix(r.Errors[0], "offset 8: ") {
		t.Fatalf("unexpected: %+v", r)
	}
}

func TestFirstNotIHDR(t *testing.T) {
	stdout, _, code := runStdin(t, assemble(mkChunk("tEXt", []byte("hi")), iend()))
	if code != 2 {
		t.Fatalf("want exit 2, got %d", code)
	}
	r := decode(t, stdout)
	if len(r.Chunks) != 2 || !strings.HasPrefix(r.Errors[0], "offset 8: ") {
		t.Fatalf("unexpected: %+v", r)
	}
}

func TestIHDRWrongLength(t *testing.T) {
	stdout, _, code := runStdin(t, assemble(mkChunk("IHDR", make([]byte, 10)), iend()))
	if code != 2 {
		t.Fatalf("want exit 2, got %d", code)
	}
	r := decode(t, stdout)
	if len(r.Chunks) != 2 || r.Chunks[0].Length != 10 {
		t.Fatalf("unexpected: %+v", r)
	}
}

func TestLastNotIEND(t *testing.T) {
	stdout, _, code := runStdin(t, assemble(ihdr()))
	if code != 2 {
		t.Fatalf("want exit 2, got %d", code)
	}
	r := decode(t, stdout)
	if len(r.Chunks) != 1 {
		t.Fatalf("want 1 chunk, got %d", len(r.Chunks))
	}
}

func TestTrailingAfterIEND(t *testing.T) {
	buf := append(assemble(ihdr(), iend()), 0x00)
	stdout, _, code := runStdin(t, buf)
	if code != 2 {
		t.Fatalf("want exit 2, got %d", code)
	}
	r := decode(t, stdout)
	if len(r.Chunks) != 2 {
		t.Fatalf("want 2 chunks, got %d", len(r.Chunks))
	}
	wantOff := 8 + len(ihdr()) + len(iend())
	prefix := "offset " + itoa(wantOff) + ": "
	if !strings.HasPrefix(r.Errors[0], prefix) {
		t.Fatalf("want error %q, got %v", prefix, r.Errors)
	}
}

func TestIENDNonzeroLength(t *testing.T) {
	stdout, _, code := runStdin(t, assemble(ihdr(), mkChunk("IEND", []byte("xyz"))))
	if code != 2 {
		t.Fatalf("want exit 2, got %d", code)
	}
	r := decode(t, stdout)
	if len(r.Chunks) != 2 || r.Chunks[1].Type != "IEND" {
		t.Fatalf("unexpected: %+v", r)
	}
}

func TestTruncatedCRC(t *testing.T) {
	bad := []byte{0x00, 0x00, 0x00, 0x04}
	bad = append(bad, []byte("tEXt")...)
	bad = append(bad, []byte("data")...)
	bad = append(bad, 0x00, 0x00) // only 2 CRC bytes
	stdout, _, code := runStdin(t, assemble(ihdr(), bad))
	if code != 2 {
		t.Fatalf("want exit 2, got %d", code)
	}
	r := decode(t, stdout)
	if len(r.Chunks) != 1 {
		t.Fatalf("want only IHDR included, got %d", len(r.Chunks))
	}
}

func TestZeroLengthIDAT(t *testing.T) {
	stdout, stderr, code := runStdin(t, assemble(ihdr(), mkChunk("IDAT", nil), iend()))
	if code != 0 {
		t.Fatalf("want exit 0, got %d (stderr=%q)", code, stderr)
	}
	r := decode(t, stdout)
	if !r.Valid || len(r.Chunks) != 3 || r.Chunks[1].Length != 0 {
		t.Fatalf("unexpected: %+v", r)
	}
}

func TestMultipleIDAT(t *testing.T) {
	stdout, _, code := runStdin(t, assemble(ihdr(), mkChunk("IDAT", []byte("a")), mkChunk("IDAT", []byte("b")), iend()))
	if code != 0 {
		t.Fatalf("want exit 0, got %d", code)
	}
	r := decode(t, stdout)
	if !r.Valid || len(r.Chunks) != 4 {
		t.Fatalf("unexpected: %+v", r)
	}
}

func TestUnknownType(t *testing.T) {
	stdout, _, code := runStdin(t, assemble(ihdr(), mkChunk("abCd", []byte("x")), iend()))
	if code != 0 {
		t.Fatalf("want exit 0, got %d", code)
	}
	r := decode(t, stdout)
	if !r.Valid || len(r.Chunks) != 3 || r.Chunks[1].Type != "abCd" {
		t.Fatalf("unexpected: %+v", r)
	}
}

func TestNulInData(t *testing.T) {
	data := []byte("key\x00value\x00more")
	stdout, _, code := runStdin(t, assemble(ihdr(), mkChunk("tEXt", data), iend()))
	if code != 0 {
		t.Fatalf("want exit 0, got %d", code)
	}
	r := decode(t, stdout)
	if !r.Valid || r.Chunks[1].Length != len(data) {
		t.Fatalf("want tEXt length %d: %+v", len(data), r)
	}
}

func TestNamedFileValid(t *testing.T) {
	f := filepath.Join(t.TempDir(), "ok.png")
	if err := os.WriteFile(f, assemble(ihdr(), iend()), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, _, code := run(t, nil, f)
	if code != 0 {
		t.Fatalf("want exit 0, got %d", code)
	}
	r := decode(t, stdout)
	if !r.Valid || len(r.Chunks) != 2 {
		t.Fatalf("unexpected: %+v", r)
	}
}

func TestNoArgs(t *testing.T) {
	stdout, stderr, code := run(t, nil)
	if code != 1 {
		t.Fatalf("want exit 1, got %d", code)
	}
	if stdout != "" {
		t.Fatalf("want empty stdout on usage error, got %q", stdout)
	}
	if strings.TrimSpace(stderr) == "" {
		t.Fatalf("want non-empty stderr")
	}
}

func TestTwoArgs(t *testing.T) {
	stdout, _, code := run(t, nil, "a", "b")
	if code != 1 {
		t.Fatalf("want exit 1, got %d", code)
	}
	if stdout != "" {
		t.Fatalf("want empty stdout, got %q", stdout)
	}
}

func TestMissingFile(t *testing.T) {
	stdout, stderr, code := run(t, nil, filepath.Join(t.TempDir(), "nope.png"))
	if code != 1 {
		t.Fatalf("want exit 1, got %d", code)
	}
	if stdout != "" {
		t.Fatalf("want empty stdout, got %q", stdout)
	}
	if strings.TrimSpace(stderr) == "" {
		t.Fatalf("want non-empty stderr")
	}
}

func TestDirectoryAsFile(t *testing.T) {
	d := t.TempDir()
	stdout, _, code := run(t, nil, d)
	if code != 1 {
		t.Fatalf("want exit 1 for directory, got %d", code)
	}
	if stdout != "" {
		t.Fatalf("want empty stdout, got %q", stdout)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
