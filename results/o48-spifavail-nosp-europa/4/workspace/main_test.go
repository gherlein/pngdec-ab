package main_test

// These tests observe the built pngdec binary entirely through its external
// behaviour: stdout JSON, stderr, and exit code. They do not import the pngdec
// package, do not call its functions, and do not build it (the binary is
// assumed to exist at PNGDEC_BIN, defaulting to ./pngdec). Fixtures are
// constructed in code as byte slices; nothing is read from a testdata/
// directory.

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

// ---- fixtures -------------------------------------------------------------

var pngSignature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

// chunk builds a well-formed chunk (correct length and CRC) for the given type
// and data.
func chunk(typ string, data []byte) []byte {
	return chunkWithLen(typ, data, uint32(len(data)))
}

// chunkWithLen builds a chunk whose declared length field is set explicitly
// (allowing malformed fixtures), with a CRC computed over type+data.
func chunkWithLen(typ string, data []byte, declaredLen uint32) []byte {
	var b bytes.Buffer
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], declaredLen)
	b.Write(l[:])
	b.WriteString(typ)
	b.Write(data)
	var c [4]byte
	binary.BigEndian.PutUint32(c[:], crc32.ChecksumIEEE(append([]byte(typ), data...)))
	b.Write(c[:])
	return b.Bytes()
}

// chunkBadCRC builds a structurally valid chunk whose stored CRC is wrong.
func chunkBadCRC(typ string, data []byte) []byte {
	var b bytes.Buffer
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], uint32(len(data)))
	b.Write(l[:])
	b.WriteString(typ)
	b.Write(data)
	good := crc32.ChecksumIEEE(append([]byte(typ), data...))
	var c [4]byte
	binary.BigEndian.PutUint32(c[:], good^0xFFFFFFFF)
	b.Write(c[:])
	return b.Bytes()
}

func ihdr() []byte { return chunk("IHDR", make([]byte, 13)) }
func iend() []byte { return chunk("IEND", nil) }

func concat(parts ...[]byte) []byte {
	var b bytes.Buffer
	for _, p := range parts {
		b.Write(p)
	}
	return b.Bytes()
}

// validPNG is the canonical well-formed file: signature, IHDR(13), IDAT(0),
// IEND(0).
func validPNG() []byte {
	return concat(pngSignature, ihdr(), chunk("IDAT", nil), iend())
}

// ---- harness --------------------------------------------------------------

func binPath() string {
	if b := os.Getenv("PNGDEC_BIN"); b != "" {
		return b
	}
	return "./pngdec"
}

