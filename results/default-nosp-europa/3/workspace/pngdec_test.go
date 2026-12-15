package main_test

// Black-box tests: every case runs the built binary (PNGDEC_BIN, default
// ./pngdec) as a subprocess and inspects stdout, stderr and the exit code.
// All fixtures are constructed in code.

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

func png(chunks ...[]byte) []byte {
	out := append([]byte{}, sig...)
	for _, c := range chunks {
		out = append(out, c...)
	}
	return out
}

func minimal() []byte { return png(ihdr(), mkChunk("IDAT", []byte{1, 2, 3}), iend()) }

type chunkOut struct {
	Type     string `json:"type"`
	Offset   int64  `json:"offset"`
	Length   int64  `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type result struct {
	Valid          bool       `json:"valid"`
	Size           int64      `json:"size"`
	SignatureValid bool       `json:"signature_valid"`
	Chunks         []chunkOut `json:"chunks"`
	Errors         []string   `json:"errors"`
}

type runOut struct {
	stdout, stderr string
	code           int
	res            result
}

func runBin(t *testing.T, stdin []byte, args ...string) runOut {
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
	r := runOut{stdout: so.String(), stderr: se.String(), code: code}
	if code != 1 {
		checkJSONShape(t, r.stdout)
		if err := json.Unmarshal(so.Bytes(), &r.res); err != nil {
			t.Fatalf("bad JSON %q: %v", r.stdout, err)
		}
	}
	return r
}

// runFile writes data to a temp file and runs the binary on it.
func runFile(t *testing.T, data []byte) runOut {
	t.Helper()
	p := filepath.Join(t.TempDir(), "in.png")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return runBin(t, nil, p)
}

var topKeys = regexp.MustCompile(`^\{"valid":(true|false),"size":\d+,"signature_valid":(true|false),"chunks":\[(.*)\],"errors":\[(.*)\]\}\n$`)
var chunkRe = regexp.MustCompile(`^\{"type":"[^"]*","offset":\d+,"length":\d+,"crc":"[0-9a-f]{8}","crc_valid":(true|false)\}$`)

func checkJSONShape(t *testing.T, s string) {
	t.Helper()
	if strings.Count(s, "\n") != 1 {
		t.Fatalf("expected exactly one trailing newline: %q", s)
	}
	m := topKeys.FindStringSubmatch(s)
	if m == nil {
		t.Fatalf("output does not match contract shape: %q", s)
	}
	if m[3] != "" {
		var raw []json.RawMessage
		if err := json.Unmarshal([]byte("["+m[3]+"]"), &raw); err != nil {
			t.Fatalf("chunks: %v", err)
		}
		for _, c := range raw {
			if !chunkRe.Match(c) {
				t.Fatalf("chunk shape wrong: %s", c)
			}
		}
	}
}

func expectValid(t *testing.T, r runOut) {
	t.Helper()
	if r.code != 0 || !r.res.Valid || len(r.res.Errors) != 0 || r.res.Errors == nil {
		t.Fatalf("expected valid; code=%d out=%q err=%q", r.code, r.stdout, r.stderr)
	}
}

func expectMalformed(t *testing.T, r runOut, firstOffset string) {
	t.Helper()
	if r.code != 2 || r.res.Valid || len(r.res.Errors) == 0 {
		t.Fatalf("expected malformed; code=%d out=%q", r.code, r.stdout)
	}
	if r.res.Chunks == nil {
		t.Fatalf("chunks must be an array, not null")
	}
	for _, e := range r.res.Errors {
		if !regexp.MustCompile(`^offset \d+: `).MatchString(e) {
			t.Fatalf("error lacks offset prefix: %q", e)
		}
	}
	want := "offset " + firstOffset + ": "
	if !strings.HasPrefix(r.res.Errors[0], want) {
		t.Fatalf("first error %q, want prefix %q", r.res.Errors[0], want)
	}
	if !strings.Contains(r.stderr, firstOffset) {
		t.Fatalf("stderr %q does not mention offset %s", r.stderr, firstOffset)
	}
}

func types(r runOut) string {
	var s []string
	for _, c := range r.res.Chunks {
		s = append(s, c.Type)
	}
	return strings.Join(s, ",")
}

func TestMinimalValid(t *testing.T) {
	data := minimal()
	r := runFile(t, data)
	expectValid(t, r)
	if r.res.Size != int64(len(data)) || !r.res.SignatureValid {
		t.Fatalf("size/sig wrong: %+v", r.res)
	}
	if types(r) != "IHDR,IDAT,IEND" {
		t.Fatalf("types %s", types(r))
	}
	wantOff := []int64{8, 33, 48}
	wantLen := []int64{13, 3, 0}
	for i, c := range r.res.Chunks {
		if c.Offset != wantOff[i] || c.Length != wantLen[i] || !c.CRCValid {
			t.Fatalf("chunk %d: %+v", i, c)
		}
	}
	if r.res.Chunks[2].CRC != "ae426082" {
		t.Fatalf("IEND crc %s", r.res.Chunks[2].CRC)
	}
	if r.stderr != "" {
		t.Fatalf("unexpected stderr %q", r.stderr)
	}
}

func TestStdin(t *testing.T) {
	r := runBin(t, minimal(), "-")
	expectValid(t, r)
	if r.res.Size != int64(len(minimal())) {
		t.Fatalf("size %d", r.res.Size)
	}
}

func TestCRCZeroPadded(t *testing.T) {
	// Find a payload whose CRC has a leading zero nibble.
	var c []byte
	for i := 0; ; i++ {
		d := []byte{byte(i), byte(i >> 8)}
		if crc32.ChecksumIEEE(append([]byte("abCd"), d...)) < 0x10000000 {
			c = mkChunk("abCd", d)
			break
		}
	}
	r := runFile(t, png(ihdr(), c, iend()))
	expectValid(t, r)
	if crc := r.res.Chunks[1].CRC; len(crc) != 8 || crc[0] != '0' {
		t.Fatalf("crc not zero padded: %s", crc)
	}
}

func TestWellFormedEdgeCases(t *testing.T) {
	cases := map[string][]byte{
		"zero-length IDAT": png(ihdr(), mkChunk("IDAT", nil), iend()),
		"NUL in tEXt":      png(ihdr(), mkChunk("tEXt", []byte("key\x00val\x00\x00ue")), iend()),
		"multiple IDAT":    png(ihdr(), mkChunk("IDAT", []byte{1}), mkChunk("IDAT", []byte{2}), mkChunk("IDAT", nil), iend()),
		"unknown type":     png(ihdr(), mkChunk("zZzZ", []byte("hello")), iend()),
		"IHDR then IEND":   png(ihdr(), iend()),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) { expectValid(t, runFile(t, data)) })
	}
	r := runFile(t, cases["NUL in tEXt"])
	if r.res.Chunks[1].Length != 11 {
		t.Fatalf("tEXt length %d", r.res.Chunks[1].Length)
	}
}

