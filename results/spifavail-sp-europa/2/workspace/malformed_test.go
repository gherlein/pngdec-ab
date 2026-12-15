package main_test

import (
	"encoding/binary"
	"fmt"
	"strings"
	"testing"
	"time"
)

// expectMalformed asserts exit 2, stdout JSON with valid=false, and that the
// first error and stderr both name firstOffset.
func expectMalformed(t *testing.T, in []byte, firstOffset int) out {
	t.Helper()
	so, se, code := runBin(t, in)
	if code != 2 {
		t.Fatalf("exit %d, want 2; stdout %q stderr %q", code, so, se)
	}
	o := decode(t, so)
	if o.Valid {
		t.Fatalf("valid=true for malformed input: %s", so)
	}
	if o.Size != len(in) {
		t.Fatalf("size %d, want %d", o.Size, len(in))
	}
	if len(o.Errors) == 0 {
		t.Fatalf("no errors: %s", so)
	}
	for _, e := range o.Errors {
		var n int
		if _, err := fmt.Sscanf(e, "offset %d: ", &n); err != nil || !strings.HasPrefix(e, fmt.Sprintf("offset %d: ", n)) {
			t.Fatalf("error %q lacks 'offset N: ' prefix", e)
		}
	}
	prefix := fmt.Sprintf("offset %d: ", firstOffset)
	if !strings.HasPrefix(o.Errors[0], prefix) {
		t.Fatalf("first error %q, want prefix %q", o.Errors[0], prefix)
	}
	if !strings.Contains(se, fmt.Sprintf("offset %d", firstOffset)) {
		t.Fatalf("stderr %q does not name offset %d", se, firstOffset)
	}
	return o
}

func types(o out) string {
	var s []string
	for _, c := range o.Chunks {
		s = append(s, c.Type)
	}
	return strings.Join(s, ",")
}

func TestEmptyFile(t *testing.T) {
	so, _, _ := runBin(t, nil)
	o := expectMalformed(t, nil, 0)
	if o.SignatureValid || len(o.Chunks) != 0 || o.Size != 0 {
		t.Fatalf("got %s", so)
	}
	if !strings.Contains(so, `"chunks":[]`) {
		t.Fatalf("chunks must be []: %s", so)
	}
}

func TestShortSignature(t *testing.T) {
	o := expectMalformed(t, pngSig[:5], 0)
	if o.SignatureValid || len(o.Chunks) != 0 {
		t.Fatalf("%+v", o)
	}
}

func TestBadSignatureKeepsChunks(t *testing.T) {
	in := png(ihdr(), iend())
	in[1] = 'X'
	o := expectMalformed(t, in, 0)
	if o.SignatureValid {
		t.Fatal("signature_valid should be false")
	}
	if types(o) != "IHDR,IEND" || o.Chunks[0].Offset != 8 {
		t.Fatalf("chunks %+v", o.Chunks)
	}
}

func TestSignatureOnly(t *testing.T) {
	o := expectMalformed(t, png(), 8)
	if !o.SignatureValid || len(o.Chunks) != 0 {
		t.Fatalf("%+v", o)
	}
}

func TestBadCRC(t *testing.T) {
	in := png(ihdr(), mkChunk("IDAT", []byte{1, 2, 3}), iend())
	in[33+8+3] ^= 0xFF // flip a byte of IDAT's CRC
	o := expectMalformed(t, in, 33)
	if types(o) != "IHDR,IDAT,IEND" {
		t.Fatalf("chunks %s", types(o))
	}
	if o.Chunks[1].CRCValid || !o.Chunks[0].CRCValid || !o.Chunks[2].CRCValid {
		t.Fatalf("crc_valid flags %+v", o.Chunks)
	}
	want := fmt.Sprintf("%08x", binary.BigEndian.Uint32(in[33+8+3:]))
	if o.Chunks[1].CRC != want {
		t.Fatalf("crc %q, want stored %q", o.Chunks[1].CRC, want)
	}
}

func TestCorruptDataFailsCRC(t *testing.T) {
	in := png(ihdr(), mkChunk("IDAT", []byte{1, 2, 3}), iend())
	in[33+8] ^= 0xFF // flip data byte, CRC now wrong
	o := expectMalformed(t, in, 33)
	if o.Chunks[1].CRCValid {
		t.Fatal("crc_valid should be false")
	}
}

