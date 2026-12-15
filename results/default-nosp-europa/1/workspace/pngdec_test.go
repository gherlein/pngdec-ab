package main

// These tests drive the built binary as a subprocess. The binary path comes
// from PNGDEC_BIN (default ./pngdec). They never call package functions.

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

type tChunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int64  `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type tReport struct {
	Valid          bool     `json:"valid"`
	Size           int      `json:"size"`
	SignatureValid bool     `json:"signature_valid"`
	Chunks         []tChunk `json:"chunks"`
	Errors         []string `json:"errors"`
}

type result struct {
	stdout, stderr string
	code           int
}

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

func runBin(t *testing.T, stdin []byte, args ...string) result {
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
			t.Fatalf("running binary: %v", err)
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
	return runBin(t, nil, p)
}

func parse(t *testing.T, r result) tReport {
	t.Helper()
	if !strings.HasSuffix(r.stdout, "\n") || strings.Count(r.stdout, "\n") != 1 {
		t.Fatalf("stdout must be one line ending in newline: %q", r.stdout)
	}
	line := strings.TrimSuffix(r.stdout, "\n")
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(line)); err != nil {
		t.Fatalf("invalid JSON %q: %v", line, err)
	}
	if compact.String() != line {
		t.Fatalf("JSON not compact: %q", line)
	}
	dec := json.NewDecoder(strings.NewReader(line))
	dec.DisallowUnknownFields()
	var rep tReport
	if err := dec.Decode(&rep); err != nil {
		t.Fatalf("decode %q: %v", line, err)
	}
	checkKeyOrder(t, line)
	return rep
}

var topKeys = regexp.MustCompile(`^\{"valid":(true|false),"size":\d+,"signature_valid":(true|false),"chunks":\[(.*)\],"errors":\[(.*)\]\}$`)
var chunkRe = regexp.MustCompile(`^\{"type":"[^"]*","offset":\d+,"length":\d+,"crc":"[0-9a-f]{8}","crc_valid":(true|false)\}$`)

func checkKeyOrder(t *testing.T, line string) {
	t.Helper()
	m := topKeys.FindStringSubmatch(line)
	if m == nil {
		t.Fatalf("top-level key order wrong: %s", line)
	}
	// Chunks array: split on "},{" is safe because types are letters only.
	if m[3] != "" {
		for _, c := range strings.Split(m[3], "},{") {
			if !strings.HasPrefix(c, "{") {
				c = "{" + c
			}
			if !strings.HasSuffix(c, "}") {
				c += "}"
			}
			if !chunkRe.MatchString(c) {
				t.Fatalf("chunk key order/format wrong: %s", c)
			}
		}
	}
}

// chunk builds a chunk with a correct CRC.
func chunk(typ string, data []byte) []byte {
	b := make([]byte, 0, 12+len(data))
	b = binary.BigEndian.AppendUint32(b, uint32(len(data)))
	b = append(b, typ...)
	b = append(b, data...)
	return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(append([]byte(typ), data...)))
}

func ihdr() []byte {
	d := []byte{0, 0, 0, 1, 0, 0, 0, 1, 8, 2, 0, 0, 0}
	return chunk("IHDR", d)
}

func iend() []byte { return chunk("IEND", nil) }

func cat(parts ...[]byte) []byte {
	var b []byte
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}

func minimal() []byte {
	return cat(sig, ihdr(), chunk("IDAT", []byte{1, 2, 3}), iend())
}

func errOffset(t *testing.T, e string) int {
	t.Helper()
	var n int
	if _, err := fmt.Sscanf(e, "offset %d: ", &n); err != nil || !strings.HasPrefix(e, fmt.Sprintf("offset %d: ", n)) {
		t.Fatalf("error %q does not begin with 'offset <N>: '", e)
	}
	return n
}

func expectValid(t *testing.T, data []byte) tReport {
	t.Helper()
	r := runFile(t, data)
	if r.code != 0 {
		t.Fatalf("exit %d, want 0; stdout=%s stderr=%s", r.code, r.stdout, r.stderr)
	}
	rep := parse(t, r)
	if !rep.Valid || !rep.SignatureValid || len(rep.Errors) != 0 || rep.Size != len(data) {
		t.Fatalf("unexpected report: %+v", rep)
	}
	for _, c := range rep.Chunks {
		if !c.CRCValid {
			t.Fatalf("chunk crc invalid: %+v", c)
		}
	}
	return rep
}

