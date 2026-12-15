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

// ---- fixture helpers (all fixtures are built in code) ----

var sig = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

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
	d[8] = 8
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
	return cat(sig, ihdr(), chunk("IDAT", []byte{0x78, 0x9c, 0x63, 0, 0, 0, 1, 0, 1}), iend())
}

// ---- subprocess runner ----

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
		t.Fatalf("binary not found at %s (set PNGDEC_BIN or run make build): %v", abs, err)
	}
	return abs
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
	return result{so.String(), se.String(), code}
}

func runFile(t *testing.T, data []byte) result {
	t.Helper()
	p := filepath.Join(t.TempDir(), "in.png")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return runBin(t, nil, p)
}

var errPrefix = regexp.MustCompile(`^offset (\d+): `)

func parse(t *testing.T, r result) report {
	t.Helper()
	out := r.stdout
	if !strings.HasSuffix(out, "\n") || strings.Count(out, "\n") != 1 {
		t.Fatalf("stdout must be one line ending in newline: %q", out)
	}
	line := strings.TrimSuffix(out, "\n")
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(line)); err != nil {
		t.Fatalf("invalid JSON %q: %v", line, err)
	}
	if compact.String() != line {
		t.Fatalf("JSON is not compact: %q", line)
	}
	var rep report
	dec := json.NewDecoder(strings.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rep); err != nil {
		t.Fatalf("decode %q: %v", line, err)
	}
	if !strings.HasPrefix(line, `{"valid":`) {
		t.Fatalf("bad key order: %q", line)
	}
	if rep.Chunks == nil || rep.Errors == nil {
		t.Fatalf("chunks/errors must be arrays, not null: %q", line)
	}
	for _, e := range rep.Errors {
		if !errPrefix.MatchString(e) {
			t.Fatalf("error lacks offset prefix: %q", e)
		}
	}
	if rep.Valid != (len(rep.Errors) == 0) {
		t.Fatalf("valid=%v but errors=%v", rep.Valid, rep.Errors)
	}
	return rep
}

func expectValid(t *testing.T, data []byte) report {
	t.Helper()
	r := runFile(t, data)
	if r.code != 0 {
		t.Fatalf("exit %d, want 0; stdout=%q stderr=%q", r.code, r.stdout, r.stderr)
	}
	rep := parse(t, r)
	if !rep.Valid || !rep.SignatureValid || rep.Size != len(data) {
		t.Fatalf("unexpected report: %+v", rep)
	}
	return rep
}

