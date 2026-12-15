package main_test

// Black-box subprocess tests. These never import or call pngdec's own
// functions; everything is observed through the built binary's stdout,
// stderr, and exit code. The binary path comes from PNGDEC_BIN (default
// ./pngdec). Fixtures are assembled in code as byte slices.

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"os"
	"os/exec"
	"strings"
	"testing"
)

var signature = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}

// mkChunk builds a well-formed chunk: 4-byte big-endian length, 4 type
// bytes, data, then the correct 4-byte big-endian CRC over type+data.
func mkChunk(typ string, data []byte) []byte {
	var b bytes.Buffer
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(data)))
	b.Write(lenBuf[:])
	b.WriteString(typ)
	b.Write(data)
	crc := crc32.ChecksumIEEE(append([]byte(typ), data...))
	var crcBuf [4]byte
	binary.BigEndian.PutUint32(crcBuf[:], crc)
	b.Write(crcBuf[:])
	return b.Bytes()
}

// crcHex returns the lowercase 8-hex-digit CRC of type+data.
func crcHex(typ string, data []byte) string {
	return fmt.Sprintf("%08x", crc32.ChecksumIEEE(append([]byte(typ), data...)))
}

// mkChunkRaw builds a chunk with an explicit declared length and CRC, so
// tests can force malformed values (wrong length, wrong CRC). typ is
// written as-is (may be fewer or more than 4 bytes, or non-letters).
func mkChunkRaw(length uint32, typ string, data []byte, crc uint32) []byte {
	var b bytes.Buffer
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], length)
	b.Write(lenBuf[:])
	b.WriteString(typ)
	b.Write(data)
	var crcBuf [4]byte
	binary.BigEndian.PutUint32(crcBuf[:], crc)
	b.Write(crcBuf[:])
	return b.Bytes()
}

