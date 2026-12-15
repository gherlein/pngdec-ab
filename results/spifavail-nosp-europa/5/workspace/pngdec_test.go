package main_test

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var sig = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

func bin(t *testing.T) string {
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
	var b bytes.Buffer
	binary.Write(&b, binary.BigEndian, uint32(len(data)))
	b.WriteString(typ)
	b.Write(data)
	binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(typ), data...)))
	return b.Bytes()
}

func ihdr() []byte { return mkChunk("IHDR", make([]byte, 13)) }
func iend() []byte { return mkChunk("IEND", nil) }

func cat(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func minimal() []byte {
	return cat(sig, ihdr(), mkChunk("IDAT", []byte{1, 2, 3}), iend())
}

type chunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int64  `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type result struct {
	Valid          bool     `json:"valid"`
	Size           int      `json:"size"`
	SignatureValid bool     `json:"signature_valid"`
	Chunks         []chunk  `json:"chunks"`
	Errors         []string `json:"errors"`
}

type outcome struct {
	stdout, stderr string
	code           int
	res            result
}

func runArgs(t *testing.T, stdin []byte, args ...string) outcome {
	t.Helper()
	cmd := exec.Command(bin(t), args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return outcome{stdout: so.String(), stderr: se.String(), code: code}
}

var keyOrder = regexp.MustCompile(`^\{"valid":(true|false),"size":\d+,"signature_valid":(true|false),"chunks":\[.*\],"errors":\[.*\]\}\n$`)
var chunkRe = regexp.MustCompile(`\{"type":"[^"]*","offset":\d+,"length":\d+,"crc":"[0-9a-f]{8}","crc_valid":(true|false)\}`)
var errPrefix = regexp.MustCompile(`^offset (\d+): `)

// decode runs pngdec on data via stdin and validates the output contract.
func decode(t *testing.T, data []byte) outcome {
	t.Helper()
	o := runArgs(t, data, "-")
	if o.code != 0 && o.code != 2 {
		t.Fatalf("exit %d, stderr %q", o.code, o.stderr)
	}
	if !keyOrder.MatchString(o.stdout) {
		t.Fatalf("stdout does not match contract: %q", o.stdout)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(o.stdout)); err != nil || compact.String()+"\n" != o.stdout {
		t.Fatalf("stdout not compact JSON: %q", o.stdout)
	}
	dec := json.NewDecoder(strings.NewReader(o.stdout))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&o.res); err != nil {
		t.Fatalf("bad JSON %q: %v", o.stdout, err)
	}
	if o.res.Chunks == nil || o.res.Errors == nil {
		t.Fatalf("chunks/errors must be arrays: %q", o.stdout)
	}
	inner := o.stdout[strings.Index(o.stdout, `"chunks":[`)+10 : strings.Index(o.stdout, `],"errors"`)]
	if n := len(chunkRe.FindAllString(inner, -1)); n != len(o.res.Chunks) {
		t.Fatalf("chunk objects key order wrong: %q", inner)
	}
	for _, e := range o.res.Errors {
		if !errPrefix.MatchString(e) {
			t.Fatalf("error lacks offset prefix: %q", e)
		}
	}
	if o.res.Size != len(data) {
		t.Fatalf("size %d, want %d", o.res.Size, len(data))
	}
	if o.res.Valid != (len(o.res.Errors) == 0) {
		t.Fatalf("valid/errors inconsistent: %q", o.stdout)
	}
	if o.res.Valid {
		if o.code != 0 || o.stderr != "" {
			t.Fatalf("valid file: exit %d stderr %q", o.code, o.stderr)
		}
	} else if o.code != 2 {
		t.Fatalf("invalid file: exit %d", o.code)
	}
	return o
}

func expectValid(t *testing.T, data []byte) outcome {
	t.Helper()
	o := decode(t, data)
	if !o.res.Valid {
		t.Fatalf("expected valid, got %q", o.stdout)
	}
	return o
}

// expectInvalid checks exit 2 and that the first error and stderr name offset off.
func expectInvalid(t *testing.T, data []byte, off string) outcome {
	t.Helper()
	o := decode(t, data)
	if o.res.Valid {
		t.Fatalf("expected invalid, got %q", o.stdout)
	}
	m := errPrefix.FindStringSubmatch(o.res.Errors[0])
	if m[1] != off {
		t.Fatalf("first error offset %s, want %s: %v", m[1], off, o.res.Errors)
	}
	if !strings.Contains(o.stderr, off) {
		t.Fatalf("stderr %q does not name offset %s", o.stderr, off)
	}
	return o
}

