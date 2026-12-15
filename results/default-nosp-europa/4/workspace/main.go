// Command pngdec reports the chunk structure of a PNG file as compact JSON.
//
// Usage:
//
//	pngdec <file>   read the named file
//	pngdec -        read the whole of standard input
//
// Exit codes: 0 well-formed, 2 malformed (JSON still on stdout, diagnostic on
// stderr), 1 usage or I/O error (nothing on stdout).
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

// Chunk describes one successfully parsed chunk. Field order is the JSON key order.
type Chunk struct {
	Type     string `json:"type"`
	Offset   int64  `json:"offset"`
	Length   uint32 `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

// Report is the top-level JSON object. Field order is the JSON key order.
type Report struct {
	Valid          bool     `json:"valid"`
	Size           int64    `json:"size"`
	SignatureValid bool     `json:"signature_valid"`
	Chunks         []Chunk  `json:"chunks"`
	Errors         []string `json:"errors"`
}

func (r *Report) addError(offset int64, format string, args ...any) {
	r.Errors = append(r.Errors, fmt.Sprintf("offset %d: ", offset)+fmt.Sprintf(format, args...))
}

func isASCIILetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// Analyze parses the PNG container structure in data.
func Analyze(data []byte) Report {
	r := Report{
		Size:   int64(len(data)),
		Chunks: []Chunk{},
		Errors: []string{},
	}
	size := int64(len(data))

	if size == 0 {
		r.addError(0, "empty input: missing PNG signature")
		return r
	}
	if size < int64(len(pngSignature)) {
		r.addError(0, "input too short (%d bytes) for 8-byte PNG signature", size)
		return r
	}
	r.SignatureValid = bytes.Equal(data[:8], pngSignature)
	if !r.SignatureValid {
		r.addError(0, "invalid PNG signature % x", data[:8])
	}

	pos := int64(8)
	parseFailed := false
	sawIEND := false
	for pos < size {
		start := pos
		remaining := size - pos
		if remaining < 8 {
			r.addError(start, "truncated chunk header: need 8 bytes for length and type, have %d", remaining)
			parseFailed = true
			break
		}
		length := binary.BigEndian.Uint32(data[pos : pos+4])
		typ := data[pos+4 : pos+8]
		for _, b := range typ {
			if !isASCIILetter(b) {
				r.addError(start, "chunk type at offset %d is not four ASCII letters: %q", start+4, string(typ))
				parseFailed = true
				break
			}
		}
		if parseFailed {
			break
		}
		dataStart := pos + 8
		afterType := size - dataStart
		if int64(length) > afterType {
			r.addError(start, "chunk %s declared length %d exceeds %d bytes remaining after type field", typ, length, afterType)
			parseFailed = true
			break
		}
		crcStart := dataStart + int64(length)
		if size-crcStart < 4 {
			r.addError(start, "chunk %s truncated: CRC at offset %d needs 4 bytes, have %d", typ, crcStart, size-crcStart)
			parseFailed = true
			break
		}
		stored := binary.BigEndian.Uint32(data[crcStart : crcStart+4])
		computed := crc32.ChecksumIEEE(data[pos+4 : crcStart])
		c := Chunk{
			Type:     string(typ),
			Offset:   start,
			Length:   length,
			CRC:      fmt.Sprintf("%08x", stored),
			CRCValid: stored == computed,
		}
		r.Chunks = append(r.Chunks, c)

		if len(r.Chunks) == 1 {
			if c.Type != "IHDR" {
				r.addError(start, "first chunk is %s, expected IHDR", c.Type)
			} else if length != 13 {
				r.addError(start, "IHDR declared length %d, expected 13", length)
			}
		}
		if !c.CRCValid {
			r.addError(start, "chunk %s CRC mismatch at offset %d: stored %08x, computed %08x", c.Type, crcStart, stored, computed)
		}
		pos = crcStart + 4

		if c.Type == "IEND" {
			sawIEND = true
			if length != 0 {
				r.addError(start, "IEND declared length %d, expected 0", length)
			}
			if pos < size {
				r.addError(pos, "%d trailing bytes after IEND chunk", size-pos)
			}
			break
		}
	}

	if !parseFailed && !sawIEND {
		if len(r.Chunks) == 0 {
			r.addError(pos, "no chunks: expected IHDR")
		}
		r.addError(pos, "missing IEND chunk at end of input")
	}

	r.Valid = len(r.Errors) == 0
	return r
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, "usage: pngdec <file|->")
		return 1
	}
	var (
		data []byte
		err  error
	)
	if args[0] == "-" {
		data, err = io.ReadAll(stdin)
	} else {
		data, err = os.ReadFile(args[0])
	}
	if err != nil {
		fmt.Fprintf(stderr, "pngdec: %v\n", err)
		return 1
	}

	rep := Analyze(data)
	out, err := json.Marshal(rep)
	if err != nil {
		fmt.Fprintf(stderr, "pngdec: encoding JSON: %v\n", err)
		return 1
	}
	out = append(out, '\n')
	if _, err := stdout.Write(out); err != nil {
		fmt.Fprintf(stderr, "pngdec: writing output: %v\n", err)
		return 1
	}
	if rep.Valid {
		return 0
	}
	fmt.Fprintf(stderr, "pngdec: malformed PNG: %s\n", rep.Errors[0])
	for _, e := range rep.Errors[1:] {
		fmt.Fprintf(stderr, "pngdec: also: %s\n", e)
	}
	return 2
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
