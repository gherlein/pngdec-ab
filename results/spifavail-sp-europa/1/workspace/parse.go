package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"sort"
)

var pngSignature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

type chunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   uint32 `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type result struct {
	Valid          bool     `json:"valid"`
	Size           int      `json:"size"`
	SignatureValid bool     `json:"signature_valid"`
	Chunks         []chunk  `json:"chunks"`
	Errors         []string `json:"errors"`
}

type problem struct {
	offset int
	msg    string
}

// parse decodes the chunk structure of b. Declared lengths are only ever
// compared against the bytes remaining, never used to allocate.
func parse(b []byte) result {
	r := result{Size: len(b), Chunks: []chunk{}, Errors: []string{}}
	var probs []problem
	add := func(off int, format string, args ...any) {
		probs = append(probs, problem{off, fmt.Sprintf(format, args...)})
	}

	r.SignatureValid = len(b) >= 8 && bytes.Equal(b[:8], pngSignature)
	switch {
	case len(b) == 0:
		add(0, "empty input: missing PNG signature")
	case len(b) < 8:
		add(0, "input too short for PNG signature (%d bytes)", len(b))
	case !r.SignatureValid:
		add(0, "invalid PNG signature")
	}

	sawIEND := false
	structural := false // parsing stopped on a structural failure
	pos := 8
	for len(b) >= 8 && pos < len(b) {
		remaining := len(b) - pos
		if remaining < 8 {
			add(pos, "truncated chunk header: %d bytes remaining, need 8", remaining)
			structural = true
			break
		}
		length := binary.BigEndian.Uint32(b[pos:])
		typ := b[pos+4 : pos+8]
		if !isLetters(typ) {
			add(pos, "invalid chunk type %q: must be four ASCII letters", typ)
			structural = true
			break
		}
		afterType := uint64(remaining - 8)
		if uint64(length) > afterType {
			add(pos, "chunk %s declared length %d exceeds %d bytes remaining", typ, length, afterType)
			structural = true
			break
		}
		if uint64(length)+4 > afterType {
			add(pos, "chunk %s truncated: CRC missing", typ)
			structural = true
			break
		}
		n := int(length)
		data := b[pos+8 : pos+8+n]
		stored := binary.BigEndian.Uint32(b[pos+8+n:])
		computed := crc32.Update(crc32.ChecksumIEEE(typ), crc32.IEEETable, data)
		c := chunk{
			Type: string(typ), Offset: pos, Length: length,
			CRC: fmt.Sprintf("%08x", stored), CRCValid: stored == computed,
		}
		r.Chunks = append(r.Chunks, c)
		if !c.CRCValid {
			add(pos, "chunk %s CRC mismatch: stored %08x, computed %08x", typ, stored, computed)
		}
		if len(r.Chunks) == 1 && (c.Type != "IHDR" || length != 13) {
			add(pos, "first chunk must be IHDR with length 13, got %s with length %d", typ, length)
		}
		pos += 12 + n
		if c.Type == "IEND" {
			sawIEND = true
			if length != 0 {
				add(c.Offset, "IEND chunk has length %d, must be 0", length)
			}
			if pos < len(b) {
				add(pos, "%d unexpected bytes after IEND chunk", len(b)-pos)
			}
			break
		}
	}

	if len(b) >= 8 && !structural {
		if len(r.Chunks) == 0 {
			add(8, "no chunks: expected IHDR")
		}
		if !sawIEND {
			add(len(b), "missing IEND chunk at end of input")
		}
	}

	sort.SliceStable(probs, func(i, j int) bool { return probs[i].offset < probs[j].offset })
	for _, p := range probs {
		r.Errors = append(r.Errors, fmt.Sprintf("offset %d: %s", p.offset, p.msg))
	}
	r.Valid = len(r.Errors) == 0
	return r
}

func isLetters(t []byte) bool {
	for _, c := range t {
		if !('A' <= c && c <= 'Z' || 'a' <= c && c <= 'z') {
			return false
		}
	}
	return true
}
