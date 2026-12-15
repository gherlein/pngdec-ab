package main_test

// Black-box tests: every case runs the built binary as a subprocess.
// The binary path comes from PNGDEC_BIN (default ./pngdec). Fixtures are
// constructed in code; nothing is read from disk.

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
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("binary not found at %q (set PNGDEC_BIN or run make build): %v", p, err)
	}
	return p
}

// mkChunk builds a chunk with a correct CRC.
func mkChunk(typ string, data []byte) []byte {
	return mkChunkCRC(typ, data, crc32.ChecksumIEEE(append([]byte(typ), data...)))
}

func mkChunkCRC(typ string, data []byte, crc uint32) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.BigEndian, uint32(len(data)))
	b.WriteString(typ)
	b.Write(data)
	binary.Write(&b, binary.BigEndian, crc)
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
	return cat(sig, ihdr(), mkChunk("IDAT", []byte{1, 2, 3, 4}), iend())
}

type outChunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   uint64 `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type output struct {
	Valid          bool       `json:"valid"`
	Size           int        `json:"size"`
	SignatureValid bool       `json:"signature_valid"`
	Chunks         []outChunk `json:"chunks"`
	Errors         []string   `json:"errors"`
}

type runResult struct {
	stdout, stderr string
	code           int
}

func runBin(t *testing.T, stdin []byte, args ...string) runResult {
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
			t.Fatalf("running binary: %v", err)
		}
		code = ee.ExitCode()
	}
	return runResult{so.String(), se.String(), code}
}

func runFile(t *testing.T, data []byte) runResult {
	t.Helper()
	p := filepath.Join(t.TempDir(), "in.png")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return runBin(t, nil, p)
}

var keyOrderRe = regexp.MustCompile(`^\{"valid":(true|false),"size":\d+,"signature_valid":(true|false),"chunks":\[.*\],"errors":\[.*\]\}\n$`)
var chunkRe = regexp.MustCompile(`^\{"type":"[^"]*","offset":\d+,"length":\d+,"crc":"[0-9a-f]{8}","crc_valid":(true|false)\}$`)

func decode(t *testing.T, r runResult) output {
	t.Helper()
	if !keyOrderRe.MatchString(r.stdout) {
		t.Fatalf("stdout not compact JSON in required key order: %q", r.stdout)
	}
	if strings.Count(r.stdout, "\n") != 1 {
		t.Fatalf("stdout must contain exactly one trailing newline: %q", r.stdout)
	}
	var o output
	if err := json.Unmarshal([]byte(r.stdout), &o); err != nil {
		t.Fatalf("invalid JSON %q: %v", r.stdout, err)
	}
	if o.Chunks == nil || o.Errors == nil {
		t.Fatalf("chunks and errors must be arrays, not null: %q", r.stdout)
	}
	// Check each chunk's key order via raw messages.
	var raw struct {
		Chunks []json.RawMessage `json:"chunks"`
	}
	json.Unmarshal([]byte(r.stdout), &raw)
	for _, c := range raw.Chunks {
		if !chunkRe.Match(c) {
			t.Fatalf("chunk object malformed or out of order: %s", c)
		}
	}
	for _, e := range o.Errors {
		if !regexp.MustCompile(`^offset \d+: `).MatchString(e) {
			t.Fatalf("error %q does not start with offset prefix", e)
		}
	}
	if o.Valid != (len(o.Errors) == 0) {
		t.Fatalf("valid=%v inconsistent with errors %v", o.Valid, o.Errors)
	}
	return o
}

func expectValid(t *testing.T, r runResult) output {
	t.Helper()
	if r.code != 0 {
		t.Fatalf("exit code %d, want 0; stderr=%q stdout=%q", r.code, r.stderr, r.stdout)
	}
	o := decode(t, r)
	if !o.Valid || len(o.Errors) != 0 {
		t.Fatalf("expected valid, got %+v", o)
	}
	return o
}

