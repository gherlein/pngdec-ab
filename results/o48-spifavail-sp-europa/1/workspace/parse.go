package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
)

// pngSignature is the 8-byte PNG file signature.
var pngSignature = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}

type chunkJSON struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int    `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type report struct {
	Valid          bool        `json:"valid"`
	Size           int         `json:"size"`
	SignatureValid bool        `json:"signature_valid"`
	Chunks         []chunkJSON `json:"chunks"`
	Errors         []string    `json:"errors"`
}

// addErr appends an error string in the contract form "offset <N>: <msg>".
func (r *report) addErr(offset int, format string, args ...any) {
	r.Errors = append(r.Errors, fmt.Sprintf("offset %d: ", offset)+fmt.Sprintf(format, args...))
}

// encode renders the report as compact JSON (no HTML escaping) followed by
// exactly one newline.
func (r report) encode() ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(r); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// isLetterType reports whether b is exactly four ASCII letters (A-Z or a-z).
func isLetterType(b []byte) bool {
	if len(b) != 4 {
		return false
	}
	for _, c := range b {
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) {
			return false
		}
	}
	return true
}

// parse decodes the PNG container structure of data. It never returns nil
// Chunks/Errors, and Valid == (len(Errors) == 0). The declared length is only
// ever used to slice already-read bytes after a bounds check, never to size an
// allocation.
func parse(data []byte) report {
	r := report{
		Size:   len(data),
		Chunks: []chunkJSON{},
		Errors: []string{},
	}

	r.SignatureValid = len(data) >= 8 && bytes.Equal(data[:8], pngSignature)
	if !r.SignatureValid {
		r.addErr(0, "invalid PNG signature")
		r.Valid = false
		return r
	}

	// stopped marks a hard structural failure that aborts parsing; structural
	// post-checks are skipped when it is set.
	stopped := false
	off := 8
	for off < len(data) {
		chunkStart := off

		if len(data)-off < 4 {
			r.addErr(chunkStart, "truncated chunk: need 4 bytes for length, have %d", len(data)-off)
			stopped = true
			break
		}
		length := binary.BigEndian.Uint32(data[off : off+4])

		if len(data)-(off+4) < 4 {
			r.addErr(chunkStart, "truncated chunk: need 4 bytes for type")
			stopped = true
			break
		}
		typeBytes := data[off+4 : off+8]
		if !isLetterType(typeBytes) {
			r.addErr(chunkStart, "invalid chunk type: not four ASCII letters")
			stopped = true
			break
		}
		typ := string(typeBytes)

		remainingAfterType := len(data) - (off + 8)
		if uint64(length) > uint64(remainingAfterType) {
			r.addErr(chunkStart, "declared length %d exceeds %d bytes remaining", length, remainingAfterType)
			stopped = true
			break
		}
		if remainingAfterType-int(length) < 4 {
			r.addErr(chunkStart, "truncated chunk: missing 4 CRC bytes")
			stopped = true
			break
		}

		dataStart := off + 8
		crcStart := dataStart + int(length)
		stored := binary.BigEndian.Uint32(data[crcStart : crcStart+4])
		computed := crc32.ChecksumIEEE(data[off+4 : crcStart])
		crcValid := stored == computed

		r.Chunks = append(r.Chunks, chunkJSON{
			Type:     typ,
			Offset:   chunkStart,
			Length:   int(length),
			CRC:      fmt.Sprintf("%08x", stored),
			CRCValid: crcValid,
		})
		if !crcValid {
			r.addErr(chunkStart, "CRC mismatch: stored %08x, computed %08x", stored, computed)
		}

		off = crcStart + 4
		if typ == "IEND" {
			if off != len(data) {
				r.addErr(off, "trailing data after IEND: %d byte(s)", len(data)-off)
			}
			break
		}
	}

	if !stopped {
		if len(r.Chunks) == 0 {
			r.addErr(8, "no chunks: missing IHDR")
		} else {
			first := r.Chunks[0]
			if first.Type != "IHDR" {
				r.addErr(first.Offset, "first chunk must be IHDR, got %s", first.Type)
			} else if first.Length != 13 {
				r.addErr(first.Offset, "IHDR length must be 13, got %d", first.Length)
			}
			last := r.Chunks[len(r.Chunks)-1]
			if last.Type != "IEND" {
				r.addErr(last.Offset, "last chunk must be IEND, got %s", last.Type)
			} else if last.Length != 0 {
				r.addErr(last.Offset, "IEND length must be 0, got %d", last.Length)
			}
		}
	}

	r.Valid = len(r.Errors) == 0
	return r
}
