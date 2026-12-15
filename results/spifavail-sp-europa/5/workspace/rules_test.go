package main_test

import (
	"bytes"
	"reflect"
	"testing"
)

// Layout of png(ihdr(), X, ...): IHDR at 8 (25 bytes), next chunk at 33.

func TestEmptyFile(t *testing.T) {
	o := expectMalformed(t, []byte{}, 0)
	if o.Size != 0 || o.SignatureValid || len(o.Chunks) != 0 {
		t.Fatalf("got %+v", o)
	}
}

func TestShortSignature(t *testing.T) {
	o := expectMalformed(t, sig[:5], 0)
	if o.SignatureValid || len(o.Chunks) != 0 {
		t.Fatalf("got %+v", o)
	}
}

func TestBadSignatureStillParsesChunks(t *testing.T) {
	b := png(ihdr(), iend())
	b[1] = 'Q'
	o := expectMalformed(t, b, 0)
	if o.SignatureValid {
		t.Fatal("signature_valid should be false")
	}
	if !reflect.DeepEqual(types(o), []string{"IHDR", "IEND"}) {
		t.Fatalf("chunks %v", types(o))
	}
}

func TestHugeLength(t *testing.T) {
	b := png(ihdr(), rawChunk(0xFFFFFFFF, "IDAT", []byte{1, 2, 3}, 0))
	o := expectMalformed(t, b, 33)
	if !reflect.DeepEqual(types(o), []string{"IHDR"}) {
		t.Fatalf("chunks %v", types(o))
	}
}

func TestLengthLeavesNoRoomForCRC(t *testing.T) {
	c := chunk("IDAT", []byte{1, 2, 3})
	c[3] = 4 // declare 4 data bytes; 7 remain, so data fits but CRC (at 45) is cut short
	b := png(ihdr(), c)
	o := expectMalformed(t, b, 45)
	if !reflect.DeepEqual(types(o), []string{"IHDR"}) {
		t.Fatalf("chunks %v", types(o))
	}
}

func TestLengthExceedsRemainingByOne(t *testing.T) {
	c := chunk("IDAT", []byte{1, 2, 3})
	c[3] = 8 // declare 8 data bytes; only 7 remain after the type field
	b := png(ihdr(), c)
	o := expectMalformed(t, b, 33)
	if !reflect.DeepEqual(types(o), []string{"IHDR"}) {
		t.Fatalf("chunks %v", types(o))
	}
}

func TestTruncatedCRC(t *testing.T) {
	b := png(ihdr(), chunk("IDAT", []byte{1, 2, 3}))
	b = b[:len(b)-2]
	// IDAT at 33: data at 41..44, crc at 44
	o := expectMalformed(t, b, 44)
	if !reflect.DeepEqual(types(o), []string{"IHDR"}) {
		t.Fatalf("chunks %v", types(o))
	}
}

func TestTruncatedHeader(t *testing.T) {
	b := png(ihdr(), []byte{0, 0, 0})
	o := expectMalformed(t, b, 33)
	if !reflect.DeepEqual(types(o), []string{"IHDR"}) {
		t.Fatalf("chunks %v", types(o))
	}
}

func TestTruncatedTypeField(t *testing.T) {
	b := png(ihdr(), []byte{0, 0, 0, 0, 'I', 'D'})
	expectMalformed(t, b, 33)
}

func TestBadCRC(t *testing.T) {
	b := png(ihdr(), rawChunk(3, "IDAT", []byte{1, 2, 3}, 0xDEADBEEF), iend())
	o := expectMalformed(t, b, 44)
	if !reflect.DeepEqual(types(o), []string{"IHDR", "IDAT", "IEND"}) {
		t.Fatalf("chunks %v", types(o))
	}
	c := o.Chunks[1]
	if c.CRCValid || c.CRC != "deadbeef" || c.Offset != 33 || c.Length != 3 {
		t.Fatalf("chunk %+v", c)
	}
	if len(o.Errors) != 1 {
		t.Fatalf("errors %q", o.Errors)
	}
}

func TestCRCLeadingZerosPadded(t *testing.T) {
	b := png(ihdr(), rawChunk(0, "abCD", nil, 0x0000001f), iend())
	o := expectMalformed(t, b, 41)
	if o.Chunks[1].CRC != "0000001f" {
		t.Fatalf("crc %q", o.Chunks[1].CRC)
	}
}

func TestBadType(t *testing.T) {
	b := png(ihdr(), chunk("ID1T", []byte{9}), iend())
	o := expectMalformed(t, b, 37)
	if !reflect.DeepEqual(types(o), []string{"IHDR", "ID1T", "IEND"}) {
		t.Fatalf("chunks %v", types(o))
	}
}