type chunkJSON struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int    `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type outJSON struct {
	Valid          bool        `json:"valid"`
	Size           int         `json:"size"`
	SignatureValid bool        `json:"signature_valid"`
	Chunks         []chunkJSON `json:"chunks"`
	Errors         []string    `json:"errors"`
}

// runStdin runs the binary with "-" and feeds input on stdin.
func runStdin(t *testing.T, input []byte) (stdout, stderr string, code int) {
	t.Helper()
	return runArgs(t, input, "-")
}

func runArgs(t *testing.T, stdin []byte, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(binPath(), args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	code = 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatalf("failed to run %s: %v", binPath(), err)
		}
	}
	return out.String(), errb.String(), code
}

// parseOut decodes stdout and checks the compact-JSON-plus-newline framing.
func parseOut(t *testing.T, stdout string) outJSON {
	t.Helper()
	if !strings.HasSuffix(stdout, "\n") {
		t.Fatalf("stdout must end with a newline, got %q", stdout)
	}
	body := strings.TrimSuffix(stdout, "\n")
	// "Compact" means no insignificant whitespace between tokens (spaces
	// inside string values are fine). json.Compact strips insignificant
	// whitespace while leaving string contents intact, so an already-compact
	// document is unchanged.
	var compacted bytes.Buffer
	if err := json.Compact(&compacted, []byte(body)); err != nil {
		t.Fatalf("stdout is not valid JSON: %v (%q)", err, body)
	}
	if compacted.String() != body {
		t.Fatalf("stdout JSON is not compact; got %q, compact form %q", body, compacted.String())
	}
	var o outJSON
	if err := json.Unmarshal([]byte(body), &o); err != nil {
		t.Fatalf("stdout is not valid JSON: %v (%q)", err, body)
	}
	return o
}

func crcHex(typ string, data []byte) string {
	return fmt.Sprintf("%08x", crc32.ChecksumIEEE(append([]byte(typ), data...)))
}

// ---- tests ----------------------------------------------------------------

func TestValidMinimal(t *testing.T) {
	stdout, stderr, code := runStdin(t, validPNG())
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty for a well-formed file", stderr)
	}
	o := parseOut(t, stdout)
	if !o.Valid {
		t.Errorf("valid = false, want true")
	}
	if !o.SignatureValid {
		t.Errorf("signature_valid = false, want true")
	}
	if o.Size != len(validPNG()) {
		t.Errorf("size = %d, want %d", o.Size, len(validPNG()))
	}
	if len(o.Errors) != 0 {
		t.Errorf("errors = %v, want empty", o.Errors)
	}
	want := []chunkJSON{
		{Type: "IHDR", Offset: 8, Length: 13, CRC: crcHex("IHDR", make([]byte, 13)), CRCValid: true},
		{Type: "IDAT", Offset: 8 + 25, Length: 0, CRC: crcHex("IDAT", nil), CRCValid: true},
		{Type: "IEND", Offset: 8 + 25 + 12, Length: 0, CRC: crcHex("IEND", nil), CRCValid: true},
	}
	if len(o.Chunks) != len(want) {
		t.Fatalf("got %d chunks, want %d: %+v", len(o.Chunks), len(want), o.Chunks)
	}
	for i := range want {
		if o.Chunks[i] != want[i] {
			t.Errorf("chunk[%d] = %+v, want %+v", i, o.Chunks[i], want[i])
		}
	}
}

func TestExactJSONShapeAndKeyOrder(t *testing.T) {
	// A file with a single IHDR and nothing else is malformed (no IEND) but
	// lets us pin the exact serialized key order and compact framing.
	stdout, _, _ := runStdin(t, validPNG())
	body := strings.TrimSuffix(stdout, "\n")
	// Top-level key order.
	for _, want := range []string{
		`"valid":`, `"size":`, `"signature_valid":`, `"chunks":`, `"errors":`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("output missing %s: %q", want, body)
		}
	}
	idx := func(s string) int { return strings.Index(body, s) }
	if !(idx(`"valid":`) < idx(`"size":`) && idx(`"size":`) < idx(`"signature_valid":`) &&
		idx(`"signature_valid":`) < idx(`"chunks":`) && idx(`"chunks":`) < idx(`"errors":`)) {
		t.Errorf("top-level keys out of order: %q", body)
	}
	// Chunk object key order.
	for _, want := range []string{`"type":`, `"offset":`, `"length":`, `"crc":`, `"crc_valid":`} {
		if !strings.Contains(body, want) {
			t.Errorf("chunk missing key %s: %q", want, body)
		}
	}
	if !(idx(`"type":`) < idx(`"offset":`) && idx(`"offset":`) < idx(`"length":`) &&
		idx(`"length":`) < idx(`"crc":`) && idx(`"crc":`) < idx(`"crc_valid":`)) {
		t.Errorf("chunk keys out of order: %q", body)
	}
}

func TestEmptyArraysNotNull(t *testing.T) {
	// Bad signature -> empty chunks array must render as [] not null.
	stdout, _, _ := runArgs(t, []byte("not a png at all"), "-")
	body := strings.TrimSuffix(stdout, "\n")
	if !strings.Contains(body, `"chunks":[]`) {
		t.Errorf("want chunks:[] in %q", body)
	}
	// Valid file -> empty errors array must render as [].
	stdout, _, _ = runStdin(t, validPNG())
	body = strings.TrimSuffix(stdout, "\n")
	if !strings.Contains(body, `"errors":[]`) {
		t.Errorf("want errors:[] in %q", body)
	}
}

func TestZeroByteFile(t *testing.T) {
	stdout, stderr, code := runArgs(t, []byte{}, "-")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	o := parseOut(t, stdout)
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
	if len(o.Errors) == 0 || !strings.HasPrefix(o.Errors[0], "offset 0:") {
		t.Errorf("errors = %v, want first at offset 0", o.Errors)
	}
	if !strings.Contains(stderr, "0") {
		t.Errorf("stderr should name offset 0: %q", stderr)
	}
}

func TestBadSignature(t *testing.T) {
	// Otherwise-valid chunk stream, but the signature is corrupted.
	in := validPNG()
	corrupt := append([]byte(nil), in...)
	corrupt[3] ^= 0xFF
	stdout, stderr, code := runStdin(t, corrupt)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr=%q", code, stderr)
	}
	o := parseOut(t, stdout)
	if o.Valid || o.SignatureValid {
		t.Errorf("valid=%v signature_valid=%v, want both false", o.Valid, o.SignatureValid)
	}
	if len(o.Chunks) != 0 {
		t.Errorf("chunks = %v, want empty (failure at offset 0)", o.Chunks)
	}
	if len(o.Errors) == 0 || !strings.HasPrefix(o.Errors[0], "offset 0:") {
		t.Errorf("errors = %v, want first at offset 0", o.Errors)
	}
}

func TestEveryErrorHasOffsetPrefix(t *testing.T) {
	// A grab-bag of malformed inputs: every error string must begin "offset N: ".
	cases := [][]byte{
		{},
		[]byte("garbage"),
		concat(pngSignature, ihdr(), chunk("IDAT", nil)), // no IEND
		concat(pngSignature, iend()),                     // first not IHDR
	}
	for i, in := range cases {
		stdout, _, _ := runStdin(t, in)
		o := parseOut(t, stdout)
		if len(o.Errors) == 0 {
			t.Errorf("case %d: expected at least one error", i)
		}
		for _, e := range o.Errors {
			if !strings.HasPrefix(e, "offset ") || !strings.Contains(e, ": ") {
				t.Errorf("case %d: error %q lacks 'offset N: ' prefix", i, e)
			}
		}
	}
}

func TestTruncatedMissingCRC(t *testing.T) {
	// Valid file with the last 2 bytes (part of IEND's CRC) chopped off.
	full := validPNG()
	in := full[:len(full)-2]
	stdout, stderr, code := runStdin(t, in)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr=%q", code, stderr)
	}
	o := parseOut(t, stdout)
	if o.Valid {
		t.Errorf("valid = true, want false")
	}
	// IHDR and IDAT parsed before the failure; IEND did not.
	if len(o.Chunks) != 2 {
		t.Errorf("got %d chunks, want 2 (IHDR, IDAT): %+v", len(o.Chunks), o.Chunks)
	}
	if len(o.Chunks) >= 1 && o.Chunks[0].Type != "IHDR" {
		t.Errorf("chunk[0] = %q, want IHDR", o.Chunks[0].Type)
	}
}

func TestTruncatedMidLengthField(t *testing.T) {
	// Signature + IHDR + IDAT + only 2 bytes of a would-be next chunk's length.
	in := concat(pngSignature, ihdr(), chunk("IDAT", nil), []byte{0x00, 0x00})
	stdout, _, code := runStdin(t, in)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	o := parseOut(t, stdout)
	if o.Valid {
		t.Errorf("valid = true, want false")
	}
	if len(o.Chunks) != 2 {
		t.Errorf("got %d chunks, want 2 before truncation", len(o.Chunks))
	}
}

func TestAbsurdDeclaredLength(t *testing.T) {
	// IHDR, then a chunk declaring length 0xFFFFFFFF with no data present.
	bad := chunkWithLen("IDAT", nil, 0xFFFFFFFF)
	in := concat(pngSignature, ihdr(), bad)
	stdout, stderr, code := runStdin(t, in)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr=%q", code, stderr)
	}
	o := parseOut(t, stdout)
	if o.Valid {
		t.Errorf("valid = true, want false")
	}
	// Only IHDR parsed; the absurd chunk is not included.
	if len(o.Chunks) != 1 || o.Chunks[0].Type != "IHDR" {
		t.Errorf("chunks = %+v, want just IHDR", o.Chunks)
	}
	if len(o.Errors) == 0 {
		t.Fatalf("expected an error")
	}
	// Error offset is the start of the offending chunk.
	if !strings.HasPrefix(o.Errors[0], fmt.Sprintf("offset %d:", 8+len(ihdr()))) {
		t.Errorf("errors = %v, want first at offset %d", o.Errors, 8+len(ihdr()))
	}
}

func TestNonLetterType(t *testing.T) {
	// IHDR, then a chunk whose type contains a digit.
	bad := chunk("I2AT", nil) // '2' is not a letter
	in := concat(pngSignature, ihdr(), bad, iend())
	stdout, _, code := runStdin(t, in)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	o := parseOut(t, stdout)
	if o.Valid {
		t.Errorf("valid = true, want false")
	}
	// Parsing stops at the bad type; only IHDR precedes it.
	if len(o.Chunks) != 1 || o.Chunks[0].Type != "IHDR" {
		t.Errorf("chunks = %+v, want just IHDR", o.Chunks)
	}
}

func TestBadCRC(t *testing.T) {
	// IHDR has a wrong CRC; everything else is fine.
	badIHDR := chunkBadCRC("IHDR", make([]byte, 13))
	in := concat(pngSignature, badIHDR, chunk("IDAT", nil), iend())
	stdout, stderr, code := runStdin(t, in)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr=%q", code, stderr)
	}
	o := parseOut(t, stdout)
	if o.Valid {
		t.Errorf("valid = true, want false")
	}
	// A CRC mismatch is a validity error, not a parse failure: the chunk is
	// still present, with crc_valid=false, and parsing continues.
	if len(o.Chunks) != 3 {
		t.Fatalf("got %d chunks, want 3: %+v", len(o.Chunks), o.Chunks)
	}
	if o.Chunks[0].CRCValid {
		t.Errorf("IHDR crc_valid = true, want false")
	}
	if !o.Chunks[1].CRCValid || !o.Chunks[2].CRCValid {
		t.Errorf("later chunks should have valid CRCs")
	}
}

func TestFirstChunkNotIHDR(t *testing.T) {
	in := concat(pngSignature, chunk("IDAT", nil), iend())
	stdout, _, code := runStdin(t, in)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	o := parseOut(t, stdout)
	if o.Valid {
		t.Errorf("valid = true, want false")
	}
	if len(o.Errors) == 0 || !strings.HasPrefix(o.Errors[0], "offset 8:") {
		t.Errorf("errors = %v, want first at offset 8", o.Errors)
	}
}

func TestIHDRWrongLength(t *testing.T) {
	// IHDR present but declared length 12 (data is 12 bytes, so it parses).
	in := concat(pngSignature, chunk("IHDR", make([]byte, 12)), chunk("IDAT", nil), iend())
	stdout, _, code := runStdin(t, in)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	o := parseOut(t, stdout)
	if o.Valid {
		t.Errorf("valid = true, want false")
	}
	if len(o.Chunks) == 0 || o.Chunks[0].Length != 12 {
		t.Errorf("chunk[0] length = %v, want 12 reported", o.Chunks)
	}
}

func TestMissingIEND(t *testing.T) {
	in := concat(pngSignature, ihdr(), chunk("IDAT", nil))
	stdout, _, code := runStdin(t, in)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	o := parseOut(t, stdout)
	if o.Valid {
		t.Errorf("valid = true, want false")
	}
	if len(o.Chunks) != 2 {
		t.Errorf("got %d chunks, want 2", len(o.Chunks))
	}
}

func TestIENDNonZeroLength(t *testing.T) {
	in := concat(pngSignature, ihdr(), chunk("IEND", []byte{0x00}))
	stdout, _, code := runStdin(t, in)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	o := parseOut(t, stdout)
	if o.Valid {
		t.Errorf("valid = true, want false")
	}
}

func TestBytesAfterIEND(t *testing.T) {
	in := concat(pngSignature, ihdr(), iend(), []byte{0xDE, 0xAD, 0xBE, 0xEF})
	stdout, _, code := runStdin(t, in)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	o := parseOut(t, stdout)
	if o.Valid {
		t.Errorf("valid = true, want false")
	}
	// IHDR and IEND both parsed.
	if len(o.Chunks) != 2 {
		t.Errorf("got %d chunks, want 2 (IHDR, IEND)", len(o.Chunks))
	}
}

func TestZeroLengthIDATIsValid(t *testing.T) {
	in := concat(pngSignature, ihdr(), chunk("IDAT", nil), iend())
	_, _, code := runStdin(t, in)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (zero-length IDAT is legal)", code)
	}
}

func TestMultipleIDATIsValid(t *testing.T) {
	in := concat(pngSignature, ihdr(),
		chunk("IDAT", []byte{1, 2, 3}), chunk("IDAT", []byte{4, 5}), chunk("IDAT", nil),
		iend())
	stdout, _, code := runStdin(t, in)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 for multiple IDAT", code)
	}
	o := parseOut(t, stdout)
	if !o.Valid || len(o.Chunks) != 5 {
		t.Errorf("valid=%v chunks=%d, want valid with 5 chunks", o.Valid, len(o.Chunks))
	}
}

func TestDataWithNULBytesIsValid(t *testing.T) {
	// A tEXt-like chunk containing NUL bytes; length reports the full declared
	// length, data is not NUL-terminated-string.
	payload := []byte("key\x00value\x00more")
	in := concat(pngSignature, ihdr(), chunk("tEXt", payload), iend())
	stdout, _, code := runStdin(t, in)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 for NUL-containing data", code)
	}
	o := parseOut(t, stdout)
	if !o.Valid {
		t.Fatalf("valid = false, want true")
	}
	var text *chunkJSON
	for i := range o.Chunks {
		if o.Chunks[i].Type == "tEXt" {
			text = &o.Chunks[i]
		}
	}
	if text == nil {
		t.Fatalf("tEXt chunk missing")
	}
	if text.Length != len(payload) {
		t.Errorf("tEXt length = %d, want %d", text.Length, len(payload))
	}
}

func TestUnknownTypeIsValid(t *testing.T) {
	in := concat(pngSignature, ihdr(), chunk("abCd", []byte{9, 9}), iend())
	_, _, code := runStdin(t, in)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 for unknown 4-letter type", code)
	}
}

func TestCRCFormatting(t *testing.T) {
	// crc must be exactly 8 lowercase hex digits, zero-padded, no 0x.
	in := validPNG()
	stdout, _, _ := runStdin(t, in)
	o := parseOut(t, stdout)
	for _, c := range o.Chunks {
		if len(c.CRC) != 8 {
			t.Errorf("crc %q is not 8 chars", c.CRC)
		}
		if c.CRC != strings.ToLower(c.CRC) {
			t.Errorf("crc %q is not lowercase", c.CRC)
		}
		for _, r := range c.CRC {
			if !strings.ContainsRune("0123456789abcdef", r) {
				t.Errorf("crc %q has non-hex char %q", c.CRC, r)
			}
		}
	}
}

// ---- argument / IO handling ----------------------------------------------

func TestNoArguments(t *testing.T) {
	_, stderr, code := runArgs(t, nil)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1 for no arguments", code)
	}
	if stderr == "" {
		t.Errorf("want a usage diagnostic on stderr")
	}
}

func TestTooManyArguments(t *testing.T) {
	_, stderr, code := runArgs(t, nil, "a", "b")
	if code != 1 {
		t.Fatalf("exit code = %d, want 1 for two arguments", code)
	}
	if stderr == "" {
		t.Errorf("want a usage diagnostic on stderr")
	}
}

func TestMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "does-not-exist.png")
	stdout, stderr, code := runArgs(t, nil, path)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1 for missing file", code)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty on I/O error", stdout)
	}
	if stderr == "" {
		t.Errorf("want a diagnostic on stderr")
	}
}

func TestDirectoryArgument(t *testing.T) {
	stdout, _, code := runArgs(t, nil, t.TempDir())
	if code != 1 {
		t.Fatalf("exit code = %d, want 1 for a directory", code)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty on I/O error", stdout)
	}
}

func TestReadsNamedFile(t *testing.T) {
	// Construct a fixture in code, write it to a temp file, and read it by name.
	path := filepath.Join(t.TempDir(), "valid.png")
	if err := os.WriteFile(path, validPNG(), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	stdout, stderr, code := runArgs(t, nil, path)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, stderr)
	}
	o := parseOut(t, stdout)
	if !o.Valid || len(o.Chunks) != 3 {
		t.Errorf("valid=%v chunks=%d, want valid with 3 chunks", o.Valid, len(o.Chunks))
	}
}