// expectMalformed checks exit 2, JSON shape, and that the first error is at wantOffset.
func expectMalformed(t *testing.T, data []byte, wantOffset int) report {
	t.Helper()
	r := runFile(t, data)
	if r.code != 2 {
		t.Fatalf("exit %d, want 2; stdout=%q stderr=%q", r.code, r.stdout, r.stderr)
	}
	rep := parse(t, r)
	if rep.Valid || len(rep.Errors) == 0 {
		t.Fatalf("expected invalid with errors: %+v", rep)
	}
	if rep.Size != len(data) {
		t.Fatalf("size %d want %d", rep.Size, len(data))
	}
	m := errPrefix.FindStringSubmatch(rep.Errors[0])
	if m[1] != itoa(wantOffset) {
		t.Fatalf("first error %q, want offset %d", rep.Errors[0], wantOffset)
	}
	if !strings.Contains(r.stderr, "offset "+itoa(wantOffset)) {
		t.Fatalf("stderr %q does not name offset %d", r.stderr, wantOffset)
	}
	return rep
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// ---- well-formed cases ----

func TestMinimalValid(t *testing.T) {
	data := minimal()
	rep := expectValid(t, data)
	if len(rep.Chunks) != 3 {
		t.Fatalf("chunks: %+v", rep.Chunks)
	}
	want := []struct {
		typ    string
		off    int
		length int64
	}{{"IHDR", 8, 13}, {"IDAT", 33, 9}, {"IEND", 54, 0}}
	for i, w := range want {
		c := rep.Chunks[i]
		if c.Type != w.typ || c.Offset != w.off || c.Length != w.length || !c.CRCValid {
			t.Errorf("chunk %d = %+v, want %+v", i, c, w)
		}
		if !regexp.MustCompile(`^[0-9a-f]{8}$`).MatchString(c.CRC) {
			t.Errorf("crc format %q", c.CRC)
		}
	}
	if rep.Chunks[2].CRC != "ae426082" {
		t.Errorf("IEND crc %q", rep.Chunks[2].CRC)
	}
}

func TestExactOutput(t *testing.T) {
	data := cat(sig, ihdr(), iend())
	r := runFile(t, data)
	ih := ihdr()
	crc := ih[len(ih)-4:]
	want := `{"valid":true,"size":45,"signature_valid":true,"chunks":[` +
		`{"type":"IHDR","offset":8,"length":13,"crc":"` + hexs(crc) + `","crc_valid":true},` +
		`{"type":"IEND","offset":33,"length":0,"crc":"ae426082","crc_valid":true}],"errors":[]}` + "\n"
	if r.stdout != want || r.code != 0 {
		t.Fatalf("got %q (exit %d)\nwant %q", r.stdout, r.code, want)
	}
	if r.stderr != "" {
		t.Errorf("unexpected stderr %q", r.stderr)
	}
}

func hexs(b []byte) string {
	const h = "0123456789abcdef"
	var s []byte
	for _, c := range b {
		s = append(s, h[c>>4], h[c&15])
	}
	return string(s)
}

func TestCRCZeroPadded(t *testing.T) {
	// Find a payload whose CRC has a leading zero nibble.
	var data []byte
	for i := 0; i < 100000; i++ {
		d := []byte{byte(i), byte(i >> 8), byte(i >> 16)}
		if crc32.ChecksumIEEE(append([]byte("abCd"), d...)) < 0x01000000 {
			data = d
			break
		}
	}
	if data == nil {
		t.Fatal("no fixture found")
	}
	rep := expectValid(t, cat(sig, ihdr(), chunk("abCd", data), iend()))
	c := rep.Chunks[1]
	if len(c.CRC) != 8 || !strings.HasPrefix(c.CRC, "0") {
		t.Fatalf("crc not zero-padded: %q", c.CRC)
	}
}

func TestZeroLengthIDAT(t *testing.T) {
	rep := expectValid(t, cat(sig, ihdr(), chunk("IDAT", nil), iend()))
	if rep.Chunks[1].Type != "IDAT" || rep.Chunks[1].Length != 0 {
		t.Fatalf("%+v", rep.Chunks[1])
	}
}

func TestNULInData(t *testing.T) {
	text := []byte("Comment\x00hello\x00\x00world")
	rep := expectValid(t, cat(sig, ihdr(), chunk("tEXt", text), iend()))
	if rep.Chunks[1].Length != int64(len(text)) {
		t.Fatalf("length %d want %d", rep.Chunks[1].Length, len(text))
	}
}

func TestMultipleIDAT(t *testing.T) {
	rep := expectValid(t, cat(sig, ihdr(), chunk("IDAT", []byte{1, 2}), chunk("IDAT", []byte{3}), chunk("IDAT", []byte{4, 5, 6}), iend()))
	if len(rep.Chunks) != 5 {
		t.Fatalf("%+v", rep.Chunks)
	}
}

func TestUnknownChunkType(t *testing.T) {
	rep := expectValid(t, cat(sig, ihdr(), chunk("zzZz", []byte("x")), iend()))
	if rep.Chunks[1].Type != "zzZz" {
		t.Fatalf("%+v", rep.Chunks[1])
	}
}

func TestStdin(t *testing.T) {
	data := minimal()
	r := runBin(t, data, "-")
	if r.code != 0 {
		t.Fatalf("exit %d stderr %q", r.code, r.stderr)
	}
	rep := parse(t, r)
	if rep.Size != len(data) || len(rep.Chunks) != 3 {
		t.Fatalf("%+v", rep)
	}
	fileOut := runFile(t, data).stdout
	if fileOut != r.stdout {
		t.Fatalf("stdin and file output differ:\n%q\n%q", r.stdout, fileOut)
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

// ---- malformed cases ----

func TestEmptyFile(t *testing.T) {
	rep := expectMalformed(t, []byte{}, 0)
	if rep.Size != 0 || rep.SignatureValid || len(rep.Chunks) != 0 {
		t.Fatalf("%+v", rep)
	}
}

func TestEmptyStdin(t *testing.T) {
	r := runBin(t, []byte{}, "-")
	if r.code != 2 {
		t.Fatalf("exit %d", r.code)
	}
	rep := parse(t, r)
	if rep.Size != 0 || rep.SignatureValid || len(rep.Chunks) != 0 {
		t.Fatalf("%+v", rep)
	}
}

func TestShortSignature(t *testing.T) {
	rep := expectMalformed(t, sig[:5], 0)
	if rep.SignatureValid || len(rep.Chunks) != 0 {
		t.Fatalf("%+v", rep)
	}
}

func TestBadSignature(t *testing.T) {
	data := minimal()
	data[1] = 'X'
	rep := expectMalformed(t, data, 0)
	if rep.SignatureValid {
		t.Fatal("signature_valid should be false")
	}
}

func TestSignatureOnly(t *testing.T) {
	rep := expectMalformed(t, sig, 8)
	if !rep.SignatureValid || len(rep.Chunks) != 0 {
		t.Fatalf("%+v", rep)
	}
}

func TestHugeLength(t *testing.T) {
	bad := []byte{0xFF, 0xFF, 0xFF, 0xFF, 'I', 'D', 'A', 'T', 1, 2, 3}
	data := cat(sig, ihdr(), bad)
	rep := expectMalformed(t, data, 33)
	if len(rep.Chunks) != 1 || rep.Chunks[0].Type != "IHDR" {
		t.Fatalf("partial chunks wrong: %+v", rep.Chunks)
	}
}

func TestLengthExceedsRemaining(t *testing.T) {
	c := chunk("IDAT", []byte{1, 2, 3, 4})
	binary.BigEndian.PutUint32(c, 100)
	rep := expectMalformed(t, cat(sig, ihdr(), c), 33)
	if len(rep.Chunks) != 1 {
		t.Fatalf("%+v", rep.Chunks)
	}
}

func TestMissingCRC(t *testing.T) {
	c := chunk("IDAT", []byte{1, 2, 3, 4})
	rep := expectMalformed(t, cat(sig, ihdr(), c[:len(c)-2]), 33)
	if len(rep.Chunks) != 1 {
		t.Fatalf("%+v", rep.Chunks)
	}
}

func TestTruncatedHeader(t *testing.T) {
	rep := expectMalformed(t, cat(sig, ihdr(), []byte{0, 0, 0}), 33)
	if len(rep.Chunks) != 1 {
		t.Fatalf("%+v", rep.Chunks)
	}
}

func TestBadCRC(t *testing.T) {
	c := chunk("IDAT", []byte{1, 2, 3})
	c[len(c)-1] ^= 0xFF
	rep := expectMalformed(t, cat(sig, ihdr(), c, iend()), 33)
	if len(rep.Chunks) != 3 || rep.Chunks[1].CRCValid || !rep.Chunks[0].CRCValid || !rep.Chunks[2].CRCValid {
		t.Fatalf("%+v", rep.Chunks)
	}
}

func TestCRCCoversTypeNotLength(t *testing.T) {
	// CRC computed over data only (wrong) must be flagged.
	c := chunk("IDAT", []byte{9, 9})
	binary.BigEndian.PutUint32(c[len(c)-4:], crc32.ChecksumIEEE([]byte{9, 9}))
	expectMalformed(t, cat(sig, ihdr(), c, iend()), 33)
}

func TestBadChunkType(t *testing.T) {
	for _, typ := range []string{"ID1T", "ID T", "IDA\x00", "IDA\xc3"} {
		t.Run(hexs([]byte(typ)), func(t *testing.T) {
			rep := expectMalformed(t, cat(sig, ihdr(), chunk(typ, []byte{1}), iend()), 33)
			if len(rep.Chunks) < 1 {
				t.Fatalf("%+v", rep.Chunks)
			}
		})
	}
}

func TestFirstNotIHDR(t *testing.T) {
	rep := expectMalformed(t, cat(sig, chunk("IDAT", nil), ihdr(), iend()), 8)
	if len(rep.Chunks) != 3 {
		t.Fatalf("%+v", rep.Chunks)
	}
}

func TestIHDRWrongLength(t *testing.T) {
	expectMalformed(t, cat(sig, chunk("IHDR", make([]byte, 12)), iend()), 8)
	expectMalformed(t, cat(sig, chunk("IHDR", make([]byte, 14)), iend()), 8)
}

func TestMissingIEND(t *testing.T) {
	data := cat(sig, ihdr(), chunk("IDAT", []byte{1}))
	rep := expectMalformed(t, data, len(data))
	if len(rep.Chunks) != 2 {
		t.Fatalf("%+v", rep.Chunks)
	}
}

func TestIENDWrongLength(t *testing.T) {
	expectMalformed(t, cat(sig, ihdr(), chunk("IEND", []byte{0})), 33)
}

func TestTrailingBytes(t *testing.T) {
	base := cat(sig, ihdr(), iend())
	rep := expectMalformed(t, cat(base, []byte{0}), len(base))
	if len(rep.Chunks) != 2 {
		t.Fatalf("%+v", rep.Chunks)
	}
}

func TestTrailingChunkAfterIEND(t *testing.T) {
	base := cat(sig, ihdr(), iend())
	expectMalformed(t, cat(base, chunk("tEXt", []byte("x")), iend()), len(base))
}

// ---- usage and I/O errors ----

func expectExit1(t *testing.T, r result) {
	t.Helper()
	if r.code != 1 {
		t.Fatalf("exit %d, want 1", r.code)
	}
	if r.stdout != "" {
		t.Fatalf("stdout must be empty, got %q", r.stdout)
	}
	if r.stderr == "" {
		t.Fatal("expected diagnostic on stderr")
	}
}

func TestNoArgs(t *testing.T) { expectExit1(t, runBin(t, nil)) }

func TestTooManyArgs(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.png")
	os.WriteFile(p, minimal(), 0o644)
	expectExit1(t, runBin(t, nil, p, p))
}

func TestMissingFile(t *testing.T) {
	expectExit1(t, runBin(t, nil, filepath.Join(t.TempDir(), "nope.png")))
}

func TestDirectory(t *testing.T) { expectExit1(t, runBin(t, nil, t.TempDir())) }

func TestUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read any file")
	}
	p := filepath.Join(t.TempDir(), "locked.png")
	os.WriteFile(p, minimal(), 0o000)
	expectExit1(t, runBin(t, nil, p))
}
