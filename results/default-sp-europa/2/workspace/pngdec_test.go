package main_test

// Black-box tests: every check drives the built binary as a subprocess.
// The binary path comes from PNGDEC_BIN (default ./pngdec). Fixtures are built
// in code; nothing is read from disk except temp files these tests create.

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
		t.Fatalf("binary %q not found (build it first with `make build`): %v", p, err)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

// chunkBytes builds a chunk with a correct CRC.
func chunkBytes(typ string, data []byte) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.BigEndian, uint32(len(data)))
	b.WriteString(typ)
	b.Write(data)
	binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(typ), data...)))
	return b.Bytes()
}

func ihdr() []byte {
	d := make([]byte, 13)
	binary.BigEndian.PutUint32(d[0:], 1) // width
	binary.BigEndian.PutUint32(d[4:], 1) // height
	d[8] = 8                             // bit depth
	return chunkBytes("IHDR", d)
}

func iend() []byte { return chunkBytes("IEND", nil) }

func cat(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func minimal() []byte { return cat(sig, ihdr(), chunkBytes("IDAT", []byte{1, 2, 3}), iend()) }

type outChunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int64  `json:"length"`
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
	out            output
}

func runBin(t *testing.T, stdin []byte, args ...string) runResult {
	t.Helper()
	cmd := exec.Command(binPath(t), args...)
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("running binary: %v", err)
		}
		code = ee.ExitCode()
	}
	return runResult{stdout: so.String(), stderr: se.String(), code: code}
}

// decode runs the binary on data via a temp file and validates the output shape.
func decode(t *testing.T, data []byte) runResult {
	t.Helper()
	p := filepath.Join(t.TempDir(), "in.png")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	r := runBin(t, nil, p)
	parseOutput(t, &r)
	return r
}

var (
	topKeys   = regexp.MustCompile(`^\{"valid":(true|false),"size":\d+,"signature_valid":(true|false),"chunks":\[.*\],"errors":\[.*\]\}\n$`)
	chunkKeys = regexp.MustCompile(`^\{"type":"[^"]*","offset":\d+,"length":\d+,"crc":"[0-9a-f]{8}","crc_valid":(true|false)\}$`)
	errPrefix = regexp.MustCompile(`^offset (\d+): .+`)
)

func parseOutput(t *testing.T, r *runResult) {
	t.Helper()
	if r.code != 0 && r.code != 2 {
		t.Fatalf("unexpected exit code %d, stderr=%q", r.code, r.stderr)
	}
	if !topKeys.MatchString(r.stdout) {
		t.Fatalf("stdout does not match compact contract: %q", r.stdout)
	}
	if strings.Count(r.stdout, "\n") != 1 {
		t.Fatalf("stdout must be exactly one line: %q", r.stdout)
	}
	if err := json.Unmarshal([]byte(r.stdout), &r.out); err != nil {
		t.Fatalf("invalid JSON %q: %v", r.stdout, err)
	}
	if r.out.Chunks == nil || r.out.Errors == nil {
		t.Fatalf("chunks/errors must be arrays, not null: %q", r.stdout)
	}
	// Check every chunk object's key order by re-extracting raw objects.
	var raw struct {
		Chunks []json.RawMessage `json:"chunks"`
	}
	json.Unmarshal([]byte(r.stdout), &raw)
	for _, c := range raw.Chunks {
		if !chunkKeys.Match(c) {
			t.Fatalf("chunk object does not match contract: %s", c)
		}
	}
	for _, e := range r.out.Errors {
		if !errPrefix.MatchString(e) {
			t.Fatalf("error lacks offset prefix: %q", e)
		}
	}
	if r.out.Valid != (len(r.out.Errors) == 0) {
		t.Fatalf("valid=%v inconsistent with errors %v", r.out.Valid, r.out.Errors)
	}
	if r.out.Valid && r.code != 0 || !r.out.Valid && r.code != 2 {
		t.Fatalf("exit code %d inconsistent with valid=%v", r.code, r.out.Valid)
	}
}

