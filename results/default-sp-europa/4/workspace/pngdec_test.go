package main_test

// These tests drive the built pngdec binary as a subprocess. The binary path
// comes from PNGDEC_BIN (default ./pngdec); tests never build it themselves.
// All fixtures are constructed in code.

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
		t.Fatalf("pngdec binary not found at %s (run make build): %v", abs, err)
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

func ihdr() []byte {
	d := make([]byte, 13)
	binary.BigEndian.PutUint32(d[0:], 1)
	binary.BigEndian.PutUint32(d[4:], 1)
	d[8] = 8 // bit depth
	d[9] = 2 // colour type
	return mkChunk("IHDR", d)
}

func iend() []byte { return mkChunk("IEND", nil) }

func cat(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func minimal() []byte {
	return cat(sig, ihdr(), mkChunk("IDAT", []byte{0x78, 0x9c, 0x63, 0x60, 0x00, 0x00, 0x00, 0x02, 0x00, 0x01}), iend())
}

type result struct {
	stdout, stderr string
	code           int
}

func run(t *testing.T, stdin []byte, args ...string) result {
	t.Helper()
	cmd := exec.Command(binPath(t), args...)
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
			t.Fatalf("running pngdec: %v", err)
		}
		code = ee.ExitCode()
	}
	return result{out.String(), errb.String(), code}
}

func runFile(t *testing.T, data []byte) result {
	t.Helper()
	p := filepath.Join(t.TempDir(), "in.png")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return run(t, nil, p)
}

type chunkOut struct {
	Type     string `json:"type"`
	Offset   int64  `json:"offset"`
	Length   int64  `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type reportOut struct {
	Valid          bool       `json:"valid"`
	Size           int64      `json:"size"`
	SignatureValid bool       `json:"signature_valid"`
	Chunks         []chunkOut `json:"chunks"`
	Errors         []string   `json:"errors"`
}

var (
	topKeys   = regexp.MustCompile(`^\{"valid":(true|false),"size":\d+,"signature_valid":(true|false),"chunks":\[.*\],"errors":\[.*\]\}\n$`)
	chunkKeys = regexp.MustCompile(`^\{"type":".*","offset":\d+,"length":\d+,"crc":"[0-9a-f]{8}","crc_valid":(true|false)\}$`)
	errPrefix = regexp.MustCompile(`^offset (\d+): .+`)
)

// parse checks the output contract (compactness, key order) and decodes it.
func parse(t *testing.T, r result) reportOut {
	t.Helper()
	if !topKeys.MatchString(r.stdout) {
		t.Fatalf("stdout does not match contract: %q", r.stdout)
	}
	if strings.Count(r.stdout, "\n") != 1 {
		t.Fatalf("stdout must be one line: %q", r.stdout)
	}
	var raw struct {
		Chunks []json.RawMessage `json:"chunks"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &raw); err != nil {
		t.Fatalf("invalid JSON %q: %v", r.stdout, err)
	}
	for _, c := range raw.Chunks {
		if !chunkKeys.Match(c) {
			t.Fatalf("chunk does not match contract: %s", c)
		}
	}
	dec := json.NewDecoder(strings.NewReader(r.stdout))
	dec.DisallowUnknownFields()
	var rep reportOut
	if err := dec.Decode(&rep); err != nil {
		t.Fatalf("decode %q: %v", r.stdout, err)
	}
	if rep.Chunks == nil || rep.Errors == nil {
		t.Fatalf("chunks/errors must be arrays, not null: %q", r.stdout)
	}
	for _, e := range rep.Errors {
		if !errPrefix.MatchString(e) {
			t.Fatalf("error %q lacks 'offset N: ' prefix", e)
		}
	}
	if rep.Valid != (len(rep.Errors) == 0) {
		t.Fatalf("valid=%v but %d errors", rep.Valid, len(rep.Errors))
	}
	return rep
}

func types(rep reportOut) string {
	var s []string
	for _, c := range rep.Chunks {
		s = append(s, c.Type)
	}
	return strings.Join(s, ",")
}

func expectValid(t *testing.T, data []byte) reportOut {
	t.Helper()
	r := runFile(t, data)
	if r.code != 0 {
		t.Fatalf("exit %d, want 0; stdout=%s stderr=%s", r.code, r.stdout, r.stderr)
	}
	rep := parse(t, r)
	if !rep.Valid || len(rep.Errors) != 0 || !rep.SignatureValid {
		t.Fatalf("expected valid report, got %s", r.stdout)
	}
	if rep.Size != int64(len(data)) {
		t.Fatalf("size %d, want %d", rep.Size, len(data))
	}
	return rep
}

