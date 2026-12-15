// External test package: it observes the built pngdec binary only through its
// stdout, stderr, and exit code. It never imports the pngdec package, calls its
// functions, or builds it. All fixtures are constructed in code as byte slices.
package main_test

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// --- fixture builders -------------------------------------------------------

var signature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

func be32(v uint32) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, v)
	return b
}

// chunk builds a well-formed chunk with a correct CRC.
func chunk(typ string, data []byte) []byte {
	return chunkWith(uint32(len(data)), typ, data, crc32.ChecksumIEEE(append([]byte(typ), data...)))
}

// chunkBadCRC builds a structurally complete chunk with a deliberately wrong CRC.
func chunkBadCRC(typ string, data []byte) []byte {
	good := crc32.ChecksumIEEE(append([]byte(typ), data...))
	return chunkWith(uint32(len(data)), typ, data, good^0xFFFFFFFF)
}

// chunkWith builds a chunk from fully explicit fields, allowing the declared
// length to disagree with the actual data length (for malformed fixtures).
func chunkWith(declaredLen uint32, typ string, data []byte, crc uint32) []byte {
	var b []byte
	b = append(b, be32(declaredLen)...)
	b = append(b, []byte(typ)...)
	b = append(b, data...)
	b = append(b, be32(crc)...)
	return b
}

var ihdrData = []byte{0, 0, 0, 1, 0, 0, 0, 1, 8, 2, 0, 0, 0} // 13 bytes

func ihdr() []byte { return chunk("IHDR", ihdrData) }
func iend() []byte { return chunk("IEND", nil) }

func concat(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// minimalPNG is the smallest well-formed file: signature + IHDR + IEND.
func minimalPNG() []byte {
	return concat(signature, ihdr(), iend())
}

// --- subprocess harness -----------------------------------------------------

func binPath() string {
	if p := os.Getenv("PNGDEC_BIN"); p != "" {
		return p
	}
	return "./pngdec"
}

type outcome struct {
	stdout string
	stderr string
	code   int
}

// runStdin feeds input on stdin using the "-" argument.
func runStdin(t *testing.T, input []byte) outcome {
	t.Helper()
	return runArgs(t, input, "-")
}

func runArgs(t *testing.T, stdin []byte, args ...string) outcome {
	t.Helper()
	cmd := exec.Command(binPath(), args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	code := 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("running %s: %v", binPath(), err)
		}
		code = ee.ExitCode()
	}
	return outcome{out.String(), errb.String(), code}
}

// --- JSON decoding for assertions ------------------------------------------

type jsonChunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int    `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type jsonResult struct {
	Valid          bool        `json:"valid"`
	Size           int         `json:"size"`
	SignatureValid bool        `json:"signature_valid"`
	Chunks         []jsonChunk `json:"chunks"`
	Errors         []string    `json:"errors"`
}

func decode(t *testing.T, stdout string) jsonResult {
	t.Helper()
	if !strings.HasSuffix(stdout, "\n") {
		t.Fatalf("stdout must end with exactly one newline; got %q", stdout)
	}
	body := strings.TrimSuffix(stdout, "\n")
	if strings.Contains(body, "\n") {
		t.Fatalf("stdout JSON must be a single line; got %q", stdout)
	}
	var r jsonResult
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\noutput: %q", err, stdout)
	}
	return r
}

// --- tests ------------------------------------------------------------------

func TestMinimalValid(t *testing.T) {
	in := minimalPNG()
	got := runStdin(t, in)
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", got.code, got.stderr)
	}
	if got.stderr != "" {
		t.Errorf("stderr = %q, want empty for a valid file", got.stderr)
	}
	r := decode(t, got.stdout)
	if !r.Valid {
		t.Errorf("valid = false, want true; errors=%v", r.Errors)
	}
	if r.Size != len(in) {
		t.Errorf("size = %d, want %d", r.Size, len(in))
	}
	if !r.SignatureValid {
		t.Errorf("signature_valid = false, want true")
	}
	if len(r.Errors) != 0 {
		t.Errorf("errors = %v, want empty", r.Errors)
	}
	if len(r.Chunks) != 2 {
		t.Fatalf("got %d chunks, want 2", len(r.Chunks))
	}
	if r.Chunks[0].Type != "IHDR" || r.Chunks[0].Offset != 8 || r.Chunks[0].Length != 13 || !r.Chunks[0].CRCValid {
		t.Errorf("IHDR chunk = %+v", r.Chunks[0])
	}
	if r.Chunks[1].Type != "IEND" || r.Chunks[1].Length != 0 || !r.Chunks[1].CRCValid {
		t.Errorf("IEND chunk = %+v", r.Chunks[1])
	}
	// IEND offset is 8 + len(IHDR chunk) = 8 + (12 + 13) = 33.
	if r.Chunks[1].Offset != 8+12+13 {
		t.Errorf("IEND offset = %d, want %d", r.Chunks[1].Offset, 8+12+13)
	}
}

func TestKeyOrderAndCompactness(t *testing.T) {
	got := runStdin(t, minimalPNG())
	body := strings.TrimSuffix(got.stdout, "\n")
	// Top-level key order.
	wantPrefix := `{"valid":true,"size":`
	if !strings.HasPrefix(body, wantPrefix) {
		t.Fatalf("output prefix = %q, want start %q", body, wantPrefix)
	}
	keys := []string{`"valid":`, `"size":`, `"signature_valid":`, `"chunks":`, `"errors":`}
	last := -1
	for _, k := range keys {
		idx := strings.Index(body, k)
		if idx < 0 {
			t.Fatalf("missing key %s in %q", k, body)
		}
		if idx < last {
			t.Fatalf("key %s out of order in %q", k, body)
		}
		last = idx
	}
	// Per-chunk key order.
	ckeys := []string{`"type":`, `"offset":`, `"length":`, `"crc":`, `"crc_valid":`}
	start := strings.Index(body, `"chunks":[`)
	sub := body[start:]
	last = -1
	for _, k := range ckeys {
		idx := strings.Index(sub, k)
		if idx < 0 {
			t.Fatalf("missing chunk key %s", k)
		}
		if idx < last {
			t.Fatalf("chunk key %s out of order", k)
		}
		last = idx
	}
	// Compact: no spaces outside of any string values (our values have none).
	if strings.Contains(body, ": ") || strings.Contains(body, ", ") {
		t.Errorf("output is not compact: %q", body)
	}
}

func TestCRCFormat(t *testing.T) {
	r := decode(t, runStdin(t, minimalPNG()).stdout)
	for _, c := range r.Chunks {
		if len(c.CRC) != 8 {
			t.Errorf("crc %q is not 8 chars", c.CRC)
		}
		if c.CRC != strings.ToLower(c.CRC) {
			t.Errorf("crc %q is not lowercase", c.CRC)
		}
		for _, ch := range c.CRC {
			if !strings.ContainsRune("0123456789abcdef", ch) {
				t.Errorf("crc %q has non-hex char", c.CRC)
			}
		}
	}
}

func TestValidRichFile(t *testing.T) {
	// IHDR, empty IDAT, non-empty IDAT, tEXt with embedded NUL, unknown but
	// 4-letter chunk, then IEND. All well-formed.
	in := concat(
		signature,
		ihdr(),
		chunk("IDAT", nil),
		chunk("IDAT", []byte{1, 2, 3, 4, 5}),
		chunk("tEXt", []byte("Key\x00Value\x00with nuls")),
		chunk("prVt", []byte{0xDE, 0xAD}),
		iend(),
	)
	got := runStdin(t, in)
	if got.code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%q", got.code, got.stderr)
	}
	r := decode(t, got.stdout)
	if !r.Valid {
		t.Fatalf("valid = false, want true; errors=%v", r.Errors)
	}
	if len(r.Chunks) != 6 {
		t.Fatalf("got %d chunks, want 6", len(r.Chunks))
	}
	if r.Chunks[1].Length != 0 {
		t.Errorf("empty IDAT length = %d, want 0", r.Chunks[1].Length)
	}
	// tEXt length counts all bytes including NULs.
	if r.Chunks[3].Type != "tEXt" || r.Chunks[3].Length != len("Key\x00Value\x00with nuls") {
		t.Errorf("tEXt chunk = %+v", r.Chunks[3])
	}
}

func TestBadSignature(t *testing.T) {
	in := concat([]byte("NOTAPNG!"), ihdr(), iend())
	got := runStdin(t, in)
	if got.code != 2 {
		t.Fatalf("exit = %d, want 2", got.code)
	}
	if got.stderr == "" {
		t.Errorf("stderr should carry a diagnostic")
	}
	r := decode(t, got.stdout)
	if r.Valid || r.SignatureValid {
		t.Errorf("valid=%v signature_valid=%v, want both false", r.Valid, r.SignatureValid)
	}
	if len(r.Chunks) != 0 {
		t.Errorf("chunks = %v, want empty for bad signature", r.Chunks)
	}
	if len(r.Errors) == 0 || !strings.HasPrefix(r.Errors[0], "offset 0: ") {
		t.Errorf("errors = %v, want first at offset 0", r.Errors)
	}
}

func TestZeroByte(t *testing.T) {
	got := runStdin(t, []byte{})
	if got.code != 2 {
		t.Fatalf("exit = %d, want 2", got.code)
	}
	r := decode(t, got.stdout)
	if r.Valid {
		t.Errorf("valid = true, want false")
	}
	if r.Size != 0 {
		t.Errorf("size = %d, want 0", r.Size)
	}
	if r.SignatureValid {
		t.Errorf("signature_valid = true, want false")
	}
	if len(r.Chunks) != 0 {
		t.Errorf("chunks not empty: %v", r.Chunks)
	}
	if len(r.Errors) != 1 || !strings.HasPrefix(r.Errors[0], "offset 0: ") {
		t.Errorf("errors = %v, want single error at offset 0", r.Errors)
	}
}

func TestTruncatedChunkHeader(t *testing.T) {
	// Signature + IHDR, then a dangling 3 bytes (not enough for a header).
	in := concat(signature, ihdr(), []byte{0, 0, 0})
	got := runStdin(t, in)
	if got.code != 2 {
		t.Fatalf("exit = %d, want 2", got.code)
	}
	r := decode(t, got.stdout)
	if r.Valid {
		t.Errorf("valid = true, want false")
	}
	if len(r.Chunks) != 1 || r.Chunks[0].Type != "IHDR" {
		t.Errorf("chunks = %+v, want only parsed IHDR", r.Chunks)
	}
	wantOff := "offset " + itoa(8+12+13) + ": "
	if len(r.Errors) == 0 || !strings.HasPrefix(r.Errors[0], wantOff) {
		t.Errorf("errors = %v, want first at %s", r.Errors, wantOff)
	}
}

func TestLengthOverflow(t *testing.T) {
	// A chunk declaring 0xFFFFFFFF bytes must be rejected without allocating.
	bad := chunkWith(0xFFFFFFFF, "IDAT", []byte{1, 2, 3}, 0)
	in := concat(signature, ihdr(), bad, iend())
	got := runStdin(t, in)
	if got.code != 2 {
		t.Fatalf("exit = %d, want 2", got.code)
	}
	r := decode(t, got.stdout)
	if r.Valid {
		t.Errorf("valid = true, want false")
	}
	// IHDR parsed; the overflowing chunk is not included.
	if len(r.Chunks) != 1 || r.Chunks[0].Type != "IHDR" {
		t.Errorf("chunks = %+v, want only IHDR", r.Chunks)
	}
	wantOff := "offset " + itoa(8+12+13) + ": "
	if len(r.Errors) == 0 || !strings.HasPrefix(r.Errors[0], wantOff) {
		t.Errorf("errors = %v, want first at %s", r.Errors, wantOff)
	}
}

func TestMissingCRC(t *testing.T) {
	// IHDR, then a chunk whose declared length consumes the remaining bytes so
	// no CRC is present: length 2 but only 2 bytes and no 4-byte CRC after.
	partial := concat(be32(2), []byte("IDAT"), []byte{9, 9}) // no CRC bytes
	in := concat(signature, ihdr(), partial)
	got := runStdin(t, in)
	if got.code != 2 {
		t.Fatalf("exit = %d, want 2", got.code)
	}
	r := decode(t, got.stdout)
	if r.Valid {
		t.Errorf("valid = true, want false")
	}
	if len(r.Chunks) != 1 {
		t.Errorf("chunks = %+v, want only IHDR", r.Chunks)
	}
}

func TestCRCMismatch(t *testing.T) {
	in := concat(signature, ihdr(), chunkBadCRC("IDAT", []byte{1, 2, 3}), iend())
	got := runStdin(t, in)
	if got.code != 2 {
		t.Fatalf("exit = %d, want 2", got.code)
	}
	r := decode(t, got.stdout)
	if r.Valid {
		t.Errorf("valid = true, want false")
	}
	// The bad-CRC chunk is structurally complete, so it is still listed.
	if len(r.Chunks) != 3 {
		t.Fatalf("chunks = %+v, want 3 (incl. bad-CRC chunk)", r.Chunks)
	}
	if r.Chunks[1].CRCValid {
		t.Errorf("IDAT crc_valid = true, want false")
	}
	if len(r.Errors) == 0 {
		t.Errorf("want a CRC error")
	}
}

func TestBadChunkType(t *testing.T) {
	// A chunk type containing a digit is not four ASCII letters.
	in := concat(signature, ihdr(), chunk("Ab1d", []byte{0}), iend())
	got := runStdin(t, in)
	if got.code != 2 {
		t.Fatalf("exit = %d, want 2", got.code)
	}
	r := decode(t, got.stdout)
	if r.Valid {
		t.Errorf("valid = true, want false")
	}
	if len(r.Errors) == 0 {
		t.Errorf("want an error about the chunk type")
	}
}

func TestUnknownFourLetterChunkIsValid(t *testing.T) {
	in := concat(signature, ihdr(), chunk("zYxW", []byte{1}), iend())
	got := runStdin(t, in)
	if got.code != 0 {
		t.Fatalf("exit = %d, want 0; errors from stderr=%q", got.code, got.stderr)
	}
	r := decode(t, got.stdout)
	if !r.Valid {
		t.Errorf("valid = false, want true; errors=%v", r.Errors)
	}
}

func TestFirstChunkNotIHDR(t *testing.T) {
	in := concat(signature, chunk("IDAT", nil), iend())
	got := runStdin(t, in)
	if got.code != 2 {
		t.Fatalf("exit = %d, want 2", got.code)
	}
	r := decode(t, got.stdout)
	if r.Valid {
		t.Errorf("valid = true, want false")
	}
	if len(r.Errors) != 1 || !strings.HasPrefix(r.Errors[0], "offset 8: ") {
		t.Errorf("errors = %v, want single error at offset 8", r.Errors)
	}
}

func TestIHDRWrongLength(t *testing.T) {
	// IHDR present but declaring 12 bytes of data instead of 13.
	in := concat(signature, chunk("IHDR", make([]byte, 12)), iend())
	got := runStdin(t, in)
	if got.code != 2 {
		t.Fatalf("exit = %d, want 2", got.code)
	}
	r := decode(t, got.stdout)
	if r.Valid {
		t.Errorf("valid = true, want false")
	}
	if len(r.Errors) != 1 || !strings.HasPrefix(r.Errors[0], "offset 8: ") {
		t.Errorf("errors = %v, want single error at offset 8", r.Errors)
	}
}

func TestMissingIEND(t *testing.T) {
	in := concat(signature, ihdr(), chunk("IDAT", []byte{1}))
	got := runStdin(t, in)
	if got.code != 2 {
		t.Fatalf("exit = %d, want 2", got.code)
	}
	r := decode(t, got.stdout)
	if r.Valid {
		t.Errorf("valid = true, want false")
	}
	if len(r.Chunks) != 2 {
		t.Errorf("chunks = %+v, want 2 parsed", r.Chunks)
	}
	if len(r.Errors) != 1 {
		t.Errorf("errors = %v, want single missing-IEND error", r.Errors)
	}
}

func TestIENDWrongLength(t *testing.T) {
	// IEND declaring 3 bytes of data.
	in := concat(signature, ihdr(), chunk("IEND", []byte{0, 0, 0}))
	got := runStdin(t, in)
	if got.code != 2 {
		t.Fatalf("exit = %d, want 2", got.code)
	}
	r := decode(t, got.stdout)
	if r.Valid {
		t.Errorf("valid = true, want false")
	}
	if len(r.Errors) != 1 {
		t.Errorf("errors = %v, want single error", r.Errors)
	}
}

func TestTrailingBytesAfterIEND(t *testing.T) {
	in := concat(minimalPNG(), []byte{0x00, 0x01, 0x02})
	got := runStdin(t, in)
	if got.code != 2 {
		t.Fatalf("exit = %d, want 2", got.code)
	}
	r := decode(t, got.stdout)
	if r.Valid {
		t.Errorf("valid = true, want false")
	}
	// Both chunks parsed; the trailing bytes are the sole problem.
	if len(r.Chunks) != 2 {
		t.Errorf("chunks = %+v, want 2", r.Chunks)
	}
	wantOff := "offset " + itoa(len(minimalPNG())) + ": "
	if len(r.Errors) != 1 || !strings.HasPrefix(r.Errors[0], wantOff) {
		t.Errorf("errors = %v, want single error at %s", r.Errors, wantOff)
	}
}

func TestUsageNoArgs(t *testing.T) {
	got := runArgs(t, nil)
	if got.code != 1 {
		t.Fatalf("exit = %d, want 1", got.code)
	}
	if got.stdout != "" {
		t.Errorf("stdout = %q, want empty on usage error", got.stdout)
	}
	if got.stderr == "" {
		t.Errorf("want a usage diagnostic on stderr")
	}
}

func TestUsageTwoArgs(t *testing.T) {
	got := runArgs(t, nil, "a", "b")
	if got.code != 1 {
		t.Fatalf("exit = %d, want 1", got.code)
	}
	if got.stdout != "" {
		t.Errorf("stdout = %q, want empty", got.stdout)
	}
}

func TestMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "does-not-exist.png")
	got := runArgs(t, nil, path)
	if got.code != 1 {
		t.Fatalf("exit = %d, want 1", got.code)
	}
	if got.stdout != "" {
		t.Errorf("stdout = %q, want empty on I/O error", got.stdout)
	}
	if got.stderr == "" {
		t.Errorf("want a diagnostic on stderr")
	}
}

func TestDirectoryIsIOError(t *testing.T) {
	dir := t.TempDir()
	got := runArgs(t, nil, dir)
	if got.code != 1 {
		t.Fatalf("exit = %d, want 1 for a directory", got.code)
	}
	if got.stdout != "" {
		t.Errorf("stdout = %q, want empty", got.stdout)
	}
}

func TestReadFromFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "valid.png")
	if err := os.WriteFile(path, minimalPNG(), 0o644); err != nil {
		t.Fatalf("writing fixture: %v", err)
	}
	got := runArgs(t, nil, path)
	if got.code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%q", got.code, got.stderr)
	}
	r := decode(t, got.stdout)
	if !r.Valid {
		t.Errorf("valid = false, want true")
	}
}

// itoa avoids importing strconv for a single conversion.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
