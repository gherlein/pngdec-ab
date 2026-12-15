package main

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
	"strconv"
	"strings"
	"testing"
)

// These tests drive the built binary as a subprocess only (PNGDEC_BIN,
// default ./pngdec). They never call package functions.

var sig = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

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

func chunk(typ string, data []byte) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.BigEndian, uint32(len(data)))
	b.WriteString(typ)
	b.Write(data)
	binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(typ), data...)))
	return b.Bytes()
}

func ihdr() []byte {
	d := make([]byte, 13)
	binary.BigEndian.PutUint32(d[0:], 1)
	binary.BigEndian.PutUint32(d[4:], 1)
	d[8], d[9] = 8, 0
	return chunk("IHDR", d)
}

func iend() []byte { return chunk("IEND", nil) }

func cat(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func minimal() []byte {
	return cat(sig, ihdr(), chunk("IDAT", []byte{0x78, 0x9c, 0x63, 0x00, 0x00}), iend())
}

type chunkOut struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int64  `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type report struct {
	Valid          bool       `json:"valid"`
	Size           int        `json:"size"`
	SignatureValid bool       `json:"signature_valid"`
	Chunks         []chunkOut `json:"chunks"`
	Errors         []string   `json:"errors"`
}

type result struct {
	stdout, stderr string
	code           int
	rep            report
}

func runBin(t *testing.T, stdin []byte, args ...string) result {
	t.Helper()
	cmd := exec.Command(binPath(t), args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("run: %v", err)
		}
		code = ee.ExitCode()
	}
	return result{stdout: so.String(), stderr: se.String(), code: code}
}

// runData feeds data via stdin and via a temp file, checks both agree, and
// validates the output contract.
func runData(t *testing.T, data []byte) result {
	t.Helper()
	r := runBin(t, data, "-")
	f := filepath.Join(t.TempDir(), "in.png")
	if err := os.WriteFile(f, data, 0o644); err != nil {
		t.Fatal(err)
	}
	r2 := runBin(t, nil, f)
	if r.stdout != r2.stdout || r.code != r2.code {
		t.Fatalf("stdin vs file mismatch:\n%s (%d)\n%s (%d)", r.stdout, r.code, r2.stdout, r2.code)
	}
	checkContract(t, &r, len(data))
	return r
}

var topKeys = regexp.MustCompile(`^\{"valid":(true|false),"size":\d+,"signature_valid":(true|false),"chunks":\[.*\],"errors":\[.*\]\}\n$`)
var chunkKeys = regexp.MustCompile(`\{"type":"(?:[^"\\]|\\.)*","offset":\d+,"length":\d+,"crc":"[0-9a-f]{8}","crc_valid":(?:true|false)\}`)
var errPrefix = regexp.MustCompile(`^offset (\d+): `)

func checkContract(t *testing.T, r *result, size int) {
	t.Helper()
	if !topKeys.MatchString(r.stdout) {
		t.Fatalf("stdout not in contract shape: %q", r.stdout)
	}
	if strings.Count(r.stdout, "\n") != 1 {
		t.Fatalf("stdout must be one line: %q", r.stdout)
	}
	if err := json.Unmarshal([]byte(r.stdout), &r.rep); err != nil {
		t.Fatalf("bad JSON: %v: %q", err, r.stdout)
	}
	if r.rep.Chunks == nil || r.rep.Errors == nil {
		t.Fatalf("chunks/errors must be arrays, not null: %q", r.stdout)
	}
	if got := len(chunkKeys.FindAllString(r.stdout, -1)); got != len(r.rep.Chunks) {
		t.Fatalf("chunk objects not in contract shape: %q", r.stdout)
	}
	if r.rep.Size != size {
		t.Errorf("size = %d, want %d", r.rep.Size, size)
	}
	for _, e := range r.rep.Errors {
		if !errPrefix.MatchString(e) {
			t.Errorf("error lacks offset prefix: %q", e)
		}
	}
	if r.rep.Valid != (len(r.rep.Errors) == 0) {
		t.Errorf("valid=%v inconsistent with errors %v", r.rep.Valid, r.rep.Errors)
	}
	if r.rep.Valid {
		if r.code != 0 {
			t.Errorf("valid file exit = %d, want 0", r.code)
		}
	} else {
		if r.code != 2 {
			t.Errorf("malformed file exit = %d, want 2", r.code)
		}
		m := errPrefix.FindStringSubmatch(r.rep.Errors[0])
		if m == nil || !strings.Contains(r.stderr, m[1]) {
			t.Errorf("stderr %q does not name offset of first error %q", r.stderr, r.rep.Errors[0])
		}
	}
}