// expectMalformed asserts exit 2, the first error's offset, and that stderr names it.
func expectMalformed(t *testing.T, data []byte, firstOffset int64) reportOut {
	t.Helper()
	r := runFile(t, data)
	if r.code != 2 {
		t.Fatalf("exit %d, want 2; stdout=%s stderr=%s", r.code, r.stdout, r.stderr)
	}
	rep := parse(t, r)
	if rep.Valid || len(rep.Errors) == 0 {
		t.Fatalf("expected malformed report, got %s", r.stdout)
	}
	if rep.Size != int64(len(data)) {
		t.Fatalf("size %d, want %d", rep.Size, len(data))
	}
	want := fmt.Sprintf("offset %d: ", firstOffset)
	if !strings.HasPrefix(rep.Errors[0], want) {
		t.Fatalf("first error %q, want prefix %q (all: %q)", rep.Errors[0], want, rep.Errors)
	}
	if !strings.Contains(r.stderr, fmt.Sprint(firstOffset)) {
		t.Fatalf("stderr %q does not name offset %d", r.stderr, firstOffset)
	}
	return rep
}

func TestMinimalValid(t *testing.T) {
	data := minimal()
	rep := expectValid(t, data)
	if got := types(rep); got != "IHDR,IDAT,IEND" {
		t.Fatalf("types %s", got)
	}
	h := rep.Chunks[0]
	if h.Offset != 8 || h.Length != 13 || !h.CRCValid {
		t.Fatalf("IHDR %+v", h)
	}
	if want := fmt.Sprintf("%08x", binary.BigEndian.Uint32(data[8+8+13:])); h.CRC != want {
		t.Fatalf("crc %s want %s", h.CRC, want)
	}
	if rep.Chunks[1].Offset != 33 || rep.Chunks[1].Length != 10 {
		t.Fatalf("IDAT %+v", rep.Chunks[1])
	}
	e := rep.Chunks[2]
	if e.Offset != 55 || e.Length != 0 || e.CRC != "ae426082" {
		t.Fatalf("IEND %+v", e)
	}
}

func TestCRCZeroPadded(t *testing.T) {
	// Search for chunk data whose CRC has a leading zero nibble.
	var c []byte
	for i := 0; i < 100000; i++ {
		d := []byte(fmt.Sprint(i))
		if crc32.ChecksumIEEE(append([]byte("abCd"), d...)) < 0x10000000 {
			c = mkChunk("abCd", d)
			break
		}
	}
	if c == nil {
		t.Fatal("no fixture found")
	}
	rep := expectValid(t, cat(sig, ihdr(), c, iend()))
	if crc := rep.Chunks[1].CRC; len(crc) != 8 || crc[0] != '0' {
		t.Fatalf("crc %q not zero-padded", crc)
	}
}

func TestStdin(t *testing.T) {
	data := minimal()
	r := run(t, data, "-")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	rep := parse(t, r)
	if rep.Size != int64(len(data)) || types(rep) != "IHDR,IDAT,IEND" {
		t.Fatalf("got %s", r.stdout)
	}
	r = run(t, []byte{0x89, 'P'}, "-")
	if r.code != 2 {
		t.Fatalf("exit %d want 2", r.code)
	}
	if rep := parse(t, r); rep.Size != 2 {
		t.Fatalf("size %d", rep.Size)
	}
}

func TestWellFormedEdgeCases(t *testing.T) {
	cases := map[string][]byte{
		"zero-length IDAT": cat(sig, ihdr(), mkChunk("IDAT", nil), iend()),
		"multiple IDAT":    cat(sig, ihdr(), mkChunk("IDAT", []byte{1}), mkChunk("IDAT", []byte{2, 3}), mkChunk("IDAT", nil), iend()),
		"unknown chunk":    cat(sig, ihdr(), mkChunk("zzZZ", []byte("hello")), iend()),
		"NUL in tEXt":      cat(sig, ihdr(), mkChunk("tEXt", []byte("Comment\x00a\x00b\x00")), iend()),
		"no IDAT":          cat(sig, ihdr(), iend()),
		"large chunk":      cat(sig, ihdr(), mkChunk("IDAT", make([]byte, 70000)), iend()),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) { expectValid(t, data) })
	}
	rep := expectValid(t, cat(sig, ihdr(), mkChunk("tEXt", []byte("a\x00\x00\x00b")), iend()))
	if rep.Chunks[1].Length != 5 {
		t.Fatalf("tEXt length %d, want 5", rep.Chunks[1].Length)
	}
}

func TestEmptyFile(t *testing.T) {
	rep := expectMalformed(t, nil, 0)
	if rep.Size != 0 || rep.SignatureValid || len(rep.Chunks) != 0 {
		t.Fatalf("got %+v", rep)
	}
}

func TestBadSignature(t *testing.T) {
	data := minimal()
	data[1] = 'X'
	rep := expectMalformed(t, data, 0)
	if rep.SignatureValid {
		t.Fatal("signature_valid should be false")
	}
	t.Run("short", func(t *testing.T) {
		rep := expectMalformed(t, sig[:5], 0)
		if rep.SignatureValid || len(rep.Chunks) != 0 {
			t.Fatalf("got %+v", rep)
		}
	})
}

func TestSignatureOnly(t *testing.T) {
	rep := expectMalformed(t, sig, 8)
	if !rep.SignatureValid || len(rep.Chunks) != 0 {
		t.Fatalf("got %+v", rep)
	}
}

