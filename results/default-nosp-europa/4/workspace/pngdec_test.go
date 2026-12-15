package main_test

// Black-box tests: every check runs the built binary as a subprocess.
// The binary path comes from PNGDEC_BIN (default ./pngdec). Fixtures are built
// in code; nothing is read from testdata.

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
		t.Fatalf("resolving binary path: %v", err)
	}
	if _, err := os.Stat(abs); err != nil {
		t.Fatalf("binary not found at %s (build it first with `make build`): %v", abs, err)
	}
	return abs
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

func cat(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func ihdr() []byte { return chunk("IHDR", []byte{0, 0, 0, 1, 0, 0, 0, 1, 8, 2, 0, 0, 0}) }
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
	Offset   int64  `json:"offset"`
	Length   int64  `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type report struct {
	Valid          bool       `json:"valid"`
	Size           int64      `json:"size"`
	SignatureValid bool       `json:"signature_valid"`
	Chunks         []chunkOut `json:"chunks"`
	Errors         []string   `json:"errors"`
}

type result struct {
	stdout, stderr string
	code           int
	rep            report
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
			t.Fatalf("running binary: %v", err)
		}
		code = ee.ExitCode()
	}
	return result{stdout: so.String(), stderr: se.String(), code: code}
}

// runData runs on data via a temp file and via stdin, checks both agree, and
// validates the output's shape.
func runData(t *testing.T, data []byte) result {
	t.Helper()
	path := filepath.Join(t.TempDir(), "in.png")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	r := runBin(t, nil, path)
	rs := runBin(t, data, "-")
	if r.stdout != rs.stdout || r.code != rs.code {
		t.Fatalf("file vs stdin mismatch:\nfile:  %d %s\nstdin: %d %s", r.code, r.stdout, rs.code, rs.stdout)
	}
	checkShape(t, r.stdout)
	if err := json.Unmarshal([]byte(r.stdout), &r.rep); err != nil {
		t.Fatalf("invalid JSON %q: %v", r.stdout, err)
	}
	if r.rep.Size != int64(len(data)) {
		t.Errorf("size = %d, want %d", r.rep.Size, len(data))
	}
	if r.rep.Valid != (len(r.rep.Errors) == 0) {
		t.Errorf("valid=%v but errors=%v", r.rep.Valid, r.rep.Errors)
	}
	if r.rep.Valid {
		if r.code != 0 {
			t.Errorf("exit code %d for valid file", r.code)
		}
	} else {
		if r.code != 2 {
			t.Errorf("exit code %d for malformed file, want 2", r.code)
		}
		m := regexp.MustCompile(`^offset (\d+): `).FindStringSubmatch(r.rep.Errors[0])
		if m == nil {
			t.Fatalf("first error %q lacks offset prefix", r.rep.Errors[0])
		}
		if !strings.Contains(r.stderr, m[1]) {
			t.Errorf("stderr %q does not name offset %s", r.stderr, m[1])
		}
	}
	for _, e := range r.rep.Errors {
		if !regexp.MustCompile(`^offset \d+: `).MatchString(e) {
			t.Errorf("error %q lacks offset prefix", e)
		}
	}
	return r
}

var keyOrderTop = regexp.MustCompile(`^\{"valid":(true|false),"size":\d+,"signature_valid":(true|false),"chunks":\[(.*)\],"errors":\[(.*)\]\}\n$`)
var chunkRe = regexp.MustCompile(`^\{"type":"[A-Za-z]{4}","offset":\d+,"length":\d+,"crc":"[0-9a-f]{8}","crc_valid":(true|false)\}$`)

func checkShape(t *testing.T, out string) {
	t.Helper()
	if strings.Count(out, "\n") != 1 {
		t.Fatalf("output must be one line ending in newline: %q", out)
	}
	m := keyOrderTop.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("output does not match required shape/key order: %q", out)
	}
	if m[3] != "" {
		for _, c := range regexp.MustCompile(`\{[^{}]*\}`).FindAllString(m[3], -1) {
			if !chunkRe.MatchString(c) {
				t.Errorf("chunk %q does not match required shape", c)
			}
		}
	}
}

func firstErrOffset(t *testing.T, r result) int64 {
	t.Helper()
	if len(r.rep.Errors) == 0 {
		t.Fatalf("expected errors, got none")
	}
	var n int64
	if _, err := fmt.Sscanf(r.rep.Errors[0], "offset %d:", &n); err != nil {
		t.Fatalf("parsing %q: %v", r.rep.Errors[0], err)
	}
	return n
}

func types(r result) []string {
	var s []string
	for _, c := range r.rep.Chunks {
		s = append(s, c.Type)
	}
	return s
}

func wantTypes(t *testing.T, r result, want ...string) {
	t.Helper()
	got := types(r)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("chunk types = %v, want %v", got, want)
	}
}

// ---- well-formed ----

func TestMinimalValid(t *testing.T) {
	data := minimal()
	r := runData(t, data)
	if !r.rep.Valid || !r.rep.SignatureValid || r.code != 0 {
		t.Fatalf("expected valid: %s", r.stdout)
	}
	if r.stderr != "" {
		t.Errorf("unexpected stderr: %q", r.stderr)
	}
	wantTypes(t, r, "IHDR", "IDAT", "IEND")
	wantOffsets := []int64{8, 33, 55}
	wantLens := []int64{13, 10, 0}
	for i, c := range r.rep.Chunks {
		if c.Offset != wantOffsets[i] || c.Length != wantLens[i] || !c.CRCValid {
			t.Errorf("chunk %d = %+v", i, c)
		}
	}
	if r.rep.Chunks[2].CRC != "ae426082" {
		t.Errorf("IEND crc = %q, want ae426082", r.rep.Chunks[2].CRC)
	}
	if !strings.Contains(r.stdout, `"errors":[]`) {
		t.Errorf("errors must be an empty array: %s", r.stdout)
	}
}

func TestCRCFormatZeroPadded(t *testing.T) {
	// Find a payload whose IDAT CRC has a leading zero nibble.
	var payload []byte
	for i := 0; ; i++ {
		p := []byte{byte(i), byte(i >> 8)}
		if crc32.ChecksumIEEE(append([]byte("IDAT"), p...)) < 0x10000000 {
			payload = p
			break
		}
	}
	r := runData(t, cat(sig, ihdr(), chunk("IDAT", payload), iend()))
	want := fmt.Sprintf("%08x", crc32.ChecksumIEEE(append([]byte("IDAT"), payload...)))
	if r.rep.Chunks[1].CRC != want || len(want) != 8 || want[0] != '0' {
		t.Errorf("crc = %q, want %q", r.rep.Chunks[1].CRC, want)
	}
}

func TestZeroLengthIDATValid(t *testing.T) {
	r := runData(t, cat(sig, ihdr(), chunk("IDAT", nil), iend()))
	if !r.rep.Valid {
		t.Fatalf("zero-length IDAT should be valid: %s", r.stdout)
	}
}

func TestMultipleIDATValid(t *testing.T) {
	r := runData(t, cat(sig, ihdr(), idat(5), idat(0), idat(300), iend()))
	if !r.rep.Valid {
		t.Fatalf("multiple IDAT should be valid: %s", r.stdout)
	}
	wantTypes(t, r, "IHDR", "IDAT", "IDAT", "IDAT", "IEND")
}

func TestNULInDataValid(t *testing.T) {
	text := []byte("Comment\x00hello\x00world\x00")
	r := runData(t, cat(sig, ihdr(), chunk("tEXt", text), idat(1), iend()))
	if !r.rep.Valid {
		t.Fatalf("tEXt with NULs should be valid: %s", r.stdout)
	}
	if r.rep.Chunks[1].Length != int64(len(text)) {
		t.Errorf("tEXt length = %d, want %d", r.rep.Chunks[1].Length, len(text))
	}
}

func TestUnknownChunkTypeValid(t *testing.T) {
	r := runData(t, cat(sig, ihdr(), chunk("zZqQ", []byte{1, 2, 3}), iend()))
	if !r.rep.Valid {
		t.Fatalf("unknown letter type should be valid: %s", r.stdout)
	}
	wantTypes(t, r, "IHDR", "zZqQ", "IEND")
}

func TestNoIDATValid(t *testing.T) {
	r := runData(t, cat(sig, ihdr(), iend()))
	if !r.rep.Valid {
		t.Fatalf("structure-only check: IHDR+IEND is valid: %s", r.stdout)
	}
}

// ---- malformed ----

func TestEmptyFile(t *testing.T) {
	r := runData(t, []byte{})
	if r.rep.Valid || r.rep.SignatureValid || r.rep.Size != 0 || len(r.rep.Chunks) != 0 {
		t.Fatalf("bad empty-file report: %s", r.stdout)
	}
	if !strings.Contains(r.stdout, `"chunks":[]`) {
		t.Errorf("chunks must be [] not null: %s", r.stdout)
	}
	if firstErrOffset(t, r) != 0 {
		t.Errorf("error offset should be 0: %v", r.rep.Errors)
	}
}

func TestShortSignature(t *testing.T) {
	r := runData(t, sig[:5])
	if r.rep.SignatureValid || r.rep.Valid || firstErrOffset(t, r) != 0 {
		t.Fatalf("bad report: %s", r.stdout)
	}
}

func TestBadSignature(t *testing.T) {
	bad := append([]byte{}, sig...)
	bad[1] = 'Q'
	r := runData(t, cat(bad, ihdr(), iend()))
	if r.rep.SignatureValid || r.rep.Valid || firstErrOffset(t, r) != 0 {
		t.Fatalf("bad report: %s", r.stdout)
	}
}

func TestSignatureOnly(t *testing.T) {
	r := runData(t, sig)
	if !r.rep.SignatureValid || r.rep.Valid || len(r.rep.Chunks) != 0 {
		t.Fatalf("bad report: %s", r.stdout)
	}
	if firstErrOffset(t, r) != 8 {
		t.Errorf("errors = %v, want offset 8", r.rep.Errors)
	}
}

func TestCRCMismatch(t *testing.T) {
	data := minimal()
	data[33+8+10] ^= 0xFF // corrupt IDAT CRC
	r := runData(t, data)
	if r.rep.Valid {
		t.Fatalf("expected invalid: %s", r.stdout)
	}
	wantTypes(t, r, "IHDR", "IDAT", "IEND")
	if r.rep.Chunks[1].CRCValid || !r.rep.Chunks[0].CRCValid || !r.rep.Chunks[2].CRCValid {
		t.Errorf("crc_valid flags wrong: %+v", r.rep.Chunks)
	}
	if firstErrOffset(t, r) != 33 {
		t.Errorf("errors = %v", r.rep.Errors)
	}
}

func TestCorruptDataBreaksCRC(t *testing.T) {
	data := minimal()
	data[33+8] ^= 0x01
	r := runData(t, data)
	if r.rep.Valid || r.rep.Chunks[1].CRCValid {
		t.Fatalf("expected CRC failure: %s", r.stdout)
	}
}

func TestCRCDoesNotCoverLength(t *testing.T) {
	// A CRC computed over length+type+data must be rejected.
	var b bytes.Buffer
	binary.Write(&b, binary.BigEndian, uint32(3))
	b.WriteString("abCD")
	b.Write([]byte{1, 2, 3})
	binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(b.Bytes()))
	r := runData(t, cat(sig, ihdr(), b.Bytes(), iend()))
	if r.rep.Valid || r.rep.Chunks[1].CRCValid {
		t.Fatalf("CRC over length should not validate: %s", r.stdout)
	}
}

func TestHugeLength(t *testing.T) {
	bad := []byte{0xFF, 0xFF, 0xFF, 0xFF, 'I', 'D', 'A', 'T', 1, 2, 3, 4}
	r := runData(t, cat(sig, ihdr(), bad))
	if r.rep.Valid {
		t.Fatalf("expected invalid: %s", r.stdout)
	}
	wantTypes(t, r, "IHDR")
	if firstErrOffset(t, r) != 33 {
		t.Errorf("errors = %v", r.rep.Errors)
	}
}

func TestLengthExceedsRemaining(t *testing.T) {
	full := idat(20)
	r := runData(t, cat(sig, ihdr(), full[:8+10]))
	if r.rep.Valid || firstErrOffset(t, r) != 33 {
		t.Fatalf("bad report: %s", r.stdout)
	}
	wantTypes(t, r, "IHDR")
}

func TestMissingCRC(t *testing.T) {
	full := idat(4)
	for cut := 1; cut <= 4; cut++ {
		r := runData(t, cat(sig, ihdr(), full[:len(full)-cut]))
		if r.rep.Valid || firstErrOffset(t, r) != 33 {
			t.Fatalf("cut %d: bad report: %s", cut, r.stdout)
		}
		wantTypes(t, r, "IHDR")
	}
}

func TestTruncatedHeader(t *testing.T) {
	for n := 1; n < 8; n++ {
		r := runData(t, cat(sig, ihdr(), iend()[:n]))
		if r.rep.Valid || firstErrOffset(t, r) != 33 {
			t.Fatalf("n=%d: bad report: %s", n, r.stdout)
		}
		wantTypes(t, r, "IHDR")
	}
}

func TestBadChunkType(t *testing.T) {
	for _, typ := range []string{"ID4T", "ID T", "ID\x00T", "\xffDAT"} {
		r := runData(t, cat(sig, ihdr(), chunk(typ, []byte{1}), iend()))
		if r.rep.Valid {
			t.Fatalf("type %q: expected invalid: %s", typ, r.stdout)
		}
		if firstErrOffset(t, r) != 33 {
			t.Errorf("type %q: errors = %v", typ, r.rep.Errors)
		}
		if len(r.rep.Chunks) < 1 || r.rep.Chunks[0].Type != "IHDR" {
			t.Errorf("type %q: partial chunks missing: %s", typ, r.stdout)
		}
	}
}

func TestFirstNotIHDR(t *testing.T) {
	r := runData(t, cat(sig, idat(3), ihdr(), iend()))
	if r.rep.Valid || firstErrOffset(t, r) != 8 {
		t.Fatalf("bad report: %s", r.stdout)
	}
	wantTypes(t, r, "IDAT", "IHDR", "IEND")
}

func TestIHDRWrongLength(t *testing.T) {
	r := runData(t, cat(sig, chunk("IHDR", make([]byte, 12)), iend()))
	if r.rep.Valid || firstErrOffset(t, r) != 8 {
		t.Fatalf("bad report: %s", r.stdout)
	}
	if r.rep.Chunks[0].Length != 12 || !r.rep.Chunks[0].CRCValid {
		t.Errorf("chunk = %+v", r.rep.Chunks[0])
	}
}

func TestMissingIEND(t *testing.T) {
	data := cat(sig, ihdr(), idat(2))
	r := runData(t, data)
	if r.rep.Valid {
		t.Fatalf("expected invalid: %s", r.stdout)
	}
	wantTypes(t, r, "IHDR", "IDAT")
	if firstErrOffset(t, r) != int64(len(data)) {
		t.Errorf("errors = %v", r.rep.Errors)
	}
}

func TestIENDWrongLength(t *testing.T) {
	r := runData(t, cat(sig, ihdr(), chunk("IEND", []byte{0})))
	if r.rep.Valid || firstErrOffset(t, r) != 33 {
		t.Fatalf("bad report: %s", r.stdout)
	}
	wantTypes(t, r, "IHDR", "IEND")
}

func TestTrailingBytes(t *testing.T) {
	data := cat(minimal(), []byte{0})
	r := runData(t, data)
	if r.rep.Valid || firstErrOffset(t, r) != int64(len(data)-1) {
		t.Fatalf("bad report: %s", r.stdout)
	}
	wantTypes(t, r, "IHDR", "IDAT", "IEND")
}

func TestChunkAfterIEND(t *testing.T) {
	base := minimal()
	r := runData(t, cat(base, iend()))
	if r.rep.Valid || firstErrOffset(t, r) != int64(len(base)) {
		t.Fatalf("bad report: %s", r.stdout)
	}
}

// ---- usage and I/O errors ----

func checkExit1(t *testing.T, r result) {
	t.Helper()
	if r.code != 1 {
		t.Errorf("exit code %d, want 1", r.code)
	}
	if r.stdout != "" {
		t.Errorf("stdout must be empty, got %q", r.stdout)
	}
	if strings.TrimSpace(r.stderr) == "" {
		t.Errorf("expected diagnostic on stderr")
	}
}

func TestNoArgs(t *testing.T) { checkExit1(t, runBin(t, nil)) }

func TestTooManyArgs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.png")
	os.WriteFile(path, minimal(), 0o644)
	checkExit1(t, runBin(t, nil, path, path))
}

func TestMissingFile(t *testing.T) {
	checkExit1(t, runBin(t, nil, filepath.Join(t.TempDir(), "nope.png")))
}

func TestDirectory(t *testing.T) { checkExit1(t, runBin(t, nil, t.TempDir())) }

func TestUnreadableFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read anything")
	}
	path := filepath.Join(t.TempDir(), "locked.png")
	os.WriteFile(path, minimal(), 0o000)
	checkExit1(t, runBin(t, nil, path))
}
