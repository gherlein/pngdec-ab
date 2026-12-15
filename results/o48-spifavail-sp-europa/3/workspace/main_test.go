package main_test

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// ---- subprocess harness -------------------------------------------------
//
// These tests never import or call the pngdec package; they only drive the
// built binary (PNGDEC_BIN, default ./pngdec) as a subprocess and observe
// stdout, stderr, and exit code.

func binPath() string {
	if p := os.Getenv("PNGDEC_BIN"); p != "" {
		return p
	}
	return "./pngdec"
}

// run executes the binary with the given args, feeding stdin, and returns
// stdout, stderr, and the process exit code.
func run(t *testing.T, stdin []byte, args ...string) (stdout, stderr []byte, exit int) {
	t.Helper()
	cmd := exec.Command(binPath(), args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	exit = 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			exit = ee.ExitCode()
		} else {
			t.Fatalf("failed to run %s: %v", binPath(), err)
		}
	}
	return outBuf.Bytes(), errBuf.Bytes(), exit
}

var pngSignature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

// chunk builds a well-formed chunk: BE length, 4 type bytes, data, BE CRC.
func chunk(typ string, data []byte) []byte {
	var b bytes.Buffer
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(data)))
	b.Write(lenBuf[:])
	b.WriteString(typ)
	b.Write(data)
	crc := crc32.ChecksumIEEE(append([]byte(typ), data...))
	var crcBuf [4]byte
	binary.BigEndian.PutUint32(crcBuf[:], crc)
	b.Write(crcBuf[:])
	return b.Bytes()
}

// png concatenates the signature with the given chunk byte slices.
func png(chunks ...[]byte) []byte {
	b := append([]byte{}, pngSignature...)
	for _, c := range chunks {
		b = append(b, c...)
	}
	return b
}

func writeTemp(t *testing.T, data []byte) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "input.png")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatalf("write temp: %v", err)
	}
	return p
}

// output mirrors the JSON contract for decoding in assertions only.
type output struct {
	Valid          bool `json:"valid"`
	Size           int  `json:"size"`
	SignatureValid bool `json:"signature_valid"`
	Chunks         []struct {
		Type     string `json:"type"`
		Offset   int    `json:"offset"`
		Length   int    `json:"length"`
		CRC      string `json:"crc"`
		CRCValid bool   `json:"crc_valid"`
	} `json:"chunks"`
	Errors []string `json:"errors"`
}

func decode(t *testing.T, stdout []byte) output {
	t.Helper()
	var o output
	if err := json.Unmarshal(stdout, &o); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\nstdout=%q", err, stdout)
	}
	return o
}

// ---- Task 1: happy path -------------------------------------------------

func TestValidMinimalPNG(t *testing.T) {
	data := png(chunk("IHDR", make([]byte, 13)), chunk("IEND", nil))
	path := writeTemp(t, data)

	stdout, stderr, exit := run(t, nil, path)

	if exit != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%q", exit, stderr)
	}
	if len(stderr) != 0 {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	o := decode(t, stdout)
	if !o.Valid {
		t.Errorf("valid = false, want true")
	}
	if !o.SignatureValid {
		t.Errorf("signature_valid = false, want true")
	}
	if o.Size != len(data) {
		t.Errorf("size = %d, want %d", o.Size, len(data))
	}
	if len(o.Errors) != 0 {
		t.Errorf("errors = %v, want empty", o.Errors)
	}
	if len(o.Chunks) != 2 {
		t.Fatalf("len(chunks) = %d, want 2", len(o.Chunks))
	}
	if o.Chunks[0].Type != "IHDR" || o.Chunks[0].Offset != 8 || o.Chunks[0].Length != 13 || !o.Chunks[0].CRCValid {
		t.Errorf("chunks[0] = %+v, want IHDR offset 8 length 13 crc_valid true", o.Chunks[0])
	}
	if o.Chunks[1].Type != "IEND" || o.Chunks[1].Length != 0 || !o.Chunks[1].CRCValid {
		t.Errorf("chunks[1] = %+v, want IEND length 0 crc_valid true", o.Chunks[1])
	}
}

// ---- Task 2: usage & I/O errors (exit 1) + zero-byte (exit 2) -----------