// expectMalformed checks exit 2 and that the first error is at wantOffset,
// which must also appear in stderr.
func expectMalformed(t *testing.T, r runResult, wantOffset string) output {
	t.Helper()
	if r.code != 2 {
		t.Fatalf("exit code %d, want 2; stderr=%q stdout=%q", r.code, r.stderr, r.stdout)
	}
	o := decode(t, r)
	if o.Valid || len(o.Errors) == 0 {
		t.Fatalf("expected malformed, got %+v", o)
	}
	if !strings.HasPrefix(o.Errors[0], "offset "+wantOffset+": ") {
		t.Fatalf("first error %q, want offset %s", o.Errors[0], wantOffset)
	}
	if !strings.Contains(r.stderr, wantOffset) {
		t.Fatalf("stderr %q does not name offset %s", r.stderr, wantOffset)
	}
	return o
}

func types(o output) []string {
	var s []string
	for _, c := range o.Chunks {
		s = append(s, c.Type)
	}
	return s
}

func eqStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------- valid files

func TestMinimalValid(t *testing.T) {
	data := minimal()
	o := expectValid(t, runFile(t, data))
	if o.Size != len(data) || !o.SignatureValid {
		t.Fatalf("bad header fields: %+v", o)
	}
	if !eqStrings(types(o), []string{"IHDR", "IDAT", "IEND"}) {
		t.Fatalf("types %v", types(o))
	}
	wantOff := []int{8, 33, 49}
	wantLen := []uint64{13, 4, 0}
	for i, c := range o.Chunks {
		if c.Offset != wantOff[i] || c.Length != wantLen[i] || !c.CRCValid {
			t.Fatalf("chunk %d = %+v", i, c)
		}
	}
	if o.Chunks[2].CRC != "ae426082" {
		t.Fatalf("IEND crc = %s, want ae426082", o.Chunks[2].CRC)
	}
	if r := runFile(t, data); r.stderr != "" {
		t.Fatalf("unexpected stderr on success: %q", r.stderr)
	}
}

func TestStdin(t *testing.T) {
	data := minimal()
	o := expectValid(t, runBin(t, data, "-"))
	if o.Size != len(data) || len(o.Chunks) != 3 {
		t.Fatalf("%+v", o)
	}
}

func TestStdinMalformed(t *testing.T) {
	o := expectMalformed(t, runBin(t, []byte("hello"), "-"), "0")
	if o.Size != 5 || o.SignatureValid {
		t.Fatalf("%+v", o)
	}
}

func TestExactExpectedOutput(t *testing.T) {
	r := runFile(t, cat(sig, ihdr(), iend()))
	want := `{"valid":true,"size":45,"signature_valid":true,"chunks":[` +
		`{"type":"IHDR","offset":8,"length":13,"crc":"` + crcHex(ihdr()) + `","crc_valid":true},` +
		`{"type":"IEND","offset":33,"length":0,"crc":"ae426082","crc_valid":true}],"errors":[]}` + "\n"
	if r.stdout != want || r.code != 0 {
		t.Fatalf("got %q (exit %d)\nwant %q", r.stdout, r.code, want)
	}
}

func crcHex(c []byte) string {
	const hexd = "0123456789abcdef"
	b := c[len(c)-4:]
	out := make([]byte, 8)
	for i, v := range b {
		out[2*i], out[2*i+1] = hexd[v>>4], hexd[v&15]
	}
	return string(out)
}

func TestZeroLengthIDAT(t *testing.T) {
	o := expectValid(t, runFile(t, cat(sig, ihdr(), mkChunk("IDAT", nil), iend())))
	if o.Chunks[1].Type != "IDAT" || o.Chunks[1].Length != 0 {
		t.Fatalf("%+v", o.Chunks[1])
	}
}

func TestNULInData(t *testing.T) {
	text := []byte("Comment\x00hello\x00\x00world")
	o := expectValid(t, runFile(t, cat(sig, ihdr(), mkChunk("tEXt", text), iend())))
	if o.Chunks[1].Type != "tEXt" || o.Chunks[1].Length != uint64(len(text)) {
		t.Fatalf("%+v", o.Chunks[1])
	}
}