// decodeReport parses the tool's stdout JSON into a generic structure for
// field-level assertions. This mirrors the output shape; it does not import
// the pngdec package.
type outChunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int    `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}
type outReport struct {
	Valid          bool       `json:"valid"`
	Size           int        `json:"size"`
	SignatureValid bool       `json:"signature_valid"`
	Chunks         []outChunk `json:"chunks"`
	Errors         []string   `json:"errors"`
}

func decode(t *testing.T, stdout string) outReport {
	t.Helper()
	var r outReport
	if err := json.Unmarshal([]byte(stdout), &r); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\nstdout=%q", err, stdout)
	}
	return r
}

func validPNG(chunks ...[]byte) []byte {
	out := append([]byte{}, signature...)
	for _, c := range chunks {
		out = append(out, c...)
	}
	return out
}

func binPath() string {
	if p := os.Getenv("PNGDEC_BIN"); p != "" {
		return p
	}
	return "./pngdec"
}

// run executes the binary with args, feeding stdin, and returns stdout,
// stderr, and the process exit code.
func run(t *testing.T, args []string, stdin []byte) (string, string, int) {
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
			t.Fatalf("failed to run binary %q: %v", binPath(), err)
		}
	}
	return out.String(), errb.String(), code
}

func TestValidMinimalExactJSON(t *testing.T) {
	ihdrData := make([]byte, 13)
	input := append([]byte{}, signature...)
	input = append(input, mkChunk("IHDR", ihdrData)...)
	iendOffset := len(input)
	input = append(input, mkChunk("IEND", nil)...)
	size := len(input)

	want := fmt.Sprintf(
		`{"valid":true,"size":%d,"signature_valid":true,`+
			`"chunks":[`+
			`{"type":"IHDR","offset":8,"length":13,"crc":"%s","crc_valid":true},`+
			`{"type":"IEND","offset":%d,"length":0,"crc":"%s","crc_valid":true}`+
			`],"errors":[]}`+"\n",
		size, crcHex("IHDR", ihdrData), iendOffset, crcHex("IEND", nil),
	)

	stdout, stderr, code := run(t, []string{"-"}, input)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	if stdout != want {
		t.Errorf("stdout mismatch\n got: %q\nwant: %q", stdout, want)
	}
}

func TestZeroLengthIDAT(t *testing.T) {
	input := validPNG(
		mkChunk("IHDR", make([]byte, 13)),
		mkChunk("IDAT", nil),
		mkChunk("IEND", nil),
	)
	stdout, _, code := run(t, []string{"-"}, input)
	if code != 0 {
		t.Fatalf("exit=%d want 0; stdout=%q", code, stdout)
	}
	r := decode(t, stdout)
	if !r.Valid || len(r.Chunks) != 3 {
		t.Fatalf("got valid=%v chunks=%d; want valid=true, 3 chunks", r.Valid, len(r.Chunks))
	}
	if r.Chunks[1].Type != "IDAT" || r.Chunks[1].Length != 0 {
		t.Errorf("IDAT chunk = %+v; want type IDAT length 0", r.Chunks[1])
	}
}

func TestMultipleIDAT(t *testing.T) {
	input := validPNG(
		mkChunk("IHDR", make([]byte, 13)),
		mkChunk("IDAT", []byte("aaa")),
		mkChunk("IDAT", []byte("bbbb")),
		mkChunk("IEND", nil),
	)
	stdout, _, code := run(t, []string{"-"}, input)
	if code != 0 {
		t.Fatalf("exit=%d want 0; stdout=%q", code, stdout)
	}
	r := decode(t, stdout)
	want := []string{"IHDR", "IDAT", "IDAT", "IEND"}
	if len(r.Chunks) != len(want) {
		t.Fatalf("chunks=%d want %d", len(r.Chunks), len(want))
	}
	for i, w := range want {
		if r.Chunks[i].Type != w {
			t.Errorf("chunk %d type=%q want %q", i, r.Chunks[i].Type, w)
		}
	}
	if !r.Valid {
		t.Errorf("valid=false want true; errors=%v", r.Errors)
	}
}

func TestUnknownChunkType(t *testing.T) {
	input := validPNG(
		mkChunk("IHDR", make([]byte, 13)),
		mkChunk("abCd", []byte("payload")),
		mkChunk("IEND", nil),
	)
	stdout, _, code := run(t, []string{"-"}, input)
	if code != 0 {
		t.Fatalf("exit=%d want 0; stdout=%q", code, stdout)
	}
	r := decode(t, stdout)
	if !r.Valid {
		t.Errorf("valid=false want true; errors=%v", r.Errors)
	}
	if r.Chunks[1].Type != "abCd" {
		t.Errorf("unknown chunk type=%q want abCd", r.Chunks[1].Type)
	}
}

func TestTextChunkWithNUL(t *testing.T) {
	payload := []byte("k\x00value")
	input := validPNG(
		mkChunk("IHDR", make([]byte, 13)),
		mkChunk("tEXt", payload),
		mkChunk("IEND", nil),
	)
	stdout, _, code := run(t, []string{"-"}, input)
	if code != 0 {
		t.Fatalf("exit=%d want 0; stdout=%q", code, stdout)
	}
	r := decode(t, stdout)
	if !r.Valid {
		t.Errorf("valid=false want true; errors=%v", r.Errors)
	}
	if r.Chunks[1].Type != "tEXt" || r.Chunks[1].Length != len(payload) {
		t.Errorf("tEXt chunk=%+v; want type tEXt length %d", r.Chunks[1], len(payload))
	}
}

// assertMalformed checks the common contract for a read-but-malformed file.
func assertMalformed(t *testing.T, stdout, stderr string, code int, wantOffset int) outReport {
	t.Helper()
	if code != 2 {
		t.Fatalf("exit=%d want 2; stdout=%q stderr=%q", code, stdout, stderr)
	}
	r := decode(t, stdout)
	if r.Valid {
		t.Errorf("valid=true want false")
	}
	if len(r.Errors) == 0 {
		t.Fatalf("errors empty; want at least one")
	}
	wantPrefix := fmt.Sprintf("offset %d: ", wantOffset)
	if !strings.HasPrefix(r.Errors[0], wantPrefix) {
		t.Errorf("errors[0]=%q; want prefix %q", r.Errors[0], wantPrefix)
	}
	if !strings.Contains(stderr, fmt.Sprintf("%d", wantOffset)) {
		t.Errorf("stderr=%q; want it to name offset %d", stderr, wantOffset)
	}
	return r
}

func TestBadSignatureExactJSON(t *testing.T) {
	input := append([]byte("NOTAPNG!"), mkChunk("IHDR", make([]byte, 13))...)
	stdout, stderr, code := run(t, []string{"-"}, input)
	r := assertMalformed(t, stdout, stderr, code, 0)
	if r.SignatureValid {
		t.Errorf("signature_valid=true want false")
	}
	if r.Size != len(input) {
		t.Errorf("size=%d want %d", r.Size, len(input))
	}
	if len(r.Chunks) != 0 {
		t.Errorf("chunks=%d want 0 (nothing parsed with a bad signature)", len(r.Chunks))
	}
}

func TestEmptyInputExactJSON(t *testing.T) {
	stdout, stderr, code := run(t, []string{"-"}, []byte{})
	r := assertMalformed(t, stdout, stderr, code, 0)
	if r.SignatureValid {
		t.Errorf("signature_valid=true want false")
	}
	if r.Size != 0 {
		t.Errorf("size=%d want 0", r.Size)
	}
	if len(r.Chunks) != 0 {
		t.Errorf("chunks=%d want 0", len(r.Chunks))
	}
	want := `{"valid":false,"size":0,"signature_valid":false,"chunks":[],"errors":[`
	if !strings.HasPrefix(stdout, want) {
		t.Errorf("stdout=%q; want prefix %q", stdout, want)
	}
	if !strings.HasSuffix(stdout, "]}\n") {
		t.Errorf("stdout=%q; want it to end with ]}\\n", stdout)
	}
}

func TestCRCMismatch(t *testing.T) {
	idatData := []byte("data")
	good := crc32.ChecksumIEEE(append([]byte("IDAT"), idatData...))
	input := validPNG(
		mkChunk("IHDR", make([]byte, 13)),
		mkChunkRaw(uint32(len(idatData)), "IDAT", idatData, good^0xffffffff),
		mkChunk("IEND", nil),
	)
	idatOffset := 8 + 25 // sig + IHDR(4+4+13+4)
	stdout, stderr, code := run(t, []string{"-"}, input)
	r := assertMalformed(t, stdout, stderr, code, idatOffset)
	if len(r.Chunks) != 3 {
		t.Fatalf("chunks=%d want 3 (bad-CRC chunk still parses structurally)", len(r.Chunks))
	}
	if r.Chunks[1].Type != "IDAT" || r.Chunks[1].CRCValid {
		t.Errorf("IDAT chunk=%+v; want type IDAT crc_valid=false", r.Chunks[1])
	}
	if len(r.Errors) != 1 {
		t.Errorf("errors=%v; want exactly one (the CRC mismatch)", r.Errors)
	}
}

func TestAbsurdLength(t *testing.T) {
	input := validPNG(
		mkChunk("IHDR", make([]byte, 13)),
		mkChunkRaw(0xFFFFFFFF, "IDAT", nil, 0),
		mkChunk("IEND", nil),
	)
	idatOffset := 8 + 25
	stdout, stderr, code := run(t, []string{"-"}, input)
	r := assertMalformed(t, stdout, stderr, code, idatOffset)
	if len(r.Chunks) != 1 || r.Chunks[0].Type != "IHDR" {
		t.Errorf("chunks=%+v; want only [IHDR] (absurd-length chunk excluded)", r.Chunks)
	}
}

func TestTruncatedLength(t *testing.T) {
	input := validPNG(mkChunk("IHDR", make([]byte, 13)))
	input = append(input, 0x00, 0x00) // 2 stray bytes: cannot read a 4-byte length
	strayOffset := 8 + 25
	stdout, stderr, code := run(t, []string{"-"}, input)
	r := assertMalformed(t, stdout, stderr, code, strayOffset)
	if len(r.Chunks) != 1 || r.Chunks[0].Type != "IHDR" {
		t.Errorf("chunks=%+v; want only [IHDR]", r.Chunks)
	}
}

func TestTruncatedType(t *testing.T) {
	input := validPNG(mkChunk("IHDR", make([]byte, 13)))
	input = append(input, 0x00, 0x00, 0x00, 0x00) // length=0
	input = append(input, 'I', 'D')               // only 2 of 4 type bytes
	chunkOffset := 8 + 25
	stdout, stderr, code := run(t, []string{"-"}, input)
	r := assertMalformed(t, stdout, stderr, code, chunkOffset)
	if len(r.Chunks) != 1 {
		t.Errorf("chunks=%+v; want only [IHDR]", r.Chunks)
	}
}

func TestTruncatedCRC(t *testing.T) {
	input := validPNG(mkChunk("IHDR", make([]byte, 13)))
	// length=4, type IDAT, 4 data bytes, but only 2 CRC bytes
	input = append(input, 0x00, 0x00, 0x00, 0x04)
	input = append(input, 'I', 'D', 'A', 'T')
	input = append(input, 'd', 'a', 't', 'a')
	input = append(input, 0x00, 0x00)
	chunkOffset := 8 + 25
	stdout, stderr, code := run(t, []string{"-"}, input)
	r := assertMalformed(t, stdout, stderr, code, chunkOffset)
	if len(r.Chunks) != 1 {
		t.Errorf("chunks=%+v; want only [IHDR] (chunk with missing CRC excluded)", r.Chunks)
	}
}

func TestInvalidType(t *testing.T) {
	crc := crc32.ChecksumIEEE([]byte("ab1d"))
	input := validPNG(
		mkChunk("IHDR", make([]byte, 13)),
		mkChunkRaw(0, "ab1d", nil, crc), // '1' is not an ASCII letter
		mkChunk("IEND", nil),
	)
	chunkOffset := 8 + 25
	stdout, stderr, code := run(t, []string{"-"}, input)
	r := assertMalformed(t, stdout, stderr, code, chunkOffset)
	if len(r.Chunks) != 1 || r.Chunks[0].Type != "IHDR" {
		t.Errorf("chunks=%+v; want only [IHDR] (invalid-type chunk excluded)", r.Chunks)
	}
}

func TestFirstNotIHDR(t *testing.T) {
	input := validPNG(
		mkChunk("IDAT", []byte("x")),
		mkChunk("IEND", nil),
	)
	stdout, stderr, code := run(t, []string{"-"}, input)
	assertMalformed(t, stdout, stderr, code, 8)
}

func TestIHDRWrongLength(t *testing.T) {
	input := validPNG(
		mkChunk("IHDR", make([]byte, 12)), // length 12, not 13
		mkChunk("IEND", nil),
	)
	stdout, stderr, code := run(t, []string{"-"}, input)
	assertMalformed(t, stdout, stderr, code, 8)
}

func TestLastNotIEND(t *testing.T) {
	input := validPNG(
		mkChunk("IHDR", make([]byte, 13)),
		mkChunk("IDAT", []byte("x")),
	)
	idatOffset := 8 + 25
	stdout, stderr, code := run(t, []string{"-"}, input)
	assertMalformed(t, stdout, stderr, code, idatOffset)
}

func TestIENDWrongLength(t *testing.T) {
	input := validPNG(
		mkChunk("IHDR", make([]byte, 13)),
		mkChunk("IEND", []byte("x")), // length 1, not 0
	)
	iendOffset := 8 + 25
	stdout, stderr, code := run(t, []string{"-"}, input)
	assertMalformed(t, stdout, stderr, code, iendOffset)
}

func TestTrailingAfterIEND(t *testing.T) {
	input := validPNG(
		mkChunk("IHDR", make([]byte, 13)),
		mkChunk("IEND", nil),
	)
	trailingOffset := len(input)
	input = append(input, 'X', 'X')
	stdout, stderr, code := run(t, []string{"-"}, input)
	assertMalformed(t, stdout, stderr, code, trailingOffset)
}

func TestNoArgs(t *testing.T) {
	stdout, stderr, code := run(t, nil, nil)
	if code != 1 {
		t.Fatalf("exit=%d want 1", code)
	}
	if stdout != "" {
		t.Errorf("stdout=%q want empty on usage error", stdout)
	}
	if stderr == "" {
		t.Errorf("stderr empty; want a diagnostic")
	}
}

func TestTwoArgs(t *testing.T) {
	stdout, stderr, code := run(t, []string{"a", "b"}, nil)
	if code != 1 {
		t.Fatalf("exit=%d want 1", code)
	}
	if stdout != "" {
		t.Errorf("stdout=%q want empty on usage error", stdout)
	}
	if stderr == "" {
		t.Errorf("stderr empty; want a diagnostic")
	}
}

func TestMissingFile(t *testing.T) {
	path := t.TempDir() + "/does-not-exist.png"
	stdout, stderr, code := run(t, []string{path}, nil)
	if code != 1 {
		t.Fatalf("exit=%d want 1", code)
	}
	if stdout != "" {
		t.Errorf("stdout=%q want empty on I/O error", stdout)
	}
	if stderr == "" {
		t.Errorf("stderr empty; want a diagnostic")
	}
}

func TestDirectoryArg(t *testing.T) {
	dir := t.TempDir()
	stdout, stderr, code := run(t, []string{dir}, nil)
	if code != 1 {
		t.Fatalf("exit=%d want 1", code)
	}
	if stdout != "" {
		t.Errorf("stdout=%q want empty on I/O error", stdout)
	}
	if stderr == "" {
		t.Errorf("stderr empty; want a diagnostic")
	}
}

func TestValidFilePath(t *testing.T) {
	ihdrData := make([]byte, 13)
	input := validPNG(mkChunk("IHDR", ihdrData), mkChunk("IEND", nil))
	path := t.TempDir() + "/ok.png"
	if err := os.WriteFile(path, input, 0o644); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	stdout, stderr, code := run(t, []string{path}, nil)
	if code != 0 {
		t.Fatalf("exit=%d want 0; stderr=%q", code, stderr)
	}
	r := decode(t, stdout)
	if !r.Valid || len(r.Chunks) != 2 || r.Size != len(input) {
		t.Errorf("got valid=%v chunks=%d size=%d; want valid=true 2 chunks size=%d",
			r.Valid, len(r.Chunks), r.Size, len(input))
	}
}