func TestBadType(t *testing.T) {
	in := png(ihdr(), mkChunk("ID4T", []byte{1}), iend())
	o := expectMalformed(t, in, 33)
	if types(o) != "IHDR,ID4T,IEND" {
		t.Fatalf("chunks %s", types(o))
	}
}

func TestNonASCIITypeStillValidJSON(t *testing.T) {
	in := png(ihdr(), mkChunk("\xff\x00<\"", []byte{1}), iend())
	o := expectMalformed(t, in, 33)
	if len(o.Chunks) != 3 {
		t.Fatalf("chunks %+v", o.Chunks)
	}
}

func TestHugeLength(t *testing.T) {
	bad := []byte{0xFF, 0xFF, 0xFF, 0xFF, 'I', 'D', 'A', 'T', 1, 2, 3}
	in := png(ihdr(), bad)
	start := time.Now()
	o := expectMalformed(t, in, 33)
	if time.Since(start) > 5*time.Second {
		t.Fatal("too slow")
	}
	if types(o) != "IHDR" {
		t.Fatalf("want only IHDR, got %s", types(o))
	}
}

func TestLengthOneTooLong(t *testing.T) {
	c := mkChunk("IDAT", []byte{1, 2, 3})
	binary.BigEndian.PutUint32(c, 8) // data(3)+crc(4)=7 bytes remain after type
	o := expectMalformed(t, png(ihdr(), c), 33)
	if types(o) != "IHDR" {
		t.Fatalf("got %s", types(o))
	}
}

func TestTruncatedCRC(t *testing.T) {
	for cut := 1; cut <= 4; cut++ {
		t.Run(fmt.Sprint(cut), func(t *testing.T) {
			c := mkChunk("IDAT", []byte{1, 2, 3})
			o := expectMalformed(t, png(ihdr(), c[:len(c)-cut]), 33)
			if types(o) != "IHDR" {
				t.Fatalf("got %s", types(o))
			}
		})
	}
}

func TestTruncatedHeader(t *testing.T) {
	for n := 1; n < 8; n++ {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			o := expectMalformed(t, png(ihdr(), iend()[:n]), 33)
			if types(o) != "IHDR" {
				t.Fatalf("got %s", types(o))
			}
		})
	}
}

func TestFirstNotIHDR(t *testing.T) {
	o := expectMalformed(t, png(mkChunk("tEXt", []byte("a")), ihdr(), iend()), 8)
	if len(o.Chunks) != 3 {
		t.Fatalf("got %s", types(o))
	}
}

func TestIHDRWrongLength(t *testing.T) {
	for _, n := range []int{0, 12, 14} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			expectMalformed(t, png(mkChunk("IHDR", make([]byte, n)), iend()), 8)
		})
	}
}

func TestMissingIEND(t *testing.T) {
	in := png(ihdr(), mkChunk("IDAT", nil))
	o := expectMalformed(t, in, len(in))
	if types(o) != "IHDR,IDAT" {
		t.Fatalf("got %s", types(o))
	}
}

func TestIHDROnlyMissingIEND(t *testing.T) {
	in := png(ihdr())
	expectMalformed(t, in, len(in))
}

func TestIENDNonZeroLength(t *testing.T) {
	o := expectMalformed(t, png(ihdr(), mkChunk("IEND", []byte{0})), 33)
	if types(o) != "IHDR,IEND" || o.Chunks[1].Length != 1 {
		t.Fatalf("%+v", o.Chunks)
	}
}

func TestTrailingBytes(t *testing.T) {
	in := append(png(ihdr(), iend()), 0)
	o := expectMalformed(t, in, 45)
	if types(o) != "IHDR,IEND" {
		t.Fatalf("got %s", types(o))
	}
}

func TestChunkAfterIEND(t *testing.T) {
	in := png(ihdr(), iend(), mkChunk("IDAT", nil))
	expectMalformed(t, in, 45)
}

func TestMalformedPartialChunksIncluded(t *testing.T) {
	// three good chunks then a truncated one: all three must be reported.
	in := png(ihdr(), mkChunk("IDAT", []byte{9}), mkChunk("IDAT", nil), []byte{0, 0})
	o := expectMalformed(t, in, 8+25+13+12)
	if types(o) != "IHDR,IDAT,IDAT" {
		t.Fatalf("got %s", types(o))
	}
}
