package main

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
)

var pngSignature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

// Chunk describes one successfully parsed chunk. Field order is JSON key order.
type Chunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   uint32 `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

// Result is the report for one input. Field order is JSON key order.
type Result struct {
	Valid          bool     `json:"valid"`
	Size           int      `json:"size"`
	SignatureValid bool     `json:"signature_valid"`
	Chunks         []Chunk  `json:"chunks"`
	Errors         []string `json:"errors"`
}

// errorf records a problem detected at byte offset.
func (r *Result) errorf(offset int, format string, args ...any) {
	r.Errors = append(r.Errors, fmt.Sprintf("offset %d: ", offset)+fmt.Sprintf(format, args...))
}

func isASCIILetters(b []byte) bool {
	for _, c := range b {
		if !('A' <= c && c <= 'Z' || 'a' <= c && c <= 'z') {
			return false
		}
	}
	return true
}

// parse reports the chunk structure of b. It never allocates based on a
// declared length: chunk data is always a sub-slice of b.
func parse(b []byte) (r Result) {
	r = Result{Size: len(b), Chunks: []Chunk{}, Errors: []string{}}
	defer func() { r.Valid = len(r.Errors) == 0 }()

	if len(b) < len(pngSignature) {
		r.errorf(0, "file too short for PNG signature (%d bytes, need 8)", len(b))
		return r
	}
	r.SignatureValid = string(b[:8]) == string(pngSignature)
	if !r.SignatureValid {
		r.errorf(0, "invalid PNG signature")
	}

	pos := len(pngSignature)
	sawIEND := false
	for pos < len(b) {
		remaining := len(b) - pos
		if remaining < 8 {
			r.errorf(pos, "truncated chunk header: %d bytes remain, need 8 for length and type", remaining)
			return r
		}
		length := binary.BigEndian.Uint32(b[pos:])
		typ := b[pos+4 : pos+8]
		afterType := uint64(remaining - 8)
		if uint64(length) > afterType {
			r.errorf(pos, "declared chunk length %d exceeds %d bytes remaining", length, afterType)
			return r
		}
		dataStart := pos + 8
		crcPos := dataStart + int(length)
		if len(b)-crcPos < 4 {
			r.errorf(crcPos, "truncated chunk CRC: %d of 4 bytes present", len(b)-crcPos)
			return r
		}
		data := b[dataStart:crcPos]
		stored := binary.BigEndian.Uint32(b[crcPos:])
		computed := crc32.Update(crc32.ChecksumIEEE(typ), crc32.IEEETable, data)
		c := Chunk{
			Type: string(typ), Offset: pos, Length: length,
			CRC: fmt.Sprintf("%08x", stored), CRCValid: stored == computed,
		}
		r.Chunks = append(r.Chunks, c)

		// Checks run in ascending offset order (chunk start, type field, CRC
		// field) so Errors[0] is always the earliest problem in the file.
		if len(r.Chunks) == 1 {
			if c.Type != "IHDR" {
				r.errorf(pos, "first chunk is %q, want IHDR", typ)
			} else if length != 13 {
				r.errorf(pos, "IHDR length is %d, want 13", length)
			}
		}
		if c.Type == "IEND" && length != 0 {
			r.errorf(pos, "IEND length is %d, want 0", length)
		}
		if !isASCIILetters(typ) {
			r.errorf(pos+4, "chunk type %q is not four ASCII letters", typ)
		}
		if !c.CRCValid {
			r.errorf(crcPos, "CRC mismatch for %q chunk: stored %08x, computed %08x", typ, stored, computed)
		}
		pos = crcPos + 4
		if c.Type == "IEND" {
			sawIEND = true
			break
		}
	}

	if len(r.Chunks) == 0 {
		r.errorf(pos, "no chunks: missing IHDR")
	}
	if !sawIEND {
		r.errorf(pos, "missing IEND chunk")
	} else if pos < len(b) {
		r.errorf(pos, "%d bytes of trailing data after IEND", len(b)-pos)
	}
	return r
}
