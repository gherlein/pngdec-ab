package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"strconv"
)

var pngSignature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

// Chunk describes one successfully parsed chunk.
type Chunk struct {
	Type     string
	Offset   int
	Length   uint32
	CRC      uint32
	CRCValid bool
}

// Result is the structural decoding of a PNG container.
type Result struct {
	Size           int
	SignatureValid bool
	Chunks         []Chunk
	Errors         []string
}

// Valid reports whether the file is well-formed.
func (r *Result) Valid() bool { return len(r.Errors) == 0 }

func (r *Result) addErr(offset int, format string, a ...any) {
	r.Errors = append(r.Errors, fmt.Sprintf("offset %d: ", offset)+fmt.Sprintf(format, a...))
}

func isASCIILetter(b byte) bool { return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') }

// Parse decodes the chunk structure of data. It never allocates based on a
// declared length; all slicing is bounds-checked against the input.
func Parse(data []byte) *Result {
	r := &Result{Size: len(data), Chunks: []Chunk{}, Errors: []string{}}

	r.SignatureValid = len(data) >= len(pngSignature) && bytes.Equal(data[:8], pngSignature)
	switch {
	case len(data) == 0:
		r.addErr(0, "empty input, missing PNG signature")
		return r
	case len(data) < len(pngSignature):
		r.addErr(0, "input too short for PNG signature (%d bytes)", len(data))
		return r
	case !r.SignatureValid:
		r.addErr(0, "invalid PNG signature")
	}

	pos := len(pngSignature)
	sawIEND := false
	truncated := false
	for pos < len(data) {
		start := pos
		remaining := len(data) - pos
		if remaining < 8 {
			r.addErr(start, "truncated chunk header: need 8 bytes, %d remain", remaining)
			truncated = true
			break
		}
		length := binary.BigEndian.Uint32(data[pos : pos+4])
		typ := data[pos+4 : pos+8]
		afterType := remaining - 8
		if uint64(length) > uint64(afterType) {
			r.addErr(start, "declared chunk length %d exceeds %d bytes remaining", length, afterType)
			truncated = true
			break
		}
		crcPos := pos + 8 + int(length)
		if len(data)-crcPos < 4 {
			r.addErr(crcPos, "missing CRC: need 4 bytes, %d remain", len(data)-crcPos)
			truncated = true
			break
		}
		stored := binary.BigEndian.Uint32(data[crcPos : crcPos+4])
		computed := crc32.ChecksumIEEE(data[pos+4 : crcPos])
		c := Chunk{
			Type:     string(typ),
			Offset:   start,
			Length:   length,
			CRC:      stored,
			CRCValid: stored == computed,
		}
		r.Chunks = append(r.Chunks, c)

		for _, b := range typ {
			if !isASCIILetter(b) {
				r.addErr(start+4, "invalid chunk type %q: must be four ASCII letters", string(typ))
				break
			}
		}
		if !c.CRCValid {
			r.addErr(crcPos, "CRC mismatch for %q chunk: stored %08x, computed %08x", c.Type, stored, computed)
		}
		if len(r.Chunks) == 1 {
			if c.Type != "IHDR" {
				r.addErr(start, "first chunk is %q, expected IHDR", c.Type)
			} else if length != 13 {
				r.addErr(start, "IHDR length is %d, expected 13", length)
			}
		}
		pos = crcPos + 4
		if c.Type == "IEND" {
			sawIEND = true
			if length != 0 {
				r.addErr(start, "IEND length is %d, expected 0", length)
			}
			if pos < len(data) {
				r.addErr(pos, "%d trailing bytes after IEND", len(data)-pos)
			}
			break
		}
	}

	if len(r.Chunks) == 0 && !truncated {
		r.addErr(pos, "no chunks: expected IHDR")
	}
	if !sawIEND && !truncated {
		r.addErr(pos, "missing IEND chunk at end of file")
	}
	return r
}

// JSON renders the result as a compact JSON object with fixed key order.
func (r *Result) JSON() []byte {
	var b bytes.Buffer
	b.WriteString(`{"valid":`)
	b.WriteString(strconv.FormatBool(r.Valid()))
	b.WriteString(`,"size":`)
	b.WriteString(strconv.Itoa(r.Size))
	b.WriteString(`,"signature_valid":`)
	b.WriteString(strconv.FormatBool(r.SignatureValid))
	b.WriteString(`,"chunks":[`)
	for i, c := range r.Chunks {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`{"type":`)
		writeJSONString(&b, c.Type)
		b.WriteString(`,"offset":`)
		b.WriteString(strconv.Itoa(c.Offset))
		b.WriteString(`,"length":`)
		b.WriteString(strconv.FormatUint(uint64(c.Length), 10))
		fmt.Fprintf(&b, `,"crc":"%08x","crc_valid":`, c.CRC)
		b.WriteString(strconv.FormatBool(c.CRCValid))
		b.WriteByte('}')
	}
	b.WriteString(`],"errors":[`)
	for i, e := range r.Errors {
		if i > 0 {
			b.WriteByte(',')
		}
		writeJSONString(&b, e)
	}
	b.WriteString(`]}`)
	return b.Bytes()
}

func writeJSONString(b *bytes.Buffer, s string) {
	enc := json.NewEncoder(b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)       // cannot fail for a string
	b.Truncate(b.Len() - 1) // drop Encoder's trailing newline
}