func TestBadCRC(t *testing.T) {
	idat := mkChunk("IDAT", []byte{1, 2, 3})
	idat[len(idat)-1] ^= 0xff
	rep := expectMalformed(t, cat(sig, ihdr(), idat, iend()), 33)
	if types(rep) != "IHDR,IDAT,IEND" {
		t.Fatalf("types %s", types(rep))
	}
	if !rep.Chunks[0].CRCValid || rep.Chunks[1].CRCValid || !rep.Chunks[2].CRCValid {
		t.Fatalf("crc_valid flags wrong: %+v", rep.Chunks)
	}
	want := fmt.Sprintf("%08x", binary.BigEndian.Uint32(idat[len(idat)-4:]))
	if rep.Chunks[1].CRC != want {
		t.Fatalf("stored crc %s want %s", rep.Chunks[1].CRC, want)
	}
}

func TestCRCCoversTypeNotLength(t *testing.T) {
	// Corrupt the type of a chunk but keep its original CRC: must fail.
	c := mkChunk("tEXt", []byte("x"))
	copy(c[4:8], "tEXT")
	expectMalformed(t, cat(sig, ihdr(), c, iend()), 33)
}

func TestBadChunkType(t *testing.T) {
	for _, typ := range []string{"ID1T", "ID T", "ID\x00T", "IDA\xff"} {
		t.Run(fmt.Sprintf("%q", typ), func(t *testing.T) {
			expectMalformed(t, cat(sig, ihdr(), mkChunk(typ, []byte{1}), iend()), 33)
		})
	}
}

func TestFirstChunkNotIHDR(t *testing.T) {
	rep := expectMalformed(t, cat(sig, mkChunk("IDAT", []byte{1}), ihdr(), iend()), 8)
	if types(rep) != "IDAT,IHDR,IEND" {
		t.Fatalf("types %s", types(rep))
	}
}

func TestIHDRWrongLength(t *testing.T) {
	expectMalformed(t, cat(sig, mkChunk("IHDR", make([]byte, 12)), iend()), 8)
	expectMalformed(t, cat(sig, mkChunk("IHDR", make([]byte, 14)), iend()), 8)
}

func TestMissingIEND(t *testing.T) {
	data := cat(sig, ihdr(), mkChunk("IDAT", []byte{1}))
	rep := expectMalformed(t, data, int64(len(data)))
	if types(rep) != "IHDR,IDAT" {
		t.Fatalf("types %s", types(rep))
	}
}

func TestIENDNonZeroLength(t *testing.T) {
	expectMalformed(t, cat(sig, ihdr(), mkChunk("IEND", []byte{0}), nil), 33)
}

func TestTrailingBytes(t *testing.T) {
	base := minimal()
	rep := expectMalformed(t, cat(base, []byte{0}), int64(len(base)))
	if types(rep) != "IHDR,IDAT,IEND" {
		t.Fatalf("types %s", types(rep))
	}
	expectMalformed(t, cat(base, iend()), int64(len(base)))
}

func TestTruncation(t *testing.T) {
	full := minimal() // IHDR@8, IDAT@33 (len 10), IEND@55
	cases := []struct {
		name   string
		cut    int
		offset int64
		chunks string
	}{
		{"mid IHDR length", 10, 8, ""},
		{"mid IHDR type", 14, 8, ""},
		{"mid IHDR data", 20, 8, ""},
		{"IHDR missing CRC", 29, 8, ""},
		{"IHDR partial CRC", 31, 8, ""},
		{"after IHDR", 33, 33, "IHDR"},
		{"mid IDAT header", 37, 33, "IHDR"},
		{"IDAT partial CRC", 53, 33, "IHDR"},
		{"after IDAT", 55, 55, "IHDR,IDAT"},
		{"mid IEND CRC", 65, 55, "IHDR,IDAT"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rep := expectMalformed(t, full[:c.cut], c.offset)
			if types(rep) != c.chunks {
				t.Fatalf("types %q want %q", types(rep), c.chunks)
			}
		})
	}
}

func TestHugeDeclaredLength(t *testing.T) {
	c := mkChunk("IDAT", []byte{1, 2, 3})
	binary.BigEndian.PutUint32(c[0:4], 0xFFFFFFFF)
	rep := expectMalformed(t, cat(sig, ihdr(), c, iend()), 33)
	if types(rep) != "IHDR" {
		t.Fatalf("types %s", types(rep))
	}
	c2 := mkChunk("IDAT", nil)
	binary.BigEndian.PutUint32(c2[0:4], 0x7FFFFFFF)
	expectMalformed(t, cat(sig, ihdr(), c2, iend()), 33)
}

func TestUsageAndIOErrors(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "a.png")
	if err := os.WriteFile(f, minimal(), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := map[string][]string{
		"no args":      {},
		"two args":     {f, f},
		"missing file": {filepath.Join(dir, "nope.png")},
		"directory":    {dir},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			r := run(t, nil, args...)
			if r.code != 1 {
				t.Fatalf("exit %d want 1", r.code)
			}
			if r.stdout != "" {
				t.Fatalf("stdout should be empty, got %q", r.stdout)
			}
			if strings.TrimSpace(r.stderr) == "" {
				t.Fatal("stderr should have a diagnostic")
			}
		})
	}
}
