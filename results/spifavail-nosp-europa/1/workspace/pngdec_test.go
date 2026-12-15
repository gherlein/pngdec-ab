package main_test

// These tests drive the built binary as a subprocess. They never build it and
// never call functions from this package. Binary path: $PNGDEC_BIN or ./pngdec.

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
	"regexp"
	"strings"
	"testing"
)

var sig = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

func binPath() string {
	if p := os.Getenv("PNGDEC_BIN"); p != "" {
		return p
	}
	return "./pngdec"
}

func chunk(typ string, data []byte) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.BigEndian, uint32(len(data)))
	b.WriteString(typ)
	b.Write(data)
	binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(typ), data...)))
	return b.Bytes()
}

func cat(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func ihdr() []byte { return chunk("IHDR", make([]byte, 13)) }
func iend() []byte { return chunk("IEND", nil) }
func idat(n int) []byte {
	d := make([]byte, n)
	for i := range d {
		d[i] = byte(i * 7)
	}
	return chunk("IDAT", d)
}

func minimal() []byte { return cat(sig, ihdr(), idat(10), iend()) }

type chunkOut struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int64  `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type output struct {
	Valid          bool       `json:"valid"`
	Size           int        `json:"size"`
	SignatureValid bool       `json:"signature_valid"`
	Chunks         []chunkOut `json:"chunks"`
	Errors         []string   `json:"errors"`
}

type result struct {
	stdout, stderr string
	code           int
	out            output
}

func run(t *testing.T, stdin []byte, args ...string) result {
	t.Helper()
	cmd := exec.Command(binPath(), args...)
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
			t.Fatalf("running %s: %v", binPath(), err)
		}
		code = ee.ExitCode()
	}
	return result{stdout: so.String(), stderr: se.String(), code: code}
}

var keyOrder = regexp.MustCompile(`^\{"valid":(true|false),"size":\d+,"signature_valid":(true|false),"chunks":\[.*\],"errors":\[.*\]\}\n$`)
var chunkRe = regexp.MustCompile(`^\{"type":"[^"]*","offset":\d+,"length":\d+,"crc":"[0-9a-f]{8}","crc_valid":(true|false)\}$`)
var errPrefix = regexp.MustCompile(`^offset \d+: .+`)

// decode runs pngdec on data (via a temp file and via stdin), checks they agree,
// validates the output format strictly, and returns the parsed result.
func decode(t *testing.T, data []byte) result {
	t.Helper()
	path := filepath.Join(t.TempDir(), "in.png")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	r := run(t, nil, path)
	rs := run(t, data, "-")
	if r.stdout != rs.stdout || r.code != rs.code {
		t.Fatalf("file vs stdin mismatch:\n%q (%d)\n%q (%d)", r.stdout, r.code, rs.stdout, rs.code)
	}
	if !keyOrder.MatchString(r.stdout) {
		t.Fatalf("stdout not in expected compact format: %q", r.stdout)
	}
	var compact bytes.Buffer
	body := strings.TrimSuffix(r.stdout, "\n")
	if err := json.Compact(&compact, []byte(body)); err != nil || compact.String() != body || strings.Contains(body, "\n") {
		t.Fatalf("stdout not compact JSON: %q", r.stdout)
	}
	var raw struct {
		Chunks []json.RawMessage `json:"chunks"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &raw); err != nil {
		t.Fatalf("bad JSON %q: %v", r.stdout, err)
	}
	for _, c := range raw.Chunks {
		if !chunkRe.Match(c) {
			t.Fatalf("chunk not in expected format: %s", c)
		}
	}
	dec := json.NewDecoder(strings.NewReader(r.stdout))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r.out); err != nil {
		t.Fatalf("bad JSON %q: %v", r.stdout, err)
	}
	if r.out.Chunks == nil || r.out.Errors == nil {
		t.Fatalf("chunks/errors must be arrays, not null: %q", r.stdout)
	}
	for _, e := range r.out.Errors {
		if !errPrefix.MatchString(e) {
			t.Fatalf("error lacks offset prefix: %q", e)
		}
	}
	if r.out.Size != len(data) {
		t.Fatalf("size = %d, want %d", r.out.Size, len(data))
	}
	if r.out.Valid != (len(r.out.Errors) == 0) {
		t.Fatalf("valid=%v inconsistent with errors %v", r.out.Valid, r.out.Errors)
	}
	return r
}

func expectValid(t *testing.T, r result) {
	t.Helper()
	if r.code != 0 || !r.out.Valid || len(r.out.Errors) != 0 {
		t.Fatalf("expected valid, got code %d stdout %q stderr %q", r.code, r.stdout, r.stderr)
	}
}

// expectMalformed checks exit 2, valid=false, and that the first error and stderr
// name firstOffset.
func expectMalformed(t *testing.T, r result, firstOffset int) {
	t.Helper()
	if r.code != 2 || r.out.Valid {
		t.Fatalf("expected malformed exit 2, got code %d stdout %q", r.code, r.stdout)
	}
	if len(r.out.Errors) == 0 {
		t.Fatalf("no errors reported")
	}
	want := fmt.Sprintf("offset %d: ", firstOffset)
	if !strings.HasPrefix(r.out.Errors[0], want) {
		t.Fatalf("first error %q, want prefix %q", r.out.Errors[0], want)
	}
	if !strings.Contains(r.stderr, fmt.Sprint(firstOffset)) {
		t.Fatalf("stderr %q does not name offset %d", r.stderr, firstOffset)
	}
}

func types(r result) []string {
	var s []string
	for _, c := range r.out.Chunks {
		s = append(s, c.Type)
	}
	return s
}

func TestMinimalValid(t *testing.T) {
	data := minimal()
	r := decode(t, data)
	expectValid(t, r)
	if !r.out.SignatureValid {
		t.Fatal("signature_valid false")
	}
	if r.stderr != "" {
		t.Fatalf("unexpected stderr %q", r.stderr)
	}
	if got := strings.Join(types(r), ","); got != "IHDR,IDAT,IEND" {
		t.Fatalf("types = %s", got)
	}
	wantOff := []int{8, 8 + 25, 8 + 25 + 22}
	wantLen := []int64{13, 10, 0}
	for i, c := range r.out.Chunks {
		if c.Offset != wantOff[i] || c.Length != wantLen[i] || !c.CRCValid {
			t.Fatalf("chunk %d = %+v", i, c)
		}
	}
	if r.out.Chunks[2].CRC != "ae426082" {
		t.Fatalf("IEND crc = %s", r.out.Chunks[2].CRC)
	}
}

func TestCRCZeroPadded(t *testing.T) {
	// Find a payload whose CRC has a leading zero nibble.
	var c []byte
	var want string
	for i := 0; ; i++ {
		d := []byte(fmt.Sprintf("k%d", i))
		v := crc32.ChecksumIEEE(append([]byte("tEXt"), d...))
		if v < 0x10000000 {
			c = chunk("tEXt", d)
			want = fmt.Sprintf("%08x", v)
			break
		}
	}
	r := decode(t, cat(sig, ihdr(), c, iend()))
	expectValid(t, r)
	if r.out.Chunks[1].CRC != want {
		t.Fatalf("crc = %q, want %q", r.out.Chunks[1].CRC, want)
	}
}

func TestWellFormedVariants(t *testing.T) {
	cases := map[string][]byte{
		"zero-length IDAT": cat(sig, ihdr(), chunk("IDAT", nil), iend()),
		"multiple IDAT":    cat(sig, ihdr(), idat(5), idat(0), idat(100), iend()),
		"unknown type":     cat(sig, ihdr(), chunk("zzZz", []byte("x")), iend()),
		"NUL in tEXt":      cat(sig, ihdr(), chunk("tEXt", []byte("Key\x00val\x00\x00ue")), iend()),
		"no IDAT":          cat(sig, ihdr(), iend()),
		"large chunk":      cat(sig, ihdr(), idat(70000), iend()),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) { expectValid(t, decode(t, data)) })
	}
}

func TestNULDataLength(t *testing.T) {
	data := []byte("a\x00\x00\x00b\x00")
	r := decode(t, cat(sig, ihdr(), chunk("tEXt", data), iend()))
	expectValid(t, r)
	if r.out.Chunks[1].Length != int64(len(data)) {
		t.Fatalf("length = %d", r.out.Chunks[1].Length)
	}
}

func TestEmptyFile(t *testing.T) {
	r := decode(t, []byte{})
	expectMalformed(t, r, 0)
	if r.out.Size != 0 || r.out.SignatureValid || len(r.out.Chunks) != 0 {
		t.Fatalf("unexpected %q", r.stdout)
	}
}

func TestShortSignature(t *testing.T) {
	r := decode(t, sig[:5])
	expectMalformed(t, r, 0)
	if r.out.SignatureValid {
		t.Fatal("signature_valid true")
	}
}

func TestSignatureOnly(t *testing.T) {
	r := decode(t, sig)
	expectMalformed(t, r, 8)
	if !r.out.SignatureValid || len(r.out.Chunks) != 0 {
		t.Fatalf("unexpected %q", r.stdout)
	}
}

func TestBadSignature(t *testing.T) {
	data := minimal()
	data[1] = 'Q'
	r := decode(t, data)
	expectMalformed(t, r, 0)
	if r.out.SignatureValid {
		t.Fatal("signature_valid true")
	}
	if len(r.out.Chunks) != 3 {
		t.Fatalf("expected chunks still parsed: %q", r.stdout)
	}
}

func TestBadCRC(t *testing.T) {
	data := minimal()
	off := 8 + 25 // IDAT
	data[off+8+10] ^= 0xFF
	r := decode(t, data)
	expectMalformed(t, r, off)
	if len(r.out.Chunks) != 3 || r.out.Chunks[1].CRCValid || !r.out.Chunks[0].CRCValid || !r.out.Chunks[2].CRCValid {
		t.Fatalf("unexpected %q", r.stdout)
	}
}

func TestCorruptedData(t *testing.T) {
	data := minimal()
	data[8+25+8] ^= 0x01 // flip a data byte of IDAT
	r := decode(t, data)
	expectMalformed(t, r, 33)
	if r.out.Chunks[1].CRCValid {
		t.Fatal("crc_valid should be false")
	}
}

func TestHugeLength(t *testing.T) {
	bad := []byte{0xFF, 0xFF, 0xFF, 0xFF, 'I', 'D', 'A', 'T', 1, 2, 3, 4}
	r := decode(t, cat(sig, ihdr(), bad))
	expectMalformed(t, r, 33)
	if strings.Join(types(r), ",") != "IHDR" {
		t.Fatalf("expected partial chunks [IHDR]: %q", r.stdout)
	}
}

func TestLengthExceedsRemaining(t *testing.T) {
	c := idat(20)
	r := decode(t, cat(sig, ihdr(), c[:len(c)-10]))
	expectMalformed(t, r, 33)
	if len(r.out.Chunks) != 1 {
		t.Fatalf("unexpected %q", r.stdout)
	}
}

func TestMissingCRC(t *testing.T) {
	c := iend()
	r := decode(t, cat(sig, ihdr(), c[:len(c)-2]))
	expectMalformed(t, r, 33)
	if strings.Join(types(r), ",") != "IHDR" {
		t.Fatalf("unexpected %q", r.stdout)
	}
}

func TestTruncatedHeader(t *testing.T) {
	r := decode(t, cat(sig, ihdr(), []byte{0, 0, 0}))
	expectMalformed(t, r, 33)
	if len(r.out.Chunks) != 1 {
		t.Fatalf("unexpected %q", r.stdout)
	}
}

func TestBadChunkType(t *testing.T) {
	for _, typ := range []string{"ID1T", "ID T", "\x00\x00\x00\x00", "IDA\xff"} {
		t.Run(fmt.Sprintf("%q", typ), func(t *testing.T) {
			r := decode(t, cat(sig, ihdr(), chunk(typ, []byte("abc")), iend()))
			expectMalformed(t, r, 33)
			if strings.Join(types(r), ",") != "IHDR" {
				t.Fatalf("unexpected %q", r.stdout)
			}
		})
	}
}

func TestFirstChunkNotIHDR(t *testing.T) {
	r := decode(t, cat(sig, idat(4), ihdr(), iend()))
	expectMalformed(t, r, 8)
	if len(r.out.Chunks) != 3 {
		t.Fatalf("unexpected %q", r.stdout)
	}
}

func TestIHDRWrongLength(t *testing.T) {
	for _, n := range []int{0, 12, 14} {
		r := decode(t, cat(sig, chunk("IHDR", make([]byte, n)), iend()))
		expectMalformed(t, r, 8)
	}
}

func TestMissingIEND(t *testing.T) {
	data := cat(sig, ihdr(), idat(3))
	r := decode(t, data)
	expectMalformed(t, r, len(data))
	if len(r.out.Chunks) != 2 {
		t.Fatalf("unexpected %q", r.stdout)
	}
}

func TestIENDNonZeroLength(t *testing.T) {
	r := decode(t, cat(sig, ihdr(), chunk("IEND", []byte{1, 2})))
	expectMalformed(t, r, 33)
	if strings.Join(types(r), ",") != "IHDR,IEND" {
		t.Fatalf("unexpected %q", r.stdout)
	}
}

func TestTrailingBytes(t *testing.T) {
	data := cat(minimal(), []byte{0})
	r := decode(t, data)
	expectMalformed(t, r, len(data)-1)
	if len(r.out.Chunks) != 3 {
		t.Fatalf("unexpected %q", r.stdout)
	}
}

func TestChunkAfterIEND(t *testing.T) {
	base := minimal()
	r := decode(t, cat(base, idat(2)))
	expectMalformed(t, r, len(base))
}

func TestMultipleErrorsOrdered(t *testing.T) {
	data := cat(sig, idat(1), chunk("tEXt", []byte("x")))
	data[0] = 0
	r := decode(t, data)
	expectMalformed(t, r, 0)
	if len(r.out.Errors) < 3 {
		t.Fatalf("expected several errors: %v", r.out.Errors)
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{{}, {"a", "b"}} {
		r := run(t, nil, args...)
		if r.code != 1 || r.stdout != "" || r.stderr == "" {
			t.Fatalf("args %v: code %d stdout %q stderr %q", args, r.code, r.stdout, r.stderr)
		}
	}
}

func TestIOErrors(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{filepath.Join(dir, "missing.png"), dir} {
		r := run(t, nil, p)
		if r.code != 1 || r.stdout != "" || r.stderr == "" {
			t.Fatalf("%s: code %d stdout %q stderr %q", p, r.code, r.stdout, r.stderr)
		}
	}
}

func TestEmptyStdin(t *testing.T) {
	r := run(t, []byte{}, "-")
	if r.code != 2 || !strings.HasPrefix(r.stdout, `{"valid":false,"size":0,"signature_valid":false,"chunks":[],"errors":["offset 0: `) {
		t.Fatalf("code %d stdout %q", r.code, r.stdout)
	}
}

func TestExactOutput(t *testing.T) {
	r := decode(t, cat(sig, ihdr(), iend()))
	want := `{"valid":true,"size":45,"signature_valid":true,"chunks":[` +
		`{"type":"IHDR","offset":8,"length":13,"crc":"` + fmt.Sprintf("%08x", crc32.ChecksumIEEE(append([]byte("IHDR"), make([]byte, 13)...))) + `","crc_valid":true},` +
		`{"type":"IEND","offset":33,"length":0,"crc":"ae426082","crc_valid":true}],"errors":[]}` + "\n"
	if r.stdout != want {
		t.Fatalf("got  %q\nwant %q", r.stdout, want)
	}
}
