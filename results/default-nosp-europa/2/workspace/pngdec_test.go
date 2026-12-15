package main_test

// These tests drive the built binary as a subprocess (path from PNGDEC_BIN,
// default ./pngdec). All fixtures are constructed in code.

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

func ihdr() []byte {
	d := []byte{0, 0, 0, 1, 0, 0, 0, 1, 8, 2, 0, 0, 0}
	return mkChunk("IHDR", d)
}

func iend() []byte { return mkChunk("IEND", nil) }

func cat(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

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

type reportOut struct {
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

func runData(t *testing.T, data []byte) (result, reportOut) {
	t.Helper()
	f := filepath.Join(t.TempDir(), "in.png")
	if err := os.WriteFile(f, data, 0o644); err != nil {
		t.Fatal(err)
	}
	res := runBin(t, nil, f)
	return res, parse(t, res)
}

var keyOrder = regexp.MustCompile(`^\{"valid":(true|false),"size":\d+,"signature_valid":(true|false),"chunks":\[.*\],"errors":\[.*\]\}\n$`)
var chunkRe = regexp.MustCompile(`^\{"type":"[A-Za-z]{4}","offset":\d+,"length":\d+,"crc":"[0-9a-f]{8}","crc_valid":(true|false)\}$`)
var errRe = regexp.MustCompile(`^offset (\d+): `)

func parse(t *testing.T, res result) reportOut {
	t.Helper()
	if !keyOrder.MatchString(res.stdout) {
		t.Fatalf("stdout not in expected compact shape: %q", res.stdout)
	}
	var compact bytes.Buffer
	body := strings.TrimSuffix(res.stdout, "\n")
	if err := json.Compact(&compact, []byte(body)); err != nil || compact.String() != body || strings.Contains(body, "\n") {
		t.Fatalf("stdout not compact JSON: %q", res.stdout)
	}
	var raw struct {
		Chunks []json.RawMessage `json:"chunks"`
	}
	if err := json.Unmarshal([]byte(res.stdout), &raw); err != nil {
		t.Fatalf("bad json: %v", err)
	}
	for _, c := range raw.Chunks {
		if !chunkRe.Match(c) {
			t.Fatalf("chunk not in expected shape: %s", c)
		}
	}
	var r reportOut
	if err := json.Unmarshal([]byte(res.stdout), &r); err != nil {
		t.Fatalf("bad json: %v", err)
	}
	for _, e := range r.Errors {
		if !errRe.MatchString(e) {
			t.Fatalf("error lacks offset prefix: %q", e)
		}
	}
	return r
}

func expectValid(t *testing.T, data []byte) reportOut {
	t.Helper()
	res, r := runData(t, data)
	if res.code != 0 || !r.Valid || len(r.Errors) != 0 || !r.SignatureValid {
		t.Fatalf("expected valid; code=%d stdout=%s stderr=%s", res.code, res.stdout, res.stderr)
	}
	if r.Size != len(data) {
		t.Fatalf("size %d, want %d", r.Size, len(data))
	}
	return r
}

func expectMalformed(t *testing.T, data []byte, wantOffset string, wantChunks int) reportOut {
	t.Helper()
	res, r := runData(t, data)
	if res.code != 2 {
		t.Fatalf("exit %d, want 2; stdout=%s", res.code, res.stdout)
	}
	if r.Valid || len(r.Errors) == 0 {
		t.Fatalf("expected invalid with errors: %s", res.stdout)
	}
	if r.Size != len(data) {
		t.Fatalf("size %d, want %d", r.Size, len(data))
	}
	m := errRe.FindStringSubmatch(r.Errors[0])
	if m[1] != wantOffset {
		t.Fatalf("first error offset %s, want %s: %q", m[1], wantOffset, r.Errors[0])
	}
	if !strings.Contains(res.stderr, wantOffset) {
		t.Fatalf("stderr does not name offset %s: %q", wantOffset, res.stderr)
	}
	if len(r.Chunks) != wantChunks {
		t.Fatalf("got %d chunks, want %d: %s", len(r.Chunks), wantChunks, res.stdout)
	}
	return r
}

func TestValidMinimal(t *testing.T) {
	data := minimal()
	r := expectValid(t, data)
	want := []struct {
		typ    string
		off    int
		length int64
	}{{"IHDR", 8, 13}, {"IDAT", 33, 3}, {"IEND", 48, 0}}
	if len(r.Chunks) != len(want) {
		t.Fatalf("chunks: %+v", r.Chunks)
	}
	for i, w := range want {
		c := r.Chunks[i]
		if c.Type != w.typ || c.Offset != w.off || c.Length != w.length || !c.CRCValid {
			t.Fatalf("chunk %d = %+v, want %+v", i, c, w)
		}
	}
	if r.Chunks[2].CRC != "ae426082" {
		t.Fatalf("IEND crc %q", r.Chunks[2].CRC)
	}
}

func TestStdin(t *testing.T) {
	data := minimal()
	res := runBin(t, data, "-")
	r := parse(t, res)
	if res.code != 0 || !r.Valid || r.Size != len(data) || len(r.Chunks) != 3 {
		t.Fatalf("stdin: code=%d %s", res.code, res.stdout)
	}
	// Same output as file mode.
	fres, _ := runData(t, data)
	if fres.stdout != res.stdout {
		t.Fatalf("stdin/file differ:\n%s\n%s", res.stdout, fres.stdout)
	}
}

func TestCRCHexZeroPadded(t *testing.T) {
	// Search for a payload whose CRC has a leading zero nibble.
	var payload []byte
	for i := 0; i < 100000; i++ {
		p := []byte{byte(i), byte(i >> 8), byte(i >> 16)}
		if crc32.ChecksumIEEE(append([]byte("tEXt"), p...)) < 0x10000000 {
			payload = p
			break
		}
	}
	if payload == nil {
		t.Skip("no payload found")
	}
	r := expectValid(t, cat(sig, ihdr(), mkChunk("tEXt", payload), iend()))
	c := r.Chunks[1]
	if len(c.CRC) != 8 || c.CRC[0] != '0' {
		t.Fatalf("crc %q not zero padded", c.CRC)
	}
}

func TestZeroLengthIDAT(t *testing.T) {
	r := expectValid(t, cat(sig, ihdr(), mkChunk("IDAT", nil), iend()))
	if r.Chunks[1].Length != 0 {
		t.Fatal("length")
	}
}

func TestNULInData(t *testing.T) {
	payload := []byte("Comment\x00hello\x00\x00world")
	r := expectValid(t, cat(sig, ihdr(), mkChunk("tEXt", payload), iend()))
	if r.Chunks[1].Length != int64(len(payload)) {
		t.Fatalf("length %d want %d", r.Chunks[1].Length, len(payload))
	}
}

func TestMultipleIDATAndUnknownType(t *testing.T) {
	r := expectValid(t, cat(sig, ihdr(), mkChunk("IDAT", []byte{1}), mkChunk("IDAT", []byte{2, 3}),
		mkChunk("zzZz", []byte("x")), mkChunk("IDAT", nil), iend()))
	if len(r.Chunks) != 6 {
		t.Fatalf("chunks %d", len(r.Chunks))
	}
}

func TestEmptyFile(t *testing.T) {
	r := expectMalformed(t, nil, "0", 0)
	if r.SignatureValid || r.Size != 0 {
		t.Fatal("empty file fields")
	}
}

func TestShortSignature(t *testing.T) {
	expectMalformed(t, sig[:5], "0", 0)
}

func TestBadSignature(t *testing.T) {
	data := minimal()
	data[1] = 'X'
	r := expectMalformed(t, data, "0", 3)
	if r.SignatureValid {
		t.Fatal("signature_valid should be false")
	}
}

func TestSignatureOnly(t *testing.T) {
	r := expectMalformed(t, sig, "8", 0)
	if !r.SignatureValid {
		t.Fatal("signature should be valid")
	}
}

func TestCRCMismatch(t *testing.T) {
	data := minimal()
	data[33+8+3] ^= 0xFF // flip IDAT CRC byte
	r := expectMalformed(t, data, "44", 3)
	if r.Chunks[1].CRCValid || !r.Chunks[0].CRCValid || !r.Chunks[2].CRCValid {
		t.Fatalf("crc_valid flags wrong: %+v", r.Chunks)
	}
}

func TestCorruptDataBreaksCRC(t *testing.T) {
	data := minimal()
	data[33+8] ^= 0x01 // flip a data byte
	r := expectMalformed(t, data, "44", 3)
	if r.Chunks[1].CRCValid {
		t.Fatal("expected crc invalid")
	}
}

func TestHugeLength(t *testing.T) {
	bad := []byte{0xFF, 0xFF, 0xFF, 0xFF, 'I', 'D', 'A', 'T', 1, 2, 3}
	r := expectMalformed(t, cat(sig, ihdr(), bad), "33", 1)
	if r.Chunks[0].Type != "IHDR" {
		t.Fatal("partial chunk missing")
	}
}

func TestLengthExceedsRemaining(t *testing.T) {
	c := mkChunk("IDAT", []byte{1, 2, 3, 4, 5})
	binary.BigEndian.PutUint32(c, 100)
	expectMalformed(t, cat(sig, ihdr(), c), "33", 1)
}

func TestMissingCRC(t *testing.T) {
	c := mkChunk("IDAT", []byte{1, 2, 3})
	expectMalformed(t, cat(sig, ihdr(), c[:len(c)-2]), "44", 1)
}

func TestTruncatedHeader(t *testing.T) {
	expectMalformed(t, cat(sig, ihdr(), []byte{0, 0, 0}), "33", 1)
}

func TestBadChunkType(t *testing.T) {
	expectMalformed(t, cat(sig, ihdr(), mkChunk("ID4T", []byte{1}), iend()), "37", 1)
	expectMalformed(t, cat(sig, ihdr(), mkChunk("ID\x00T", []byte{1}), iend()), "37", 1)
}

func TestFirstChunkNotIHDR(t *testing.T) {
	expectMalformed(t, cat(sig, mkChunk("IDAT", nil), iend()), "8", 2)
}

func TestIHDRWrongLength(t *testing.T) {
	expectMalformed(t, cat(sig, mkChunk("IHDR", make([]byte, 12)), iend()), "8", 2)
}

func TestMissingIEND(t *testing.T) {
	data := cat(sig, ihdr(), mkChunk("IDAT", nil))
	expectMalformed(t, data, "45", 2)
}

func TestIENDNonZeroLength(t *testing.T) {
	expectMalformed(t, cat(sig, ihdr(), mkChunk("IEND", []byte{0})), "33", 2)
}

func TestTrailingBytes(t *testing.T) {
	data := cat(minimal(), []byte{0})
	expectMalformed(t, data, "60", 3)
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{{}, {"a", "b"}} {
		res := runBin(t, nil, args...)
		if res.code != 1 || res.stdout != "" || res.stderr == "" {
			t.Fatalf("args %v: code=%d stdout=%q stderr=%q", args, res.code, res.stdout, res.stderr)
		}
	}
}

func TestIOErrors(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{filepath.Join(dir, "missing.png"), dir} {
		res := runBin(t, nil, p)
		if res.code != 1 || res.stdout != "" || res.stderr == "" {
			t.Fatalf("%s: code=%d stdout=%q stderr=%q", p, res.code, res.stdout, res.stderr)
		}
	}
}
