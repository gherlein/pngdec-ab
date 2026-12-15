package main

import (
	"encoding/binary"
	"hash/crc32"
	"strings"
	"testing"
)

var sig = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

// mkChunk builds a well-formed chunk: 4-byte BE length, type, data, 4-byte BE CRC.
func mkChunk(typ string, data []byte) []byte {
	b := make([]byte, 0, 8+len(data)+4)
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], uint32(len(data)))
	b = append(b, l[:]...)
	b = append(b, []byte(typ)...)
	b = append(b, data...)
	crc := crc32.ChecksumIEEE(append([]byte(typ), data...))
	var c [4]byte
	binary.BigEndian.PutUint32(c[:], crc)
	b = append(b, c[:]...)
	return b
}

// mkChunkBadCRC builds a chunk whose stored CRC is deliberately wrong.
func mkChunkBadCRC(typ string, data []byte) []byte {
	b := mkChunk(typ, data)
	b[len(b)-1] ^= 0xFF // corrupt last CRC byte
	return b
}

// mkChunkLen builds a chunk with an explicit declared length (may mismatch data/crc).
func mkChunkRawLen(declared uint32, typ string, data []byte) []byte {
	b := make([]byte, 0, 8+len(data)+4)
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], declared)
	b = append(b, l[:]...)
	b = append(b, []byte(typ)...)
	b = append(b, data...)
	crc := crc32.ChecksumIEEE(append([]byte(typ), data...))
	var c [4]byte
	binary.BigEndian.PutUint32(c[:], crc)
	b = append(b, c[:]...)
	return b
}

func assemble(chunks ...[]byte) []byte {
	out := append([]byte{}, sig...)
	for _, c := range chunks {
		out = append(out, c...)
	}
	return out
}

func ihdr() []byte { return mkChunk("IHDR", make([]byte, 13)) }
func iend() []byte { return mkChunk("IEND", nil) }

func TestParseValidMinimal(t *testing.T) {
	r := parse(assemble(ihdr(), iend()))
	if !r.valid {
		t.Fatalf("want valid, got invalid; errors=%v", r.errors)
	}
	if !r.signatureValid {
		t.Fatalf("want signatureValid")
	}
	if len(r.errors) != 0 {
		t.Fatalf("want no errors, got %v", r.errors)
	}
	if len(r.chunks) != 2 {
		t.Fatalf("want 2 chunks, got %d", len(r.chunks))
	}
	if r.chunks[0].typ != "IHDR" || r.chunks[0].length != 13 || r.chunks[0].offset != 8 || !r.chunks[0].crcValid {
		t.Fatalf("bad IHDR chunk: %+v", r.chunks[0])
	}
	if r.chunks[1].typ != "IEND" || r.chunks[1].length != 0 || !r.chunks[1].crcValid {
		t.Fatalf("bad IEND chunk: %+v", r.chunks[1])
	}
}

func TestParseZeroByte(t *testing.T) {
	r := parse(nil)
	if r.valid || r.signatureValid || r.size != 0 {
		t.Fatalf("want invalid,size0,!sig; got %+v", r)
	}
	if len(r.chunks) != 0 {
		t.Fatalf("want 0 chunks, got %d", len(r.chunks))
	}
	if len(r.errors) != 1 || !strings.HasPrefix(r.errors[0], "offset 0: ") {
		t.Fatalf("want one error at offset 0, got %v", r.errors)
	}
}

func TestParseBadSignature(t *testing.T) {
	buf := append([]byte("notapng!"), ihdr()...)
	r := parse(buf)
	if r.signatureValid {
		t.Fatalf("want !signatureValid")
	}
	if len(r.chunks) != 0 {
		t.Fatalf("want no chunks parsed on bad sig, got %d", len(r.chunks))
	}
	if len(r.errors) == 0 || !strings.HasPrefix(r.errors[0], "offset 0: ") {
		t.Fatalf("want error offset 0, got %v", r.errors)
	}
}