func types(o outcome) string {
	var s []string
	for _, c := range o.res.Chunks {
		s = append(s, c.Type)
	}
	return strings.Join(s, ",")
}

func TestMinimalValid(t *testing.T) {
	data := minimal()
	o := expectValid(t, data)
	if !o.res.SignatureValid || types(o) != "IHDR,IDAT,IEND" {
		t.Fatalf("got %q", o.stdout)
	}
	want := []chunk{
		{"IHDR", 8, 13, "", true},
		{"IDAT", 33, 3, "", true},
		{"IEND", 48, 0, "ae426082", true},
	}
	for i, w := range want {
		g := o.res.Chunks[i]
		if g.Type != w.Type || g.Offset != w.Offset || g.Length != w.Length || !g.CRCValid {
			t.Errorf("chunk %d = %+v, want %+v", i, g, w)
		}
	}
	if o.res.Chunks[2].CRC != "ae426082" {
		t.Errorf("IEND crc %q", o.res.Chunks[2].CRC)
	}
}

func TestReadFromFileArgument(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.png")
	if err := os.WriteFile(p, minimal(), 0o644); err != nil {
		t.Fatal(err)
	}
	o := runArgs(t, nil, p)
	if o.code != 0 || !strings.HasPrefix(o.stdout, `{"valid":true,"size":60,`) {
		t.Fatalf("exit %d out %q err %q", o.code, o.stdout, o.stderr)
	}
}

func TestCRCFormatZeroPadded(t *testing.T) {
	// Find a payload whose CRC has a leading zero nibble.
	var c []byte
	for i := 0; ; i++ {
		c = mkChunk("tEXt", []byte{byte(i), byte(i >> 8)})
		if c[len(c)-4] < 0x10 {
			break
		}
	}
	o := expectValid(t, cat(sig, ihdr(), c, iend()))
	got := o.res.Chunks[1].CRC
	if len(got) != 8 || got[0] != '0' {
		t.Fatalf("crc %q not zero padded", got)
	}
}

func TestWellFormedEdgeCases(t *testing.T) {
	cases := map[string][]byte{
		"zero-length IDAT": cat(sig, ihdr(), mkChunk("IDAT", nil), iend()),
		"NUL in tEXt":      cat(sig, ihdr(), mkChunk("tEXt", []byte("key\x00val\x00\x00ue")), iend()),
		"multiple IDAT":    cat(sig, ihdr(), mkChunk("IDAT", []byte{1}), mkChunk("IDAT", []byte{2}), mkChunk("IDAT", nil), iend()),
		"unknown type":     cat(sig, ihdr(), mkChunk("zzZZ", []byte("x")), iend()),
		"no IDAT at all":   cat(sig, ihdr(), iend()),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) { expectValid(t, data) })
	}
	o := expectValid(t, cases["NUL in tEXt"])
	if o.res.Chunks[1].Length != 11 {
		t.Fatalf("tEXt length %d", o.res.Chunks[1].Length)
	}
}

func TestZeroByteFile(t *testing.T) {
	o := expectInvalid(t, nil, "0")
	if o.stdout != `{"valid":false,"size":0,"signature_valid":false,"chunks":[],"errors":[`+strings.TrimPrefix(o.stdout, `{"valid":false,"size":0,"signature_valid":false,"chunks":[],"errors":[`) {
		t.Fatalf("got %q", o.stdout)
	}
	p := filepath.Join(t.TempDir(), "empty.png")
	os.WriteFile(p, nil, 0o644)
	if f := runArgs(t, nil, p); f.code != 2 {
		t.Fatalf("empty file exit %d", f.code)
	}
}

func TestShortSignature(t *testing.T) {
	o := expectInvalid(t, sig[:5], "0")
	if o.res.SignatureValid || len(o.res.Chunks) != 0 {
		t.Fatalf("got %q", o.stdout)
	}
}

func TestBadSignatureKeepsChunks(t *testing.T) {
	data := minimal()
	data[1] = 'X'
	o := expectInvalid(t, data, "0")
	if o.res.SignatureValid || types(o) != "IHDR,IDAT,IEND" {
		t.Fatalf("got %q", o.stdout)
	}
}

func TestSignatureOnly(t *testing.T) {
	o := expectInvalid(t, sig, "8")
	if !o.res.SignatureValid || len(o.res.Chunks) != 0 {
		t.Fatalf("got %q", o.stdout)
	}
}

