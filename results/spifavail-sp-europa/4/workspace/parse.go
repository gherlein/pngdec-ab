package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"sort"
)

var pngSignature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

// Chunk describes one successfully parsed chunk. Field order is the JSON key order.
type Chunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   uint32 `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

// Result is the report for one input. Field order is the JSON key order.
type Result struct {
	Valid          bool     `json:"valid"`
	Size           int      `json:"size"`
	SignatureValid bool     `json:"signature_valid"`
	Chunks         []Chunk  `json:"chunks"`
	Errors         []string `json:"errors"`
}

type problem struct {
	offset int
	msg    string
}

func isLetter(c byte) bool { return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') }

// parse reports the chunk structure of b. It never allocates based on a
// declared length; all data access is by slicing b.
func parse(b []byte) Result {
	r := Result{Size: len(b), Chunks: []Chunk{}, Errors: []string{}}
	var probs []problem
	fail := func(off int, format string, args ...any) {
		probs = append(probs, problem{off, fmt.Sprintf(format, args...)})
	}

	r.SignatureValid = len(b) >= 8 && bytes.Equal(b[:8], pngSignature)
	if !r.SignatureValid {
		if len(b) < 8 {
			fail(0, "missing or truncated PNG signature (%d bytes)", len(b))
		} else {
			fail(0, "invalid PNG signature")
		}
	}

	if len(b) >= 8 {
		off := 8
		sawIEND, fatal := false, false
		for off < len(b) {
			if len(b)-off < 8 {
				fail(off, "truncated chunk header: need 8 bytes, %d remain", len(b)-off)
				fatal = true
				break
			}
			length := binary.BigEndian.Uint32(b[off:])
			typ := b[off+4 : off+8]
			if !isLetter(typ[0]) || !isLetter(typ[1]) || !isLetter(typ[2]) || !isLetter(typ[3]) {
				fail(off, "invalid chunk type %q: must be four ASCII letters", typ)
				fatal = true
				break
			}
			remaining := uint64(len(b) - (off + 8))
			if uint64(length) > remaining {
				fail(off, "chunk %s declared length %d exceeds %d bytes remaining", typ, length, remaining)
				fatal = true
				break
			}
			if uint64(length)+4 > remaining {
				fail(off, "chunk %s truncated: CRC missing (%d of 4 bytes present)", typ, remaining-uint64(length))
				fatal = true
				break
			}
			dataEnd := off + 8 + int(length)
			stored := binary.BigEndian.Uint32(b[dataEnd:])
			computed := crc32.ChecksumIEEE(b[off+4 : dataEnd])
			c := Chunk{Type: string(typ), Offset: off, Length: length,
				CRC: fmt.Sprintf("%08x", stored), CRCValid: stored == computed}
			r.Chunks = append(r.Chunks, c)
			if !c.CRCValid {
				fail(off, "chunk %s CRC mismatch: stored %08x, computed %08x", c.Type, stored, computed)
			}
			if len(r.Chunks) == 1 && (c.Type != "IHDR" || c.Length != 13) {
				fail(off, "first chunk must be IHDR with length 13, got %s with length %d", c.Type, c.Length)
			}
			off = dataEnd + 4
			if c.Type == "IEND" {
				sawIEND = true
				if c.Length != 0 {
					fail(c.Offset, "IEND chunk has length %d, must be 0", c.Length)
				}
				if off < len(b) {
					fail(off, "%d bytes of trailing data after IEND", len(b)-off)
				}
				break
			}
		}
		if len(r.Chunks) == 0 && !fatal {
			fail(8, "missing IHDR chunk")
		}
		if !sawIEND && !fatal {
			fail(len(b), "missing IEND chunk: reached end of input")
		}
	}

	sort.SliceStable(probs, func(i, j int) bool { return probs[i].offset < probs[j].offset })
	for _, p := range probs {
		r.Errors = append(r.Errors, fmt.Sprintf("offset %d: %s", p.offset, p.msg))
	}
	r.Valid = len(r.Errors) == 0
	return r
}