func expectValid(t *testing.T, r runResult) {
	t.Helper()
	if !r.out.Valid || r.code != 0 || len(r.out.Errors) != 0 {
		t.Fatalf("expected valid, got code=%d out=%s stderr=%q", r.code, r.stdout, r.stderr)
	}
}

// expectMalformed checks exit 2 and that the first error (and stderr) names wantOffset.
func expectMalformed(t *testing.T, r runResult, wantOffset string) {
	t.Helper()
	if r.out.Valid || r.code != 2 || len(r.out.Errors) == 0 {
		t.Fatalf("expected malformed, got code=%d out=%s", r.code, r.stdout)
	}
	m := errPrefix.FindStringSubmatch(r.out.Errors[0])
	if m[1] != wantOffset {
		t.Fatalf("first error offset = %s, want %s (errors=%v)", m[1], wantOffset, r.out.Errors)
	}
	if !strings.Contains(r.stderr, "offset "+wantOffset) {
		t.Fatalf("stderr %q does not name offset %s", r.stderr, wantOffset)
	}
}

func chunkTypes(r runResult) []string {
	var ts []string
	for _, c := range r.out.Chunks {
		ts = append(ts, c.Type)
	}
	return ts
}

func TestMinimalValid(t *testing.T) {
	data := minimal()
	r := decode(t, data)
	expectValid(t, r)
	if r.out.Size != len(data) || !r.out.SignatureValid {
		t.Fatalf("bad size/signature: %s", r.stdout)
	}
	want := []outChunk{
		{"IHDR", 8, 13, "", true},
		{"IDAT", 33, 3, "", true},
		{"IEND", 48, 0, "ae426082", true},
	}
	if len(r.out.Chunks) != len(want) {
		t.Fatalf("chunks = %v", r.out.Chunks)
	}
	for i, w := range want {
		g := r.out.Chunks[i]
		if g.Type != w.Type || g.Offset != w.Offset || g.Length != w.Length || !g.CRCValid {
			t.Errorf("chunk %d = %+v, want %+v", i, g, w)
		}
		if w.CRC != "" && g.CRC != w.CRC {
			t.Errorf("chunk %d crc = %s, want %s", i, g.CRC, w.CRC)
		}
	}
	if r.stderr != "" {
		t.Errorf("unexpected stderr on success: %q", r.stderr)
	}
}

func TestCRCZeroPadded(t *testing.T) {
	// Find chunk data whose CRC has a leading zero nibble.
	var c []byte
	for i := 0; i < 1<<16; i++ {
		d := []byte{byte(i), byte(i >> 8)}
		if crc32.ChecksumIEEE(append([]byte("abCd"), d...)) < 0x10000000 {
			c = chunkBytes("abCd", d)
			break
		}
	}
	r := decode(t, cat(sig, ihdr(), c, iend()))
	expectValid(t, r)
	crc := r.out.Chunks[1].CRC
	if len(crc) != 8 || crc[0] != '0' {
		t.Fatalf("crc not zero padded: %q", crc)
	}
}

func TestStdin(t *testing.T) {
	data := minimal()
	r := runBin(t, data, "-")
	parseOutput(t, &r)
	expectValid(t, r)
	if r.out.Size != len(data) {
		t.Fatalf("size = %d", r.out.Size)
	}
}

func TestStdinMalformed(t *testing.T) {
	r := runBin(t, []byte("hello"), "-")
	parseOutput(t, &r)
	expectMalformed(t, r, "0")
}

func TestWellFormedEdgeCases(t *testing.T) {
	cases := map[string][]byte{
		"zero-length IDAT": cat(sig, ihdr(), chunkBytes("IDAT", nil), iend()),
		"multiple IDAT":    cat(sig, ihdr(), chunkBytes("IDAT", []byte{1}), chunkBytes("IDAT", []byte{2, 3}), chunkBytes("IDAT", nil), iend()),
		"unknown type":     cat(sig, ihdr(), chunkBytes("zzZz", []byte("x")), iend()),
		"NUL in tEXt":      cat(sig, ihdr(), chunkBytes("tEXt", []byte("Comment\x00a\x00b\x00")), iend()),
		"no IDAT":          cat(sig, ihdr(), iend()),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			expectValid(t, decode(t, data))
		})
	}
}

