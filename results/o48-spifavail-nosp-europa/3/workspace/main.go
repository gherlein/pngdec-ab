// Command pngdec reports the chunk structure of a PNG file as JSON.
//
// It is a structural decoder: it parses the 8-byte PNG signature and the
// sequence of chunks (length, type, data, CRC). It does not decompress image
// data, validate pixel formats, or render anything. See VISION.md for the exact
// rules, JSON shape, and exit codes.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"sort"
)

// pngSignature is the fixed 8-byte PNG file signature.
var pngSignature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

// Chunk describes one successfully parsed PNG chunk. Field order is significant:
// the JSON output must list the keys in exactly this order.
type Chunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int    `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

// Result is the top-level JSON object written to stdout. Field order is
// significant and must match the output contract exactly.
type Result struct {
	Valid          bool     `json:"valid"`
	Size           int      `json:"size"`
	SignatureValid bool     `json:"signature_valid"`
	Chunks         []Chunk  `json:"chunks"`
	Errors         []string `json:"errors"`
}

// parseError records a malformed-ness reason together with the byte offset at
// which it was detected, so errors can be reported in offset order.
type parseError struct {
	offset int
	msg    string
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: pngdec <file>|-")
		os.Exit(1)
	}

	arg := os.Args[1]
	var data []byte
	var err error
	if arg == "-" {
		data, err = io.ReadAll(os.Stdin)
	} else {
		data, err = os.ReadFile(arg)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "pngdec: %v\n", err)
		os.Exit(1)
	}

	result, firstErr := parse(data)

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(result); err != nil {
		fmt.Fprintf(os.Stderr, "pngdec: %v\n", err)
		os.Exit(1)
	}
	os.Stdout.Write(buf.Bytes())

	if result.Valid {
		os.Exit(0)
	}
	fmt.Fprintln(os.Stderr, firstErr)
	os.Exit(2)
}

// parse decodes the chunk structure of data and returns the Result plus the
// first (lowest-offset) error message, if any.
func parse(data []byte) (Result, string) {
	size := len(data)
	chunks := []Chunk{}
	var errs []parseError

	sigValid := bytes.HasPrefix(data, pngSignature)

	if !sigValid {
		errs = append(errs, parseError{0, "offset 0: invalid PNG signature"})
	} else {
		truncated := false
		offset := 8
		for offset < size {
			// Need 8 bytes for the length and type fields.
			if size-offset < 8 {
				errs = append(errs, parseError{offset, fmt.Sprintf(
					"offset %d: unexpected end of file while reading chunk header", offset)})
				truncated = true
				break
			}

			length := int(uint32(data[offset])<<24 | uint32(data[offset+1])<<16 |
				uint32(data[offset+2])<<8 | uint32(data[offset+3]))
			typeBytes := data[offset+4 : offset+8]
			remainingAfterType := size - (offset + 8)

			// Declared length must not exceed the bytes remaining after the
			// type field. Detect this before touching the data so an absurd
			// length (e.g. 0xFFFFFFFF) is reported, never allocated.
			if length > remainingAfterType {
				errs = append(errs, parseError{offset, fmt.Sprintf(
					"offset %d: declared length %d exceeds %d bytes remaining", offset, length, remainingAfterType)})
				truncated = true
				break
			}
			// The 4 CRC bytes must be present after the data.
			if remainingAfterType-length < 4 {
				errs = append(errs, parseError{offset, fmt.Sprintf(
					"offset %d: chunk CRC is truncated", offset)})
				truncated = true
				break
			}

			dataStart := offset + 8
			dataEnd := dataStart + length
			crcStored := uint32(data[dataEnd])<<24 | uint32(data[dataEnd+1])<<16 |
				uint32(data[dataEnd+2])<<8 | uint32(data[dataEnd+3])
			crcComputed := crc32.ChecksumIEEE(data[offset+4 : dataEnd]) // type then data
			typeStr := string(typeBytes)
			crcValid := crcStored == crcComputed

			chunks = append(chunks, Chunk{
				Type:     typeStr,
				Offset:   offset,
				Length:   length,
				CRC:      fmt.Sprintf("%08x", crcStored),
				CRCValid: crcValid,
			})

			if !isFourLetters(typeBytes) {
				errs = append(errs, parseError{offset, fmt.Sprintf(
					"offset %d: chunk type %q is not four ASCII letters", offset, typeStr)})
			}
			if !crcValid {
				errs = append(errs, parseError{offset, fmt.Sprintf(
					"offset %d: CRC mismatch: stored %08x computed %08x", offset, crcStored, crcComputed)})
			}

			offset = dataEnd + 4
		}

		// Positional / whole-file rules only make sense when the stream was not
		// truncated mid-chunk; a truncation is itself the reported problem.
		if !truncated {
			if len(chunks) == 0 {
				errs = append(errs, parseError{8, "offset 8: no chunks found; expected IHDR"})
			} else {
				first := chunks[0]
				if first.Type != "IHDR" || first.Length != 13 {
					errs = append(errs, parseError{first.Offset, fmt.Sprintf(
						"offset %d: first chunk must be IHDR with length 13", first.Offset)})
				}
				last := chunks[len(chunks)-1]
				if last.Type != "IEND" || last.Length != 0 {
					errs = append(errs, parseError{last.Offset, fmt.Sprintf(
						"offset %d: last chunk must be IEND with length 0", last.Offset)})
				}
				// No bytes (i.e. further chunks) may follow IEND.
				for i, c := range chunks {
					if c.Type == "IEND" {
						if i != len(chunks)-1 {
							next := chunks[i+1]
							errs = append(errs, parseError{next.Offset, fmt.Sprintf(
								"offset %d: unexpected bytes after IEND chunk", next.Offset)})
						}
						break
					}
				}
			}
		}
	}

	sort.SliceStable(errs, func(i, j int) bool { return errs[i].offset < errs[j].offset })

	errStrings := make([]string, len(errs))
	for i, e := range errs {
		errStrings[i] = e.msg
	}

	result := Result{
		Valid:          len(errs) == 0,
		Size:           size,
		SignatureValid: sigValid,
		Chunks:         chunks,
		Errors:         errStrings,
	}

	first := ""
	if len(errStrings) > 0 {
		first = errStrings[0]
	}
	return result, first
}

// isFourLetters reports whether b is exactly four ASCII letters (A-Z or a-z).
func isFourLetters(b []byte) bool {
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
