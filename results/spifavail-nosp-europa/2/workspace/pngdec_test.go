package main_test

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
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
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("binary not found at %q (set PNGDEC_BIN or run make build): %v", p, err)
	}
	return p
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

func cat(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func ihdr() []byte { return mkChunk("IHDR", make([]byte, 13)) }
func iend() []byte { return mkChunk("IEND", nil) }
func minimal() []byte {
	return cat(sig, ihdr(), mkChunk("IDAT", []byte{1, 2, 3}), iend())
}

type chunkOut struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int64  `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type result struct {
	Valid          bool       `json:"valid"`
	Size           int        `json:"size"`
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
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("run: %v", err)
	}
	r := runOut{stdout: so.String(), stderr: se.String(), code: code}
	if code != 1 {
		if !strings.HasSuffix(r.stdout, "\n") || strings.Count(r.stdout, "\n") != 1 {
			t.Fatalf("stdout must be one line ending in newline: %q", r.stdout)
		}
		if err := json.Unmarshal([]byte(r.stdout), &r.res); err != nil {
			t.Fatalf("bad JSON %q: %v", r.stdout, err)
		}
	}
	return r
}

func runData(t *testing.T, data []byte) runOut {
	t.Helper()
	return runBin(t, data, "-")
}

var errRe = regexp.MustCompile(`^offset (\d+): .+`)

func expectMalformed(t *testing.T, r runOut, firstOffset string) {
	t.Helper()
	if r.code != 2 {
		t.Fatalf("exit code %d, want 2; stdout=%s stderr=%s", r.code, r.stdout, r.stderr)
	}
	if r.res.Valid {
		t.Fatalf("valid=true for malformed input")
	}
	if len(r.res.Errors) == 0 {
		t.Fatalf("no errors reported")
	}
	for _, e := range r.res.Errors {
		if !errRe.MatchString(e) {
			t.Fatalf("error %q not of form 'offset N: ...'", e)
		}
	}
	if !strings.HasPrefix(r.res.Errors[0], "offset "+firstOffset+": ") {
		t.Fatalf("first error %q, want offset %s", r.res.Errors[0], firstOffset)
	}
	if !strings.Contains(r.stderr, firstOffset) {
		t.Fatalf("stderr %q does not name offset %s", r.stderr, firstOffset)
	}
}

func chunkTypes(r runOut) []string {
	var s []string
	for _, c := range r.res.Chunks {
		s = append(s, c.Type)
	}
	return s
}

func TestValidMinimalExactOutput(t *testing.T) {
	data := minimal()
	r := runData(t, data)
	if r.code != 0 || r.stderr != "" {
		t.Fatalf("code=%d stderr=%q", r.code, r.stderr)
	}
	crc := func(typ string, d []byte) string {
		return fmt.Sprintf("%08x", crc32.ChecksumIEEE(append([]byte(typ), d...)))
	}
	want := `{"valid":true,"size":` + itoa(len(data)) + `,"signature_valid":true,"chunks":[` +
		`{"type":"IHDR","offset":8,"length":13,"crc":"` + crc("IHDR", make([]byte, 13)) + `","crc_valid":true},` +
		`{"type":"IDAT","offset":33,"length":3,"crc":"` + crc("IDAT", []byte{1, 2, 3}) + `","crc_valid":true},` +
		`{"type":"IEND","offset":48,"length":0,"crc":"ae426082","crc_valid":true}` +
		`],"errors":[]}` + "\n"
	if r.stdout != want {
		t.Fatalf("stdout\n got %s\nwant %s", r.stdout, want)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestValidFromFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.png")
	if err := os.WriteFile(p, minimal(), 0o644); err != nil {
		t.Fatal(err)
	}
	r := runBin(t, nil, p)
	if r.code != 0 || !r.res.Valid || len(r.res.Chunks) != 3 || len(r.res.Errors) != 0 {
		t.Fatalf("unexpected: %+v", r)
	}
}

func TestValidVariants(t *testing.T) {
	cases := map[string][]byte{
		"zero-length IDAT":   cat(sig, ihdr(), mkChunk("IDAT", nil), iend()),
		"NUL in tEXt":        cat(sig, ihdr(), mkChunk("tEXt", []byte("key\x00val\x00ue")), iend()),
		"multiple IDAT":      cat(sig, ihdr(), mkChunk("IDAT", []byte{1}), mkChunk("IDAT", []byte{2}), mkChunk("IDAT", []byte{3}), iend()),
		"unknown chunk type": cat(sig, ihdr(), mkChunk("zzZZ", []byte("hello")), iend()),
		"IHDR then IEND":     cat(sig, ihdr(), iend()),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			r := runData(t, data)
			if r.code != 0 || !r.res.Valid || len(r.res.Errors) != 0 || !r.res.SignatureValid {
				t.Fatalf("expected valid: code=%d out=%s err=%s", r.code, r.stdout, r.stderr)
			}
			if r.res.Size != len(data) {
				t.Fatalf("size %d want %d", r.res.Size, len(data))
			}
		})
	}
}

func TestNULDataLength(t *testing.T) {
	payload := []byte("a\x00\x00\x00b\x00c")
	r := runData(t, cat(sig, ihdr(), mkChunk("tEXt", payload), iend()))
	if r.res.Chunks[1].Length != int64(len(payload)) {
		t.Fatalf("length %d want %d", r.res.Chunks[1].Length, len(payload))
	}
}

func TestZeroByteFile(t *testing.T) {
	r := runData(t, []byte{})
	expectMalformed(t, r, "0")
	if r.res.Size != 0 || r.res.SignatureValid || len(r.res.Chunks) != 0 {
		t.Fatalf("unexpected: %s", r.stdout)
	}
	if !strings.Contains(r.stdout, `"chunks":[]`) || !strings.Contains(r.stdout, `"errors":["`) {
		t.Fatalf("arrays must be JSON arrays: %s", r.stdout)
	}
}

