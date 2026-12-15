package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
)

type chunk struct {
	typ      string // 4 ASCII letters
	offset   int    // start of chunk (its length field)
	length   int    // declared length
	crc      uint32 // stored CRC
	crcValid bool
}

type result struct {
	valid          bool
	size           int
	signatureValid bool
	chunks         []chunk  // non-nil, possibly empty
	errors         []string // non-nil, possibly empty; each "offset <N>: ..."
}

var pngSig = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

func isLetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func isValidType(b []byte) bool {
	if len(b) != 4 {
		return false
	}
	for _, c := range b {
		if !isLetter(c) {
			return false
		}
	}
	return true
}

func parse(buf []byte) result {
	r := result{
		size:   len(buf),
		chunks: []chunk{},
		errors: []string{},
	}
	r.signatureValid = len(buf) >= 8 && bytes.Equal(buf[:8], pngSig)

	if !r.signatureValid {
		r.errors = append(r.errors, "offset 0: invalid PNG signature")
		return r
	}

	size := len(buf)
	p := 8
	parseStopped := false
	sawIEND := false

	for p < size {
		start := p
		// length field: need 4 bytes
		if size-p < 4 {
			r.errors = append(r.errors, fmt.Sprintf("offset %d: truncated chunk length field", p))
			parseStopped = true
			break
		}
		length := binary.BigEndian.Uint32(buf[p : p+4])
		// type field: need 4 bytes after length
		if size-(p+4) < 4 {
			r.errors = append(r.errors, fmt.Sprintf("offset %d: truncated chunk type field", start))
			parseStopped = true
			break
		}
		typeBytes := buf[p+4 : p+8]
		if !isValidType(typeBytes) {
			r.errors = append(r.errors, fmt.Sprintf("offset %d: invalid chunk type (not four ASCII letters)", start))
			parseStopped = true
			break
		}
		dataStart := p + 8
		remaining := size - dataStart
		// guard against absurd declared length without allocating
		if uint64(length) > uint64(remaining) {
			r.errors = append(r.errors, fmt.Sprintf("offset %d: declared length %d exceeds %d bytes remaining", start, length, remaining))
			parseStopped = true
			break
		}
		dataEnd := dataStart + int(length)
		// CRC: need 4 bytes
		if size-dataEnd < 4 {
			r.errors = append(r.errors, fmt.Sprintf("offset %d: truncated chunk CRC", start))
			parseStopped = true
			break
		}
		stored := binary.BigEndian.Uint32(buf[dataEnd : dataEnd+4])
		computed := crc32.ChecksumIEEE(buf[p+4 : dataEnd])
		crcValid := stored == computed

		typ := string(typeBytes)
		r.chunks = append(r.chunks, chunk{
			typ:      typ,
			offset:   start,
			length:   int(length),
			crc:      stored,
			crcValid: crcValid,
		})
		if !crcValid {
			r.errors = append(r.errors, fmt.Sprintf("offset %d: CRC mismatch (stored %08x, computed %08x)", start, stored, computed))
		}

		p = dataEnd + 4
		if typ == "IEND" {
			sawIEND = true
			break
		}
	}

	if !parseStopped {
		if len(r.chunks) == 0 {
			r.errors = append(r.errors, "offset 8: missing IHDR chunk")
		} else {
			first := r.chunks[0]
			if first.typ != "IHDR" || first.length != 13 {
				r.errors = append(r.errors, fmt.Sprintf("offset %d: first chunk must be IHDR with length 13", first.offset))
			}
			last := r.chunks[len(r.chunks)-1]
			if last.typ != "IEND" || last.length != 0 {
				r.errors = append(r.errors, fmt.Sprintf("offset %d: last chunk must be IEND with length 0", last.offset))
			}
		}
		if sawIEND && p < size {
			r.errors = append(r.errors, fmt.Sprintf("offset %d: unexpected bytes after IEND chunk", p))
		}
	}

	r.valid = len(r.errors) == 0
	return r
}
