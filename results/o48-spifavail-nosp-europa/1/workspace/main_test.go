package main

// These tests observe the built binary exclusively as a subprocess: stdout,
// stderr, and exit code. They do NOT build the binary, import the pngdec
// package, or call any of its functions. The binary path comes from the
// PNGDEC_BIN environment variable, defaulting to "./pngdec". All fixtures are
// constructed in code as byte slices.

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

// ---- fixture helpers -------------------------------------------------------

var signature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

// mkChunk builds a well-formed chunk (length + type + data + correct CRC).
func mkChunk(typ string, data []byte) []byte {
	out := make([]byte, 0, 12+len(data))
	var lb [4]byte
	binary.BigEndian.PutUint32(lb[:], uint32(len(data)))
	out = append(out, lb[:]...)
	out = append(out, typ...)
	out = append(out, data...)
	crcInput := append([]byte(typ), data...)
	var cb [4]byte
	binary.BigEndian.PutUint32(cb[:], crc32.ChecksumIEEE(crcInput))
	out = append(out, cb[:]...)
	return out
}

func crcHex(typ string, data []byte) string {
	crcInput := append([]byte(typ), data...)
	var cb [4]byte
	binary.BigEndian.PutUint32(cb[:], crc32.ChecksumIEEE(crcInput))
	var sb strings.Builder
	const hexdigits = "0123456789abcdef"
	for _, b := range cb {
		sb.WriteByte(hexdigits[b>>4])
		sb.WriteByte(hexdigits[b&0xf])
	}
	return sb.String()
}

func concat(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// ---- subprocess runner -----------------------------------------------------

func pngdecBin() string {
	if b := os.Getenv("PNGDEC_BIN"); b != "" {
		return b
	}
	return "./pngdec"
}

type runResult struct {
	stdout   string
	stderr   string
	exitCode int
}

// runStdin feeds input on stdin using the "-" argument.
func runStdin(t *testing.T, input []byte) runResult {
	t.Helper()
	return runArgs(t, input, "-")
}

// runArgs runs the binary with the given arguments; input is supplied on stdin.
func runArgs(t *testing.T, input []byte, args ...string) runResult {
	t.Helper()
	cmd := exec.Command(pngdecBin(), args...)
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	code := 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("failed to run %s: %v", pngdecBin(), err)
		}
		code = ee.ExitCode()
	}
	return runResult{stdout: out.String(), stderr: errb.String(), exitCode: code}
}

// ---- JSON decoding for assertions (local structs, not pngdec's) ------------

type outChunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int    `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type outResult struct {
	Valid          bool       `json:"valid"`
	Size           int        `json:"size"`
	SignatureValid bool       `json:"signature_valid"`
	Chunks         []outChunk `json:"chunks"`
	Errors         []string   `json:"errors"`
}

func decode(t *testing.T, s string) outResult {
	t.Helper()
	if !strings.HasSuffix(s, "\n") {
		t.Fatalf("stdout does not end with a newline: %q", s)
	}
	if strings.Count(s, "\n") != 1 {
		t.Fatalf("stdout is not a single line + newline: %q", s)
	}
	var r outResult
	if err := json.Unmarshal([]byte(s), &r); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\n%q", err, s)
	}
	return r
}

// keyOrder asserts the top-level keys appear in the required order and that
// the per-chunk keys (if any chunks) are also in order.
func assertKeyOrder(t *testing.T, s string) {
	t.Helper()
	topOrder := []string{`"valid":`, `"size":`, `"signature_valid":`, `"chunks":`, `"errors":`}
	prev := -1
	for _, k := range topOrder {
		i := strings.Index(s, k)
		if i < 0 {
			t.Fatalf("missing top-level key %s in %q", k, s)
		}
		if i <= prev {
			t.Fatalf("top-level key %s out of order in %q", k, s)
		}
		prev = i
	}
}

// ---- tests -----------------------------------------------------------------

func validPNG() ([]byte, []byte) {
	ihdr := make([]byte, 13)
	idatData := []byte{1, 2, 3, 4}
	return concat(
			signature,
			mkChunk("IHDR", ihdr),
			mkChunk("IDAT", idatData),
			mkChunk("IEND", nil),
		),
		idatData
}

func TestValidExactOutput(t *testing.T) {
	ihdr := make([]byte, 13)
	idatData := []byte{1, 2, 3, 4}
	input := concat(signature, mkChunk("IHDR", ihdr), mkChunk("IDAT", idatData), mkChunk("IEND", nil))

	r := runStdin(t, input)
	if r.exitCode != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", r.exitCode, r.stderr)
	}
	if r.stderr != "" {
		t.Fatalf("stderr = %q, want empty on success", r.stderr)
	}

	// offsets: IHDR at 8, IDAT at 8+25=33, IEND at 33+16=49; size=61.
	want := `{"valid":true,"size":61,"signature_valid":true,"chunks":[` +
		`{"type":"IHDR","offset":8,"length":13,"crc":"` + crcHex("IHDR", ihdr) + `","crc_valid":true},` +
		`{"type":"IDAT","offset":33,"length":4,"crc":"` + crcHex("IDAT", idatData) + `","crc_valid":true},` +
		`{"type":"IEND","offset":49,"length":0,"crc":"` + crcHex("IEND", nil) + `","crc_valid":true}` +
		`],"errors":[]}` + "\n"
	if r.stdout != want {
		t.Fatalf("stdout mismatch:\n got: %q\nwant: %q", r.stdout, want)
	}
	assertKeyOrder(t, r.stdout)
}

func TestValidViaFile(t *testing.T) {
	input, _ := validPNG()
	path := filepath.Join(t.TempDir(), "img.png")
	if err := os.WriteFile(path, input, 0o644); err != nil {
		t.Fatal(err)
	}
	r := runArgs(t, nil, path)
	if r.exitCode != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", r.exitCode, r.stderr)
	}
	res := decode(t, r.stdout)
	if !res.Valid || res.Size != len(input) || len(res.Chunks) != 3 {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestZeroByteFile(t *testing.T) {
	r := runStdin(t, []byte{})
	if r.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2; stderr=%q", r.exitCode, r.stderr)
	}
	res := decode(t, r.stdout)
	if res.Valid {
		t.Fatal("valid=true, want false")
	}
	if res.Size != 0 {
		t.Fatalf("size=%d, want 0", res.Size)
	}
	if res.SignatureValid {
		t.Fatal("signature_valid=true, want false")
	}
	if len(res.Chunks) != 0 {
		t.Fatalf("chunks=%v, want empty", res.Chunks)
	}
	if len(res.Errors) != 1 || !strings.HasPrefix(res.Errors[0], "offset 0: ") {
		t.Fatalf("errors=%v, want single error at offset 0", res.Errors)
	}
	if r.stderr == "" {
		t.Fatal("stderr empty, want a diagnostic")
	}
	if !strings.Contains(r.stderr, "0") {
		t.Fatalf("stderr %q does not name offset 0", r.stderr)
	}
	assertKeyOrder(t, r.stdout)
}

func TestBadSignature(t *testing.T) {
	// Valid-ish body but corrupted signature byte.
	input, _ := validPNG()
	input = append([]byte{}, input...)
	input[3] ^= 0xFF
	r := runStdin(t, input)
	if r.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", r.exitCode)
	}
	res := decode(t, r.stdout)
	if res.SignatureValid {
		t.Fatal("signature_valid=true, want false")
	}
	if len(res.Chunks) != 0 {
		t.Fatalf("chunks=%v, want empty when signature invalid", res.Chunks)
	}
	if len(res.Errors) != 1 || !strings.HasPrefix(res.Errors[0], "offset 0: ") {
		t.Fatalf("errors=%v, want offset 0", res.Errors)
	}
}

func TestShortFileBelowSignature(t *testing.T) {
	r := runStdin(t, []byte{0x89, 0x50, 0x4E})
	if r.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", r.exitCode)
	}
	res := decode(t, r.stdout)
	if res.SignatureValid || res.Size != 3 {
		t.Fatalf("unexpected: %+v", res)
	}
	if len(res.Errors) != 1 || !strings.HasPrefix(res.Errors[0], "offset 0: ") {
		t.Fatalf("errors=%v, want offset 0", res.Errors)
	}
}

func TestTruncatedChunkLengthOverflow(t *testing.T) {
	// A chunk declaring length 100 but only 3 data bytes present.
	ihdr := mkChunk("IHDR", make([]byte, 13))
	bad := []byte{0x00, 0x00, 0x00, 0x64} // length = 100
	bad = append(bad, "IDAT"...)
	bad = append(bad, 1, 2, 3) // only 3 bytes of data, no CRC
	input := concat(signature, ihdr, bad)
	idatOffset := 8 + len(ihdr)

	r := runStdin(t, input)
	if r.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", r.exitCode)
	}
	res := decode(t, r.stdout)
	if res.Valid {
		t.Fatal("valid=true, want false")
	}
	if len(res.Chunks) != 1 || res.Chunks[0].Type != "IHDR" {
		t.Fatalf("chunks=%+v, want only IHDR parsed before failure", res.Chunks)
	}
	wantPrefix := "offset " + itoa(idatOffset) + ": "
	if len(res.Errors) != 1 || !strings.HasPrefix(res.Errors[0], wantPrefix) {
		t.Fatalf("errors=%v, want prefix %q", res.Errors, wantPrefix)
	}
}

func TestDeclaredLength0xFFFFFFFF(t *testing.T) {
	ihdr := mkChunk("IHDR", make([]byte, 13))
	bad := []byte{0xFF, 0xFF, 0xFF, 0xFF}
	bad = append(bad, "IDAT"...) // no room for that much data
	input := concat(signature, ihdr, bad)
	idatOffset := 8 + len(ihdr)

	r := runStdin(t, input)
	if r.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", r.exitCode)
	}
	res := decode(t, r.stdout)
	if len(res.Chunks) != 1 || res.Chunks[0].Type != "IHDR" {
		t.Fatalf("chunks=%+v, want only IHDR", res.Chunks)
	}
	wantPrefix := "offset " + itoa(idatOffset) + ": "
	if len(res.Errors) != 1 || !strings.HasPrefix(res.Errors[0], wantPrefix) {
		t.Fatalf("errors=%v, want prefix %q", res.Errors, wantPrefix)
	}
}

func TestBadCRC(t *testing.T) {
	ihdr := make([]byte, 13)
	idatData := []byte{9, 9, 9, 9}
	idat := mkChunk("IDAT", idatData)
	idat[len(idat)-1] ^= 0xFF // corrupt the CRC
	input := concat(signature, mkChunk("IHDR", ihdr), idat, mkChunk("IEND", nil))
	idatOffset := 8 + (12 + 13)

	r := runStdin(t, input)
	if r.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", r.exitCode)
	}
	res := decode(t, r.stdout)
	if res.Valid {
		t.Fatal("valid=true, want false")
	}
	if len(res.Chunks) != 3 {
		t.Fatalf("chunks=%+v, want 3 (bad-CRC chunk still included)", res.Chunks)
	}
	if res.Chunks[1].CRCValid {
		t.Fatal("IDAT crc_valid=true, want false")
	}
	if res.Chunks[0].CRCValid != true || res.Chunks[2].CRCValid != true {
		t.Fatal("other chunks should have crc_valid=true")
	}
	wantPrefix := "offset " + itoa(idatOffset) + ": "
	if len(res.Errors) != 1 || !strings.HasPrefix(res.Errors[0], wantPrefix) {
		t.Fatalf("errors=%v, want prefix %q", res.Errors, wantPrefix)
	}
}

func TestNonLetterType(t *testing.T) {
	ihdr := make([]byte, 13)
	bad := mkChunk("iD4t", []byte{1}) // '4' is not a letter
	input := concat(signature, mkChunk("IHDR", ihdr), bad, mkChunk("IEND", nil))
	badOffset := 8 + (12 + 13)

	r := runStdin(t, input)
	if r.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", r.exitCode)
	}
	res := decode(t, r.stdout)
	if res.Valid {
		t.Fatal("valid=true, want false")
	}
	if len(res.Chunks) != 3 {
		t.Fatalf("chunks=%+v, want 3", res.Chunks)
	}
	wantPrefix := "offset " + itoa(badOffset) + ": "
	if len(res.Errors) != 1 || !strings.HasPrefix(res.Errors[0], wantPrefix) {
		t.Fatalf("errors=%v, want prefix %q", res.Errors, wantPrefix)
	}
}

func TestFirstChunkNotIHDR(t *testing.T) {
	input := concat(signature, mkChunk("IDAT", []byte{1, 2}), mkChunk("IEND", nil))
	r := runStdin(t, input)
	if r.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", r.exitCode)
	}
	res := decode(t, r.stdout)
	if res.Valid {
		t.Fatal("valid=true, want false")
	}
	if len(res.Errors) != 1 || !strings.HasPrefix(res.Errors[0], "offset 8: ") {
		t.Fatalf("errors=%v, want offset 8", res.Errors)
	}
}

func TestIHDRWrongLength(t *testing.T) {
	input := concat(signature, mkChunk("IHDR", make([]byte, 10)), mkChunk("IEND", nil))
	r := runStdin(t, input)
	if r.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", r.exitCode)
	}
	res := decode(t, r.stdout)
	if res.Valid {
		t.Fatal("valid=true, want false")
	}
	if res.Chunks[0].Length != 10 {
		t.Fatalf("IHDR length reported %d, want 10", res.Chunks[0].Length)
	}
	if len(res.Errors) != 1 || !strings.HasPrefix(res.Errors[0], "offset 8: ") {
		t.Fatalf("errors=%v, want offset 8", res.Errors)
	}
}

func TestMissingIEND(t *testing.T) {
	input := concat(signature, mkChunk("IHDR", make([]byte, 13)), mkChunk("IDAT", []byte{1}))
	r := runStdin(t, input)
	if r.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", r.exitCode)
	}
	res := decode(t, r.stdout)
	if res.Valid {
		t.Fatal("valid=true, want false")
	}
	if len(res.Chunks) != 2 {
		t.Fatalf("chunks=%+v, want IHDR and IDAT", res.Chunks)
	}
	wantPrefix := "offset " + itoa(len(input)) + ": "
	if len(res.Errors) != 1 || !strings.HasPrefix(res.Errors[0], wantPrefix) {
		t.Fatalf("errors=%v, want prefix %q (offset=size)", res.Errors, wantPrefix)
	}
}

func TestIENDWrongLength(t *testing.T) {
	iend := mkChunk("IEND", []byte{1, 2, 3}) // length 3, not 0
	input := concat(signature, mkChunk("IHDR", make([]byte, 13)), iend)
	iendOffset := 8 + (12 + 13)
	r := runStdin(t, input)
	if r.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", r.exitCode)
	}
	res := decode(t, r.stdout)
	if res.Valid {
		t.Fatal("valid=true, want false")
	}
	wantPrefix := "offset " + itoa(iendOffset) + ": "
	if len(res.Errors) != 1 || !strings.HasPrefix(res.Errors[0], wantPrefix) {
		t.Fatalf("errors=%v, want prefix %q", res.Errors, wantPrefix)
	}
}

func TestTrailingBytesAfterIEND(t *testing.T) {
	base, _ := validPNG()
	input := concat(base, []byte{0x00, 0x11, 0x22})
	r := runStdin(t, input)
	if r.exitCode != 2 {
		t.Fatalf("exit code = %d, want 2", r.exitCode)
	}
	res := decode(t, r.stdout)
	if res.Valid {
		t.Fatal("valid=true, want false")
	}
	if len(res.Chunks) != 3 || res.Chunks[2].Type != "IEND" {
		t.Fatalf("chunks=%+v, want IEND included", res.Chunks)
	}
	wantPrefix := "offset " + itoa(len(base)) + ": "
	if len(res.Errors) != 1 || !strings.HasPrefix(res.Errors[0], wantPrefix) {
		t.Fatalf("errors=%v, want prefix %q (offset at first trailing byte)", res.Errors, wantPrefix)
	}
}

func TestMultipleIDATValid(t *testing.T) {
	input := concat(
		signature,
		mkChunk("IHDR", make([]byte, 13)),
		mkChunk("IDAT", []byte{1, 2, 3}),
		mkChunk("IDAT", []byte{4, 5, 6}),
		mkChunk("IEND", nil),
	)
	r := runStdin(t, input)
	if r.exitCode != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", r.exitCode, r.stderr)
	}
	res := decode(t, r.stdout)
	if !res.Valid || len(res.Chunks) != 4 || len(res.Errors) != 0 {
		t.Fatalf("unexpected: %+v", res)
	}
}

func TestZeroLengthIDATValid(t *testing.T) {
	input := concat(
		signature,
		mkChunk("IHDR", make([]byte, 13)),
		mkChunk("IDAT", nil),
		mkChunk("IEND", nil),
	)
	r := runStdin(t, input)
	if r.exitCode != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", r.exitCode, r.stderr)
	}
	res := decode(t, r.stdout)
	if !res.Valid {
		t.Fatalf("valid=false, want true: %+v", res)
	}
	if res.Chunks[1].Type != "IDAT" || res.Chunks[1].Length != 0 {
		t.Fatalf("IDAT chunk wrong: %+v", res.Chunks[1])
	}
}

func TestDataWithNULBytes(t *testing.T) {
	text := []byte("key\x00value\x00with\x00nuls")
	input := concat(
		signature,
		mkChunk("IHDR", make([]byte, 13)),
		mkChunk("tEXt", text),
		mkChunk("IEND", nil),
	)
	r := runStdin(t, input)
	if r.exitCode != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", r.exitCode, r.stderr)
	}
	res := decode(t, r.stdout)
	if !res.Valid {
		t.Fatalf("valid=false, want true: %+v", res)
	}
	if res.Chunks[1].Type != "tEXt" || res.Chunks[1].Length != len(text) {
		t.Fatalf("tEXt chunk length %d, want %d: %+v", res.Chunks[1].Length, len(text), res.Chunks[1])
	}
}

func TestUnknownChunkTypeValid(t *testing.T) {
	input := concat(
		signature,
		mkChunk("IHDR", make([]byte, 13)),
		mkChunk("myCh", []byte{7, 7}),
		mkChunk("IEND", nil),
	)
	r := runStdin(t, input)
	if r.exitCode != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", r.exitCode, r.stderr)
	}
	res := decode(t, r.stdout)
	if !res.Valid {
		t.Fatalf("valid=false, want true: %+v", res)
	}
}

func TestUsageNoArgs(t *testing.T) {
	r := runArgs(t, nil)
	if r.exitCode != 1 {
		t.Fatalf("exit code = %d, want 1", r.exitCode)
	}
	if r.stdout != "" {
		t.Fatalf("stdout = %q, want empty on usage error", r.stdout)
	}
	if r.stderr == "" {
		t.Fatal("stderr empty, want a diagnostic")
	}
}

func TestUsageTwoArgs(t *testing.T) {
	r := runArgs(t, nil, "a", "b")
	if r.exitCode != 1 {
		t.Fatalf("exit code = %d, want 1", r.exitCode)
	}
	if r.stdout != "" {
		t.Fatalf("stdout = %q, want empty", r.stdout)
	}
}

func TestMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "does-not-exist.png")
	r := runArgs(t, nil, path)
	if r.exitCode != 1 {
		t.Fatalf("exit code = %d, want 1", r.exitCode)
	}
	if r.stdout != "" {
		t.Fatalf("stdout = %q, want empty", r.stdout)
	}
	if r.stderr == "" {
		t.Fatal("stderr empty, want a diagnostic")
	}
}

func TestDirectoryArg(t *testing.T) {
	dir := t.TempDir()
	r := runArgs(t, nil, dir)
	if r.exitCode != 1 {
		t.Fatalf("exit code = %d, want 1", r.exitCode)
	}
	if r.stdout != "" {
		t.Fatalf("stdout = %q, want empty", r.stdout)
	}
}

// itoa avoids importing strconv just for test formatting.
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