func TestEmptyFile(t *testing.T) {
	r := runFile(t, nil)
	expectMalformed(t, r, "0")
	if r.res.Size != 0 || r.res.SignatureValid || len(r.res.Chunks) != 0 {
		t.Fatalf("%+v", r.res)
	}
	if !strings.Contains(r.stdout, `"chunks":[]`) {
		t.Fatalf("chunks must be [] : %s", r.stdout)
	}
}

func TestEmptyStdin(t *testing.T) {
	r := runBin(t, []byte{}, "-")
	expectMalformed(t, r, "0")
}

func TestShortSignature(t *testing.T) {
	r := runFile(t, sig[:5])
	expectMalformed(t, r, "0")
	if r.res.SignatureValid || r.res.Size != 5 {
		t.Fatalf("%+v", r.res)
	}
}

func TestBadSignature(t *testing.T) {
	data := minimal()
	data[1] = 'X'
	r := runFile(t, data)
	expectMalformed(t, r, "0")
	if r.res.SignatureValid {
		t.Fatal("signature_valid should be false")
	}
}

func TestBadCRC(t *testing.T) {
	data := minimal()
	// corrupt IDAT CRC (IDAT at 33, data 3 bytes, CRC at 44)
	data[44] ^= 0xFF
	r := runFile(t, data)
	expectMalformed(t, r, "44")
	if types(r) != "IHDR,IDAT,IEND" || r.res.Chunks[1].CRCValid || !r.res.Chunks[2].CRCValid {
		t.Fatalf("%+v", r.res.Chunks)
	}
}