func TestNoArgs(t *testing.T) {
	stdout, stderr, exit := run(t, nil)
	if exit != 1 {
		t.Errorf("exit = %d, want 1", exit)
	}
	if len(stdout) != 0 {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if len(stderr) == 0 {
		t.Errorf("stderr empty, want a diagnostic")
	}
}

func TestTwoArgs(t *testing.T) {
	stdout, stderr, exit := run(t, nil, "a", "b")
	if exit != 1 {
		t.Errorf("exit = %d, want 1", exit)
	}
	if len(stdout) != 0 {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if len(stderr) == 0 {
		t.Errorf("stderr empty, want a diagnostic")
	}
}

func TestMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "does-not-exist.png")
	stdout, stderr, exit := run(t, nil, path)
	if exit != 1 {
		t.Errorf("exit = %d, want 1", exit)
	}
	if len(stdout) != 0 {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if len(stderr) == 0 {
		t.Errorf("stderr empty, want a diagnostic")
	}
}

func TestDirectory(t *testing.T) {
	dir := t.TempDir()
	stdout, stderr, exit := run(t, nil, dir)
	if exit != 1 {
		t.Errorf("exit = %d, want 1", exit)
	}
	if len(stdout) != 0 {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if len(stderr) == 0 {
		t.Errorf("stderr empty, want a diagnostic")
	}
}

func TestZeroByteFile(t *testing.T) {
	path := writeTemp(t, []byte{})
	stdout, stderr, exit := run(t, nil, path)
	if exit != 2 {
		t.Fatalf("exit = %d, want 2; stderr=%q", exit, stderr)
	}
	o := decode(t, stdout)
	if o.Valid {
		t.Errorf("valid = true, want false")
	}
	if o.Size != 0 {
		t.Errorf("size = %d, want 0", o.Size)
	}
	if o.SignatureValid {
		t.Errorf("signature_valid = true, want false")
	}
	if len(o.Chunks) != 0 {
		t.Errorf("chunks = %v, want empty", o.Chunks)
	}
	if len(o.Errors) == 0 || !strings.HasPrefix(o.Errors[0], "offset 0: ") {
		t.Errorf("errors = %v, want first to begin \"offset 0: \"", o.Errors)
	}
	if len(stderr) == 0 {
		t.Errorf("stderr empty, want a diagnostic")
	}
}

// ---- Task 3: malformed structural (exit 2) ------------------------------

// assertMalformed checks the common exit-2 contract: exit 2, JSON on stdout
// with valid=false, a stderr diagnostic naming an offset, and the first
// error beginning "offset <wantOffset>: ".
func assertMalformed(t *testing.T, stdout, stderr []byte, exit, wantOffset int) output {
	t.Helper()
	if exit != 2 {
		t.Fatalf("exit = %d, want 2; stderr=%q", exit, stderr)
	}
	o := decode(t, stdout)
	if o.Valid {
		t.Errorf("valid = true, want false")
	}
	if len(o.Errors) == 0 {
		t.Fatalf("errors empty, want at least one")
	}
	wantPrefix := "offset " + strconv.Itoa(wantOffset) + ": "
	if !strings.HasPrefix(o.Errors[0], wantPrefix) {
		t.Errorf("errors[0] = %q, want prefix %q", o.Errors[0], wantPrefix)
	}
	if !strings.Contains(string(stderr), "offset ") {
		t.Errorf("stderr = %q, want it to name an offset", stderr)
	}
	return o
}

func TestBadSignature(t *testing.T) {
	data := append([]byte("notapng!"), chunk("IHDR", make([]byte, 13))...)
	path := writeTemp(t, data)
	stdout, stderr, exit := run(t, nil, path)
	o := assertMalformed(t, stdout, stderr, exit, 0)
	if o.SignatureValid {
		t.Errorf("signature_valid = true, want false")
	}
	if len(o.Chunks) != 0 {
		t.Errorf("chunks = %v, want empty when signature invalid", o.Chunks)
	}
}

func TestTruncatedLength(t *testing.T) {
	data := append(append([]byte{}, pngSignature...), 0x00, 0x00) // 2 bytes after sig
	path := writeTemp(t, data)
	stdout, stderr, exit := run(t, nil, path)
	o := assertMalformed(t, stdout, stderr, exit, 8)
	if len(o.Chunks) != 0 {
		t.Errorf("chunks = %v, want empty", o.Chunks)
	}
}

func TestDeclaredLengthExceedsRemaining(t *testing.T) {
	// length 0xFFFFFFFF, type IHDR, then a few data bytes. Must be reported,
	// never allocated.
	var data []byte
	data = append(data, pngSignature...)
	data = append(data, 0xFF, 0xFF, 0xFF, 0xFF)
	data = append(data, []byte("IHDR")...)
	data = append(data, 0x01, 0x02, 0x03)
	path := writeTemp(t, data)
	stdout, stderr, exit := run(t, nil, path)
	o := assertMalformed(t, stdout, stderr, exit, 8)
	if len(o.Chunks) != 0 {
		t.Errorf("chunks = %v, want empty (oversized chunk not parsed)", o.Chunks)
	}
}

func TestMissingCRC(t *testing.T) {
	// A full IHDR header and 13 data bytes, but only 2 of the 4 CRC bytes.
	var data []byte
	data = append(data, pngSignature...)
	data = append(data, 0x00, 0x00, 0x00, 0x0D) // length 13
	data = append(data, []byte("IHDR")...)
	data = append(data, make([]byte, 13)...)
	data = append(data, 0xAA, 0xBB) // only 2 CRC bytes
	path := writeTemp(t, data)
	stdout, stderr, exit := run(t, nil, path)
	o := assertMalformed(t, stdout, stderr, exit, 8)
	if len(o.Chunks) != 0 {
		t.Errorf("chunks = %v, want empty (CRC bytes missing)", o.Chunks)
	}
}

// ---- Task 4: malformed semantic (exit 2) --------------------------------

func TestBadCRC(t *testing.T) {
	data := png(chunk("IHDR", make([]byte, 13)), chunk("IEND", nil))
	// IHDR's stored CRC occupies the 4 bytes at offset 8+4+4+13 = 29.
	data[29] ^= 0xFF
	path := writeTemp(t, data)
	stdout, stderr, exit := run(t, nil, path)
	o := assertMalformed(t, stdout, stderr, exit, 8)
	if len(o.Chunks) == 0 {
		t.Fatalf("chunks empty, want IHDR present even with bad CRC")
	}
	if o.Chunks[0].Type != "IHDR" || o.Chunks[0].CRCValid {
		t.Errorf("chunks[0] = %+v, want IHDR with crc_valid false", o.Chunks[0])
	}
}

func TestNonLetterType(t *testing.T) {
	// IHDR, then a parseable chunk whose type is not four ASCII letters.
	data := png(chunk("IHDR", make([]byte, 13)), chunk("1234", nil), chunk("IEND", nil))
	ihdrLen := 4 + 4 + 13 + 4 // 25
	wantOffset := 8 + ihdrLen // 33
	path := writeTemp(t, data)
	stdout, stderr, exit := run(t, nil, path)
	o := assertMalformed(t, stdout, stderr, exit, wantOffset)
	found := false
	for _, c := range o.Chunks {
		if c.Type == "1234" {
			found = true
		}
	}
	if !found {
		t.Errorf("chunks = %v, want a chunk of type \"1234\" present", o.Chunks)
	}
}

func TestFirstNotIHDR(t *testing.T) {
	data := png(chunk("IDAT", nil), chunk("IEND", nil))
	path := writeTemp(t, data)
	stdout, stderr, exit := run(t, nil, path)
	assertMalformed(t, stdout, stderr, exit, 8)
}

func TestIHDRWrongLength(t *testing.T) {
	data := png(chunk("IHDR", make([]byte, 12)), chunk("IEND", nil))
	path := writeTemp(t, data)
	stdout, stderr, exit := run(t, nil, path)
	assertMalformed(t, stdout, stderr, exit, 8)
}

func TestMissingIEND(t *testing.T) {
	data := png(chunk("IHDR", make([]byte, 13)), chunk("IDAT", nil))
	path := writeTemp(t, data)
	stdout, stderr, exit := run(t, nil, path)
	assertMalformed(t, stdout, stderr, exit, len(data))
}

func TestTrailingAfterIEND(t *testing.T) {
	valid := png(chunk("IHDR", make([]byte, 13)), chunk("IEND", nil))
	data := append(append([]byte{}, valid...), 0x01, 0x02, 0x03)
	path := writeTemp(t, data)
	stdout, stderr, exit := run(t, nil, path)
	assertMalformed(t, stdout, stderr, exit, len(valid))
}

// ---- Task 5: output format & well-formed edge cases ---------------------

func TestCompactFormat(t *testing.T) {
	data := png(chunk("IHDR", make([]byte, 13)), chunk("IEND", nil))
	path := writeTemp(t, data)
	stdout, _, exit := run(t, nil, path)
	if exit != 0 {
		t.Fatalf("exit = %d, want 0", exit)
	}
	if len(stdout) == 0 || stdout[len(stdout)-1] != '\n' {
		t.Fatalf("stdout must end with a newline")
	}
	body := stdout[:len(stdout)-1]
	if bytes.Contains(body, []byte("\n")) {
		t.Errorf("JSON body contains an embedded newline")
	}
	if bytes.Contains(body, []byte(": ")) || bytes.Contains(body, []byte(", ")) {
		t.Errorf("JSON body contains spaces after punctuation; want compact")
	}
}

func TestCRCHexFormat(t *testing.T) {
	// Find data whose IHDR CRC has a leading zero hex digit, to prove
	// zero-padding to 8 digits.
	var data []byte
	for n := 0; n < 256; n++ {
		d := make([]byte, 13)
		d[0] = byte(n)
		if crc32.ChecksumIEEE(append([]byte("IHDR"), d...))>>28 == 0 {
			data = png(chunk("IHDR", d), chunk("IEND", nil))
			break
		}
	}
	if data == nil {
		t.Skip("no leading-zero CRC found")
	}
	path := writeTemp(t, data)
	stdout, _, exit := run(t, nil, path)
	if exit != 0 {
		t.Fatalf("exit = %d, want 0", exit)
	}
	o := decode(t, stdout)
	crc := o.Chunks[0].CRC
	if len(crc) != 8 {
		t.Errorf("crc = %q, want 8 hex digits", crc)
	}
	for _, c := range crc {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			t.Fatalf("crc = %q contains non lowercase-hex", crc)
		}
	}
	if crc[0] != '0' {
		t.Errorf("crc = %q, expected a leading zero for this fixture", crc)
	}
}

func TestStdin(t *testing.T) {
	data := png(chunk("IHDR", make([]byte, 13)), chunk("IEND", nil))
	stdout, stderr, exit := run(t, data, "-")
	if exit != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%q", exit, stderr)
	}
	o := decode(t, stdout)
	if !o.Valid {
		t.Errorf("valid = false, want true")
	}
	if o.Size != len(data) {
		t.Errorf("size = %d, want %d", o.Size, len(data))
	}
}