func TestBadSignature(t *testing.T) {
	data := minimal()
	data[1] = 'X'
	r := runData(t, data)
	expectMalformed(t, r, "0")
	if r.res.SignatureValid {
		t.Fatal("signature_valid should be false")
	}
	if len(r.res.Chunks) != 3 {
		t.Fatalf("expected chunks still reported, got %v", chunkTypes(r))
	}
}

func TestShortSignature(t *testing.T) {
	r := runData(t, sig[:5])
	expectMalformed(t, r, "0")
	if r.res.Size != 5 || r.res.SignatureValid {
		t.Fatalf("unexpected: %s", r.stdout)
	}
}

func TestSignatureOnly(t *testing.T) {
	r := runData(t, sig)
	expectMalformed(t, r, "8")
	if !r.res.SignatureValid || len(r.res.Chunks) != 0 {
		t.Fatalf("unexpected: %s", r.stdout)
	}
}

func TestHugeLength(t *testing.T) {
	bad := []byte{0xFF, 0xFF, 0xFF, 0xFF, 'I', 'D', 'A', 'T', 0, 0, 0, 0}
	r := runData(t, cat(sig, ihdr(), bad))
	expectMalformed(t, r, "33")
	if got := chunkTypes(r); len(got) != 1 || got[0] != "IHDR" {
		t.Fatalf("partial chunks = %v, want [IHDR]", got)
	}
}

func TestLengthExceedsRemaining(t *testing.T) {
	c := mkChunk("IDAT", []byte{1, 2, 3, 4})
	r := runData(t, cat(sig, ihdr(), c[:10]))
	expectMalformed(t, r, "33")
	if len(r.res.Chunks) != 1 {
		t.Fatalf("partial chunks = %v", chunkTypes(r))
	}
}

func TestMissingCRC(t *testing.T) {
	c := iend()
	r := runData(t, cat(sig, ihdr(), c[:len(c)-2]))
	expectMalformed(t, r, "33")
	if len(r.res.Chunks) != 1 {
		t.Fatalf("partial chunks = %v", chunkTypes(r))
	}
}

func TestTruncatedHeader(t *testing.T) {
	r := runData(t, cat(sig, ihdr(), []byte{0, 0, 0}))
	expectMalformed(t, r, "33")
	if len(r.res.Chunks) != 1 {
		t.Fatalf("partial chunks = %v", chunkTypes(r))
	}
}

