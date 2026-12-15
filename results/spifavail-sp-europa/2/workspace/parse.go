package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
)

var pngSignature = []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}

// chunk is one successfully parsed chunk. Field order fixes JSON key order.
type chunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   uint32 `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

// result is the whole report. Field order fixes JSON key order.
type result struct {
	Valid          bool     `json:"valid"`
	Size           int      `json:"size"`
	SignatureValid bool     `json:"signature_valid"`
	Chunks         []chunk  `json:"chunks"`
	Errors         []string `json:"errors"`
}

func (r *result) fail(offset int, format string, a ...any) {
	r.Errors = append(r.Errors, fmt.Sprintf("offset %d: ", offset)+fmt.Sprintf(format, a...))
}

// parse walks the PNG container structure of b, recording every chunk that
// parses completely and an "offset N: ..." error for every rule violated. It
// never allocates based on a declared chunk length; all data is sliced from b.
func parse(b []byte) result {
	r := result{Size: len(b), Chunks: []chunk{}, Errors: []string{}}
	r.SignatureValid = len(b) >= 8 && bytes.Equal(b[:8], pngSignature)
	if len(b) < 8 {
		r.fail(0, "file is %d bytes, too short for the 8-byte PNG signature", len(b))
		return r
	}
	if !r.SignatureValid {
		r.fail(0, "invalid PNG signature % x", b[:8])
	}

	pos := 8
	truncated, sawIEND := false, false
	for pos < len(b) {
		if len(b)-pos < 8 {
			r.fail(pos, "truncated chunk header: %d bytes remain, need 8", len(b)-pos)
			truncated = true
			break
		}
		length := binary.BigEndian.Uint32(b[pos:])
		typ := b[pos+4 : pos+8]
		remaining := len(b) - (pos + 8)
		if uint64(length) > uint64(remaining) {
			r.fail(pos, "chunk declared length %d exceeds %d bytes remaining", length, remaining)
			truncated = true
			break
		}
		end := pos + 8 + int(length)
		if len(b)-end < 4 {
			r.fail(pos, "chunk CRC truncated: %d of 4 bytes present", len(b)-end)
			truncated = true
			break
		}
		stored := binary.BigEndian.Uint32(b[end:])
		computed := crc32.ChecksumIEEE(b[pos+4 : end])
		c := chunk{
			Type:     string(typ),
			Offset:   pos,
			Length:   length,
			CRC:      fmt.Sprintf("%08x", stored),
			CRCValid: computed == stored,
		}
		r.Chunks = append(r.Chunks, c)

		if !isLetters(typ) {
			r.fail(pos, "invalid chunk type %q: must be four ASCII letters", typ)
		}
		if !c.CRCValid {
			r.fail(pos, "%s chunk CRC mismatch: stored %08x, computed %08x", typ, stored, computed)
		}
		if len(r.Chunks) == 1 && (c.Type != "IHDR" || length != 13) {
			r.fail(pos, "first chunk must be IHDR with length 13, got %q with length %d", typ, length)
		}
		next := end + 4
		if c.Type == "IEND" {
			sawIEND = true
			if length != 0 {
				r.fail(pos, "IEND chunk must have length 0, got %d", length)
			}
			if next < len(b) {
				r.fail(next, "%d unexpected bytes after IEND chunk", len(b)-next)
			}
			break
		}
		pos = next
	}

	if !truncated && !sawIEND {
		if len(r.Chunks) == 0 {
			r.fail(8, "no chunks: first chunk must be IHDR")
		}
		r.fail(len(b), "missing IEND chunk at end of file")
	}

	r.Valid = len(r.Errors) == 0
	return r
}

// isLetters reports whether t consists only of ASCII letters A-Z / a-z.
func isLetters(t []byte) bool {
	for _, ch := range t {
		if !('A' <= ch && ch <= 'Z' || 'a' <= ch && ch <= 'z') {
			return false
		}
	}
	return true
}