func expectValid(t *testing.T, data []byte) result {
	t.Helper()
	r := runData(t, data)
	if !r.rep.Valid || r.code != 0 {
		t.Fatalf("expected valid, got %s (exit %d) stderr=%q", r.stdout, r.code, r.stderr)
	}
	return r
}

func expectMalformed(t *testing.T, data []byte, firstOffset int) result {
	t.Helper()
	r := runData(t, data)
	if r.rep.Valid || r.code != 2 {
		t.Fatalf("expected malformed, got %s (exit %d)", r.stdout, r.code)
	}
	want := "offset " + itoa(firstOffset) + ": "
	if !strings.HasPrefix(r.rep.Errors[0], want) {
		t.Errorf("first error = %q, want prefix %q", r.rep.Errors[0], want)
	}
	return r
}

func itoa(n int) string { return strconv.Itoa(n) }

func fmtInt(n int) string { return strconv.Itoa(n) }

func types(r result) []string {
	var out []string
	for _, c := range r.rep.Chunks {
		out = append(out, c.Type)
	}
	return out
}

func TestMinimalValid(t *testing.T) {
	data := minimal()
	r := expectValid(t, data)
	if !r.rep.SignatureValid {
		t.Error("signature_valid should be true")
	}
	if got := strings.Join(types(r), ","); got != "IHDR,IDAT,IEND" {
		t.Errorf("types = %s", got)
	}
	c := r.rep.Chunks
	if c[0].Offset != 8 || c[0].Length != 13 || c[1].Offset != 8+25 || c[1].Length != 5 || c[2].Offset != 8+25+17 || c[2].Length != 0 {
		t.Errorf("offsets/lengths wrong: %+v", c)
	}
	if c[2].CRC != "ae426082" {
		t.Errorf("IEND crc = %s, want ae426082", c[2].CRC)
	}
	for _, ch := range c {
		if !ch.CRCValid {
			t.Errorf("chunk %s crc_valid false", ch.Type)
		}
	}
	if r.stderr != "" {
		t.Errorf("unexpected stderr on success: %q", r.stderr)
	}
}

func TestExactOutput(t *testing.T) {
	data := cat(sig, ihdr(), iend())
	r := expectValid(t, data)
	ihdrCRC := crc32.ChecksumIEEE(ihdr()[4:21])
	want := `{"valid":true,"size":45,"signature_valid":true,"chunks":[` +
		`{"type":"IHDR","offset":8,"length":13,"crc":"` + hex8(ihdrCRC) + `","crc_valid":true},` +
		`{"type":"IEND","offset":33,"length":0,"crc":"ae426082","crc_valid":true}],"errors":[]}` + "\n"
	if r.stdout != want {
		t.Errorf("stdout =\n%s\nwant\n%s", r.stdout, want)
	}
}

func hex8(v uint32) string {
	const digits = "0123456789abcdef"
	b := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		b[i] = digits[v&0xf]
		v >>= 4
	}
	return string(b)
}

func TestCRCZeroPadded(t *testing.T) {
	// Find a tEXt payload whose CRC has a leading zero nibble.
	var payload []byte
	for i := 0; i < 100000; i++ {
		p := []byte("k\x00" + fmtInt(i))
		if crc32.ChecksumIEEE(append([]byte("tEXt"), p...)) < 0x10000000 {
			payload = p
			break
		}
	}
	if payload == nil {
		t.Skip("no small CRC found")
	}
	r := expectValid(t, cat(sig, ihdr(), chunk("tEXt", payload), iend()))
	c := r.rep.Chunks[1].CRC
	if len(c) != 8 || c[0] != '0' {
		t.Errorf("crc not zero padded: %q", c)
	}
}