func TestParseTruncatedLength(t *testing.T) {
	buf := append(append([]byte{}, sig...), 0x00, 0x00)
	r := parse(buf)
	if r.valid || len(r.chunks) != 0 {
		t.Fatalf("want invalid, no chunks; got %+v", r)
	}
	if !strings.HasPrefix(r.errors[0], "offset 8: ") {
		t.Fatalf("want error offset 8, got %v", r.errors)
	}
}

func TestParseBadCRC(t *testing.T) {
	r := parse(assemble(mkChunkBadCRC("IHDR", make([]byte, 13)), iend()))
	if r.valid {
		t.Fatalf("want invalid")
	}
	if len(r.chunks) != 2 {
		t.Fatalf("want IHDR+IEND both included (2), got %d", len(r.chunks))
	}
	if r.chunks[0].crcValid {
		t.Fatalf("want IHDR crcValid false")
	}
	if !r.chunks[1].crcValid || r.chunks[1].typ != "IEND" {
		t.Fatalf("want IEND included & valid, got %+v", r.chunks[1])
	}
	if len(r.errors) == 0 {
		t.Fatalf("want at least one error")
	}
}

func TestParseLengthExceeds(t *testing.T) {
	// declared 0xFFFFFFFF, only a few bytes present -> must report, not allocate.
	buf := assemble(mkChunkRawLen(0xFFFFFFFF, "IHDR", []byte{1, 2, 3}))
	r := parse(buf)
	if r.valid || len(r.chunks) != 0 {
		t.Fatalf("want invalid, no chunks; got %+v", r)
	}
	if !strings.HasPrefix(r.errors[0], "offset 8: ") {
		t.Fatalf("want error offset 8, got %v", r.errors)
	}
}

func TestParseInvalidType(t *testing.T) {
	r := parse(assemble(mkChunk("IH0R", make([]byte, 13)), iend()))
	if r.valid || len(r.chunks) != 0 {
		t.Fatalf("want invalid, no chunks (stopped at bad type); got %+v", r)
	}
	if !strings.HasPrefix(r.errors[0], "offset 8: ") {
		t.Fatalf("want error offset 8, got %v", r.errors)
	}
}

func TestParseFirstNotIHDR(t *testing.T) {
	r := parse(assemble(mkChunk("tEXt", []byte("hi")), iend()))
	if r.valid {
		t.Fatalf("want invalid (first not IHDR)")
	}
	if len(r.chunks) != 2 {
		t.Fatalf("want 2 chunks included, got %d", len(r.chunks))
	}
	if !strings.HasPrefix(r.errors[0], "offset 8: ") {
		t.Fatalf("want error at first chunk offset 8, got %v", r.errors)
	}
}

func TestParseIHDRWrongLength(t *testing.T) {
	r := parse(assemble(mkChunk("IHDR", make([]byte, 10)), iend()))
	if r.valid {
		t.Fatalf("want invalid (IHDR length != 13)")
	}
	if len(r.chunks) != 2 || r.chunks[0].length != 10 {
		t.Fatalf("want IHDR included with length 10, got %+v", r.chunks)
	}
}

func TestParseLastNotIEND(t *testing.T) {
	r := parse(assemble(ihdr())) // IHDR only
	if r.valid {
		t.Fatalf("want invalid (no IEND)")
	}
	if len(r.chunks) != 1 {
		t.Fatalf("want 1 chunk, got %d", len(r.chunks))
	}
}

func TestParseTrailingAfterIEND(t *testing.T) {
	buf := append(assemble(ihdr(), iend()), 0x00)
	r := parse(buf)
	if r.valid {
		t.Fatalf("want invalid (trailing bytes)")
	}
	if len(r.chunks) != 2 {
		t.Fatalf("want 2 chunks, got %d", len(r.chunks))
	}
	// trailing byte offset = 8 + len(ihdr) + len(iend)
	wantOff := 8 + len(ihdr()) + len(iend())
	if !strings.HasPrefix(r.errors[0], "offset "+itoa(wantOff)+": ") {
		t.Fatalf("want error at offset %d, got %v", wantOff, r.errors)
	}
}

