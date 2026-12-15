package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
)

var pngSignature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

// chunkInfo is one successfully parsed chunk. Field order is the JSON key order.
type chunkInfo struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   uint32 `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

// result is the whole report. Field order is the JSON key order.
type result struct {
	Valid          bool        `json:"valid"`
	Size           int         `json:"size"`
	SignatureValid bool        `json:"signature_valid"`
	Chunks         []chunkInfo `json:"chunks"`
	Errors         []string    `json:"errors"`
}

func (r *result) errorf(offset int, format string, a ...any) {
	r.Errors = append(r.Errors, fmt.Sprintf("offset %d: ", offset)+fmt.Sprintf(format, a...))
}

// parse walks the PNG container structure in b. It never allocates based on a
// declared length; all data access is by slicing b. Errors are recorded in
// detection order, which is nondecreasing by offset.
func parse(b []byte) result {
	r := result{Size: len(b), Chunks: []chunkInfo{}, Errors: []string{}}
	r.SignatureValid = len(b) >= 8 && bytes.Equal(b[:8], pngSignature)
	if !r.SignatureValid {
		if len(b) < 8 {
			r.errorf(0, "file too short for PNG signature (%d bytes)", len(b))
			return r
		}
		r.errorf(0, "invalid PNG signature")
	}

	pos := 8
	sawIEND := false
	clean := true // false once a structural failure stops parsing
	for pos < len(b) {
		if len(b)-pos < 8 {
			r.errorf(pos, "truncated chunk header: %d bytes remain, need 8", len(b)-pos)
			clean = false
			break
		}
		length := binary.BigEndian.Uint32(b[pos:])
		typ := b[pos+4 : pos+8]
		remaining := uint64(len(b) - (pos + 8))
		if uint64(length) > remaining {
			r.errorf(pos, "declared chunk length %d exceeds %d bytes remaining", length, remaining)
			clean = false
			break
		}
		if !validType(typ) {
			r.errorf(pos+4, "invalid chunk type %q", typ)
			clean = false
			break
		}
		dataEnd := pos + 8 + int(length)
		if len(b)-dataEnd < 4 {
			r.errorf(dataEnd, "truncated CRC: %d of 4 bytes present", len(b)-dataEnd)
			clean = false
			break
		}
		data := b[pos+8 : dataEnd]
		stored := binary.BigEndian.Uint32(b[dataEnd:])
		computed := crc32.Update(crc32.ChecksumIEEE(typ), crc32.IEEETable, data)
		name := string(typ)

		if len(r.Chunks) == 0 {
			if name != "IHDR" {
				r.errorf(pos, "first chunk is %s, want IHDR", name)
			} else if length != 13 {
				r.errorf(pos, "IHDR length is %d, want 13", length)
			}
		}
		if name == "IEND" && length != 0 {
			r.errorf(pos, "IEND length is %d, want 0", length)
		}
		if stored != computed {
			r.errorf(dataEnd, "CRC mismatch for %s chunk: stored %08x, computed %08x", name, stored, computed)
		}
		r.Chunks = append(r.Chunks, chunkInfo{
			Type:     name,
			Offset:   pos,
			Length:   length,
			CRC:      fmt.Sprintf("%08x", stored),
			CRCValid: stored == computed,
		})
		pos = dataEnd + 4
		if name == "IEND" {
			sawIEND = true
			break
		}
	}

	if clean {
		switch {
		case sawIEND && pos < len(b):
			r.errorf(pos, "%d trailing bytes after IEND", len(b)-pos)
		case len(r.Chunks) == 0:
			r.errorf(pos, "no chunks: missing IHDR")
			r.errorf(pos, "no chunks: missing IEND")
		case !sawIEND:
			r.errorf(pos, "missing IEND chunk at end of file")
		}
	}
	r.Valid = len(r.Errors) == 0
	return r
}

// validType reports whether t is four ASCII letters.
func validType(t []byte) bool {
	for _, c := range t {
		if !('A' <= c && c <= 'Z' || 'a' <= c && c <= 'z') {
			return false
		}
	}
	return len(t) == 4
}