func TestHugeLengthNoAlloc(t *testing.T) {
	bad := []byte{0xFF, 0xFF, 0xFF, 0xFF, 'I', 'D', 'A', 'T', 1, 2, 3, 4}
	o := expectInvalid(t, cat(sig, ihdr(), bad), "33")
	if types(o) != "IHDR" {
		t.Fatalf("partial chunks wrong: %q", o.stdout)
	}
}

func TestLengthExceedsRemaining(t *testing.T) {
	c := mkChunk("IDAT", make([]byte, 10))
	o := expectInvalid(t, cat(sig, ihdr(), c[:15]), "33")
	if types(o) != "IHDR" {
		t.Fatalf("got %q", o.stdout)
	}
}

func TestMissingCRC(t *testing.T) {
	c := mkChunk("IDAT", []byte{1, 2})
	for cut := 1; cut <= 4; cut++ {
		o := expectInvalid(t, cat(sig, ihdr(), c[:len(c)-cut]), "33")
		if types(o) != "IHDR" {
			t.Fatalf("got %q", o.stdout)
		}
	}
}

func TestTruncatedHeader(t *testing.T) {
	o := expectInvalid(t, cat(sig, ihdr(), []byte{0, 0, 0}), "33")
	if types(o) != "IHDR" {
		t.Fatalf("got %q", o.stdout)
	}
}

func TestBadCRC(t *testing.T) {
	c := mkChunk("IDAT", []byte{9, 9})
	c[len(c)-1] ^= 0xFF
	o := expectInvalid(t, cat(sig, ihdr(), c, iend()), "33")
	if types(o) != "IHDR,IDAT,IEND" || o.res.Chunks[1].CRCValid || !o.res.Chunks[0].CRCValid {
		t.Fatalf("got %q", o.stdout)
	}
}

func TestBadChunkType(t *testing.T) {
	for _, typ := range []string{"ID1T", "ID T", "\x00DAT", "IDA\xff"} {
		o := expectInvalid(t, cat(sig, ihdr(), mkChunk(typ, []byte{1}), iend()), "33")
		if len(o.res.Chunks) != 3 {
			t.Fatalf("type %q: got %q", typ, o.stdout)
		}
	}
}

func TestFirstChunkNotIHDR(t *testing.T) {
	o := expectInvalid(t, cat(sig, mkChunk("IDAT", nil), iend()), "8")
	if types(o) != "IDAT,IEND" {
		t.Fatalf("got %q", o.stdout)
	}
}

func TestIHDRWrongLength(t *testing.T) {
	for _, n := range []int{0, 12, 14} {
		expectInvalid(t, cat(sig, mkChunk("IHDR", make([]byte, n)), iend()), "8")
	}
}

func TestMissingIEND(t *testing.T) {
	data := cat(sig, ihdr(), mkChunk("IDAT", nil))
	o := expectInvalid(t, data, "45")
	if types(o) != "IHDR,IDAT" {
		t.Fatalf("got %q", o.stdout)
	}
}

func TestIENDNonZeroLength(t *testing.T) {
	expectInvalid(t, cat(sig, ihdr(), mkChunk("IEND", []byte{0})), "33")
}

func TestTrailingBytesAfterIEND(t *testing.T) {
	o := expectInvalid(t, cat(minimal(), []byte{0}), "60")
	if types(o) != "IHDR,IDAT,IEND" {
		t.Fatalf("got %q", o.stdout)
	}
	expectInvalid(t, cat(minimal(), mkChunk("IDAT", nil)), "60")
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{{}, {"a", "b"}} {
		o := runArgs(t, nil, args...)
		if o.code != 1 || o.stdout != "" || o.stderr == "" {
			t.Fatalf("args %v: exit %d out %q err %q", args, o.code, o.stdout, o.stderr)
		}
	}
}

func TestIOErrors(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{filepath.Join(dir, "nope.png"), dir} {
		o := runArgs(t, nil, p)
		if o.code != 1 || o.stdout != "" || o.stderr == "" {
			t.Fatalf("%s: exit %d out %q err %q", p, o.code, o.stdout, o.stderr)
		}
	}
	if os.Geteuid() != 0 {
		p := filepath.Join(dir, "locked.png")
		os.WriteFile(p, minimal(), 0o000)
		if o := runArgs(t, nil, p); o.code != 1 || o.stdout != "" {
			t.Fatalf("unreadable: exit %d out %q", o.code, o.stdout)
		}
	}
}