func TestBadCRC(t *testing.T) {
	idat := mkChunk("IDAT", []byte{9, 9})
	idat[len(idat)-1] ^= 0xFF
	r := runData(t, cat(sig, ihdr(), idat, iend()))
	expectMalformed(t, r, "33")
	if len(r.res.Chunks) != 3 {
		t.Fatalf("chunks = %v", chunkTypes(r))
	}
	c := r.res.Chunks[1]
	if c.CRCValid || len(c.CRC) != 8 || strings.ToLower(c.CRC) != c.CRC {
		t.Fatalf("bad crc fields: %+v", c)
	}
	if !r.res.Chunks[0].CRCValid || !r.res.Chunks[2].CRCValid {
		t.Fatal("other chunks should have valid CRCs")
	}
}

func TestCRCZeroPadded(t *testing.T) {
	c := mkChunk("IDAT", nil)
	copy(c[8:], []byte{0, 0, 0x0a, 0xbc})
	r := runData(t, cat(sig, ihdr(), c, iend()))
	if r.res.Chunks[1].CRC != "00000abc" {
		t.Fatalf("crc %q want 00000abc", r.res.Chunks[1].CRC)
	}
}

func TestInvalidChunkType(t *testing.T) {
	for _, typ := range []string{"ID1T", "ID T", "ID\x00T", "IDA\xff"} {
		r := runData(t, cat(sig, ihdr(), mkChunk(typ, []byte{1}), iend()))
		expectMalformed(t, r, "33")
	}
}

func TestFirstChunkNotIHDR(t *testing.T) {
	r := runData(t, cat(sig, mkChunk("IDAT", nil), ihdr(), iend()))
	expectMalformed(t, r, "8")
}

func TestIHDRWrongLength(t *testing.T) {
	r := runData(t, cat(sig, mkChunk("IHDR", make([]byte, 12)), iend()))
	expectMalformed(t, r, "8")
	if r.res.Chunks[0].Length != 12 {
		t.Fatalf("length %d", r.res.Chunks[0].Length)
	}
}

func TestMissingIEND(t *testing.T) {
	data := cat(sig, ihdr(), mkChunk("IDAT", nil))
	r := runData(t, data)
	expectMalformed(t, r, itoa(len(data)))
	if len(r.res.Chunks) != 2 {
		t.Fatalf("chunks = %v", chunkTypes(r))
	}
}

func TestIENDNonZeroLength(t *testing.T) {
	r := runData(t, cat(sig, ihdr(), mkChunk("IEND", []byte{1})))
	expectMalformed(t, r, "33")
}

func TestTrailingBytes(t *testing.T) {
	data := cat(minimal(), []byte{0})
	r := runData(t, data)
	expectMalformed(t, r, itoa(len(data)-1))
	if len(r.res.Chunks) != 3 || r.res.Size != len(data) {
		t.Fatalf("unexpected: %s", r.stdout)
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{{}, {"a", "b"}} {
		r := runBin(t, nil, args...)
		if r.code != 1 || r.stdout != "" || r.stderr == "" {
			t.Fatalf("args %v: code=%d stdout=%q stderr=%q", args, r.code, r.stdout, r.stderr)
		}
	}
}

func TestIOErrors(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{filepath.Join(dir, "missing.png"), dir} {
		r := runBin(t, nil, p)
		if r.code != 1 || r.stdout != "" || r.stderr == "" {
			t.Fatalf("%s: code=%d stdout=%q stderr=%q", p, r.code, r.stdout, r.stderr)
		}
	}
}

func TestKeyOrder(t *testing.T) {
	data := minimal()
	data[0] = 0
	r := runData(t, data)
	re := regexp.MustCompile(`^\{"valid":(true|false),"size":\d+,"signature_valid":(true|false),"chunks":\[(\{"type":"[^"]*","offset":\d+,"length":\d+,"crc":"[0-9a-f]{8}","crc_valid":(true|false)\},?)*\],"errors":\[.*\]\}\n$`)
	if !re.MatchString(r.stdout) {
		t.Fatalf("output shape mismatch: %s", r.stdout)
	}
}