func TestWellFormedEdgeCases(t *testing.T) {
	cases := map[string][]byte{
		"zero-length IDAT":  cat(sig, ihdr(), chunk("IDAT", nil), iend()),
		"multiple IDAT":     cat(sig, ihdr(), chunk("IDAT", []byte{1, 2}), chunk("IDAT", []byte{3}), chunk("IDAT", nil), iend()),
		"unknown type":      cat(sig, ihdr(), chunk("zzZz", []byte("hello")), iend()),
		"NUL in tEXt":       cat(sig, ihdr(), chunk("tEXt", []byte("Comment\x00a\x00b\x00\x00")), iend()),
		"binary data":       cat(sig, ihdr(), chunk("IDAT", []byte{0, 0xff, '"', '\\', '\n', 0}), iend()),
		"html-ish in chunk": cat(sig, ihdr(), chunk("tEXt", []byte("<a&b>")), iend()),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) { expectValid(t, data) })
	}
	t.Run("NUL length counted", func(t *testing.T) {
		r := expectValid(t, cat(sig, ihdr(), chunk("tEXt", []byte("Comment\x00a\x00b\x00\x00")), iend()))
		if r.rep.Chunks[1].Length != 13 {
			t.Errorf("length = %d, want 13", r.rep.Chunks[1].Length)
		}
	})
}

func TestEmptyFile(t *testing.T) {
	r := expectMalformed(t, []byte{}, 0)
	if r.rep.Size != 0 || r.rep.SignatureValid || len(r.rep.Chunks) != 0 {
		t.Errorf("unexpected report: %s", r.stdout)
	}
}

func TestBadSignature(t *testing.T) {
	data := minimal()
	data[1] = 'X'
	r := expectMalformed(t, data, 0)
	if r.rep.SignatureValid {
		t.Error("signature_valid should be false")
	}
}

func TestShortSignature(t *testing.T) {
	r := expectMalformed(t, sig[:5], 0)
	if r.rep.SignatureValid || len(r.rep.Chunks) != 0 {
		t.Errorf("unexpected: %s", r.stdout)
	}
}

func TestSignatureOnly(t *testing.T) {
	r := expectMalformed(t, sig, 8)
	if !r.rep.SignatureValid || len(r.rep.Chunks) != 0 {
		t.Errorf("unexpected: %s", r.stdout)
	}
}

func TestHugeLength(t *testing.T) {
	bad := []byte{0xff, 0xff, 0xff, 0xff, 'I', 'D', 'A', 'T', 1, 2, 3}
	r := expectMalformed(t, cat(sig, ihdr(), bad), 33)
	if strings.Join(types(r), ",") != "IHDR" {
		t.Errorf("partial chunks wrong: %v", types(r))
	}
}

func TestLengthExceedsRemaining(t *testing.T) {
	c := chunk("IDAT", []byte{1, 2, 3, 4})
	binary.BigEndian.PutUint32(c, 100)
	r := expectMalformed(t, cat(sig, ihdr(), c, iend()), 33)
	if len(r.rep.Chunks) != 1 {
		t.Errorf("chunks = %v", types(r))
	}
}

func TestTruncations(t *testing.T) {
	full := minimal()
	// IDAT chunk at 33, 17 bytes long; IEND at 50.
	cases := []struct {
		name   string
		cut    int
		offset int
		chunks int
	}{
		{"mid length field", 35, 33, 1},
		{"mid type field", 39, 33, 1},
		{"mid data", 43, 33, 1},
		{"missing crc", 46, 33, 1},
		{"partial crc", 48, 33, 1},
		{"before IEND", 50, 50, 2},
		{"IEND partial crc", 60, 50, 2},
		{"mid IHDR", 20, 8, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := expectMalformed(t, full[:tc.cut], tc.offset)
			if len(r.rep.Chunks) != tc.chunks {
				t.Errorf("chunks = %v, want %d", types(r), tc.chunks)
			}
			if r.rep.Size != tc.cut {
				t.Errorf("size = %d", r.rep.Size)
			}
		})
	}
}