func TestMultipleIDAT(t *testing.T) {
	o := expectValid(t, runFile(t, cat(sig, ihdr(),
		mkChunk("IDAT", []byte{1}), mkChunk("IDAT", []byte{2, 3}), mkChunk("IDAT", []byte{4, 5, 6}), iend())))
	if !eqStrings(types(o), []string{"IHDR", "IDAT", "IDAT", "IDAT", "IEND"}) {
		t.Fatalf("%v", types(o))
	}
}

func TestUnknownChunkType(t *testing.T) {
	o := expectValid(t, runFile(t, cat(sig, ihdr(), mkChunk("zZzZ", []byte("x")), iend())))
	if o.Chunks[1].Type != "zZzZ" {
		t.Fatalf("%+v", o.Chunks[1])
	}
}

func TestCRCZeroPadded(t *testing.T) {
	// Search for a payload whose CRC has a leading zero nibble.
	var data []byte
	for i := 0; i < 1<<16; i++ {
		d := []byte{byte(i >> 8), byte(i)}
		if crc32.ChecksumIEEE(append([]byte("abCD"), d...)) < 0x01000000 {
			data = d
			break
		}
	}
	if data == nil {
		t.Fatal("no fixture found")
	}
	o := expectValid(t, runFile(t, cat(sig, ihdr(), mkChunk("abCD", data), iend())))
	if c := o.Chunks[1].CRC; len(c) != 8 || !strings.HasPrefix(c, "00") {
		t.Fatalf("crc %q not zero-padded", c)
	}
}

// ------------------------------------------------------------ malformed files

func TestEmptyFile(t *testing.T) {
	r := runFile(t, nil)
	o := expectMalformed(t, r, "0")
	if o.Size != 0 || o.SignatureValid || len(o.Chunks) != 0 {
		t.Fatalf("%+v", o)
	}
}

func TestBadSignature(t *testing.T) {
	data := minimal()
	data[1] = 'X'
	o := expectMalformed(t, runFile(t, data), "0")
	if o.SignatureValid {
		t.Fatal("signature_valid should be false")
	}
}

func TestShortSignature(t *testing.T) {
	o := expectMalformed(t, runFile(t, sig[:5]), "0")
	if o.SignatureValid || o.Size != 5 || len(o.Chunks) != 0 {
		t.Fatalf("%+v", o)
	}
}

func TestSignatureOnly(t *testing.T) {
	o := expectMalformed(t, runFile(t, sig), "8")
	if !o.SignatureValid || len(o.Chunks) != 0 {
		t.Fatalf("%+v", o)
	}
}

func TestHugeLength(t *testing.T) {
	bad := []byte{0xFF, 0xFF, 0xFF, 0xFF, 'I', 'D', 'A', 'T', 1, 2, 3}
	o := expectMalformed(t, runFile(t, cat(sig, ihdr(), bad)), "33")
	if !eqStrings(types(o), []string{"IHDR"}) {
		t.Fatalf("partial chunks %v", types(o))
	}
}

func TestLengthExceedsRemaining(t *testing.T) {
	c := mkChunk("IDAT", make([]byte, 100))
	o := expectMalformed(t, runFile(t, cat(sig, ihdr(), c[:50])), "33")
	if !eqStrings(types(o), []string{"IHDR"}) {
		t.Fatalf("%v", types(o))
	}
}

func TestMissingCRC(t *testing.T) {
	c := mkChunk("IDAT", []byte{1, 2, 3})
	o := expectMalformed(t, runFile(t, cat(sig, ihdr(), c[:len(c)-2])), "33")
	if !eqStrings(types(o), []string{"IHDR"}) {
		t.Fatalf("%v", types(o))
	}
}

func TestTruncatedHeader(t *testing.T) {
	o := expectMalformed(t, runFile(t, cat(sig, ihdr(), []byte{0, 0, 0})), "33")
	if !eqStrings(types(o), []string{"IHDR"}) {
		t.Fatalf("%v", types(o))
	}
}

func TestBadCRC(t *testing.T) {
	data := cat(sig, ihdr(), mkChunkCRC("IDAT", []byte{9}, 0xdeadbeef), iend())
	o := expectMalformed(t, runFile(t, data), "33")
	if len(o.Chunks) != 3 || o.Chunks[1].CRCValid || o.Chunks[1].CRC != "deadbeef" {
		t.Fatalf("%+v", o.Chunks)
	}
	if !o.Chunks[0].CRCValid || !o.Chunks[2].CRCValid {
		t.Fatalf("other chunks should have valid CRC: %+v", o.Chunks)
	}
}

