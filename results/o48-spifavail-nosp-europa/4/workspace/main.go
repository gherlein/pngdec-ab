// Command pngdec reports the chunk structure of a PNG file as JSON.
//
// It is a *structural* decoder: it parses the PNG container (the 8-byte
// signature and the sequence of chunks). It does not decompress image data,
// validate pixel formats, or render anything. See VISION.md for the exact
// contract this implements.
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

// signature is the 8-byte PNG file signature.
var signature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

// chunkOut is one element of the "chunks" array. Field order fixes JSON key
// order; do not reorder.
type chunkOut struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int    `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

// output is the top-level JSON object. Field order fixes JSON key order; do
// not reorder.
type output struct {
	Valid          bool       `json:"valid"`
	Size           int        `json:"size"`
	SignatureValid bool       `json:"signature_valid"`
	Chunks         []chunkOut `json:"chunks"`
	Errors         []string   `json:"errors"`
}

// errItem is an error paired with the byte offset where it was detected.
type errItem struct {
	offset int
	text   string
}

// isLetter reports whether b is an ASCII letter (A-Z or a-z).
func isLetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// parse decodes the chunk structure of data. It returns the chunks parsed
// successfully (in file order), the errors detected (each tagged with the
// offset where it was found), and whether the file is well-formed.
//
// A chunk is "parsed successfully" when its length, type, data, and CRC bytes
// are all present and its type is four ASCII letters. Such a chunk is included
// in chunks even if its stored CRC does not match (that is a validity error,
// not a parse failure). A structural failure (truncation, an over-long
// declared length, or a non-letter type) stops parsing; a CRC mismatch does
// not.
func parse(data []byte) (chunks []chunkOut, errs []errItem, valid bool) {
	chunks = []chunkOut{}
	size := len(data)

	if !(size >= 8 && bytes.Equal(data[:8], signature)) {
		errs = append(errs, errItem{0, "invalid PNG signature"})
		return chunks, errs, false
	}

	pos := 8
	structuralStop := false
	sawIEND := false
	iendLen := 0
	iendOffset := 0

	for pos < size {
		chunkOffset := pos

		// length field (4 bytes)
		if pos+4 > size {
			errs = append(errs, errItem{pos, "unexpected end of data while reading chunk length"})
			structuralStop = true
			break
		}
		length := int64(data[pos])<<24 | int64(data[pos+1])<<16 | int64(data[pos+2])<<8 | int64(data[pos+3])

		// type field (4 bytes)
		if pos+8 > size {
			errs = append(errs, errItem{pos, "unexpected end of data while reading chunk type"})
			structuralStop = true
			break
		}
		typeBytes := data[pos+4 : pos+8]
		lettersOK := true
		for _, b := range typeBytes {
			if !isLetter(b) {
				lettersOK = false
				break
			}
		}
		if !lettersOK {
			errs = append(errs, errItem{pos, "chunk type is not four ASCII letters"})
			structuralStop = true
			break
		}
		typeStr := string(typeBytes)

		// data (length bytes) + crc (4 bytes). Use int64 throughout so an
		// absurd declared length (e.g. 0xFFFFFFFF) cannot overflow or cause an
		// allocation: we only ever slice bytes that are actually present.
		need := int64(pos) + 8 + length + 4
		if need > int64(size) {
			errs = append(errs, errItem{pos, fmt.Sprintf("chunk %q declared length %d exceeds remaining bytes", typeStr, length)})
			structuralStop = true
			break
		}

		dataEnd := pos + 8 + int(length)
		storedCRC := uint32(data[dataEnd])<<24 | uint32(data[dataEnd+1])<<16 | uint32(data[dataEnd+2])<<8 | uint32(data[dataEnd+3])
		computed := crc32.ChecksumIEEE(data[pos+4 : dataEnd]) // over type then data
		crcValid := storedCRC == computed

		chunks = append(chunks, chunkOut{
			Type:     typeStr,
			Offset:   chunkOffset,
			Length:   int(length),
			CRC:      fmt.Sprintf("%08x", storedCRC),
			CRCValid: crcValid,
		})
		if !crcValid {
			errs = append(errs, errItem{chunkOffset, fmt.Sprintf("chunk %q CRC mismatch: stored %08x, computed %08x", typeStr, storedCRC, computed)})
		}

		pos = dataEnd + 4

		if typeStr == "IEND" {
			sawIEND = true
			iendLen = int(length)
			iendOffset = chunkOffset
			if pos < size {
				errs = append(errs, errItem{pos, "unexpected bytes after IEND chunk"})
				structuralStop = true
			}
			break
		}
	}

	// Ordering rules are only meaningful when the chunk sequence parsed
	// cleanly to a natural stopping point. A structural failure already tells
	// the whole story, so don't pile on.
	if !structuralStop {
		// Rule 5: first chunk is IHDR with declared length exactly 13.
		if len(chunks) == 0 {
			errs = append(errs, errItem{8, "missing IHDR chunk"})
		} else if c := chunks[0]; c.Type != "IHDR" {
			errs = append(errs, errItem{c.Offset, fmt.Sprintf("first chunk is %q, expected IHDR", c.Type)})
		} else if c.Length != 13 {
			errs = append(errs, errItem{c.Offset, fmt.Sprintf("IHDR declared length is %d, expected 13", c.Length)})
		}

		// Rule 6: last chunk is IEND with declared length exactly 0.
		if !sawIEND {
			errs = append(errs, errItem{size, "missing IEND chunk"})
		} else if iendLen != 0 {
			errs = append(errs, errItem{iendOffset, fmt.Sprintf("IEND declared length is %d, expected 0", iendLen)})
		}
	}

	return chunks, errs, len(errs) == 0
}

func main() {
	args := os.Args[1:]
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "pngdec: exactly one argument required: pngdec <file>|-")
		os.Exit(1)
	}

	var (
		data []byte
		err  error
	)
	if args[0] == "-" {
		data, err = io.ReadAll(os.Stdin)
	} else {
		data, err = os.ReadFile(args[0])
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "pngdec: %v\n", err)
		os.Exit(1)
	}

	chunks, errs, valid := parse(data)

	// Present errors in file order so errors[0] is the first problem.
	sort.SliceStable(errs, func(i, j int) bool { return errs[i].offset < errs[j].offset })
	errStrings := make([]string, len(errs))
	for i, e := range errs {
		errStrings[i] = fmt.Sprintf("offset %d: %s", e.offset, e.text)
	}

	out := output{
		Valid:          valid,
		Size:           len(data),
		SignatureValid: len(data) >= 8 && bytes.Equal(data[:8], signature),
		Chunks:         chunks,
		Errors:         errStrings,
	}

	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		fmt.Fprintf(os.Stderr, "pngdec: %v\n", err)
		os.Exit(1)
	}

	if valid {
		os.Exit(0)
	}
	fmt.Fprintf(os.Stderr, "pngdec: malformed PNG: %s\n", errStrings[0])
	os.Exit(2)
}
