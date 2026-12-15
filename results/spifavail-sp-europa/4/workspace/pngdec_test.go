package main_test

// All tests drive the built binary as a subprocess (path from PNGDEC_BIN,
// default ./pngdec). Fixtures are built in code.

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var sig = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

func bin() string {
	if b := os.Getenv("PNGDEC_BIN"); b != "" {
		return b
	}
	return "./pngdec"
}

func run(t *testing.T, stdin []byte, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(bin(), args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("running %s: %v", bin(), err)
		}
		code = ee.ExitCode()
	}
	return out.String(), errb.String(), code
}

// runFile writes data to a temp file and runs the binary on it.
func runFile(t *testing.T, data []byte) (string, string, int) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "in.png")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return run(t, nil, p)
}

func rawChunk(length uint32, typ string, data []byte, crc uint32) []byte {
	b := make([]byte, 8, 12+len(data))
	binary.BigEndian.PutUint32(b, length)
	copy(b[4:], typ)
	b = append(b, data...)
	return binary.BigEndian.AppendUint32(b, crc)
}

func chunk(typ string, data []byte) []byte {
	return rawChunk(uint32(len(data)), typ, data, crc32.ChecksumIEEE(append([]byte(typ), data...)))
}

func ihdr() []byte {
	return chunk("IHDR", []byte{0, 0, 0, 1, 0, 0, 0, 1, 8, 2, 0, 0, 0})
}

