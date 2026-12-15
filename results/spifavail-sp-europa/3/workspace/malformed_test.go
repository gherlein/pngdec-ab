package main_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func ihdrChunk() []byte { return mkChunk("IHDR", ihdrData()) } // 25 bytes, at offset 8
func iendChunk() []byte { return mkChunk("IEND", nil) }        // 12 bytes

func types(out output) []string {
	ts := []string{}
	for _, c := range out.Chunks {
		ts = append(ts, c.Type)
	}
	return ts
}

// expectMalformed checks exit 2, valid=false, the first error offset, the
// stderr diagnostic, and the list of chunk types reported.
func expectMalformed(t *testing.T, b []byte, wantOffset int, wantTypes []string) output {
	t.Helper()
	out, raw, stderr, code := runBytes(t, b)
	if code != 2 {
		t.Fatalf("exit %d, want 2; stdout %q", code, raw)
	}
	if out.Valid {
		t.Fatalf("valid=true for malformed input: %q", raw)
	}
	if out.Size != len(b) {
		t.Fatalf("size %d, want %d", out.Size, len(b))
	}
	if len(out.Errors) == 0 {
		t.Fatalf("no errors: %q", raw)
	}
	for _, e := range out.Errors {
		if !strings.HasPrefix(e, "offset ") {
			t.Fatalf("error %q lacks offset prefix", e)
		}
	}
	prefix := fmt.Sprintf("offset %d: ", wantOffset)
	if !strings.HasPrefix(out.Errors[0], prefix) {
		t.Fatalf("first error %q, want prefix %q (all: %q)", out.Errors[0], prefix, out.Errors)
	}
	if !strings.Contains(stderr, fmt.Sprintf("offset %d", wantOffset)) {
		t.Fatalf("stderr %q does not name offset %d", stderr, wantOffset)
	}
	if got := types(out); !reflect.DeepEqual(got, wantTypes) {
		t.Fatalf("chunks %v, want %v", got, wantTypes)
	}
	if !strings.Contains(raw, `"chunks":[`) || strings.Contains(raw, "null") {
		t.Fatalf("chunks/errors must be arrays, never null: %q", raw)
	}
	return out
}

func expectValid(t *testing.T, b []byte) output {
	t.Helper()
	out, raw, stderr, code := runBytes(t, b)
	if code != 0 || !out.Valid || len(out.Errors) != 0 || stderr != "" {
		t.Fatalf("exit %d stderr %q stdout %q", code, stderr, raw)
	}
	return out
}

func TestEmptyFile(t *testing.T) {
	out := expectMalformed(t, []byte{}, 0, []string{})
	if out.SignatureValid || out.Size != 0 {
		t.Fatalf("got %+v", out)
	}
}