func TestNULInData(t *testing.T) {
	text := []byte("Comment\x00with NUL\x00bytes")
	data := png(chunk("IHDR", make([]byte, 13)), chunk("tEXt", text), chunk("IEND", nil))
	path := writeTemp(t, data)
	stdout, stderr, exit := run(t, nil, path)
	if exit != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%q", exit, stderr)
	}
	o := decode(t, stdout)
	if !o.Valid {
		t.Errorf("valid = false, want true")
	}
	if len(o.Chunks) != 3 {
		t.Fatalf("len(chunks) = %d, want 3", len(o.Chunks))
	}
	if o.Chunks[1].Type != "tEXt" || o.Chunks[1].Length != len(text) {
		t.Errorf("chunks[1] = %+v, want tEXt length %d", o.Chunks[1], len(text))
	}
}

func TestZeroLengthAndMultipleIDAT(t *testing.T) {
	data := png(
		chunk("IHDR", make([]byte, 13)),
		chunk("IDAT", nil),
		chunk("IDAT", []byte{0x01, 0x02}),
		chunk("IEND", nil),
	)
	path := writeTemp(t, data)
	stdout, stderr, exit := run(t, nil, path)
	if exit != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%q", exit, stderr)
	}
	o := decode(t, stdout)
	if !o.Valid {
		t.Errorf("valid = false, want true")
	}
	if len(o.Chunks) != 4 {
		t.Fatalf("len(chunks) = %d, want 4", len(o.Chunks))
	}
	if o.Chunks[1].Length != 0 {
		t.Errorf("chunks[1].length = %d, want 0 (zero-length IDAT)", o.Chunks[1].Length)
	}
}

func TestUnknownType(t *testing.T) {
	data := png(chunk("IHDR", make([]byte, 13)), chunk("prVt", []byte{0xAB}), chunk("IEND", nil))
	path := writeTemp(t, data)
	stdout, stderr, exit := run(t, nil, path)
	if exit != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%q", exit, stderr)
	}
	o := decode(t, stdout)
	if !o.Valid {
		t.Errorf("valid = false, want true (unknown 4-letter type is fine)")
	}
}
