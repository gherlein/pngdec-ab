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
	"strings"
	"testing"
)

// --- test helpers (black-box: everything observed through the subprocess) ---

func binPath() string {
	if p := os.Getenv("PNGDEC_BIN"); p != "" {
		return p
	}
	return "./pngdec"
}

// run executes the built binary with the given stdin and args, returning
// stdout, stderr (as string), and the process exit code.
func run(t *testing.T, stdin []byte, args ...string) (stdout []byte, stderr string, exit int) {
	t.Helper()
	cmd := exec.Command(binPath(), args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	exit = 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			exit = ee.ExitCode()
		} else {
			t.Fatalf("failed to run binary %q: %v", binPath(), err)
		}
	}
	return out.Bytes(), errb.String(), exit
}

// writeTemp writes data to a temp file and returns its path.
func writeTemp(t *testing.T, data []byte) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "input.bin")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("writeTemp: %v", err)
	}
	return path
}

// sig returns the 8-byte PNG signature.
func sig() []byte {
	return []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}
}

func crcHex(typ string, data []byte) string {
	h := crc32.NewIEEE()
	h.Write([]byte(typ))
	h.Write(data)
	return fmt.Sprintf("%08x", h.Sum32())
}

// chunk builds a well-formed chunk: length(4 BE) + type(4) + data + crc(4).
func chunk(typ string, data []byte) []byte {
	var b bytes.Buffer
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(data)))
	b.Write(lenBuf[:])
	b.WriteString(typ)
	b.Write(data)
	h := crc32.NewIEEE()
	h.Write([]byte(typ))
	h.Write(data)
	var crcBuf [4]byte
	binary.BigEndian.PutUint32(crcBuf[:], h.Sum32())
	b.Write(crcBuf[:])
	return b.Bytes()
}

// png concatenates the signature with the given chunk byte slices.
func png(chunks ...[]byte) []byte {
	out := sig()
	for _, c := range chunks {
		out = append(out, c...)
	}
	return out
}

// --- Task 1: well-formed happy path ---

func TestWellFormedMinimal(t *testing.T) {
	in := png(chunk("IHDR", make([]byte, 13)), chunk("IEND", nil))
	path := writeTemp(t, in)
	stdout, stderr, exit := run(t, nil, path)

	if exit != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %q)", exit, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	ihdrCRC := crcHex("IHDR", make([]byte, 13))
	iendCRC := crcHex("IEND", nil)
	want := fmt.Sprintf(`{"valid":true,"size":45,"signature_valid":true,`+
		`"chunks":[`+
		`{"type":"IHDR","offset":8,"length":13,"crc":"%s","crc_valid":true},`+
		`{"type":"IEND","offset":33,"length":0,"crc":"%s","crc_valid":true}`+
		`],"errors":[]}`+"\n", ihdrCRC, iendCRC)
	if string(stdout) != want {
		t.Errorf("stdout mismatch:\n got: %q\nwant: %q", string(stdout), want)
	}
}

