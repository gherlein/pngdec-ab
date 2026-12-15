package main

// These tests drive the built binary as a subprocess (path from PNGDEC_BIN,
// default ./pngdec). They never call package functions; all fixtures are
// constructed in code.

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

// chunk builds a chunk with a correct CRC.
func chunk(typ string, data []byte) []byte {
	return rawChunk(uint32(len(data)), typ, data, crc32.ChecksumIEEE(append([]byte(typ), data...)))
}

func rawChunk(length uint32, typ string, data []byte, crc uint32) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.BigEndian, length)
	b.WriteString(typ)
	b.Write(data)
	binary.Write(&b, binary.BigEndian, crc)
	return b.Bytes()
}

func cat(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func ihdr() []byte { return chunk("IHDR", make([]byte, 13)) }
func iend() []byte { return chunk("IEND", nil) }
func minimal() []byte {
	return cat(sig, ihdr(), chunk("IDAT", []byte{1, 2, 3}), iend())
}

type result struct {
	stdout, stderr string
	code           int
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
			t.Fatalf("run: %v", err)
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

type jChunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int64  `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type jReport struct {
	Valid          bool     `json:"valid"`
	Size           int      `json:"size"`
	SignatureValid bool     `json:"signature_valid"`
	Chunks         []jChunk `json:"chunks"`
	Errors         []string `json:"errors"`
}

var (
	topKeys   = regexp.MustCompile(`^\{"valid":(true|false),"size":\d+,"signature_valid":(true|false),"chunks":\[.*\],"errors":\[.*\]\}\n$`)
	chunkKeys = regexp.MustCompile(`\{"type":"[^"]*","offset":\d+,"length":\d+,"crc":"[0-9a-f]{8}","crc_valid":(true|false)\}`)
	errPrefix = regexp.MustCompile(`^offset (\d+): .+`)
)

func decode(t *testing.T, r result) jReport {
	t.Helper()
	if !topKeys.MatchString(r.stdout) {
		t.Fatalf("stdout not compact JSON with expected key order: %q", r.stdout)
	}
	if strings.Count(r.stdout, "\n") != 1 {
		t.Fatalf("stdout must be a single line: %q", r.stdout)
	}
	var rep jReport
	dec := json.NewDecoder(strings.NewReader(r.stdout))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rep); err != nil {
		t.Fatalf("decode %q: %v", r.stdout, err)
	}
	if rep.Chunks == nil || rep.Errors == nil {
		t.Fatalf("chunks/errors must be arrays, not null: %q", r.stdout)
	}
	if got := len(chunkKeys.FindAllString(r.stdout, -1)); got != len(rep.Chunks) {
		t.Fatalf("chunk objects have unexpected shape/key order: %q", r.stdout)
	}
	for _, e := range rep.Errors {
		if !errPrefix.MatchString(e) {
			t.Fatalf("error lacks offset prefix: %q", e)
		}
	}
	if rep.Valid != (len(rep.Errors) == 0) {
		t.Fatalf("valid=%v inconsistent with errors %v", rep.Valid, rep.Errors)
	}
	return rep
}

func expectValid(t *testing.T, data []byte) jReport {
	t.Helper()
	r := runFile(t, data)
	if r.code != 0 {
		t.Fatalf("exit %d, want 0; stdout=%q stderr=%q", r.code, r.stdout, r.stderr)
	}
	rep := decode(t, r)
	if !rep.Valid || len(rep.Errors) != 0 || !rep.SignatureValid || rep.Size != len(data) {
		t.Fatalf("unexpected report: %+v", rep)
	}
	return rep
}

