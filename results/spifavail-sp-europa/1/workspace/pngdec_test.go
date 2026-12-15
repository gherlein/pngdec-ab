package main_test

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
)

var sig = []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}

func binPath(t *testing.T) string {
	t.Helper()
	p := os.Getenv("PNGDEC_BIN")
	if p == "" {
		p = "./pngdec"
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(abs); err != nil {
		t.Fatalf("binary not found at %s (run make build): %v", abs, err)
	}
	return abs
}

// mkChunk builds a chunk with a correct CRC.
func mkChunk(typ string, data []byte) []byte {
	var b []byte
	b = binary.BigEndian.AppendUint32(b, uint32(len(data)))
	b = append(b, typ...)
	b = append(b, data...)
	return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(append([]byte(typ), data...)))
}

func png(chunks ...[]byte) []byte {
	b := append([]byte{}, sig...)
	for _, c := range chunks {
		b = append(b, c...)
	}
	return b
}

func cat(parts ...[]byte) []byte {
	var b []byte
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}

func ihdr() []byte { return mkChunk("IHDR", make([]byte, 13)) }
func iend() []byte { return mkChunk("IEND", nil) }

func run(t *testing.T, args []string, stdin []byte) (string, string, int) {
	t.Helper()
	cmd := exec.Command(binPath(t), args...)
	cmd.Stdin = bytes.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("run: %v", err)
		}
		code = ee.ExitCode()
	}
	return out.String(), errb.String(), code
}

