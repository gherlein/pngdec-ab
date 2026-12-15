// Command pngdec reports the chunk structure of a PNG file as compact JSON.
//
// It is a purely structural decoder: it parses the 8-byte signature and the
// sequence of chunks (length / type / data / crc). It does not decompress image
// data, validate pixel formats, or render anything. See VISION.md.
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"sort"
)

// pngSignature is the fixed 8-byte PNG file signature.
var pngSignature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

// Chunk describes a single successfully parsed PNG chunk. The struct field
// order defines the JSON key order required by the output contract.
type Chunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int    `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

// Result is the top-level JSON object. Field order defines JSON key order.
type Result struct {
	Valid          bool     `json:"valid"`
	Size           int      `json:"size"`
	SignatureValid bool     `json:"signature_valid"`
	Chunks         []Chunk  `json:"chunks"`
	Errors         []string `json:"errors"`
}

// parseError carries an offset so errors can be ordered by where in the file
// the problem was detected.
type parseError struct {
	offset int
	msg    string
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

// decode parses the PNG container structure of data and returns the Result.
// It never allocates a buffer sized by a declared chunk length; it checks
// bounds against the bytes actually present before slicing.
func decode(data []byte) Result {
	size := len(data)
	chunks := []Chunk{}
	var errs []parseError
	add := func(offset int, msg string) { errs = append(errs, parseError{offset, msg}) }

	signatureValid := size >= 8 && bytes.Equal(data[:8], pngSignature)

	if !signatureValid {
		add(0, "invalid PNG signature")
	} else {
		pos := 8
		stopped := false
		brokeOnIEND := false
		for pos < size {
			if size-pos < 8 {
				add(pos, fmt.Sprintf("truncated chunk header: only %d byte(s) remain, need at least 8 for length and type", size-pos))
				stopped = true
				break
			}
			length := binary.BigEndian.Uint32(data[pos : pos+4])
			typeBytes := data[pos+4 : pos+8]
			// Bytes available after the type field for data plus the 4-byte CRC.
			// Compared in uint64 so an absurd declared length (e.g. 0xFFFFFFFF)
			// is detected without overflowing int or allocating a buffer.
			avail := size - (pos + 8) // >= 0: the "< 8 remaining" check already passed
			if uint64(length)+4 > uint64(avail) {
				add(pos, fmt.Sprintf("declared length %d exceeds %d byte(s) remaining", length, avail))
				stopped = true
				break
			}

			dataEnd := pos + 8 + int(length)
			end := dataEnd + 4
			stored := binary.BigEndian.Uint32(data[dataEnd:end])
			computed := crc32.ChecksumIEEE(data[pos+4 : dataEnd])
			crcValid := stored == computed
			typeStr := string(typeBytes)

			chunks = append(chunks, Chunk{
				Type:     typeStr,
				Offset:   pos,
				Length:   int(length),
				CRC:      fmt.Sprintf("%08x", stored),
				CRCValid: crcValid,
			})

			if !isFourLetters(typeBytes) {
				add(pos, fmt.Sprintf("chunk type %q is not four ASCII letters", typeStr))
			}
			if !crcValid {
				add(pos, fmt.Sprintf("crc mismatch: stored %08x, computed %08x", stored, computed))
			}

			pos = end
			if typeStr == "IEND" {
				brokeOnIEND = true
				break
			}
		}

		if !stopped {
			switch {
			case len(chunks) == 0:
				add(8, "no chunks: expected an IHDR chunk")
			default:
				first := chunks[0]
				if first.Type != "IHDR" {
					add(8, fmt.Sprintf("first chunk is %q, expected IHDR", first.Type))
				} else if first.Length != 13 {
					add(8, fmt.Sprintf("IHDR declared length is %d, expected 13", first.Length))
				}

				last := chunks[len(chunks)-1]
				if last.Type != "IEND" {
					add(size, fmt.Sprintf("last chunk is %q, expected IEND", last.Type))
				} else if last.Length != 0 {
					add(last.Offset, fmt.Sprintf("IEND declared length is %d, expected 0", last.Length))
				}

				if brokeOnIEND && pos < size {
					add(pos, fmt.Sprintf("%d byte(s) present after the IEND chunk", size-pos))
				}
			}
		}
	}

	sort.SliceStable(errs, func(i, j int) bool { return errs[i].offset < errs[j].offset })
	errStrings := []string{}
	for _, e := range errs {
		errStrings = append(errStrings, fmt.Sprintf("offset %d: %s", e.offset, e.msg))
	}

	return Result{
		Valid:          len(errStrings) == 0,
		Size:           size,
		SignatureValid: signatureValid,
		Chunks:         chunks,
		Errors:         errStrings,
	}
}

// readInput returns the bytes named by arg: stdin for "-", otherwise the file.
func readInput(arg string) ([]byte, error) {
	if arg == "-" {
		return io.ReadAll(os.Stdin)
	}
	return os.ReadFile(arg)
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintf(os.Stderr, "usage: pngdec <file>   (use - for standard input)\n")
		os.Exit(1)
	}

	data, err := readInput(os.Args[1])
	if err != nil {
		fmt.Fprintf(os.Stderr, "pngdec: %v\n", err)
		os.Exit(1)
	}

	result := decode(data)

	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(result); err != nil {
		fmt.Fprintf(os.Stderr, "pngdec: %v\n", err)
		os.Exit(1)
	}

	if result.Valid {
		os.Exit(0)
	}
	fmt.Fprintf(os.Stderr, "pngdec: %s\n", result.Errors[0])
	os.Exit(2)
}