func expectMalformed(t *testing.T, data []byte, firstOffset int) tReport {
	t.Helper()
	r := runFile(t, data)
	if r.code != 2 {
		t.Fatalf("exit %d, want 2; stdout=%s stderr=%s", r.code, r.stdout, r.stderr)
	}
	rep := parse(t, r)
	if rep.Valid || len(rep.Errors) == 0 || rep.Size != len(data) {
		t.Fatalf("unexpected report: %+v", rep)
	}
	for _, e := range rep.Errors {
		errOffset(t, e)
	}
	if got := errOffset(t, rep.Errors[0]); got != firstOffset {
		t.Fatalf("first error offset %d, want %d: %v", got, firstOffset, rep.Errors)
	}
	if !strings.Contains(r.stderr, fmt.Sprintf("offset %d", firstOffset)) {
		t.Fatalf("stderr %q lacks offset %d", r.stderr, firstOffset)
	}
	return rep
}

func TestMinimalValid(t *testing.T) {
	data := minimal()
	rep := expectValid(t, data)
	want := []struct {
		typ    string
		off    int
		length int64
	}{{"IHDR", 8, 13}, {"IDAT", 33, 3}, {"IEND", 48, 0}}
	if len(rep.Chunks) != len(want) {
		t.Fatalf("chunks %+v", rep.Chunks)
	}
	for i, w := range want {
		c := rep.Chunks[i]
		if c.Type != w.typ || c.Offset != w.off || c.Length != w.length {
			t.Errorf("chunk %d = %+v, want %+v", i, c, w)
		}
	}
	if rep.Chunks[2].CRC != "ae426082" {
		t.Errorf("IEND crc %q", rep.Chunks[2].CRC)
	}
}

func TestExactOutput(t *testing.T) {
	data := cat(sig, ihdr(), iend())
	r := runFile(t, data)
	c := ihdr()
	ihdrCRC := fmt.Sprintf("%08x", binary.BigEndian.Uint32(c[len(c)-4:]))
	want := `{"valid":true,"size":45,"signature_valid":true,"chunks":[` +
		`{"type":"IHDR","offset":8,"length":13,"crc":"` + ihdrCRC + `","crc_valid":true},` +
		`{"type":"IEND","offset":33,"length":0,"crc":"ae426082","crc_valid":true}],"errors":[]}` + "\n"
	if r.stdout != want || r.code != 0 {
		t.Fatalf("got %q (exit %d)\nwant %q", r.stdout, r.code, want)
	}
}

func TestStdin(t *testing.T) {
	data := minimal()
	r := runBin(t, data, "-")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	rep := parse(t, r)
	if !rep.Valid || rep.Size != len(data) || len(rep.Chunks) != 3 {
		t.Fatalf("%+v", rep)
	}
}

func TestStdinMalformed(t *testing.T) {
	r := runBin(t, []byte("hello"), "-")
	if r.code != 2 {
		t.Fatalf("exit %d", r.code)
	}
	rep := parse(t, r)
	if rep.Size != 5 || rep.SignatureValid {
		t.Fatalf("%+v", rep)
	}
}

func TestZeroLengthIDAT(t *testing.T) {
	rep := expectValid(t, cat(sig, ihdr(), chunk("IDAT", nil), iend()))
	if rep.Chunks[1].Length != 0 {
		t.Fatal(rep.Chunks)
	}
}

func TestNULInData(t *testing.T) {
	d := []byte("Comment\x00hello\x00\x00world")
	rep := expectValid(t, cat(sig, ihdr(), chunk("tEXt", d), iend()))
	if rep.Chunks[1].Type != "tEXt" || rep.Chunks[1].Length != int64(len(d)) {
		t.Fatal(rep.Chunks)
	}
}

func TestMultipleIDAT(t *testing.T) {
	rep := expectValid(t, cat(sig, ihdr(), chunk("IDAT", []byte{1}), chunk("IDAT", []byte{2, 3}), chunk("IDAT", nil), iend()))
	if len(rep.Chunks) != 5 {
		t.Fatal(rep.Chunks)
	}
}

func TestUnknownType(t *testing.T) {
	expectValid(t, cat(sig, ihdr(), chunk("zZzZ", []byte("x")), iend()))
}

func TestCRCZeroPadded(t *testing.T) {
	// Search for data giving a CRC with a leading zero nibble.
	for i := 0; i < 100000; i++ {
		d := []byte(fmt.Sprint(i))
		if crc32.ChecksumIEEE(append([]byte("abCD"), d...)) < 0x10000000 {
			rep := expectValid(t, cat(sig, ihdr(), chunk("abCD", d), iend()))
			if c := rep.Chunks[1].CRC; len(c) != 8 || c[0] != '0' {
				t.Fatalf("crc %q", c)
			}
			return
		}
	}
	t.Fatal("no small CRC found")
}

func TestEmptyFile(t *testing.T) {
	rep := expectMalformed(t, nil, 0)
	if rep.Size != 0 || rep.SignatureValid || rep.Chunks == nil || len(rep.Chunks) != 0 {
		t.Fatalf("%+v", rep)
	}
}