func TestEmptyStdin(t *testing.T) {
	stdout, stderr, code := run(t, []byte{}, "-")
	want := `{"valid":false,"size":0,"signature_valid":false,"chunks":[],"errors":["offset 0: `
	if code != 2 || !strings.HasPrefix(stdout, want) || !strings.Contains(stderr, "offset 0") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestShortFile(t *testing.T) {
	out := expectMalformed(t, pngSig[:5], 0, []string{})
	if out.SignatureValid {
		t.Fatal("signature_valid should be false")
	}
}

func TestBadSignatureStillReportsChunks(t *testing.T) {
	sig := append([]byte{}, pngSig...)
	sig[1] = 'X'
	out := expectMalformed(t, cat(sig, ihdrChunk(), iendChunk()), 0, []string{"IHDR", "IEND"})
	if out.SignatureValid || len(out.Errors) != 1 {
		t.Fatalf("got %+v", out)
	}
	if out.Chunks[0].Offset != 8 {
		t.Fatalf("first chunk offset %d", out.Chunks[0].Offset)
	}
}

func TestOnlySignature(t *testing.T) {
	out := expectMalformed(t, pngSig, 8, []string{})
	if !out.SignatureValid {
		t.Fatal("signature should be valid")
	}
}

func TestHugeLength(t *testing.T) {
	b := cat(pngSig, ihdrChunk(), []byte{0xFF, 0xFF, 0xFF, 0xFF}, []byte("IDAT"), []byte{1, 2, 3, 4, 5, 6, 7, 8})
	expectMalformed(t, b, 33, []string{"IHDR"})
}

func TestLengthExceedsRemaining(t *testing.T) {
	data := make([]byte, 10)
	b := cat(pngSig, ihdrChunk(), rawChunk(100, "IDAT", data, crcOf("IDAT", data)))
	expectMalformed(t, b, 33, []string{"IHDR"})
}

func TestTruncatedHeader(t *testing.T) {
	expectMalformed(t, cat(pngSig, ihdrChunk(), []byte{0, 0}), 33, []string{"IHDR"})
}

func TestTruncatedHeaderNoType(t *testing.T) {
	expectMalformed(t, cat(pngSig, ihdrChunk(), []byte{0, 0, 0, 0, 'I', 'E'}), 33, []string{"IHDR"})
}

func TestTruncatedCRC(t *testing.T) {
	idat := mkChunk("IDAT", []byte{1, 2, 3, 4})
	// length(4)+type(4)+data(4)+2 of the 4 CRC bytes; CRC field starts at 33+12.
	expectMalformed(t, cat(pngSig, ihdrChunk(), idat[:14]), 45, []string{"IHDR"})
}

func TestMissingCRCEntirely(t *testing.T) {
	idat := mkChunk("IDAT", []byte{1, 2, 3, 4})
	expectMalformed(t, cat(pngSig, ihdrChunk(), idat[:12]), 45, []string{"IHDR"})
}

func TestBadTypeDigit(t *testing.T) {
	b := cat(pngSig, ihdrChunk(), mkChunk("ID4T", []byte{1}), iendChunk())
	expectMalformed(t, b, 37, []string{"IHDR"})
}

func TestBadTypeNonASCII(t *testing.T) {
	b := cat(pngSig, ihdrChunk(), mkChunk("ID\xffT", []byte{1}), iendChunk())
	expectMalformed(t, b, 37, []string{"IHDR"})
}

func TestBadTypeSpace(t *testing.T) {
	b := cat(pngSig, ihdrChunk(), mkChunk("ID T", nil), iendChunk())
	expectMalformed(t, b, 37, []string{"IHDR"})
}

func TestBadCRC(t *testing.T) {
	data := []byte{1, 2, 3, 4}
	b := cat(pngSig, ihdrChunk(), rawChunk(4, "IDAT", data, 0xDEADBEEF), iendChunk())
	out := expectMalformed(t, b, 45, []string{"IHDR", "IDAT", "IEND"})
	c := out.Chunks[1]
	if c.CRC != "deadbeef" || c.CRCValid || c.Offset != 33 || c.Length != 4 {
		t.Fatalf("got %+v", c)
	}
	if !out.Chunks[0].CRCValid || !out.Chunks[2].CRCValid || len(out.Errors) != 1 {
		t.Fatalf("got %+v", out)
	}
}

func TestBadCRCOverLengthNotCounted(t *testing.T) {
	// A CRC computed over length+type+data (wrong) must be flagged.
	data := []byte{9}
	wrong := crcOf("\x00\x00\x00\x01IDAT", data)
	b := cat(pngSig, ihdrChunk(), rawChunk(1, "IDAT", data, wrong), iendChunk())
	expectMalformed(t, b, 42, []string{"IHDR", "IDAT", "IEND"})
}

func TestFirstNotIHDR(t *testing.T) {
	b := cat(pngSig, mkChunk("IDAT", []byte{1}), ihdrChunk(), iendChunk())
	expectMalformed(t, b, 8, []string{"IDAT", "IHDR", "IEND"})
}

func TestIHDRWrongLength(t *testing.T) {
	b := cat(pngSig, mkChunk("IHDR", make([]byte, 12)), iendChunk())
	expectMalformed(t, b, 8, []string{"IHDR", "IEND"})
}

func TestMissingIEND(t *testing.T) {
	b := cat(pngSig, ihdrChunk(), mkChunk("IDAT", []byte{1, 2, 3, 4}))
	expectMalformed(t, b, 49, []string{"IHDR", "IDAT"})
}

func TestIENDNonzeroLength(t *testing.T) {
	b := cat(pngSig, ihdrChunk(), mkChunk("IEND", []byte{1}))
	expectMalformed(t, b, 33, []string{"IHDR", "IEND"})
}

func TestTrailingByte(t *testing.T) {
	expectMalformed(t, cat(minimalPNG(), []byte{0}), 61, []string{"IHDR", "IDAT", "IEND"})
}

func TestTrailingChunkAfterIEND(t *testing.T) {
	b := cat(minimalPNG(), mkChunk("tEXt", []byte("hi")))
	expectMalformed(t, b, 61, []string{"IHDR", "IDAT", "IEND"})
}

func TestMalformedViaStdin(t *testing.T) {
	stdout, stderr, code := run(t, cat(minimalPNG(), []byte{0}), "-")
	if code != 2 || !strings.Contains(stdout, `"size":62`) || !strings.Contains(stderr, "offset 61") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestErrorsInOffsetOrder(t *testing.T) {
	sig := append([]byte{}, pngSig...)
	sig[0] = 0
	b := cat(sig, rawChunk(1, "IDAT", []byte{1}, 0), []byte{7})
	out := expectMalformed(t, b, 0, []string{"IDAT"})
	last := -1
	for _, e := range out.Errors {
		var n int
		fmt.Sscanf(e, "offset %d:", &n)
		if n < last {
			t.Fatalf("errors out of order: %q", out.Errors)
		}
		last = n
	}
	if len(out.Errors) < 3 {
		t.Fatalf("want signature, IHDR, CRC errors at least: %q", out.Errors)
	}
}

// --- well-formed edge cases ---

func TestZeroLengthIDAT(t *testing.T) {
	out := expectValid(t, cat(pngSig, ihdrChunk(), mkChunk("IDAT", nil), iendChunk()))
	if out.Chunks[1].Length != 0 || out.Chunks[1].Type != "IDAT" {
		t.Fatalf("got %+v", out.Chunks[1])
	}
}

func TestNULBytesInData(t *testing.T) {
	data := []byte("Comment\x00hello\x00\x00world")
	out := expectValid(t, cat(pngSig, ihdrChunk(), mkChunk("tEXt", data), iendChunk()))
	if out.Chunks[1].Length != len(data) {
		t.Fatalf("length %d, want %d", out.Chunks[1].Length, len(data))
	}
}

func TestMultipleIDAT(t *testing.T) {
	b := cat(pngSig, ihdrChunk(), mkChunk("IDAT", []byte{1}), mkChunk("IDAT", []byte{2, 3}), mkChunk("IDAT", nil), iendChunk())
	out := expectValid(t, b)
	if !reflect.DeepEqual(types(out), []string{"IHDR", "IDAT", "IDAT", "IDAT", "IEND"}) {
		t.Fatalf("got %v", types(out))
	}
}

func TestUnknownType(t *testing.T) {
	out := expectValid(t, cat(pngSig, ihdrChunk(), mkChunk("zzYq", []byte("x")), iendChunk()))
	if out.Chunks[1].Type != "zzYq" {
		t.Fatalf("got %+v", out.Chunks[1])
	}
}

func TestLargeChunk(t *testing.T) {
	data := make([]byte, 200000)
	out := expectValid(t, cat(pngSig, ihdrChunk(), mkChunk("IDAT", data), iendChunk()))
	if out.Chunks[1].Length != 200000 || out.Chunks[2].Offset != 33+12+200000 {
		t.Fatalf("got %+v", out.Chunks)
	}
}