// expectMalformed checks exit 2, JSON on stdout, and that the first error
// offset is wantOff and named on stderr.
func expectMalformed(t *testing.T, data []byte, wantOff string) jReport {
	t.Helper()
	r := runFile(t, data)
	if r.code != 2 {
		t.Fatalf("exit %d, want 2; stdout=%q stderr=%q", r.code, r.stdout, r.stderr)
	}
	rep := decode(t, r)
	if rep.Valid || len(rep.Errors) == 0 {
		t.Fatalf("expected invalid with errors: %+v", rep)
	}
	if rep.Size != len(data) {
		t.Fatalf("size %d, want %d", rep.Size, len(data))
	}
	m := errPrefix.FindStringSubmatch(rep.Errors[0])
	if wantOff == "" {
		wantOff = m[1] // caller checks the offset itself
	}
	if m[1] != wantOff {
		t.Fatalf("first error %q, want offset %s", rep.Errors[0], wantOff)
	}
	if !regexp.MustCompile(`\b` + wantOff + `\b`).MatchString(r.stderr) {
		t.Fatalf("stderr %q does not name offset %s", r.stderr, wantOff)
	}
	return rep
}

func chunkTypes(rep jReport) string {
	var s []string
	for _, c := range rep.Chunks {
		s = append(s, c.Type)
	}
	return strings.Join(s, ",")
}

func TestMinimalValid(t *testing.T) {
	data := minimal()
	rep := expectValid(t, data)
	if chunkTypes(rep) != "IHDR,IDAT,IEND" {
		t.Fatalf("chunks %s", chunkTypes(rep))
	}
	want := []jChunk{
		{"IHDR", 8, 13, "", true},
		{"IDAT", 33, 3, "", true},
		{"IEND", 48, 0, "ae426082", true},
	}
	for i, w := range want {
		c := rep.Chunks[i]
		if c.Offset != w.Offset || c.Length != w.Length || !c.CRCValid {
			t.Fatalf("chunk %d = %+v, want %+v", i, c, w)
		}
	}
	if rep.Chunks[2].CRC != "ae426082" {
		t.Fatalf("IEND crc %s", rep.Chunks[2].CRC)
	}
}

func TestExactOutput(t *testing.T) {
	r := runFile(t, cat(sig, ihdr(), iend()))
	ihdrCRC := crc32.ChecksumIEEE(append([]byte("IHDR"), make([]byte, 13)...))
	want := `{"valid":true,"size":45,"signature_valid":true,"chunks":[` +
		`{"type":"IHDR","offset":8,"length":13,"crc":"` + hex8(ihdrCRC) + `","crc_valid":true},` +
		`{"type":"IEND","offset":33,"length":0,"crc":"ae426082","crc_valid":true}],"errors":[]}` + "\n"
	if r.stdout != want || r.code != 0 {
		t.Fatalf("got %q (exit %d)\nwant %q", r.stdout, r.code, want)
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
	// Search for a payload whose CRC has a leading zero nibble.
	var payload []byte
	for i := 0; i < 1<<16; i++ {
		p := []byte{byte(i), byte(i >> 8)}
		if crc32.ChecksumIEEE(append([]byte("abCD"), p...)) < 0x10000000 {
			payload = p
			break
		}
	}
	data := cat(sig, ihdr(), chunk("abCD", payload), iend())
	rep := expectValid(t, data)
	c := rep.Chunks[1]
	if len(c.CRC) != 8 || c.CRC[0] != '0' {
		t.Fatalf("crc not zero-padded: %q", c.CRC)
	}
}

func TestStdin(t *testing.T) {
	data := minimal()
	r := runBin(t, data, "-")
	if r.code != 0 {
		t.Fatalf("exit %d stderr %q", r.code, r.stderr)
	}
	rep := decode(t, r)
	if rep.Size != len(data) || len(rep.Chunks) != 3 {
		t.Fatalf("%+v", rep)
	}
}

func TestStdinMalformed(t *testing.T) {
	r := runBin(t, []byte("nope"), "-")
	if r.code != 2 {
		t.Fatalf("exit %d", r.code)
	}
	if rep := decode(t, r); rep.Size != 4 || rep.SignatureValid {
		t.Fatalf("%+v", rep)
	}
}

func TestWellFormedEdgeCases(t *testing.T) {
	cases := map[string][]byte{
		"zero-length IDAT": cat(sig, ihdr(), chunk("IDAT", nil), iend()),
		"NUL in tEXt":      cat(sig, ihdr(), chunk("tEXt", []byte("key\x00val\x00\x00")), chunk("IDAT", []byte{0}), iend()),
		"multiple IDAT":    cat(sig, ihdr(), chunk("IDAT", []byte{1}), chunk("IDAT", []byte{2, 3}), chunk("IDAT", nil), iend()),
		"unknown type":     cat(sig, ihdr(), chunk("zzZZ", []byte("hello")), iend()),
		"no IDAT":          cat(sig, ihdr(), iend()),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) { expectValid(t, data) })
	}
}