func TestParseSignatureOnly(t *testing.T) {
	r := parse(append([]byte{}, sig...))
	if r.valid || len(r.chunks) != 0 {
		t.Fatalf("want invalid, no chunks; got %+v", r)
	}
	if !strings.HasPrefix(r.errors[0], "offset 8: ") {
		t.Fatalf("want error offset 8, got %v", r.errors)
	}
}

func TestParseZeroLengthIDAT(t *testing.T) {
	r := parse(assemble(ihdr(), mkChunk("IDAT", nil), iend()))
	if !r.valid {
		t.Fatalf("want valid (zero-length IDAT ok); errors=%v", r.errors)
	}
	if len(r.chunks) != 3 {
		t.Fatalf("want 3 chunks, got %d", len(r.chunks))
	}
}

func TestParseMultipleIDAT(t *testing.T) {
	r := parse(assemble(ihdr(), mkChunk("IDAT", []byte("a")), mkChunk("IDAT", []byte("b")), iend()))
	if !r.valid || len(r.chunks) != 4 {
		t.Fatalf("want valid with 4 chunks; got valid=%v n=%d errors=%v", r.valid, len(r.chunks), r.errors)
	}
}

func TestParseUnknownType(t *testing.T) {
	r := parse(assemble(ihdr(), mkChunk("abCd", []byte("x")), iend()))
	if !r.valid || len(r.chunks) != 3 {
		t.Fatalf("want valid 3 chunks; got valid=%v n=%d", r.valid, len(r.chunks))
	}
}

func TestParseNulData(t *testing.T) {
	data := []byte("key\x00value\x00more")
	r := parse(assemble(ihdr(), mkChunk("tEXt", data), iend()))
	if !r.valid {
		t.Fatalf("want valid (NUL in data ok); errors=%v", r.errors)
	}
	if r.chunks[1].typ != "tEXt" || r.chunks[1].length != len(data) {
		t.Fatalf("want tEXt length %d, got %+v", len(data), r.chunks[1])
	}
}

func TestParseIENDNonzeroLength(t *testing.T) {
	r := parse(assemble(ihdr(), mkChunk("IEND", []byte("xyz"))))
	if r.valid {
		t.Fatalf("want invalid (IEND length != 0)")
	}
	if len(r.chunks) != 2 || r.chunks[1].typ != "IEND" {
		t.Fatalf("want IEND included, got %+v", r.chunks)
	}
}

func TestParseTruncatedCRC(t *testing.T) {
	// A chunk declaring 4 data bytes but with only 2 CRC bytes present.
	bad := []byte{0x00, 0x00, 0x00, 0x04} // length 4
	bad = append(bad, []byte("tEXt")...)
	bad = append(bad, []byte("data")...) // 4 data bytes
	bad = append(bad, 0x00, 0x00)        // only 2 CRC bytes
	buf := assemble(ihdr(), bad)
	// but ihdr is valid; the bad chunk is second.
	r := parse(buf)
	if r.valid {
		t.Fatalf("want invalid (truncated CRC)")
	}
	// IHDR included; bad chunk not included.
	if len(r.chunks) != 1 {
		t.Fatalf("want 1 chunk (IHDR), got %d", len(r.chunks))
	}
}

func TestParseIENDCRCConstant(t *testing.T) {
	// Well-known CRC of an empty IEND chunk.
	r := parse(assemble(ihdr(), iend()))
	if r.chunks[1].crc != 0xAE426082 {
		t.Fatalf("want IEND crc 0xAE426082, got %08x", r.chunks[1].crc)
	}
}

// small helper so the test file doesn't import strconv just for this
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
