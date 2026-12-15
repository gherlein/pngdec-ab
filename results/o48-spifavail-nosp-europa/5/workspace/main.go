// Command pngdec reports the chunk structure of a PNG file as JSON.
//
// It is a structural decoder: it parses the 8-byte PNG signature and the
// sequence of chunks (length, type, data, CRC). It does not decompress image
// data, validate pixel formats, or render anything. Correctness is entirely
// observable from stdout JSON, stderr, and the exit code.
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"os"
)

// pngSignature is the fixed 8-byte PNG file signature.
var pngSignature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

// Chunk describes a single successfully-parsed chunk. The JSON field order is
// part of the output contract and must not change.
type Chunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int    `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

// Result is the top-level JSON object. The JSON field order is part of the
// output contract and must not change.
type Result struct {
	Valid          bool     `json:"valid"`
	Size           int      `json:"size"`
	SignatureValid bool     `json:"signature_valid"`
	Chunks         []Chunk  `json:"chunks"`
	Errors         []string `json:"errors"`
}

// isASCIILetter reports whether b is an ASCII letter (A-Z or a-z).
func isASCIILetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// allLetters reports whether b is exactly four ASCII letters.
func allLetters(b []byte) bool {
	if len(b) != 4 {
		return false
	}
	for _, c := range b {
		if !isASCIILetter(c) {
			return false
		}
	}
	return true
}

// parse decodes the chunk structure of data and returns the Result. The Chunks
// and Errors slices are always non-nil so they marshal as [] rather than null.
func parse(data []byte) Result {
	res := Result{
		Size:   len(data),
		Chunks: []Chunk{},
		Errors: []string{},
	}

	addErr := func(offset int, msg string) {
		res.Errors = append(res.Errors, fmt.Sprintf("offset %d: %s", offset, msg))
	}

	// Rule 1: the first 8 bytes must be the PNG signature. If not, there are
	// no chunks "parsed before the failure" (the signature precedes all
	// chunks), so report and stop.
	sigOK := len(data) >= 8 && bytes.Equal(data[:8], pngSignature)
	res.SignatureValid = sigOK
	if !sigOK {
		addErr(0, "invalid PNG signature")
		res.Valid = false
		return res
	}

	pos := 8
	sawIEND := false
	brokeStructurally := false

	for pos < len(data) {
		cOff := pos

		// Need 8 bytes for the length (4) and type (4) fields.
		if len(data)-pos < 8 {
			addErr(cOff, "truncated chunk header: need 8 bytes for length and type")
			brokeStructurally = true
			break
		}

		length := binary.BigEndian.Uint32(data[pos : pos+4])
		typeBytes := data[pos+4 : pos+8]

		// Rule 2a: the declared length must not exceed the bytes remaining
		// after the type field. Compare in uint64 so a declared length of
		// 0xFFFFFFFF is detected rather than causing an allocation.
		avail := len(data) - (pos + 8)
		if uint64(length) > uint64(avail) {
			addErr(cOff, fmt.Sprintf("declared length %d exceeds %d bytes remaining", length, avail))
			brokeStructurally = true
			break
		}

		dataStart := pos + 8
		dataEnd := dataStart + int(length)

		// Rule 2b: the 4 CRC bytes must be present.
		if len(data)-dataEnd < 4 {
			addErr(cOff, "missing CRC: chunk ends before its 4-byte CRC")
			brokeStructurally = true
			break
		}

		crcStored := binary.BigEndian.Uint32(data[dataEnd : dataEnd+4])
		// CRC is computed over the type bytes followed by the data bytes.
		crcComputed := crc32.ChecksumIEEE(data[pos+4 : dataEnd])
		crcValid := crcStored == crcComputed
		typeStr := string(typeBytes)

		// The chunk parsed completely (all bytes present), so it is included
		// regardless of type-letter or CRC validity.
		res.Chunks = append(res.Chunks, Chunk{
			Type:     typeStr,
			Offset:   cOff,
			Length:   int(length),
			CRC:      fmt.Sprintf("%08x", crcStored),
			CRCValid: crcValid,
		})

		// Rule 3: every chunk type is four ASCII letters.
		if !allLetters(typeBytes) {
			addErr(cOff, "chunk type is not four ASCII letters")
		}
		// Rule 4: the stored CRC must match the computed CRC.
		if !crcValid {
			addErr(cOff, fmt.Sprintf("CRC mismatch: stored %08x, computed %08x", crcStored, crcComputed))
		}
		// Rule 5: the first chunk is IHDR with declared length exactly 13.
		if len(res.Chunks) == 1 {
			if typeStr != "IHDR" || length != 13 {
				addErr(cOff, "first chunk must be IHDR with declared length 13")
			}
		}

		pos = dataEnd + 4

		// IEND must be the last chunk, so stop here. Rule 7 (no trailing
		// bytes) is checked after the loop.
		if typeStr == "IEND" {
			sawIEND = true
			// Rule 6: IEND declared length must be exactly 0.
			if length != 0 {
				addErr(cOff, "IEND chunk must have declared length 0")
			}
			break
		}
	}

	switch {
	case sawIEND:
		// Rule 7: there must be no bytes after the IEND chunk's CRC.
		if pos < len(data) {
			addErr(pos, fmt.Sprintf("%d bytes after IEND chunk", len(data)-pos))
		}
	case !brokeStructurally:
		// The chunk stream ended cleanly without an IEND chunk.
		// Rule 6: the last chunk must be IEND.
		addErr(len(data), "missing IEND chunk: last chunk must be IEND")
	}

	res.Valid = len(res.Errors) == 0
	return res
}

func main() {
	args := os.Args[1:]
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: pngdec <file>|-")
		os.Exit(1)
	}

	var (
		data []byte
		err  error
	)
	if args[0] == "-" {
		data, err = io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintf(os.Stderr, "pngdec: reading standard input: %v\n", err)
			os.Exit(1)
		}
	} else {
		data, err = os.ReadFile(args[0])
		if err != nil {
			fmt.Fprintf(os.Stderr, "pngdec: %v\n", err)
			os.Exit(1)
		}
	}

	res := parse(data)

	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(res); err != nil {
		fmt.Fprintf(os.Stderr, "pngdec: encoding JSON: %v\n", err)
		os.Exit(1)
	}

	if res.Valid {
		os.Exit(0)
	}

	// Malformed: JSON already went to stdout; name the first problem on stderr.
	if len(res.Errors) > 0 {
		fmt.Fprintf(os.Stderr, "pngdec: malformed PNG: %s\n", res.Errors[0])
	} else {
		fmt.Fprintln(os.Stderr, "pngdec: malformed PNG")
	}
	os.Exit(2)
}