func cat(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func goodPNG() []byte {
	return cat(sig, ihdr(), chunk("IDAT", []byte{1, 2, 3}), chunk("IEND", nil))
}

type jchunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int64  `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type jresult struct {
	Valid          bool     `json:"valid"`
	Size           int      `json:"size"`
	SignatureValid bool     `json:"signature_valid"`
	Chunks         []jchunk `json:"chunks"`
	Errors         []string `json:"errors"`
}

func decode(t *testing.T, out string) jresult {
	t.Helper()
	if !strings.HasSuffix(out, "\n") || strings.Count(out, "\n") != 1 {
		t.Fatalf("stdout must be one line ending in newline: %q", out)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(out[:len(out)-1])); err != nil || compact.String() != out[:len(out)-1] {
		t.Fatalf("stdout must be compact JSON: %q", out)
	}
	dec := json.NewDecoder(strings.NewReader(out))
	dec.DisallowUnknownFields()
	var r jresult
	if err := dec.Decode(&r); err != nil {
		t.Fatalf("bad JSON %q: %v", out, err)
	}
	if r.Chunks == nil || r.Errors == nil {
		t.Fatalf("chunks/errors must be arrays, not null: %q", out)
	}
	return r
}

// expectMalformed checks exit 2, valid=false, and that the first error and
// stderr name the given offset.
func expectMalformed(t *testing.T, data []byte, offset int) jresult {
	t.Helper()
	out, errOut, code := runFile(t, data)
	if code != 2 {
		t.Fatalf("exit %d, want 2; stdout=%q stderr=%q", code, out, errOut)
	}
	r := decode(t, out)
	if r.Valid {
		t.Fatalf("valid=true for malformed input: %q", out)
	}
	if r.Size != len(data) {
		t.Errorf("size=%d want %d", r.Size, len(data))
	}
	if len(r.Errors) == 0 {
		t.Fatalf("no errors: %q", out)
	}
	for _, e := range r.Errors {
		if !strings.HasPrefix(e, "offset ") {
			t.Errorf("error %q lacks offset prefix", e)
		}
	}
	want := fmt.Sprintf("offset %d: ", offset)
	if !strings.HasPrefix(r.Errors[0], want) {
		t.Errorf("first error %q, want prefix %q (all: %q)", r.Errors[0], want, r.Errors)
	}
	if !strings.Contains(errOut, fmt.Sprintf("offset %d", offset)) {
		t.Errorf("stderr %q does not name offset %d", errOut, offset)
	}
	return r
}

func expectValid(t *testing.T, data []byte) jresult {
	t.Helper()
	out, errOut, code := runFile(t, data)
	if code != 0 {
		t.Fatalf("exit %d, want 0; stdout=%q stderr=%q", code, out, errOut)
	}
	r := decode(t, out)
	if !r.Valid || !r.SignatureValid || len(r.Errors) != 0 || r.Size != len(data) {
		t.Fatalf("unexpected result: %q", out)
	}
	return r
}

func types(r jresult) string {
	var s []string
	for _, c := range r.Chunks {
		s = append(s, c.Type)
	}
	return strings.Join(s, ",")
}

func TestValidMinimalExactOutput(t *testing.T) {
	data := goodPNG()
	out, errOut, code := runFile(t, data)
	if code != 0 {
		t.Fatalf("exit %d stderr=%q", code, errOut)
	}
	ihdrCRC := crc32.ChecksumIEEE(append([]byte("IHDR"), 0, 0, 0, 1, 0, 0, 0, 1, 8, 2, 0, 0, 0))
	idatCRC := crc32.ChecksumIEEE([]byte{'I', 'D', 'A', 'T', 1, 2, 3})
	want := fmt.Sprintf(`{"valid":true,"size":%d,"signature_valid":true,"chunks":[`+
		`{"type":"IHDR","offset":8,"length":13,"crc":"%08x","crc_valid":true},`+
		`{"type":"IDAT","offset":33,"length":3,"crc":"%08x","crc_valid":true},`+
		`{"type":"IEND","offset":48,"length":0,"crc":"ae426082","crc_valid":true}],"errors":[]}`+"\n",
		len(data), ihdrCRC, idatCRC)
	if out != want {
		t.Fatalf("got  %s\nwant %s", out, want)
	}
}

func TestCRCZeroPaddedLowercase(t *testing.T) {
	// A chunk whose stored CRC is small must print as 8 zero-padded digits.
	data := cat(sig, ihdr(), rawChunk(0, "abCD", nil, 0xab), chunk("IEND", nil))
	r := expectMalformed(t, data, 33)
	if r.Chunks[1].CRC != "000000ab" || r.Chunks[1].CRCValid {
		t.Fatalf("got %+v", r.Chunks[1])
	}
}

func TestStdin(t *testing.T) {
	out, _, code := run(t, goodPNG(), "-")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if r := decode(t, out); !r.Valid || r.Size != len(goodPNG()) {
		t.Fatalf("%q", out)
	}
}

func TestStdinMalformed(t *testing.T) {
	out, _, code := run(t, []byte("hello"), "-")
	if code != 2 {
		t.Fatalf("exit %d", code)
	}
	if r := decode(t, out); r.Size != 5 || r.SignatureValid {
		t.Fatalf("%q", out)
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{{}, {"a", "b"}} {
		out, errOut, code := run(t, nil, args...)
		if code != 1 || out != "" || errOut == "" {
			t.Errorf("args %q: exit %d stdout %q stderr %q", args, code, out, errOut)
		}
	}
}

func TestMissingFile(t *testing.T) {
	out, errOut, code := run(t, nil, filepath.Join(t.TempDir(), "nope.png"))
	if code != 1 || out != "" || errOut == "" {
		t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
	}
}

func TestDirectoryIsIOError(t *testing.T) {
	out, errOut, code := run(t, nil, t.TempDir())
	if code != 1 || out != "" || errOut == "" {
		t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
	}
}

func TestEmptyFile(t *testing.T) {
	out, _, code := runFile(t, nil)
	if code != 2 {
		t.Fatalf("exit %d", code)
	}
	if !strings.HasPrefix(out, `{"valid":false,"size":0,"signature_valid":false,"chunks":[],"errors":["offset 0: `) {
		t.Fatalf("%q", out)
	}
	expectMalformed(t, nil, 0)
}

func TestShortFile(t *testing.T) {
	r := expectMalformed(t, sig[:3], 0)
	if r.SignatureValid || len(r.Chunks) != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestZeroLengthIDAT(t *testing.T) {
	r := expectValid(t, cat(sig, ihdr(), chunk("IDAT", nil), chunk("IEND", nil)))
	if r.Chunks[1].Length != 0 || r.Chunks[1].Type != "IDAT" {
		t.Fatalf("%+v", r.Chunks)
	}
}

func TestNULData(t *testing.T) {
	text := []byte("Comment\x00a\x00b\x00\x00c")
	r := expectValid(t, cat(sig, ihdr(), chunk("tEXt", text), chunk("IEND", nil)))
	if r.Chunks[1].Length != int64(len(text)) {
		t.Fatalf("length %d want %d", r.Chunks[1].Length, len(text))
	}
}

func TestMultipleIDAT(t *testing.T) {
	r := expectValid(t, cat(sig, ihdr(), chunk("IDAT", []byte{1}), chunk("IDAT", []byte{2, 3}),
		chunk("IDAT", []byte{4}), chunk("IEND", nil)))
	if types(r) != "IHDR,IDAT,IDAT,IDAT,IEND" {
		t.Fatal(types(r))
	}
	if r.Chunks[2].Offset != 33+13 || r.Chunks[3].Offset != 33+13+14 {
		t.Fatalf("offsets %+v", r.Chunks)
	}
}

func TestUnknownType(t *testing.T) {
	r := expectValid(t, cat(sig, ihdr(), chunk("zzZZ", []byte("x")), chunk("IEND", nil)))
	if types(r) != "IHDR,zzZZ,IEND" {
		t.Fatal(types(r))
	}
}

func TestBadCRC(t *testing.T) {
	bad := rawChunk(3, "IDAT", []byte{1, 2, 3}, 0xdeadbeef)
	r := expectMalformed(t, cat(sig, ihdr(), bad, chunk("IEND", nil)), 33)
	if types(r) != "IHDR,IDAT,IEND" {
		t.Fatal(types(r))
	}
	if r.Chunks[1].CRCValid || r.Chunks[1].CRC != "deadbeef" || !r.Chunks[0].CRCValid || !r.Chunks[2].CRCValid {
		t.Fatalf("%+v", r.Chunks)
	}
}

func TestHugeLength(t *testing.T) {
	data := cat(sig, ihdr(), rawChunk(0xFFFFFFFF, "IDAT", nil, 0))
	start := time.Now()
	r := expectMalformed(t, data, 33)
	if time.Since(start) > 5*time.Second {
		t.Fatal("too slow")
	}
	if types(r) != "IHDR" {
		t.Fatal(types(r))
	}
}

func TestLengthOneTooLong(t *testing.T) {
	// declared length 4 but only 3 data bytes + 4 crc bytes remain... still a
	// complete-looking chunk is impossible: length must fit before the CRC.
	c := chunk("IDAT", []byte{1, 2, 3})
	binary.BigEndian.PutUint32(c, 4)
	r := expectMalformed(t, cat(sig, ihdr(), c), 33)
	if types(r) != "IHDR" {
		t.Fatal(types(r))
	}
}

func TestBadType(t *testing.T) {
	r := expectMalformed(t, cat(sig, ihdr(), chunk("ID1T", []byte{1}), chunk("IEND", nil)), 33)
	if types(r) != "IHDR" {
		t.Fatal(types(r))
	}
}

func TestNonASCIIType(t *testing.T) {
	r := expectMalformed(t, cat(sig, ihdr(), chunk("ID\xc3T", []byte{1}), chunk("IEND", nil)), 33)
	if types(r) != "IHDR" {
		t.Fatal(types(r))
	}
}

func TestFirstNotIHDR(t *testing.T) {
	r := expectMalformed(t, cat(sig, chunk("IDAT", nil), ihdr(), chunk("IEND", nil)), 8)
	if types(r) != "IDAT,IHDR,IEND" {
		t.Fatal(types(r))
	}
}

func TestIHDRWrongLength(t *testing.T) {
	expectMalformed(t, cat(sig, chunk("IHDR", make([]byte, 12)), chunk("IEND", nil)), 8)
}

func TestMissingIEND(t *testing.T) {
	data := cat(sig, ihdr(), chunk("IDAT", []byte{1}))
	r := expectMalformed(t, data, len(data))
	if types(r) != "IHDR,IDAT" {
		t.Fatal(types(r))
	}
}

func TestSignatureOnly(t *testing.T) {
	r := expectMalformed(t, sig, 8)
	if !r.SignatureValid || len(r.Chunks) != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestIENDNonZeroLength(t *testing.T) {
	r := expectMalformed(t, cat(sig, ihdr(), chunk("IEND", []byte{0})), 33)
	if types(r) != "IHDR,IEND" {
		t.Fatal(types(r))
	}
}

func TestTrailingAfterIEND(t *testing.T) {
	base := cat(sig, ihdr(), chunk("IEND", nil))
	r := expectMalformed(t, cat(base, chunk("tEXt", []byte("x"))), len(base))
	if types(r) != "IHDR,IEND" {
		t.Fatal(types(r))
	}
	expectMalformed(t, cat(base, []byte{0}), len(base))
}

func TestTruncatedCRC(t *testing.T) {
	c := chunk("IDAT", []byte{1, 2})
	r := expectMalformed(t, cat(sig, ihdr(), c[:len(c)-1]), 33)
	if types(r) != "IHDR" {
		t.Fatal(types(r))
	}
}

func TestTruncatedHeader(t *testing.T) {
	r := expectMalformed(t, cat(sig, ihdr(), []byte{0, 0, 0, 0, 'I', 'E'}), 33)
	if types(r) != "IHDR" {
		t.Fatal(types(r))
	}
}

func TestBadSignatureStillParses(t *testing.T) {
	data := goodPNG()
	data[1] = 'X'
	r := expectMalformed(t, data, 0)
	if r.SignatureValid {
		t.Fatal("signature_valid should be false")
	}
	if types(r) != "IHDR,IDAT,IEND" || len(r.Errors) != 1 {
		t.Fatalf("%+v", r)
	}
}