func TestShortFile(t *testing.T) {
	expectMalformed(t, sig[:5], 0)
}

func TestBadSignature(t *testing.T) {
	data := minimal()
	data[1] = 'X'
	rep := expectMalformed(t, data, 0)
	if rep.SignatureValid {
		t.Fatal("signature_valid true")
	}
}

func TestSignatureOnly(t *testing.T) {
	rep := expectMalformed(t, sig, 8)
	if !rep.SignatureValid || len(rep.Chunks) != 0 {
		t.Fatalf("%+v", rep)
	}
}

func TestBadCRC(t *testing.T) {
	data := minimal()
	data[33+8+3+3] ^= 0xFF // corrupt IDAT CRC
	rep := expectMalformed(t, data, 33)
	if len(rep.Chunks) != 3 || rep.Chunks[1].CRCValid || !rep.Chunks[0].CRCValid || !rep.Chunks[2].CRCValid {
		t.Fatalf("%+v", rep.Chunks)
	}
}

func TestCRCCoversType(t *testing.T) {
	// The CRC covers the type bytes, so changing the type must break it.
	c := chunk("abcd", []byte{1})
	c[4] = 'x'
	expectMalformed(t, cat(sig, ihdr(), c, iend()), 33)
}

func TestHugeLength(t *testing.T) {
	c := chunk("IDAT", []byte{1, 2, 3})
	binary.BigEndian.PutUint32(c, 0xFFFFFFFF)
	rep := expectMalformed(t, cat(sig, ihdr(), c, iend()), 33)
	if len(rep.Chunks) != 1 || rep.Chunks[0].Type != "IHDR" {
		t.Fatalf("partial chunks wrong: %+v", rep.Chunks)
	}
}

func TestLengthExceedsRemaining(t *testing.T) {
	c := chunk("IDAT", []byte{1, 2, 3})
	binary.BigEndian.PutUint32(c, 100)
	rep := expectMalformed(t, cat(sig, ihdr(), c), 33)
	if len(rep.Chunks) != 1 {
		t.Fatal(rep.Chunks)
	}
}

func TestMissingCRC(t *testing.T) {
	data := minimal()
	data = data[:len(data)-2]
	rep := expectMalformed(t, data, 48)
	if len(rep.Chunks) != 2 {
		t.Fatal(rep.Chunks)
	}
}

func TestTruncatedHeader(t *testing.T) {
	data := cat(sig, ihdr(), []byte{0, 0, 0})
	rep := expectMalformed(t, data, 33)
	if len(rep.Chunks) != 1 {
		t.Fatal(rep.Chunks)
	}
}

func TestBadType(t *testing.T) {
	for _, typ := range []string{"ID4T", "ID T", "\x00IDA", "IDA\xff", "[abc"} {
		t.Run(fmt.Sprintf("%q", typ), func(t *testing.T) {
			rep := expectMalformed(t, cat(sig, ihdr(), chunk(typ, []byte{1}), iend()), 33)
			if len(rep.Chunks) != 1 {
				t.Fatal(rep.Chunks)
			}
		})
	}
}

func TestFirstNotIHDR(t *testing.T) {
	rep := expectMalformed(t, cat(sig, chunk("IDAT", nil), ihdr(), iend()), 8)
	if len(rep.Chunks) != 3 {
		t.Fatal(rep.Chunks)
	}
}

func TestIHDRWrongLength(t *testing.T) {
	expectMalformed(t, cat(sig, chunk("IHDR", make([]byte, 12)), iend()), 8)
}

func TestMissingIEND(t *testing.T) {
	data := cat(sig, ihdr(), chunk("IDAT", nil))
	rep := expectMalformed(t, data, len(data))
	if len(rep.Chunks) != 2 {
		t.Fatal(rep.Chunks)
	}
}

func TestIENDNonZeroLength(t *testing.T) {
	expectMalformed(t, cat(sig, ihdr(), chunk("IEND", []byte{0})), 33)
}

func TestTrailingBytes(t *testing.T) {
	data := cat(minimal(), []byte{0})
	rep := expectMalformed(t, data, len(data)-1)
	if len(rep.Chunks) != 3 {
		t.Fatal(rep.Chunks)
	}
}

func TestChunkAfterIEND(t *testing.T) {
	m := minimal()
	expectMalformed(t, cat(m, chunk("IDAT", nil)), len(m))
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{{}, {"a", "b"}} {
		r := runBin(t, nil, args...)
		if r.code != 1 || r.stdout != "" || r.stderr == "" {
			t.Errorf("args %v: %+v", args, r)
		}
	}
}

func TestIOErrors(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{filepath.Join(dir, "missing.png"), dir} {
		r := runBin(t, nil, p)
		if r.code != 1 || r.stdout != "" || r.stderr == "" {
			t.Errorf("%s: %+v", p, r)
		}
	}
}
