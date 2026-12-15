package main_test

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var sig = []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}

func bin() string {
	if b := os.Getenv("PNGDEC_BIN"); b != "" {
		return b
	}
	return "./pngdec"
}

// chunk builds a chunk with a correct CRC.
func chunk(typ string, data []byte) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.BigEndian, uint32(len(data)))
	b.WriteString(typ)
	b.Write(data)
	binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(typ), data...)))
	return b.Bytes()
}

func cat(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func ihdr() []byte { return chunk("IHDR", make([]byte, 13)) }
func iend() []byte { return chunk("IEND", nil) }
func minimal() []byte {
	return cat(sig, ihdr(), chunk("IDAT", []byte{1, 2, 3}), iend())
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

type run struct {
	stdout, stderr string
	code           int
	res            result
}

func execBin(t *testing.T, stdin []byte, args ...string) run {
	t.Helper()
	cmd := exec.Command(bin(), args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("running %s: %v", bin(), err)
	}
	return run{stdout: out.String(), stderr: errb.String(), code: code}
}

var errRe = regexp.MustCompile(`^offset \d+: .+`)

// decode runs the binary on data via a temp file and validates the output contract.
func decode(t *testing.T, data []byte) run {
	t.Helper()
	p := filepath.Join(t.TempDir(), "in.png")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	r := execBin(t, nil, p)
	checkContract(t, &r)
	if r.res.Size != len(data) {
		t.Errorf("size = %d, want %d", r.res.Size, len(data))
	}
	return r
}

var keyOrderRe = regexp.MustCompile(`^\{"valid":(true|false),"size":\d+,"signature_valid":(true|false),"chunks":\[.*\],"errors":\[.*\]\}\n$`)
var chunkRe = regexp.MustCompile(`\{"type":"[^"]*","offset":\d+,"length":\d+,"crc":"[0-9a-f]{8}","crc_valid":(true|false)\}`)

func checkContract(t *testing.T, r *run) {
	t.Helper()
	if r.code == 1 {
		t.Fatalf("unexpected exit 1, stderr=%q", r.stderr)
	}
	if !keyOrderRe.MatchString(r.stdout) {
		t.Fatalf("stdout not in contract shape: %q", r.stdout)
	}
	if strings.Count(r.stdout, "\n") != 1 {
		t.Fatalf("stdout must have exactly one newline: %q", r.stdout)
	}
	dec := json.NewDecoder(strings.NewReader(r.stdout))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r.res); err != nil {
		t.Fatalf("bad JSON %q: %v", r.stdout, err)
	}
	if r.res.Chunks == nil || r.res.Errors == nil {
		t.Fatalf("chunks/errors must be arrays, not null: %q", r.stdout)
	}
	if n := len(chunkRe.FindAllString(r.stdout, -1)); n != len(r.res.Chunks) {
		t.Fatalf("chunk key order/format wrong: %q", r.stdout)
	}
	for _, e := range r.res.Errors {
		if !errRe.MatchString(e) {
			t.Errorf("error %q does not start with offset N: ", e)
		}
	}
	if r.res.Valid != (len(r.res.Errors) == 0) {
		t.Errorf("valid=%v but errors=%v", r.res.Valid, r.res.Errors)
	}
	if r.res.Valid && r.code != 0 {
		t.Errorf("valid but exit %d", r.code)
	}
	if !r.res.Valid {
		if r.code != 2 {
			t.Errorf("malformed but exit %d", r.code)
		}
		first := regexp.MustCompile(`^offset (\d+):`).FindStringSubmatch(r.res.Errors[0])
		if first == nil || !strings.Contains(r.stderr, "offset "+first[1]) {
			t.Errorf("stderr %q does not name first error offset", r.stderr)
		}
	}
}

func wantValid(t *testing.T, r run) {
	t.Helper()
	if !r.res.Valid || r.code != 0 || !r.res.SignatureValid {
		t.Fatalf("want valid, got %+v code=%d stderr=%q", r.res, r.code, r.stderr)
	}
}

func wantInvalidAt(t *testing.T, r run, offset string) {
	t.Helper()
	if r.res.Valid || r.code != 2 {
		t.Fatalf("want malformed exit 2, got %+v code=%d", r.res, r.code)
	}
	if !strings.HasPrefix(r.res.Errors[0], "offset "+offset+": ") {
		t.Errorf("first error %q, want offset %s", r.res.Errors[0], offset)
	}
}

func types(r run) string {
	var s []string
	for _, c := range r.res.Chunks {
		s = append(s, c.Type)
	}
	return strings.Join(s, ",")
}

func TestMinimalValid(t *testing.T) {
	r := decode(t, minimal())
	wantValid(t, r)
	if types(r) != "IHDR,IDAT,IEND" {
		t.Fatalf("types = %s", types(r))
	}
	c := r.res.Chunks
	if c[0].Offset != 8 || c[0].Length != 13 || !c[0].CRCValid {
		t.Errorf("IHDR = %+v", c[0])
	}
	if c[1].Offset != 8+25 || c[1].Length != 3 {
		t.Errorf("IDAT = %+v", c[1])
	}
	if c[2].Offset != 8+25+15 || c[2].Length != 0 || c[2].CRC != "ae426082" {
		t.Errorf("IEND = %+v", c[2])
	}
	if len(r.res.Errors) != 0 {
		t.Errorf("errors = %v", r.res.Errors)
	}
}

func TestExactOutput(t *testing.T) {
	r := decode(t, cat(sig, ihdr(), iend()))
	h := ihdr()
	crc := h[len(h)-4:]
	want := `{"valid":true,"size":45,"signature_valid":true,"chunks":[` +
		`{"type":"IHDR","offset":8,"length":13,"crc":"` + hexs(crc) + `","crc_valid":true},` +
		`{"type":"IEND","offset":33,"length":0,"crc":"ae426082","crc_valid":true}],"errors":[]}` + "\n"
	if r.stdout != want {
		t.Fatalf("got  %q\nwant %q", r.stdout, want)
	}
	if r.stderr != "" {
		t.Errorf("stderr should be empty on success: %q", r.stderr)
	}
}

func hexs(b []byte) string {
	const d = "0123456789abcdef"
	var s []byte
	for _, x := range b {
		s = append(s, d[x>>4], d[x&15])
	}
	return string(s)
}

func TestCRCZeroPadded(t *testing.T) {
	// Find data whose CRC has a leading zero nibble.
	var data []byte
	for i := 0; ; i++ {
		data = []byte{byte(i), byte(i >> 8)}
		if crc32.ChecksumIEEE(append([]byte("tEXt"), data...)) < 0x10000000 {
			break
		}
	}
	r := decode(t, cat(sig, ihdr(), chunk("tEXt", data), iend()))
	wantValid(t, r)
	if c := r.res.Chunks[1].CRC; len(c) != 8 || c[0] != '0' {
		t.Errorf("crc not zero padded: %q", c)
	}
}

func TestZeroLengthIDAT(t *testing.T) {
	wantValid(t, decode(t, cat(sig, ihdr(), chunk("IDAT", nil), iend())))
}

func TestMultipleIDAT(t *testing.T) {
	r := decode(t, cat(sig, ihdr(), chunk("IDAT", []byte{1}), chunk("IDAT", []byte{2, 3}), chunk("IDAT", nil), iend()))
	wantValid(t, r)
	if len(r.res.Chunks) != 5 {
		t.Errorf("chunks = %d", len(r.res.Chunks))
	}
}

func TestNULInData(t *testing.T) {
	r := decode(t, cat(sig, ihdr(), chunk("tEXt", []byte("Key\x00val\x00ue")), iend()))
	wantValid(t, r)
	if r.res.Chunks[1].Length != 10 {
		t.Errorf("length = %d, want 10", r.res.Chunks[1].Length)
	}
}

func TestUnknownChunkType(t *testing.T) {
	r := decode(t, cat(sig, ihdr(), chunk("zZzZ", []byte("x")), iend()))
	wantValid(t, r)
	if r.res.Chunks[1].Type != "zZzZ" {
		t.Errorf("type = %q", r.res.Chunks[1].Type)
	}
}

func TestStdin(t *testing.T) {
	r := execBin(t, minimal(), "-")
	checkContract(t, &r)
	wantValid(t, r)
	if r.res.Size != len(minimal()) {
		t.Errorf("size = %d", r.res.Size)
	}
}

func TestStdinMalformed(t *testing.T) {
	r := execBin(t, []byte("hello"), "-")
	checkContract(t, &r)
	wantInvalidAt(t, r, "0")
}

func TestEmptyFile(t *testing.T) {
	r := decode(t, nil)
	wantInvalidAt(t, r, "0")
	if r.res.Size != 0 || r.res.SignatureValid || len(r.res.Chunks) != 0 {
		t.Errorf("got %+v", r.res)
	}
}

func TestShortSignature(t *testing.T) {
	r := decode(t, sig[:5])
	wantInvalidAt(t, r, "0")
	if r.res.SignatureValid {
		t.Error("signature_valid should be false")
	}
}

func TestBadSignature(t *testing.T) {
	d := minimal()
	d[1] = 'X'
	r := decode(t, d)
	wantInvalidAt(t, r, "0")
	if r.res.SignatureValid {
		t.Error("signature_valid should be false")
	}
}

func TestSignatureOnly(t *testing.T) {
	r := decode(t, sig)
	wantInvalidAt(t, r, "8")
	if !r.res.SignatureValid || len(r.res.Chunks) != 0 {
		t.Errorf("got %+v", r.res)
	}
}

func TestBadCRC(t *testing.T) {
	d := minimal()
	// corrupt IDAT CRC (IDAT at 33, data len 3, crc at 33+8+3 = 44)
	d[44] ^= 0xFF
	r := decode(t, d)
	wantInvalidAt(t, r, "44")
	if types(r) != "IHDR,IDAT,IEND" {
		t.Fatalf("types = %s", types(r))
	}
	if r.res.Chunks[1].CRCValid || !r.res.Chunks[0].CRCValid || !r.res.Chunks[2].CRCValid {
		t.Errorf("crc_valid flags wrong: %+v", r.res.Chunks)
	}
}

func TestCorruptDataBreaksCRC(t *testing.T) {
	d := minimal()
	d[33+8] ^= 1 // flip an IDAT data byte
	r := decode(t, d)
	wantInvalidAt(t, r, "44")
	if r.res.Chunks[1].CRCValid {
		t.Error("IDAT crc_valid should be false")
	}
}

func TestHugeLength(t *testing.T) {
	bad := []byte{0xFF, 0xFF, 0xFF, 0xFF, 'I', 'D', 'A', 'T', 1, 2, 3}
	r := decode(t, cat(sig, ihdr(), bad))
	wantInvalidAt(t, r, "33")
	if types(r) != "IHDR" {
		t.Errorf("partial chunks = %s", types(r))
	}
}

func TestLengthExceedsRemaining(t *testing.T) {
	c := chunk("IDAT", []byte{1, 2, 3, 4})
	r := decode(t, cat(sig, ihdr(), c[:10]))
	wantInvalidAt(t, r, "33")
	if types(r) != "IHDR" {
		t.Errorf("partial chunks = %s", types(r))
	}
}

func TestMissingCRC(t *testing.T) {
	c := chunk("IDAT", []byte{1, 2, 3})
	r := decode(t, cat(sig, ihdr(), c[:len(c)-2]))
	wantInvalidAt(t, r, "44")
	if types(r) != "IHDR" {
		t.Errorf("partial chunks = %s", types(r))
	}
}

func TestTruncatedHeader(t *testing.T) {
	r := decode(t, cat(sig, ihdr(), []byte{0, 0, 0}))
	wantInvalidAt(t, r, "33")
	r = decode(t, cat(sig, ihdr(), []byte{0, 0, 0, 0, 'I', 'E'}))
	wantInvalidAt(t, r, "33")
	if types(r) != "IHDR" {
		t.Errorf("partial chunks = %s", types(r))
	}
}

func TestBadChunkType(t *testing.T) {
	for _, typ := range []string{"ID1T", "ID T", "\x00DAT", "IDA\xff"} {
		r := decode(t, cat(sig, ihdr(), chunk(typ, []byte{1}), iend()))
		wantInvalidAt(t, r, "37")
	}
}

func TestFirstChunkNotIHDR(t *testing.T) {
	r := decode(t, cat(sig, chunk("IDAT", nil), iend()))
	wantInvalidAt(t, r, "8")
}

func TestIHDRWrongLength(t *testing.T) {
	r := decode(t, cat(sig, chunk("IHDR", make([]byte, 12)), iend()))
	wantInvalidAt(t, r, "8")
	if !r.res.Chunks[0].CRCValid {
		t.Error("IHDR CRC should still be valid")
	}
}

func TestMissingIEND(t *testing.T) {
	d := cat(sig, ihdr(), chunk("IDAT", nil))
	r := decode(t, d)
	wantInvalidAt(t, r, "45")
	if types(r) != "IHDR,IDAT" {
		t.Errorf("types = %s", types(r))
	}
}

func TestIENDNonZeroLength(t *testing.T) {
	r := decode(t, cat(sig, ihdr(), chunk("IEND", []byte{0})))
	wantInvalidAt(t, r, "33")
}

func TestTrailingBytes(t *testing.T) {
	d := cat(minimal(), []byte{0})
	r := decode(t, d)
	wantInvalidAt(t, r, "60")
	if types(r) != "IHDR,IDAT,IEND" {
		t.Errorf("types = %s", types(r))
	}
}

func TestChunkAfterIEND(t *testing.T) {
	r := decode(t, cat(minimal(), chunk("tEXt", nil)))
	wantInvalidAt(t, r, "60")
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{{}, {"a", "b"}} {
		r := execBin(t, nil, args...)
		if r.code != 1 || r.stdout != "" || r.stderr == "" {
			t.Errorf("args %v: code=%d stdout=%q stderr=%q", args, r.code, r.stdout, r.stderr)
		}
	}
}

func TestIOErrors(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{filepath.Join(dir, "nope.png"), dir} {
		r := execBin(t, nil, p)
		if r.code != 1 || r.stdout != "" || r.stderr == "" {
			t.Errorf("%s: code=%d stdout=%q stderr=%q", p, r.code, r.stdout, r.stderr)
		}
	}
}