// decode parses the compact JSON stdout into a generic structure for assertions.
type jsonChunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int    `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type jsonOut struct {
	Valid          bool        `json:"valid"`
	Size           int         `json:"size"`
	SignatureValid bool        `json:"signature_valid"`
	Chunks         []jsonChunk `json:"chunks"`
	Errors         []string    `json:"errors"`
}

func decode(t *testing.T, stdout []byte) jsonOut {
	t.Helper()
	var o jsonOut
	if err := json.Unmarshal(stdout, &o); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\nraw: %q", err, stdout)
	}
	return o
}

func assertWellFormed(t *testing.T, in []byte) jsonOut {
	t.Helper()
	stdout, stderr, exit := run(t, in, "-")
	if exit != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %q, stdout: %q)", exit, stderr, stdout)
	}
	o := decode(t, stdout)
	if !o.Valid {
		t.Errorf("valid = false, want true (errors: %v)", o.Errors)
	}
	if len(o.Errors) != 0 {
		t.Errorf("errors = %v, want empty", o.Errors)
	}
	if o.Size != len(in) {
		t.Errorf("size = %d, want %d", o.Size, len(in))
	}
	return o
}

// --- Task 3: well-formed variety ---

func TestIDATZeroLength(t *testing.T) {
	in := png(chunk("IHDR", make([]byte, 13)), chunk("IDAT", nil), chunk("IEND", nil))
	o := assertWellFormed(t, in)
	if len(o.Chunks) != 3 {
		t.Fatalf("got %d chunks, want 3", len(o.Chunks))
	}
	if o.Chunks[1].Type != "IDAT" || o.Chunks[1].Length != 0 || !o.Chunks[1].CRCValid {
		t.Errorf("IDAT chunk = %+v, want type IDAT length 0 crc_valid true", o.Chunks[1])
	}
}

func TestMultipleIDAT(t *testing.T) {
	in := png(
		chunk("IHDR", make([]byte, 13)),
		chunk("IDAT", []byte("a")),
		chunk("IDAT", []byte("bc")),
		chunk("IEND", nil),
	)
	o := assertWellFormed(t, in)
	if len(o.Chunks) != 4 {
		t.Fatalf("got %d chunks, want 4", len(o.Chunks))
	}
	if o.Chunks[1].Length != 1 || o.Chunks[2].Length != 2 {
		t.Errorf("IDAT lengths = %d,%d, want 1,2", o.Chunks[1].Length, o.Chunks[2].Length)
	}
}

func TestUnknownType(t *testing.T) {
	in := png(
		chunk("IHDR", make([]byte, 13)),
		chunk("pHYs", make([]byte, 4)),
		chunk("IEND", nil),
	)
	o := assertWellFormed(t, in)
	if len(o.Chunks) != 3 || o.Chunks[1].Type != "pHYs" {
		t.Errorf("chunks = %+v, want middle chunk pHYs", o.Chunks)
	}
}

func TestDataWithNUL(t *testing.T) {
	payload := []byte{'k', 0, 'v', 0, 'x'}
	in := png(
		chunk("IHDR", make([]byte, 13)),
		chunk("tEXt", payload),
		chunk("IEND", nil),
	)
	o := assertWellFormed(t, in)
	if len(o.Chunks) != 3 {
		t.Fatalf("got %d chunks, want 3", len(o.Chunks))
	}
	if o.Chunks[1].Type != "tEXt" || o.Chunks[1].Length != 5 {
		t.Errorf("tEXt chunk = %+v, want type tEXt length 5", o.Chunks[1])
	}
}

// --- Task 4: signature, empty file, structural parse failures ---

// u32 encodes a big-endian uint32 as 4 bytes.
func u32(v uint32) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return b[:]
}

func assertMalformed(t *testing.T, in []byte) (jsonOut, string) {
	t.Helper()
	stdout, stderr, exit := run(t, in, "-")
	if exit != 2 {
		t.Fatalf("exit = %d, want 2 (stderr: %q, stdout: %q)", exit, stderr, stdout)
	}
	o := decode(t, stdout)
	if o.Valid {
		t.Errorf("valid = true, want false")
	}
	if len(o.Errors) == 0 {
		t.Errorf("errors empty, want at least one")
	}
	if stderr == "" {
		t.Errorf("stderr empty, want a diagnostic")
	}
	return o, stderr
}

func TestEmptyFile(t *testing.T) {
	o, _ := assertMalformed(t, []byte{})
	if o.Size != 0 {
		t.Errorf("size = %d, want 0", o.Size)
	}
	if o.SignatureValid {
		t.Errorf("signature_valid = true, want false")
	}
	if len(o.Chunks) != 0 {
		t.Errorf("chunks = %+v, want empty", o.Chunks)
	}
	if len(o.Errors) != 1 || !strings.HasPrefix(o.Errors[0], "offset 0: ") {
		t.Errorf("errors = %v, want one error prefixed 'offset 0: '", o.Errors)
	}
}

func TestBadSignature(t *testing.T) {
	in := append([]byte{0, 1, 2, 3, 4, 5, 6, 7}, chunk("IHDR", make([]byte, 13))...)
	o, _ := assertMalformed(t, in)
	if o.SignatureValid {
		t.Errorf("signature_valid = true, want false")
	}
	if len(o.Chunks) != 0 {
		t.Errorf("chunks = %+v, want empty", o.Chunks)
	}
	if !strings.HasPrefix(o.Errors[0], "offset 0: ") {
		t.Errorf("errors[0] = %q, want prefix 'offset 0: '", o.Errors[0])
	}
}

func TestShortSignature(t *testing.T) {
	o, _ := assertMalformed(t, []byte{0x89, 0x50, 0x4E})
	if o.SignatureValid {
		t.Errorf("signature_valid = true, want false")
	}
	if len(o.Chunks) != 0 {
		t.Errorf("chunks = %+v, want empty", o.Chunks)
	}
	if !strings.HasPrefix(o.Errors[0], "offset 0: ") {
		t.Errorf("errors[0] = %q, want prefix 'offset 0: '", o.Errors[0])
	}
}

func TestLengthExceedsRemaining(t *testing.T) {
	// IHDR ok, then a chunk declaring 0xFFFFFFFF with only a few bytes after.
	bad := append(u32(0xFFFFFFFF), []byte("IDAT")...)
	bad = append(bad, 1, 2, 3) // far fewer than declared; no room for data+crc
	in := append(png(chunk("IHDR", make([]byte, 13))), bad...)
	o, stderr := assertMalformed(t, in)
	if len(o.Chunks) != 1 || o.Chunks[0].Type != "IHDR" {
		t.Fatalf("chunks = %+v, want only IHDR (failed chunk excluded)", o.Chunks)
	}
	wantOff := "offset 33: " // IHDR starts at 8, next chunk at 8+25=33
	if !strings.HasPrefix(o.Errors[0], wantOff) {
		t.Errorf("errors[0] = %q, want prefix %q", o.Errors[0], wantOff)
	}
	if !strings.Contains(stderr, "33") {
		t.Errorf("stderr = %q, want it to name offset 33", stderr)
	}
}

func TestTruncatedChunk(t *testing.T) {
	// After IHDR, two stray bytes cannot hold a 4-byte length field.
	in := append(png(chunk("IHDR", make([]byte, 13))), 0x00, 0x00)
	o, _ := assertMalformed(t, in)
	if len(o.Chunks) != 1 || o.Chunks[0].Type != "IHDR" {
		t.Fatalf("chunks = %+v, want only IHDR", o.Chunks)
	}
	if !strings.HasPrefix(o.Errors[0], "offset 33: ") {
		t.Errorf("errors[0] = %q, want prefix 'offset 33: '", o.Errors[0])
	}
}

func TestMissingCRCBytes(t *testing.T) {
	// A chunk declaring length 1, its data byte present, but <4 CRC bytes follow.
	bad := append(u32(1), []byte("IDAT")...)
	bad = append(bad, 0xAA)       // the 1 data byte
	bad = append(bad, 0x00, 0x00) // only 2 of 4 CRC bytes
	in := append(png(chunk("IHDR", make([]byte, 13))), bad...)
	o, _ := assertMalformed(t, in)
	if len(o.Chunks) != 1 || o.Chunks[0].Type != "IHDR" {
		t.Fatalf("chunks = %+v, want only IHDR (failed chunk excluded)", o.Chunks)
	}
	if !strings.HasPrefix(o.Errors[0], "offset 33: ") {
		t.Errorf("errors[0] = %q, want prefix 'offset 33: '", o.Errors[0])
	}
}

// --- Task 5: per-chunk validity errors (chunk still included) ---

// badCRCChunk builds a chunk like chunk() but stores a deliberately wrong CRC.
func badCRCChunk(typ string, data []byte) []byte {
	c := chunk(typ, data)
	// corrupt the last CRC byte
	c[len(c)-1] ^= 0xFF
	return c
}

// rawChunk builds a chunk whose 4 type bytes are taken verbatim (may be
// non-letters), with a correct CRC over those bytes and the data.
func rawChunk(typ [4]byte, data []byte) []byte {
	var b bytes.Buffer
	b.Write(u32(uint32(len(data))))
	b.Write(typ[:])
	b.Write(data)
	h := crc32.NewIEEE()
	h.Write(typ[:])
	h.Write(data)
	b.Write(u32(h.Sum32()))
	return b.Bytes()
}

func TestCRCMismatch(t *testing.T) {
	in := png(
		chunk("IHDR", make([]byte, 13)),
		badCRCChunk("IDAT", []byte("x")),
		chunk("IEND", nil),
	)
	o, _ := assertMalformed(t, in)
	if len(o.Chunks) != 3 {
		t.Fatalf("got %d chunks, want 3 (bad-CRC chunk still included)", len(o.Chunks))
	}
	idat := o.Chunks[1]
	if idat.Type != "IDAT" || idat.CRCValid {
		t.Errorf("IDAT chunk = %+v, want crc_valid false", idat)
	}
	// crc string reflects the stored (wrong) value: 8 lowercase hex digits.
	if len(idat.CRC) != 8 {
		t.Errorf("crc = %q, want 8 hex digits", idat.CRC)
	}
	// Well-formed chunks keep crc_valid true.
	if !o.Chunks[0].CRCValid || !o.Chunks[2].CRCValid {
		t.Errorf("IHDR/IEND crc_valid = %v/%v, want true/true", o.Chunks[0].CRCValid, o.Chunks[2].CRCValid)
	}
	// Error is reported at the IDAT chunk's start offset (33).
	if !strings.HasPrefix(o.Errors[0], "offset 33: ") {
		t.Errorf("errors[0] = %q, want prefix 'offset 33: '", o.Errors[0])
	}
}

func TestNonLetterType(t *testing.T) {
	// Type "IH0R" contains a digit -> not four ASCII letters.
	in := png(
		chunk("IHDR", make([]byte, 13)),
		rawChunk([4]byte{'I', 'H', '0', 'R'}, []byte{0x01}),
		chunk("IEND", nil),
	)
	o, _ := assertMalformed(t, in)
	if len(o.Chunks) != 3 {
		t.Fatalf("got %d chunks, want 3 (non-letter-type chunk still included)", len(o.Chunks))
	}
	if o.Chunks[1].Type != "IH0R" {
		t.Errorf("middle chunk type = %q, want \"IH0R\"", o.Chunks[1].Type)
	}
	if !strings.HasPrefix(o.Errors[0], "offset 33: ") {
		t.Errorf("errors[0] = %q, want prefix 'offset 33: '", o.Errors[0])
	}
}

// --- Task 6: structural ordering rules ---

func TestFirstNotIHDR(t *testing.T) {
	in := png(chunk("IDAT", nil), chunk("IEND", nil))
	o, _ := assertMalformed(t, in)
	if len(o.Chunks) != 2 {
		t.Fatalf("got %d chunks, want 2 (both present)", len(o.Chunks))
	}
	if !strings.HasPrefix(o.Errors[0], "offset 8: ") {
		t.Errorf("errors[0] = %q, want prefix 'offset 8: '", o.Errors[0])
	}
}

func TestIHDRWrongLength(t *testing.T) {
	// A real IHDR type but declared length 12 (not 13).
	in := png(chunk("IHDR", make([]byte, 12)), chunk("IEND", nil))
	o, _ := assertMalformed(t, in)
	if len(o.Chunks) == 0 || o.Chunks[0].Length != 12 {
		t.Fatalf("chunks = %+v, want first chunk length 12 present", o.Chunks)
	}
	if !strings.HasPrefix(o.Errors[0], "offset 8: ") {
		t.Errorf("errors[0] = %q, want prefix 'offset 8: '", o.Errors[0])
	}
}

func TestLastNotIEND(t *testing.T) {
	// Missing IEND; stream ends cleanly after IHDR.
	in := png(chunk("IHDR", make([]byte, 13)))
	o, _ := assertMalformed(t, in)
	if len(o.Chunks) != 1 || o.Chunks[0].Type != "IHDR" {
		t.Fatalf("chunks = %+v, want only IHDR", o.Chunks)
	}
	// Problem detected at end of input (size == 33).
	want := fmt.Sprintf("offset %d: ", len(in))
	if !strings.HasPrefix(o.Errors[0], want) {
		t.Errorf("errors[0] = %q, want prefix %q", o.Errors[0], want)
	}
}

func TestIENDWrongLength(t *testing.T) {
	// IEND with a declared length of 3 (must be 0).
	in := png(chunk("IHDR", make([]byte, 13)), chunk("IEND", []byte("xyz")))
	o, _ := assertMalformed(t, in)
	iend := o.Chunks[len(o.Chunks)-1]
	if iend.Type != "IEND" || iend.Length != 3 {
		t.Fatalf("last chunk = %+v, want IEND length 3", iend)
	}
	if !strings.HasPrefix(o.Errors[0], "offset 33: ") {
		t.Errorf("errors[0] = %q, want prefix 'offset 33: ' (IEND's offset)", o.Errors[0])
	}
}

func TestTrailingAfterIEND(t *testing.T) {
	base := png(chunk("IHDR", make([]byte, 13)), chunk("IEND", nil))
	trailingAt := len(base) // offset just past IEND's CRC
	in := append(base, 0xDE, 0xAD, 0xBE, 0xEF)
	o, _ := assertMalformed(t, in)
	if len(o.Chunks) != 2 {
		t.Fatalf("got %d chunks, want exactly IHDR and IEND (trailing not parsed)", len(o.Chunks))
	}
	want := fmt.Sprintf("offset %d: ", trailingAt)
	if !strings.HasPrefix(o.Errors[0], want) {
		t.Errorf("errors[0] = %q, want prefix %q", o.Errors[0], want)
	}
}

func TestSignatureOnly(t *testing.T) {
	in := sig()
	o, _ := assertMalformed(t, in)
	if !o.SignatureValid {
		t.Errorf("signature_valid = false, want true")
	}
	if len(o.Chunks) != 0 {
		t.Errorf("chunks = %+v, want empty", o.Chunks)
	}
	if !strings.HasPrefix(o.Errors[0], "offset 8: ") {
		t.Errorf("errors[0] = %q, want prefix 'offset 8: '", o.Errors[0])
	}
}

// --- Task 2: argument / IO errors (exit 1) and stdin ---

func TestNoArgs(t *testing.T) {
	stdout, stderr, exit := run(t, nil)
	if exit != 1 {
		t.Errorf("exit = %d, want 1", exit)
	}
	if len(stdout) != 0 {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if stderr == "" {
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
	if stderr == "" {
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
	if stderr == "" {
		t.Errorf("stderr empty, want a diagnostic")
	}
}

func TestDirectoryArg(t *testing.T) {
	dir := t.TempDir()
	stdout, stderr, exit := run(t, nil, dir)
	if exit != 1 {
		t.Errorf("exit = %d, want 1", exit)
	}
	if len(stdout) != 0 {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if stderr == "" {
		t.Errorf("stderr empty, want a diagnostic")
	}
}

func TestStdinWellFormed(t *testing.T) {
	in := png(chunk("IHDR", make([]byte, 13)), chunk("IEND", nil))
	stdout, stderr, exit := run(t, in, "-")
	if exit != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %q)", exit, stderr)
	}
	ihdrCRC := crcHex("IHDR", make([]byte, 13))
	iendCRC := crcHex("IEND", nil)
	want := fmt.Sprintf(`{"valid":true,"size":45,"signature_valid":true,`+
		`"chunks":[`+
		`{"type":"IHDR","offset":8,"length":13,"crc":"%s","crc_valid":true},`+
		`{"type":"IEND","offset":33,"length":0,"crc":"%s","crc_valid":true}`+
		`],"errors":[]}`+"\n", ihdrCRC, iendCRC)
	if string(stdout) != want {
		t.Errorf("stdout mismatch:\n got: %q\nwant: %q", string(stdout), want)
	}
}