func TestCRCCoversLengthNot(t *testing.T) {
	// A CRC computed including the length field must be rejected.
	d := []byte{1, 2}
	withLen := cat([]byte{0, 0, 0, 2}, []byte("IDAT"), d)
	c := mkChunkCRC("IDAT", d, crc32.ChecksumIEEE(withLen))
	expectMalformed(t, runFile(t, cat(sig, ihdr(), c, iend())), "33")
}

func TestBadChunkType(t *testing.T) {
	expectMalformed(t, runFile(t, cat(sig, ihdr(), mkChunk("ID1T", []byte{1}), iend())), "33")
	expectMalformed(t, runFile(t, cat(sig, ihdr(), mkChunk("ID\x00T", []byte{1}), iend())), "33")
	expectMalformed(t, runFile(t, cat(sig, ihdr(), mkChunk("ID\xffT", []byte{1}), iend())), "33")
}

func TestFirstNotIHDR(t *testing.T) {
	o := expectMalformed(t, runFile(t, cat(sig, mkChunk("IDAT", []byte{1}), ihdr(), iend())), "8")
	if len(o.Chunks) != 3 {
		t.Fatalf("%v", types(o))
	}
}

func TestIHDRWrongLength(t *testing.T) {
	expectMalformed(t, runFile(t, cat(sig, mkChunk("IHDR", make([]byte, 12)), iend())), "8")
	expectMalformed(t, runFile(t, cat(sig, mkChunk("IHDR", make([]byte, 14)), iend())), "8")
}

func TestMissingIEND(t *testing.T) {
	data := cat(sig, ihdr(), mkChunk("IDAT", []byte{1}))
	o := expectMalformed(t, runFile(t, data), "46")
	if !eqStrings(types(o), []string{"IHDR", "IDAT"}) {
		t.Fatalf("%v", types(o))
	}
}

func TestIENDNonZeroLength(t *testing.T) {
	o := expectMalformed(t, runFile(t, cat(sig, ihdr(), mkChunk("IEND", []byte{0}))), "33")
	if len(o.Chunks) != 2 || o.Chunks[1].Length != 1 {
		t.Fatalf("%+v", o.Chunks)
	}
}

func TestTrailingBytes(t *testing.T) {
	data := cat(minimal(), []byte{0})
	o := expectMalformed(t, runFile(t, data), "61")
	if o.Size != 62 || len(o.Chunks) != 3 {
		t.Fatalf("%+v", o)
	}
}

func TestChunkAfterIEND(t *testing.T) {
	data := cat(minimal(), mkChunk("tEXt", []byte("x")))
	expectMalformed(t, runFile(t, data), "61")
}

// ------------------------------------------------------------ usage / I/O

func expectIOError(t *testing.T, r runResult) {
	t.Helper()
	if r.code != 1 {
		t.Fatalf("exit %d, want 1; stdout=%q stderr=%q", r.code, r.stdout, r.stderr)
	}
	if r.stdout != "" {
		t.Fatalf("stdout must be empty, got %q", r.stdout)
	}
	if r.stderr == "" {
		t.Fatal("expected diagnostic on stderr")
	}
}

func TestNoArgs(t *testing.T)      { expectIOError(t, runBin(t, nil)) }
func TestTooManyArgs(t *testing.T) { expectIOError(t, runBin(t, nil, "a", "b")) }
func TestMissingFile(t *testing.T) {
	expectIOError(t, runBin(t, nil, filepath.Join(t.TempDir(), "nope.png")))
}
func TestDirectory(t *testing.T) { expectIOError(t, runBin(t, nil, t.TempDir())) }

func TestUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read anything")
	}
	p := filepath.Join(t.TempDir(), "x.png")
	if err := os.WriteFile(p, minimal(), 0o000); err != nil {
		t.Fatal(err)
	}
	expectIOError(t, runBin(t, nil, p))
}