func TestFirstNotIHDR(t *testing.T) {
	b := png(chunk("IDAT", nil), ihdr(), iend())
	expectMalformed(t, b, 8)
}

func TestIHDRWrongLength(t *testing.T) {
	b := png(chunk("IHDR", make([]byte, 12)), iend())
	expectMalformed(t, b, 8)
}

func TestSignatureOnly(t *testing.T) {
	o := expectMalformed(t, png(), 8)
	if len(o.Chunks) != 0 || !o.SignatureValid {
		t.Fatalf("got %+v", o)
	}
}

func TestMissingIEND(t *testing.T) {
	b := png(ihdr(), chunk("IDAT", []byte{1}))
	o := expectMalformed(t, b, len(b))
	if !reflect.DeepEqual(types(o), []string{"IHDR", "IDAT"}) {
		t.Fatalf("chunks %v", types(o))
	}
}

func TestIENDNonZeroLength(t *testing.T) {
	b := png(ihdr(), chunk("IEND", []byte{0}))
	o := expectMalformed(t, b, 33)
	if !reflect.DeepEqual(types(o), []string{"IHDR", "IEND"}) {
		t.Fatalf("chunks %v", types(o))
	}
}

func TestTrailingBytes(t *testing.T) {
	b := append(png(ihdr(), iend()), 0)
	o := expectMalformed(t, b, 45)
	if !reflect.DeepEqual(types(o), []string{"IHDR", "IEND"}) {
		t.Fatalf("chunks %v", types(o))
	}
}

func TestChunkAfterIEND(t *testing.T) {
	b := png(ihdr(), iend(), iend())
	o := expectMalformed(t, b, 45)
	if !reflect.DeepEqual(types(o), []string{"IHDR", "IEND"}) {
		t.Fatalf("chunks %v", types(o))
	}
}

func TestZeroLengthIDATValid(t *testing.T) {
	o := expectValid(t, png(ihdr(), chunk("IDAT", nil), iend()))
	if o.Chunks[1].Length != 0 || o.Chunks[1].Type != "IDAT" {
		t.Fatalf("chunk %+v", o.Chunks[1])
	}
}

func TestNulDataValid(t *testing.T) {
	data := []byte("key\x00val<&>\x00\x00ue")
	r, o := runFile(t, png(ihdr(), chunk("tEXt", data), iend()))
	if r.code != 0 || !o.Valid || o.Chunks[1].Length != int64(len(data)) {
		t.Fatalf("code %d out %q", r.code, r.stdout)
	}
}

func TestMultipleIDATValid(t *testing.T) {
	o := expectValid(t, png(ihdr(), chunk("IDAT", []byte{1}), chunk("IDAT", []byte{2}), chunk("IDAT", nil), iend()))
	if len(o.Chunks) != 5 {
		t.Fatalf("chunks %v", types(o))
	}
}

func TestUnknownTypeValid(t *testing.T) {
	o := expectValid(t, png(ihdr(), chunk("zzZZ", []byte{1, 2}), iend()))
	if o.Chunks[1].Type != "zzZZ" || o.Chunks[1].Offset != 33 || o.Chunks[1].Length != 2 {
		t.Fatalf("chunk %+v", o.Chunks[1])
	}
}

func TestLargeChunkLengthReported(t *testing.T) {
	data := bytes.Repeat([]byte{0xAB}, 70000)
	o := expectValid(t, png(ihdr(), chunk("IDAT", data), iend()))
	if o.Chunks[1].Length != 70000 || o.Chunks[2].Offset != 33+12+70000 {
		t.Fatalf("chunks %+v", o.Chunks)
	}
}

func TestFirstNotIHDRWithBadCRCReportsChunkOffsetFirst(t *testing.T) {
	b := png(rawChunk(1, "ABCD", []byte("x"), 0), iend())
	expectMalformed(t, b, 8)
}

func TestIHDRBadTypeOrderingAscending(t *testing.T) {
	// bad type and bad CRC on a non-IHDR first chunk: errors must be in ascending offset order
	b := png(rawChunk(1, "A1CD", []byte("x"), 0), iend())
	o := expectMalformed(t, b, 8)
	if len(o.Errors) < 3 || o.Errors[1][:9] != "offset 12" || o.Errors[2][:9] != "offset 17" {
		t.Fatalf("errors %q", o.Errors)
	}
}

func TestIENDNonZeroWithBadCRCReportsChunkOffsetFirst(t *testing.T) {
	b := png(ihdr(), rawChunk(1, "IEND", []byte{0}, 0))
	expectMalformed(t, b, 33)
}