func TestNULLengthReported(t *testing.T) {
	payload := []byte("Comment\x00\x00\x00tail\x00")
	r := decode(t, cat(sig, ihdr(), chunkBytes("tEXt", payload), iend()))
	expectValid(t, r)
	if r.out.Chunks[1].Length != int64(len(payload)) {
		t.Fatalf("length = %d, want %d", r.out.Chunks[1].Length, len(payload))
	}
}

func TestEmptyFile(t *testing.T) {
	r := decode(t, nil)
	expectMalformed(t, r, "0")
	if r.out.Size != 0 || r.out.SignatureValid || len(r.out.Chunks) != 0 {
		t.Fatalf("unexpected: %s", r.stdout)
	}
}

func TestBadSignature(t *testing.T) {
	data := minimal()
	data[1] = 'X'
	r := decode(t, data)
	expectMalformed(t, r, "0")
	if r.out.SignatureValid {
		t.Fatal("signature_valid should be false")
	}
}

func TestShortSignature(t *testing.T) {
	r := decode(t, sig[:5])
	expectMalformed(t, r, "0")
	if r.out.SignatureValid || r.out.Size != 5 {
		t.Fatalf("unexpected: %s", r.stdout)
	}
}

func TestSignatureOnly(t *testing.T) {
	r := decode(t, sig)
	expectMalformed(t, r, "8")
	if !r.out.SignatureValid || len(r.out.Chunks) != 0 {
		t.Fatalf("unexpected: %s", r.stdout)
	}
}

func TestBadCRC(t *testing.T) {
	idat := chunkBytes("IDAT", []byte{1, 2, 3})
	idat[len(idat)-1] ^= 0xff
	r := decode(t, cat(sig, ihdr(), idat, iend()))
	expectMalformed(t, r, "33")
	if got := chunkTypes(r); strings.Join(got, ",") != "IHDR,IDAT,IEND" {
		t.Fatalf("chunks = %v", got)
	}
	if r.out.Chunks[1].CRCValid || !r.out.Chunks[0].CRCValid || !r.out.Chunks[2].CRCValid {
		t.Fatalf("crc_valid flags wrong: %s", r.stdout)
	}
}

func TestCRCDoesNotCoverLength(t *testing.T) {
	// A CRC computed over length+type+data must be rejected.
	var b bytes.Buffer
	binary.Write(&b, binary.BigEndian, uint32(1))
	b.WriteString("IDAT")
	b.WriteByte(7)
	binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(b.Bytes()))
	r := decode(t, cat(sig, ihdr(), b.Bytes(), iend()))
	expectMalformed(t, r, "33")
}

func TestHugeLength(t *testing.T) {
	bad := []byte{0xff, 0xff, 0xff, 0xff, 'I', 'D', 'A', 'T', 0, 0, 0, 0}
	r := decode(t, cat(sig, ihdr(), bad))
	expectMalformed(t, r, "33")
	if got := chunkTypes(r); strings.Join(got, ",") != "IHDR" {
		t.Fatalf("partial chunks = %v", got)
	}
}

func TestLengthExceedsRemaining(t *testing.T) {
	idat := chunkBytes("IDAT", make([]byte, 10))
	r := decode(t, cat(sig, ihdr(), idat[:15]))
	expectMalformed(t, r, "33")
	if len(r.out.Chunks) != 1 {
		t.Fatalf("chunks = %v", chunkTypes(r))
	}
}

func TestMissingCRC(t *testing.T) {
	idat := chunkBytes("IDAT", []byte{1, 2})
	r := decode(t, cat(sig, ihdr(), idat[:len(idat)-2]))
	expectMalformed(t, r, "33")
	if len(r.out.Chunks) != 1 {
		t.Fatalf("chunks = %v", chunkTypes(r))
	}
}

