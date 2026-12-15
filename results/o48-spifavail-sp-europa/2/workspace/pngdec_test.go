package main_test

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var sig = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

// chunk builds a complete, structurally valid chunk with a correct CRC.
func chunk(typ string, data []byte) []byte {
	return chunkCRC(typ, data, crc32.ChecksumIEEE(append([]byte(typ), data...)))
}

// chunkCRC builds a chunk with an explicit stored CRC (for mismatch tests).
func chunkCRC(typ string, data []byte, crc uint32) []byte {
	var b bytes.Buffer
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], uint32(len(data)))
	b.Write(l[:])
	b.WriteString(typ)
	b.Write(data)
	var c [4]byte
	binary.BigEndian.PutUint32(c[:], crc)
	b.Write(c[:])
	return b.Bytes()
}

func cat(parts ...[]byte) []byte {
	var b []byte
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}

func binPath() string {
	if p := os.Getenv("PNGDEC_BIN"); p != "" {
		return p
	}
	return "./pngdec"
}

// runFile writes content to a temp file and runs the binary against it.
func runFile(t *testing.T, content []byte) (stdout, stderr string, code int) {
	t.Helper()
	f := filepath.Join(t.TempDir(), "in.png")
	if err := os.WriteFile(f, content, 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	return runArgs(t, nil, f)
}

// runArgs runs the binary with the given args and optional stdin.
func runArgs(t *testing.T, stdin []byte, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(binPath(), args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	code = 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("run %v: %v", args, err)
		}
		code = ee.ExitCode()
	}
	return out.String(), errb.String(), code
}

type jsonChunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int    `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type jsonResult struct {
	Valid          bool        `json:"valid"`
	Size           int         `json:"size"`
	SignatureValid bool        `json:"signature_valid"`
	Chunks         []jsonChunk `json:"chunks"`
	Errors         []string    `json:"errors"`
}

func parse(t *testing.T, stdout string) jsonResult {
	t.Helper()
	var r jsonResult
	if err := json.Unmarshal([]byte(stdout), &r); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\nstdout=%q", err, stdout)
	}
	return r
}

func ihdr13() []byte { return chunk("IHDR", make([]byte, 13)) }
func iend() []byte   { return chunk("IEND", nil) }

func wellFormed() []byte { return cat(sig, ihdr13(), iend()) }

func errOffset(t *testing.T, r jsonResult, want int) {
	t.Helper()
	if len(r.Errors) == 0 {
		t.Fatalf("expected an error at offset %d, got none", want)
	}
	prefix := fmt.Sprintf("offset %d: ", want)
	for _, e := range r.Errors {
		if strings.HasPrefix(e, prefix) {
			return
		}
	}
	t.Fatalf("no error with prefix %q; errors=%v", prefix, r.Errors)
}

// --- well-formed cases ---

func TestWellFormedExactJSON(t *testing.T) {
	stdout, stderr, code := runFile(t, wellFormed())
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, stderr)
	}
	ihdrCRC := crc32.ChecksumIEEE(append([]byte("IHDR"), make([]byte, 13)...))
	iendCRC := crc32.ChecksumIEEE([]byte("IEND"))
	want := fmt.Sprintf(`{"valid":true,"size":45,"signature_valid":true,`+
		`"chunks":[`+
		`{"type":"IHDR","offset":8,"length":13,"crc":"%08x","crc_valid":true},`+
		`{"type":"IEND","offset":33,"length":0,"crc":"%08x","crc_valid":true}`+
		`],"errors":[]}`+"\n", ihdrCRC, iendCRC)
	if stdout != want {
		t.Fatalf("stdout mismatch:\n got %q\nwant %q", stdout, want)
	}
	if stderr != "" {
		t.Fatalf("stderr should be empty, got %q", stderr)
	}
}

func TestWellFormedZeroLengthIDAT(t *testing.T) {
	stdout, _, code := runFile(t, cat(sig, ihdr13(), chunk("IDAT", nil), iend()))
	if code != 0 {
		t.Fatalf("exit=%d want 0", code)
	}
	r := parse(t, stdout)
	if !r.Valid || len(r.Chunks) != 3 || r.Chunks[1].Length != 0 {
		t.Fatalf("unexpected result: %+v", r)
	}
}

func TestWellFormedMultipleIDAT(t *testing.T) {
	_, _, code := runFile(t, cat(sig, ihdr13(), chunk("IDAT", []byte{1, 2}), chunk("IDAT", []byte{3, 4}), iend()))
	if code != 0 {
		t.Fatalf("exit=%d want 0", code)
	}
}

func TestWellFormedTextWithNUL(t *testing.T) {
	data := []byte("Key\x00value\x00more")
	stdout, _, code := runFile(t, cat(sig, ihdr13(), chunk("tEXt", data), iend()))
	if code != 0 {
		t.Fatalf("exit=%d want 0", code)
	}
	r := parse(t, stdout)
	if r.Chunks[1].Length != len(data) {
		t.Fatalf("tEXt length = %d, want %d (full declared length including NULs)", r.Chunks[1].Length, len(data))
	}
}

func TestWellFormedUnknownChunk(t *testing.T) {
	_, _, code := runFile(t, cat(sig, ihdr13(), chunk("tEST", []byte{9}), iend()))
	if code != 0 {
		t.Fatalf("exit=%d want 0 for unknown 4-letter chunk", code)
	}
}

func TestWellFormedViaStdin(t *testing.T) {
	stdout, _, code := runArgs(t, wellFormed(), "-")
	if code != 0 {
		t.Fatalf("exit=%d want 0", code)
	}
	if !parse(t, stdout).Valid {
		t.Fatalf("stdin well-formed should be valid")
	}
}

// --- malformed cases (exit 2) ---

func TestBadSignature(t *testing.T) {
	bad := append([]byte{0x00}, wellFormed()[1:]...)
	stdout, stderr, code := runFile(t, bad)
	if code != 2 {
		t.Fatalf("exit=%d want 2", code)
	}
	r := parse(t, stdout)
	if r.Valid || r.SignatureValid || len(r.Chunks) != 0 {
		t.Fatalf("unexpected: %+v", r)
	}
	errOffset(t, r, 0)
	if stderr == "" {
		t.Fatalf("stderr should carry a diagnostic")
	}
}

func TestZeroByteFile(t *testing.T) {
	stdout, stderr, code := runFile(t, []byte{})
	if code != 2 {
		t.Fatalf("exit=%d want 2", code)
	}
	r := parse(t, stdout)
	if r.Valid || r.Size != 0 || r.SignatureValid || len(r.Chunks) != 0 {
		t.Fatalf("unexpected: %+v", r)
	}
	errOffset(t, r, 0)
	if stderr == "" {
		t.Fatalf("stderr should carry a diagnostic")
	}
}

func TestShortSignature(t *testing.T) {
	stdout, _, code := runFile(t, sig[:3])
	if code != 2 {
		t.Fatalf("exit=%d want 2", code)
	}
	errOffset(t, parse(t, stdout), 0)
}

func TestTruncatedChunkHeader(t *testing.T) {
	// valid IHDR then 3 stray bytes (not enough for length+type)
	stdout, _, code := runFile(t, cat(sig, ihdr13(), []byte{0, 0, 0}))
	if code != 2 {
		t.Fatalf("exit=%d want 2", code)
	}
	r := parse(t, stdout)
	if len(r.Chunks) != 1 || r.Chunks[0].Type != "IHDR" {
		t.Fatalf("expected partial chunks [IHDR], got %+v", r.Chunks)
	}
	errOffset(t, r, 33)
}

func TestHugeDeclaredLength(t *testing.T) {
	// IHDR, then a chunk declaring 0xFFFFFFFF data with only the header present.
	header := []byte{0xFF, 0xFF, 0xFF, 0xFF, 'I', 'D', 'A', 'T'}
	stdout, _, code := runFile(t, cat(sig, ihdr13(), header))
	if code != 2 {
		t.Fatalf("exit=%d want 2", code)
	}
	r := parse(t, stdout)
	if len(r.Chunks) != 1 || r.Chunks[0].Type != "IHDR" {
		t.Fatalf("expected partial chunks [IHDR], got %+v", r.Chunks)
	}
	errOffset(t, r, 33)
}

func TestBadChunkType(t *testing.T) {
	stdout, _, code := runFile(t, cat(sig, ihdr13(), chunk("IHD1", []byte{1}), iend()))
	if code != 2 {
		t.Fatalf("exit=%d want 2", code)
	}
	r := parse(t, stdout)
	if len(r.Chunks) != 3 || r.Chunks[1].Type != "IHD1" {
		t.Fatalf("bad-type chunk should still be included: %+v", r.Chunks)
	}
	errOffset(t, r, 33)
}

func TestCRCMismatch(t *testing.T) {
	good := crc32.ChecksumIEEE(append([]byte("IDAT"), []byte{1, 2, 3}...))
	bad := chunkCRC("IDAT", []byte{1, 2, 3}, good+1)
	stdout, _, code := runFile(t, cat(sig, ihdr13(), bad, iend()))
	if code != 2 {
		t.Fatalf("exit=%d want 2", code)
	}
	r := parse(t, stdout)
	if len(r.Chunks) != 3 || r.Chunks[1].CRCValid {
		t.Fatalf("expected IDAT crc_valid=false: %+v", r.Chunks)
	}
	errOffset(t, r, 33)
}

func TestFirstChunkNotIHDR(t *testing.T) {
	stdout, _, code := runFile(t, cat(sig, chunk("gAMA", []byte{0, 0, 0, 1}), iend()))
	if code != 2 {
		t.Fatalf("exit=%d want 2", code)
	}
	errOffset(t, parse(t, stdout), 8)
}

func TestIHDRWrongLength(t *testing.T) {
	stdout, _, code := runFile(t, cat(sig, chunk("IHDR", make([]byte, 12)), iend()))
	if code != 2 {
		t.Fatalf("exit=%d want 2", code)
	}
	errOffset(t, parse(t, stdout), 8)
}

func TestMissingIEND(t *testing.T) {
	stdout, _, code := runFile(t, cat(sig, ihdr13()))
	if code != 2 {
		t.Fatalf("exit=%d want 2", code)
	}
	r := parse(t, stdout)
	if len(r.Chunks) != 1 || r.Chunks[0].Type != "IHDR" {
		t.Fatalf("expected [IHDR]: %+v", r.Chunks)
	}
	if r.Valid {
		t.Fatalf("missing IEND must be invalid")
	}
}

func TestIENDWrongLength(t *testing.T) {
	stdout, _, code := runFile(t, cat(sig, ihdr13(), chunk("IEND", []byte{0})))
	if code != 2 {
		t.Fatalf("exit=%d want 2", code)
	}
	errOffset(t, parse(t, stdout), 33)
}

func TestTrailingBytesAfterIEND(t *testing.T) {
	stdout, _, code := runFile(t, cat(sig, ihdr13(), iend(), []byte{0x00}))
	if code != 2 {
		t.Fatalf("exit=%d want 2", code)
	}
	r := parse(t, stdout)
	if len(r.Chunks) != 2 || r.Chunks[1].Type != "IEND" {
		t.Fatalf("expected [IHDR,IEND]: %+v", r.Chunks)
	}
	errOffset(t, r, 45)
}

// --- usage / IO errors (exit 1, nothing on stdout) ---

func TestUsageNoArgs(t *testing.T) {
	stdout, stderr, code := runArgs(t, nil)
	if code != 1 {
		t.Fatalf("exit=%d want 1", code)
	}
	if stdout != "" {
		t.Fatalf("stdout should be empty on usage error, got %q", stdout)
	}
	if stderr == "" {
		t.Fatalf("stderr should carry a diagnostic")
	}
}

func TestUsageTwoArgs(t *testing.T) {
	f := filepath.Join(t.TempDir(), "a.png")
	os.WriteFile(f, wellFormed(), 0o644)
	stdout, _, code := runArgs(t, nil, f, f)
	if code != 1 {
		t.Fatalf("exit=%d want 1", code)
	}
	if stdout != "" {
		t.Fatalf("stdout should be empty, got %q", stdout)
	}
}

func TestMissingFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope.png")
	stdout, stderr, code := runArgs(t, nil, missing)
	if code != 1 {
		t.Fatalf("exit=%d want 1", code)
	}
	if stdout != "" {
		t.Fatalf("stdout should be empty on IO error, got %q", stdout)
	}
	if stderr == "" {
		t.Fatalf("stderr should carry a diagnostic")
	}
}

func TestDirectoryArg(t *testing.T) {
	dir := t.TempDir()
	stdout, _, code := runArgs(t, nil, dir)
	if code != 1 {
		t.Fatalf("exit=%d want 1 for a directory arg", code)
	}
	if stdout != "" {
		t.Fatalf("stdout should be empty, got %q", stdout)
	}
}

// --- output format pins ---

func TestKeyOrderAndCompact(t *testing.T) {
	stdout, _, _ := runFile(t, wellFormed())
	if !strings.HasPrefix(stdout, `{"valid":`) {
		t.Fatalf("top-level JSON must start with \"valid\": got %q", stdout)
	}
	if !strings.Contains(stdout, `"chunks":[{"type":`) {
		t.Fatalf("chunk objects must start with \"type\": got %q", stdout)
	}
	if strings.ContainsAny(stdout[:len(stdout)-1], "\n") {
		t.Fatalf("JSON must be a single compact line")
	}
	if !strings.HasSuffix(stdout, "\n") {
		t.Fatalf("output must end with one newline")
	}
}