func TestNULDataLength(t *testing.T) {
	payload := []byte("a\x00b\x00\x00\x00c")
	rep := expectValid(t, cat(sig, ihdr(), chunk("tEXt", payload), iend()))
	if rep.Chunks[1].Length != int64(len(payload)) {
		t.Fatalf("length %d", rep.Chunks[1].Length)
	}
}

func TestEmptyFile(t *testing.T) {
	rep := expectMalformed(t, nil, "0")
	if rep.Size != 0 || rep.SignatureValid || len(rep.Chunks) != 0 {
		t.Fatalf("%+v", rep)
	}
}

func TestBadSignature(t *testing.T) {
	data := minimal()
	data[1] = 'X'
	rep := expectMalformed(t, data, "0")
	if rep.SignatureValid {
		t.Fatal("signature_valid should be false")
	}
}

func TestShortSignature(t *testing.T) {
	rep := expectMalformed(t, sig[:5], "0")
	if rep.SignatureValid {
		t.Fatal("signature_valid should be false")
	}
}

func TestSignatureOnly(t *testing.T) {
	rep := expectMalformed(t, sig, "8")
	if !rep.SignatureValid || len(rep.Chunks) != 0 {
		t.Fatalf("%+v", rep)
	}
}

func TestBadCRC(t *testing.T) {
	bad := rawChunk(3, "IDAT", []byte{1, 2, 3}, 0xdeadbeef)
	data := cat(sig, ihdr(), bad, iend())
	rep := expectMalformed(t, data, "44") // CRC field: 33+8+3
	if chunkTypes(rep) != "IHDR,IDAT,IEND" {
		t.Fatalf("chunks %s", chunkTypes(rep))
	}
	c := rep.Chunks[1]
	if c.CRCValid || c.CRC != "deadbeef" {
		t.Fatalf("%+v", c)
	}
	if !rep.Chunks[0].CRCValid || !rep.Chunks[2].CRCValid {
		t.Fatal("other chunks should have valid CRC")
	}
}

func TestHugeLength(t *testing.T) {
	data := cat(sig, ihdr(), rawChunk(0xFFFFFFFF, "IDAT", []byte{1, 2, 3, 4}, 0))
	rep := expectMalformed(t, data, "33")
	if chunkTypes(rep) != "IHDR" {
		t.Fatalf("partial chunks %s", chunkTypes(rep))
	}
}

func TestLengthExceedsRemaining(t *testing.T) {
	full := chunk("IDAT", []byte{1, 2, 3, 4, 5})
	data := cat(sig, ihdr(), full[:12]) // header + 4 of 5 data bytes
	rep := expectMalformed(t, data, "33")
	if chunkTypes(rep) != "IHDR" {
		t.Fatalf("partial chunks %s", chunkTypes(rep))
	}
}

func TestMissingCRC(t *testing.T) {
	full := chunk("IDAT", []byte{1, 2, 3})
	data := cat(sig, ihdr(), full[:len(full)-2])
	rep := expectMalformed(t, data, "44")
	if chunkTypes(rep) != "IHDR" {
		t.Fatalf("partial chunks %s", chunkTypes(rep))
	}
}