func TestBadCRCFromCorruptData(t *testing.T) {
	data := minimal()
	data[41] ^= 0x01 // IDAT data byte
	r := runFile(t, data)
	expectMalformed(t, r, "44")
	if r.res.Chunks[1].CRCValid {
		t.Fatal("expected crc_valid false")
	}
}

func TestHugeLength(t *testing.T) {
	bad := []byte{0xFF, 0xFF, 0xFF, 0xFF, 'I', 'D', 'A', 'T', 1, 2, 3}
	r := runFile(t, png(ihdr(), bad))
	expectMalformed(t, r, "33")
	if types(r) != "IHDR" {
		t.Fatalf("partial chunks wrong: %s", types(r))
	}
}

func TestLengthExceedsRemaining(t *testing.T) {
	c := mkChunk("IDAT", []byte{1, 2, 3, 4, 5})
	data := png(ihdr(), c)
	data = data[:len(data)-6] // truncate inside data
	r := runFile(t, data)
	expectMalformed(t, r, "33")
	if types(r) != "IHDR" {
		t.Fatalf("partial chunks wrong: %s", types(r))
	}
}

func TestMissingCRC(t *testing.T) {
	data := png(ihdr(), mkChunk("IDAT", []byte{1, 2}))
	data = data[:len(data)-2]
	r := runFile(t, data)
	expectMalformed(t, r, "43")
	if types(r) != "IHDR" {
		t.Fatalf("partial chunks wrong: %s", types(r))
	}
}

func TestTruncatedHeader(t *testing.T) {
	data := append(png(ihdr()), 0, 0, 0)
	r := runFile(t, data)
	expectMalformed(t, r, "33")
	if types(r) != "IHDR" {
		t.Fatal(types(r))
	}
}

func TestBadType(t *testing.T) {
	for _, typ := range []string{"ID1T", "ID T", "ID\x00T", "\xffDAT"} {
		t.Run(typ, func(t *testing.T) {
			r := runFile(t, png(ihdr(), mkChunk(typ, []byte{1}), iend()))
			expectMalformed(t, r, "37")
			if types(r) != "IHDR" {
				t.Fatal(types(r))
			}
		})
	}
}

func TestFirstChunkNotIHDR(t *testing.T) {
	r := runFile(t, png(mkChunk("IDAT", nil), ihdr(), iend()))
	expectMalformed(t, r, "8")
	if types(r) != "IDAT,IHDR,IEND" {
		t.Fatal(types(r))
	}
}

func TestIHDRWrongLength(t *testing.T) {
	r := runFile(t, png(mkChunk("IHDR", make([]byte, 12)), iend()))
	expectMalformed(t, r, "8")
	if r.res.Chunks[0].Length != 12 {
		t.Fatal(r.res.Chunks)
	}
}

func TestMissingIEND(t *testing.T) {
	data := png(ihdr(), mkChunk("IDAT", nil))
	r := runFile(t, data)
	expectMalformed(t, r, "45")
	if types(r) != "IHDR,IDAT" {
		t.Fatal(types(r))
	}
}

func TestIENDWrongLength(t *testing.T) {
	r := runFile(t, png(ihdr(), mkChunk("IEND", []byte{0})))
	expectMalformed(t, r, "33")
}

func TestTrailingBytes(t *testing.T) {
	data := append(minimal(), 0)
	r := runFile(t, data)
	expectMalformed(t, r, "60")
	if types(r) != "IHDR,IDAT,IEND" || r.res.Size != 61 {
		t.Fatalf("%+v", r.res)
	}
}

func TestSignatureOnly(t *testing.T) {
	r := runFile(t, sig)
	expectMalformed(t, r, "8")
	if !r.res.SignatureValid || len(r.res.Chunks) != 0 {
		t.Fatalf("%+v", r.res)
	}
}

func TestUsageAndIOErrors(t *testing.T) {
	dir := t.TempDir()
	cases := map[string][]string{
		"no args":      {},
		"two args":     {"a", "b"},
		"missing file": {filepath.Join(dir, "nope.png")},
		"directory":    {dir},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			r := runBin(t, nil, args...)
			if r.code != 1 {
				t.Fatalf("code %d", r.code)
			}
			if r.stdout != "" {
				t.Fatalf("stdout must be empty: %q", r.stdout)
			}
			if r.stderr == "" {
				t.Fatal("expected diagnostic on stderr")
			}
		})
	}
}