func TestTruncatedHeader(t *testing.T) {
	r := decode(t, cat(sig, ihdr(), []byte{0, 0, 0}))
	expectMalformed(t, r, "33")
	if len(r.out.Chunks) != 1 || r.out.Size != 36 {
		t.Fatalf("unexpected: %s", r.stdout)
	}
}

func TestBadChunkType(t *testing.T) {
	for _, typ := range []string{"ID1T", "I DT", "ID\x00T", "IDA\xc3"} {
		t.Run(typ, func(t *testing.T) {
			r := decode(t, cat(sig, ihdr(), chunkBytes(typ, []byte{1}), iend()))
			expectMalformed(t, r, "33")
			if got := chunkTypes(r); strings.Join(got, ",") != "IHDR" {
				t.Fatalf("chunks = %v", got)
			}
		})
	}
}

func TestFirstChunkNotIHDR(t *testing.T) {
	r := decode(t, cat(sig, chunkBytes("IDAT", []byte{1}), iend()))
	expectMalformed(t, r, "8")
	if got := chunkTypes(r); strings.Join(got, ",") != "IDAT,IEND" {
		t.Fatalf("chunks = %v", got)
	}
}

func TestIHDRWrongLength(t *testing.T) {
	r := decode(t, cat(sig, chunkBytes("IHDR", make([]byte, 12)), iend()))
	expectMalformed(t, r, "8")
	if r.out.Chunks[0].Length != 12 {
		t.Fatalf("length = %d", r.out.Chunks[0].Length)
	}
}

func TestMissingIEND(t *testing.T) {
	data := cat(sig, ihdr(), chunkBytes("IDAT", []byte{1}))
	r := decode(t, data)
	expectMalformed(t, r, "46")
	if len(r.out.Chunks) != 2 {
		t.Fatalf("chunks = %v", chunkTypes(r))
	}
}

func TestIENDNonZeroLength(t *testing.T) {
	r := decode(t, cat(sig, ihdr(), chunkBytes("IEND", []byte{0})))
	expectMalformed(t, r, "33")
	if got := chunkTypes(r); strings.Join(got, ",") != "IHDR,IEND" {
		t.Fatalf("chunks = %v", got)
	}
}

func TestTrailingBytes(t *testing.T) {
	data := cat(minimal(), []byte{0})
	r := decode(t, data)
	expectMalformed(t, r, "60")
	if len(r.out.Chunks) != 3 || r.out.Size != 61 {
		t.Fatalf("unexpected: %s", r.stdout)
	}
}

func TestTrailingChunkAfterIEND(t *testing.T) {
	data := cat(minimal(), chunkBytes("tEXt", []byte("x")))
	r := decode(t, data)
	expectMalformed(t, r, "60")
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{{}, {"a", "b"}} {
		r := runBin(t, nil, args...)
		if r.code != 1 || r.stdout != "" || r.stderr == "" {
			t.Errorf("args %v: code=%d stdout=%q stderr=%q", args, r.code, r.stdout, r.stderr)
		}
	}
}

func TestIOErrors(t *testing.T) {
	dir := t.TempDir()
	for name, path := range map[string]string{
		"missing":   filepath.Join(dir, "nope.png"),
		"directory": dir,
	} {
		t.Run(name, func(t *testing.T) {
			r := runBin(t, nil, path)
			if r.code != 1 || r.stdout != "" || r.stderr == "" {
				t.Errorf("code=%d stdout=%q stderr=%q", r.code, r.stdout, r.stderr)
			}
		})
	}
}

func TestUnreadableFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read mode-000 files")
	}
	p := filepath.Join(t.TempDir(), "locked.png")
	if err := os.WriteFile(p, minimal(), 0o000); err != nil {
		t.Fatal(err)
	}
	r := runBin(t, nil, p)
	if r.code != 1 || r.stdout != "" || r.stderr == "" {
		t.Errorf("code=%d stdout=%q stderr=%q", r.code, r.stdout, r.stderr)
	}
}