type chunkOut struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int64  `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type out struct {
	Valid          bool       `json:"valid"`
	Size           int        `json:"size"`
	SignatureValid bool       `json:"signature_valid"`
	Chunks         []chunkOut `json:"chunks"`
	Errors         []string   `json:"errors"`
}

func decode(t *testing.T, stdout string) out {
	t.Helper()
	if !strings.HasSuffix(stdout, "\n") || strings.Count(stdout, "\n") != 1 {
		t.Fatalf("stdout must be one line ending in newline: %q", stdout)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(strings.TrimSuffix(stdout, "\n"))); err != nil || compact.String()+"\n" != stdout {
		t.Fatalf("stdout not compact JSON: %q (%v)", stdout, err)
	}
	dec := json.NewDecoder(strings.NewReader(stdout))
	dec.DisallowUnknownFields()
	var o out
	if err := dec.Decode(&o); err != nil {
		t.Fatalf("bad json %q: %v", stdout, err)
	}
	if o.Chunks == nil || o.Errors == nil {
		t.Fatalf("chunks/errors must be arrays, not null: %q", stdout)
	}
	return o
}

// stdin runs the binary on data via "-".
func stdin(t *testing.T, data []byte) (out, string, int) {
	t.Helper()
	so, se, code := run(t, []string{"-"}, data)
	return decode(t, so), se, code
}

func TestMinimalValid(t *testing.T) {
	data := png(ihdr(), mkChunk("IDAT", []byte{1, 2, 3}), iend())
	so, se, code := run(t, []string{"-"}, data)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, se)
	}
	if se != "" {
		t.Fatalf("unexpected stderr %q", se)
	}
	want := `{"valid":true,"size":60,"signature_valid":true,"chunks":[` +
		`{"type":"IHDR","offset":8,"length":13,"crc":"` + crcHex(ihdr()) + `","crc_valid":true},` +
		`{"type":"IDAT","offset":33,"length":3,"crc":"` + crcHex(mkChunk("IDAT", []byte{1, 2, 3})) + `","crc_valid":true},` +
		`{"type":"IEND","offset":48,"length":0,"crc":"ae426082","crc_valid":true}` +
		`],"errors":[]}` + "\n"
	if so != want {
		t.Fatalf("stdout\n got %q\nwant %q", so, want)
	}
}

func crcHex(chunk []byte) string {
	c := chunk[len(chunk)-4:]
	const h = "0123456789abcdef"
	var s []byte
	for _, b := range c {
		s = append(s, h[b>>4], h[b&15])
	}
	return string(s)
}

// checkMalformed asserts exit 2, valid=false, first error at wantOff (in both
// JSON and stderr), and the listed chunk types in order.
func checkMalformed(t *testing.T, data []byte, wantOff int, wantTypes ...string) out {
	t.Helper()
	o, se, code := stdin(t, data)
	if code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if o.Valid {
		t.Fatal("valid=true, want false")
	}
	if o.Size != len(data) {
		t.Fatalf("size %d, want %d", o.Size, len(data))
	}
	if len(o.Errors) == 0 {
		t.Fatal("no errors reported")
	}
	for _, e := range o.Errors {
		var n int
		if _, err := fmt.Sscanf(e, "offset %d: ", &n); err != nil || !strings.HasPrefix(e, fmt.Sprintf("offset %d: ", n)) {
			t.Fatalf("error %q lacks offset prefix", e)
		}
	}
	prefix := fmt.Sprintf("offset %d: ", wantOff)
	if !strings.HasPrefix(o.Errors[0], prefix) {
		t.Fatalf("first error %q, want prefix %q (all: %q)", o.Errors[0], prefix, o.Errors)
	}
	if !strings.Contains(se, fmt.Sprintf("offset %d", wantOff)) {
		t.Fatalf("stderr %q does not name offset %d", se, wantOff)
	}
	var got []string
	for _, c := range o.Chunks {
		got = append(got, c.Type)
	}
	if strings.Join(got, ",") != strings.Join(wantTypes, ",") {
		t.Fatalf("chunks %v, want %v", got, wantTypes)
	}
	return o
}

func TestEmptyFile(t *testing.T) {
	o := checkMalformed(t, nil, 0)
	if o.SignatureValid || o.Size != 0 {
		t.Fatalf("got %+v", o)
	}
}

func TestShortSignature(t *testing.T) {
	o := checkMalformed(t, sig[:5], 0)
	if o.SignatureValid {
		t.Fatal("signature_valid true")
	}
}

func TestBadSignature(t *testing.T) {
	data := png(ihdr(), iend())
	data[1] = 'X'
	o := checkMalformed(t, data, 0, "IHDR", "IEND")
	if o.SignatureValid {
		t.Fatal("signature_valid true")
	}
	if len(o.Errors) != 1 {
		t.Fatalf("errors %q, want only the signature error", o.Errors)
	}
}

func TestCRCMismatch(t *testing.T) {
	bad := mkChunk("IDAT", []byte{1, 2, 3})
	bad[len(bad)-1] ^= 0xff
	o := checkMalformed(t, png(ihdr(), bad, iend()), 33, "IHDR", "IDAT", "IEND")
	if o.Chunks[1].CRCValid || !o.Chunks[0].CRCValid || !o.Chunks[2].CRCValid {
		t.Fatalf("crc_valid flags wrong: %+v", o.Chunks)
	}
	if o.Chunks[1].CRC != crcHex(bad) {
		t.Fatalf("crc %q want stored %q", o.Chunks[1].CRC, crcHex(bad))
	}
}

func TestHugeLength(t *testing.T) {
	c := cat([]byte{0xff, 0xff, 0xff, 0xff}, []byte("IDAT"), []byte{1, 2, 3, 4, 5, 6, 7, 8})
	checkMalformed(t, png(ihdr(), c), 33, "IHDR")
}

func TestLengthExceedsRemaining(t *testing.T) {
	c := mkChunk("IDAT", []byte{1, 2, 3, 4})
	binary.BigEndian.PutUint32(c, 100)
	checkMalformed(t, png(ihdr(), c), 33, "IHDR")
}

func TestTruncatedCRC(t *testing.T) {
	c := mkChunk("IDAT", []byte{1, 2, 3})
	checkMalformed(t, png(ihdr(), c[:len(c)-2]), 33, "IHDR")
}

func TestTruncatedHeader(t *testing.T) {
	checkMalformed(t, png(ihdr(), []byte{0, 0}), 33, "IHDR")
	checkMalformed(t, png(ihdr(), []byte{0, 0, 0, 0, 'I', 'D'}), 33, "IHDR")
}

func TestBadType(t *testing.T) {
	c := mkChunk("ID1T", []byte{1})
	checkMalformed(t, png(ihdr(), c, iend()), 33, "IHDR")
	c = mkChunk("ID\x00T", []byte{1})
	checkMalformed(t, png(ihdr(), c, iend()), 33, "IHDR")
}

func TestFirstNotIHDR(t *testing.T) {
	checkMalformed(t, png(mkChunk("IDAT", []byte{1}), ihdr(), iend()), 8, "IDAT", "IHDR", "IEND")
}

func TestIHDRWrongLength(t *testing.T) {
	checkMalformed(t, png(mkChunk("IHDR", make([]byte, 12)), iend()), 8, "IHDR", "IEND")
}

func TestNoChunks(t *testing.T) {
	checkMalformed(t, png(), 8)
}

func TestMissingIEND(t *testing.T) {
	data := png(ihdr(), mkChunk("IDAT", []byte{1}))
	checkMalformed(t, data, len(data), "IHDR", "IDAT")
}

func TestIENDNonZeroLength(t *testing.T) {
	checkMalformed(t, png(ihdr(), mkChunk("IEND", []byte{1})), 33, "IHDR", "IEND")
}

func TestTrailingBytes(t *testing.T) {
	data := png(ihdr(), iend())
	end := len(data)
	checkMalformed(t, cat(data, []byte{0}), end, "IHDR", "IEND")
	checkMalformed(t, cat(data, iend()), end, "IHDR", "IEND")
}

func checkIOError(t *testing.T, args []string) {
	t.Helper()
	so, se, code := run(t, args, nil)
	if code != 1 {
		t.Fatalf("args %q: exit %d, want 1", args, code)
	}
	if so != "" {
		t.Fatalf("args %q: stdout %q, want empty", args, so)
	}
	if strings.TrimSpace(se) == "" {
		t.Fatalf("args %q: no stderr diagnostic", args)
	}
}

func TestNoArgs(t *testing.T) { checkIOError(t, nil) }

func TestTooManyArgs(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ok.png")
	if err := os.WriteFile(p, png(ihdr(), iend()), 0o644); err != nil {
		t.Fatal(err)
	}
	checkIOError(t, []string{p, p})
}

func TestMissingFile(t *testing.T) {
	checkIOError(t, []string{filepath.Join(t.TempDir(), "nope.png")})
}

func TestDirectoryIsIOError(t *testing.T) {
	checkIOError(t, []string{t.TempDir()})
}

func TestReadsFile(t *testing.T) {
	data := png(ihdr(), iend())
	p := filepath.Join(t.TempDir(), "x.png")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	so, se, code := run(t, []string{p}, nil)
	if code != 0 || se != "" {
		t.Fatalf("exit %d stderr %q", code, se)
	}
	if o := decode(t, so); !o.Valid || o.Size != len(data) || len(o.Chunks) != 2 {
		t.Fatalf("got %+v", o)
	}
}

func TestEmptyFileOnDiskIsMalformed(t *testing.T) {
	p := filepath.Join(t.TempDir(), "empty.png")
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	so, _, code := run(t, []string{p}, nil)
	if code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if so != `{"valid":false,"size":0,"signature_valid":false,"chunks":[],"errors":["offset 0: empty input: missing PNG signature"]}`+"\n" {
		t.Fatalf("stdout %q", so)
	}
}

func checkValid(t *testing.T, data []byte) out {
	t.Helper()
	o, se, code := stdin(t, data)
	if code != 0 || !o.Valid || len(o.Errors) != 0 || se != "" {
		t.Fatalf("exit %d stderr %q out %+v", code, se, o)
	}
	return o
}

func TestNulDataAndZeroIDAT(t *testing.T) {
	text := []byte("Comment\x00hello\x00\x00world")
	o := checkValid(t, png(ihdr(), mkChunk("tEXt", text), mkChunk("IDAT", nil), iend()))
	if o.Chunks[1].Length != int64(len(text)) || o.Chunks[2].Length != 0 || o.Chunks[2].Type != "IDAT" {
		t.Fatalf("chunks %+v", o.Chunks)
	}
}

func TestMultipleIDATAndUnknownType(t *testing.T) {
	o := checkValid(t, png(ihdr(), mkChunk("IDAT", []byte{1}), mkChunk("IDAT", []byte{2}), mkChunk("zzZZ", []byte{3}), iend()))
	want := []int{8, 33, 46, 59, 72}
	for i, c := range o.Chunks {
		if c.Offset != want[i] {
			t.Fatalf("chunk %d offset %d want %d", i, c.Offset, want[i])
		}
	}
}

func TestCRCHexZeroPadded(t *testing.T) {
	// Find data whose CRC has a leading zero nibble.
	for i := 0; i < 100000; i++ {
		d := []byte{byte(i), byte(i >> 8), byte(i >> 16)}
		c := mkChunk("tEXt", d)
		h := crcHex(c)
		if h[0] != '0' {
			continue
		}
		o := checkValid(t, png(ihdr(), c, iend()))
		if o.Chunks[1].CRC != h || len(o.Chunks[1].CRC) != 8 {
			t.Fatalf("crc %q want %q", o.Chunks[1].CRC, h)
		}
		return
	}
	t.Fatal("no zero-prefixed CRC found")
}
