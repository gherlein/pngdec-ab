// Command pngdec reports the chunk structure of a PNG file as compact JSON.
//
// It is a structural decoder only: it parses the 8-byte signature and the
// sequence of chunks (length / type / data / CRC). It does not decompress
// image data, validate pixel formats, or render anything. Correctness is
// fully observable from stdout (the JSON), stderr (a diagnostic), and the
// process exit code.
package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"os"
)

// pngSignature is the fixed 8-byte PNG file signature.
var pngSignature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

// chunkOut is one element of the output "chunks" array. Field order fixes
// the JSON key order.
type chunkOut struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int    `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

// output is the top-level JSON object. Field order fixes the JSON key order.
type output struct {
	Valid          bool       `json:"valid"`
	Size           int        `json:"size"`
	SignatureValid bool       `json:"signature_valid"`
	Chunks         []chunkOut `json:"chunks"`
	Errors         []string   `json:"errors"`
}

func main() {
	args := os.Args[1:]
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "pngdec: exactly one argument required\nusage: pngdec <file>|-")
		os.Exit(1)
	}

	data, err := readInput(args[0])
	if err != nil {
		fmt.Fprintf(os.Stderr, "pngdec: %v\n", err)
		os.Exit(1)
	}

	out := parse(data)

	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	// Encode writes compact JSON followed by exactly one newline.
	if err := enc.Encode(out); err != nil {
		fmt.Fprintf(os.Stderr, "pngdec: %v\n", err)
		os.Exit(1)
	}

	if !out.Valid {
		// out.Errors is non-empty whenever Valid is false; errors[0] is the
		// first problem, in non-decreasing offset order.
		fmt.Fprintln(os.Stderr, "pngdec: "+out.Errors[0])
		os.Exit(2)
	}
	os.Exit(0)
}

// readInput reads the named file, or all of stdin when arg is "-".
func readInput(arg string) ([]byte, error) {
	if arg == "-" {
		return io.ReadAll(os.Stdin)
	}
	return os.ReadFile(arg)
}

// parse walks the PNG container and reports its chunk structure. It never
// allocates based on a declared length; it only ever slices bytes already
// read.
func parse(data []byte) output {
	size := len(data)
	out := output{
		Size:   size,
		Chunks: []chunkOut{},
		Errors: []string{},
	}

	out.SignatureValid = size >= 8 && string(data[:8]) == string(pngSignature)
	if !out.SignatureValid {
		out.addError(0, "invalid PNG signature")
		out.Valid = false
		return out
	}

	pos := 8
	sawIEND := false
	for {
		chunkOffset := pos

		// Need 4 bytes for the length field.
		if pos+4 > size {
			if pos == size {
				break // clean end at a chunk boundary
			}
			out.addError(chunkOffset, "truncated chunk: fewer than 4 bytes remain for the length field")
			break
		}
		length := binary.BigEndian.Uint32(data[pos : pos+4])

		// Need 4 bytes for the type field.
		if pos+8 > size {
			out.addError(chunkOffset, "truncated chunk: fewer than 4 bytes remain for the type field")
			break
		}
		typeBytes := data[pos+4 : pos+8]

		// Declared length must not exceed the bytes remaining after the type
		// field. This catches 0xFFFFFFFF without ever allocating.
		remaining := size - (pos + 8)
		if int64(length) > int64(remaining) {
			out.addError(chunkOffset, fmt.Sprintf("declared length %d exceeds %d bytes remaining", length, remaining))
			break
		}

		dataStart := pos + 8
		dataEnd := dataStart + int(length)

		// Need 4 CRC bytes after the data.
		if dataEnd+4 > size {
			out.addError(chunkOffset, "truncated chunk: missing 4 CRC bytes")
			break
		}

		storedCRC := binary.BigEndian.Uint32(data[dataEnd : dataEnd+4])
		computedCRC := crc32.ChecksumIEEE(data[pos+4 : dataEnd]) // type then data
		crcValid := storedCRC == computedCRC

		typeStr := string(typeBytes)
		out.Chunks = append(out.Chunks, chunkOut{
			Type:     typeStr,
			Offset:   chunkOffset,
			Length:   int(length),
			CRC:      fmt.Sprintf("%08x", storedCRC),
			CRCValid: crcValid,
		})

		// Semantic rules that do not stop the walk, anchored at the chunk
		// start offset.
		if len(out.Chunks) == 1 && (typeStr != "IHDR" || length != 13) {
			out.addError(chunkOffset, "first chunk must be IHDR with length 13")
		}
		if !isFourASCIILetters(typeBytes) {
			out.addError(chunkOffset, "chunk type is not four ASCII letters")
		}
		if !crcValid {
			out.addError(chunkOffset, fmt.Sprintf("CRC mismatch: stored %08x, computed %08x", storedCRC, computedCRC))
		}

		pos = dataEnd + 4

		if typeStr == "IEND" {
			if length != 0 {
				out.addError(chunkOffset, "IEND chunk must have length 0")
			}
			sawIEND = true
			break
		}
	}

	// Post-walk structural checks.
	if sawIEND {
		if pos < size {
			out.addError(pos, fmt.Sprintf("%d bytes present after IEND chunk", size-pos))
		}
	} else if len(out.Errors) == 0 {
		// We ran out of bytes at a clean boundary without ever seeing IEND,
		// and nothing else was wrong yet.
		out.addError(size, "missing IEND chunk")
	}

	out.Valid = len(out.Errors) == 0
	return out
}

// addError appends an error string beginning "offset <N>: ".
func (o *output) addError(offset int, msg string) {
	o.Errors = append(o.Errors, fmt.Sprintf("offset %d: %s", offset, msg))
}

// isFourASCIILetters reports whether b is exactly four bytes, each an ASCII
// letter A-Z or a-z.
func isFourASCIILetters(b []byte) bool {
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