func TestTruncatedHeader(t *testing.T) {
	data := cat(sig, ihdr(), []byte{0, 0, 0})
	rep := expectMalformed(t, data, "33")
	if chunkTypes(rep) != "IHDR" {
		t.Fatalf("partial chunks %s", chunkTypes(rep))
	}
}

func TestBadChunkType(t *testing.T) {
	for _, typ := range []string{"ID4T", "ID T", "\x00DAT", "IDA\xff"} {
		t.Run(typ, func(t *testing.T) {
			bad := rawChunk(1, typ, []byte{9}, crc32.ChecksumIEEE([]byte(typ+"\x09")))
			data := cat(sig, ihdr(), bad, iend())
			rep := expectMalformed(t, data, "")
			if chunkTypes(rep) != "IHDR" {
				t.Fatalf("partial chunks %s", chunkTypes(rep))
			}
			m := errPrefix.FindStringSubmatch(rep.Errors[0])
			if m[1] < "37" || m[1] > "40" {
				t.Fatalf("error offset %s not within type field 37..40", m[1])
			}
		})
	}
}

func TestFirstChunkNotIHDR(t *testing.T) {
	data := cat(sig, chunk("IDAT", []byte{1}), ihdr(), iend())
	rep := expectMalformed(t, data, "8")
	if len(rep.Chunks) != 3 {
		t.Fatalf("chunks %s", chunkTypes(rep))
	}
}

func TestIHDRWrongLength(t *testing.T) {
	data := cat(sig, chunk("IHDR", make([]byte, 12)), iend())
	expectMalformed(t, data, "8")
}

func TestMissingIEND(t *testing.T) {
	data := cat(sig, ihdr(), chunk("IDAT", []byte{1}))
	rep := expectMalformed(t, data, "46") // end of input
	if chunkTypes(rep) != "IHDR,IDAT" {
		t.Fatalf("chunks %s", chunkTypes(rep))
	}
}

func TestIENDNonZeroLength(t *testing.T) {
	data := cat(sig, ihdr(), chunk("IEND", []byte{1, 2}))
	rep := expectMalformed(t, data, "33")
	if chunkTypes(rep) != "IHDR,IEND" {
		t.Fatalf("chunks %s", chunkTypes(rep))
	}
}

func TestTrailingBytes(t *testing.T) {
	data := cat(minimal(), []byte{0})
	rep := expectMalformed(t, data, "60")
	if chunkTypes(rep) != "IHDR,IDAT,IEND" {
		t.Fatalf("chunks %s", chunkTypes(rep))
	}
}

func TestChunkAfterIEND(t *testing.T) {
	data := cat(sig, ihdr(), iend(), chunk("IDAT", []byte{1}))
	expectMalformed(t, data, "45")
}

func TestUsageErrors(t *testing.T) {
	for name, args := range map[string][]string{
		"no args":  nil,
		"two args": {"a", "b"},
		"three":    {"-", "-", "-"},
	} {
		t.Run(name, func(t *testing.T) {
			r := runBin(t, nil, args...)
			if r.code != 1 || r.stdout != "" || r.stderr == "" {
				t.Fatalf("%+v", r)
			}
		})
	}
}

func TestIOErrors(t *testing.T) {
	dir := t.TempDir()
	for name, p := range map[string]string{
		"missing":   filepath.Join(dir, "does-not-exist.png"),
		"directory": dir,
	} {
		t.Run(name, func(t *testing.T) {
			r := runBin(t, nil, p)
			if r.code != 1 || r.stdout != "" || r.stderr == "" {
				t.Fatalf("%+v", r)
			}
		})
	}
}

func TestUnreadableFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read any file")
	}
	p := filepath.Join(t.TempDir(), "secret.png")
	if err := os.WriteFile(p, minimal(), 0o000); err != nil {
		t.Fatal(err)
	}
	r := runBin(t, nil, p)
	if r.code != 1 || r.stdout != "" || r.stderr == "" {
		t.Fatalf("%+v", r)
	}
}