func TestBadCRC(t *testing.T) {
	data := minimal()
	data[33+8+5+3] ^= 0x01 // last byte of IDAT CRC
	r := expectMalformed(t, data, 33)
	if len(r.rep.Chunks) != 3 {
		t.Fatalf("chunks = %v", types(r))
	}
	if r.rep.Chunks[1].CRCValid || !r.rep.Chunks[0].CRCValid || !r.rep.Chunks[2].CRCValid {
		t.Errorf("crc_valid flags wrong: %+v", r.rep.Chunks)
	}
}

func TestCorruptDataBadCRC(t *testing.T) {
	data := minimal()
	data[33+8] ^= 0xff
	r := expectMalformed(t, data, 33)
	if r.rep.Chunks[1].CRCValid {
		t.Error("crc_valid should be false")
	}
}

func TestBadType(t *testing.T) {
	for _, typ := range []string{"ID4T", "ID T", "IDA\x00", "IDA\xc3"} {
		t.Run(typ, func(t *testing.T) {
			expectMalformed(t, cat(sig, ihdr(), chunk(typ, []byte{1}), iend()), 33)
		})
	}
}

func TestFirstChunkNotIHDR(t *testing.T) {
	expectMalformed(t, cat(sig, chunk("IDAT", nil), ihdr(), iend()), 8)
}

func TestIHDRWrongLength(t *testing.T) {
	expectMalformed(t, cat(sig, chunk("IHDR", make([]byte, 12)), iend()), 8)
	expectMalformed(t, cat(sig, chunk("IHDR", make([]byte, 14)), iend()), 8)
}

func TestMissingIEND(t *testing.T) {
	r := expectMalformed(t, cat(sig, ihdr(), chunk("IDAT", nil)), 45)
	if len(r.rep.Chunks) != 2 {
		t.Errorf("chunks = %v", types(r))
	}
}

func TestIENDWrongLength(t *testing.T) {
	expectMalformed(t, cat(sig, ihdr(), chunk("IEND", []byte{0})), 33)
}

func TestOnlyIEND(t *testing.T) {
	expectMalformed(t, cat(sig, iend()), 8)
}

func TestTrailingBytes(t *testing.T) {
	data := minimal()
	n := len(data)
	r := expectMalformed(t, cat(data, []byte{0}), n)
	if len(r.rep.Chunks) != 3 {
		t.Errorf("chunks = %v", types(r))
	}
	expectMalformed(t, cat(data, iend()), n)
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{{}, {"a", "b"}, {"-", "-"}} {
		r := runBin(t, nil, args...)
		if r.code != 1 || r.stdout != "" || r.stderr == "" {
			t.Errorf("args %v: code=%d stdout=%q stderr=%q", args, r.code, r.stdout, r.stderr)
		}
	}
}

func TestIOErrors(t *testing.T) {
	dir := t.TempDir()
	for name, path := range map[string]string{
		"missing":   filepath.Join(dir, "nope.png"),
		"directory": dir,
	} {
		t.Run(name, func(t *testing.T) {
			r := runBin(t, nil, path)
			if r.code != 1 || r.stdout != "" || r.stderr == "" {
				t.Errorf("code=%d stdout=%q stderr=%q", r.code, r.stdout, r.stderr)
			}
		})
	}
	if os.Getuid() != 0 {
		t.Run("unreadable", func(t *testing.T) {
			p := filepath.Join(dir, "secret.png")
			if err := os.WriteFile(p, minimal(), 0o000); err != nil {
				t.Fatal(err)
			}
			r := runBin(t, nil, p)
			if r.code != 1 || r.stdout != "" || r.stderr == "" {
				t.Errorf("code=%d stdout=%q stderr=%q", r.code, r.stdout, r.stderr)
			}
		})
	}
}
