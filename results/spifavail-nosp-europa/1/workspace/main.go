// Command pngdec reports the chunk structure of a PNG file as compact JSON.
//
// Usage:
//
//	pngdec <file>   read the named file
//	pngdec -        read all of standard input
//
// Exit codes: 0 well-formed, 2 malformed (JSON on stdout, diagnostic on stderr),
// 1 usage or I/O error (nothing on stdout).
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

var pngSignature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

// Chunk describes one successfully parsed chunk. Field order is the JSON key order.
type Chunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   uint32 `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

// Report is the JSON document written to stdout. Field order is the key order.
type Report struct {
	Valid          bool     `json:"valid"`
	Size           int      `json:"size"`
	SignatureValid bool     `json:"signature_valid"`
	Chunks         []Chunk  `json:"chunks"`
	Errors         []string `json:"errors"`
}

func (r *Report) addError(offset int, format string, args ...any) {
	r.Errors = append(r.Errors, fmt.Sprintf("offset %d: ", offset)+fmt.Sprintf(format, args...))
}

func isASCIILetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// Analyze parses the PNG container structure of data.
func Analyze(data []byte) Report {
	r := Report{Size: len(data), Chunks: []Chunk{}, Errors: []string{}}

	if len(data) < len(pngSignature) {
		r.addError(0, "file too short for PNG signature (%d bytes)", len(data))
		return r.finish()
	}
	r.SignatureValid = bytes.Equal(data[:8], pngSignature)
	if !r.SignatureValid {
		r.addError(0, "invalid PNG signature")
	}

	pos := 8
	parseFailed := false
	sawIEND := false
	for pos < len(data) {
		remaining := len(data) - pos
		if remaining < 8 {
			r.addError(pos, "truncated chunk header: %d bytes remain, need 8", remaining)
			parseFailed = true
			break
		}
		length := binary.BigEndian.Uint32(data[pos : pos+4])
		typ := data[pos+4 : pos+8]
		afterType := remaining - 8
		if uint64(length) > uint64(afterType) {
			r.addError(pos, "declared chunk length %d exceeds %d bytes remaining", length, afterType)
			parseFailed = true
			break
		}
		if uint64(afterType)-uint64(length) < 4 {
			r.addError(pos, "chunk CRC missing: %d of 4 bytes present", uint64(afterType)-uint64(length))
			parseFailed = true
			break
		}
		if !(isASCIILetter(typ[0]) && isASCIILetter(typ[1]) && isASCIILetter(typ[2]) && isASCIILetter(typ[3])) {
			r.addError(pos, "invalid chunk type %q: must be four ASCII letters", typ)
			parseFailed = true
			break
		}
		dataEnd := pos + 8 + int(length)
		stored := binary.BigEndian.Uint32(data[dataEnd : dataEnd+4])
		computed := crc32.ChecksumIEEE(data[pos+4 : dataEnd])
		c := Chunk{
			Type:     string(typ),
			Offset:   pos,
			Length:   length,
			CRC:      fmt.Sprintf("%08x", stored),
			CRCValid: stored == computed,
		}
		if len(r.Chunks) == 0 && (c.Type != "IHDR" || c.Length != 13) {
			r.addError(pos, "first chunk must be IHDR with length 13, got %s with length %d", c.Type, c.Length)
		}
		if !c.CRCValid {
			r.addError(pos, "CRC mismatch for %s chunk: stored %08x, computed %08x", c.Type, stored, computed)
		}
		if c.Type == "IEND" && c.Length != 0 {
			r.addError(pos, "IEND chunk must have length 0, got %d", c.Length)
		}
		r.Chunks = append(r.Chunks, c)
		pos = dataEnd + 4
		if c.Type == "IEND" {
			sawIEND = true
			break
		}
	}

	switch {
	case parseFailed:
	case sawIEND:
		if pos < len(data) {
			r.addError(pos, "%d unexpected bytes after IEND chunk", len(data)-pos)
		}
	case len(r.Chunks) == 0:
		r.addError(pos, "no chunks: missing IHDR and IEND")
	default:
		r.addError(pos, "missing IEND chunk: last chunk is %s", r.Chunks[len(r.Chunks)-1].Type)
	}
	return r.finish()
}

func (r Report) finish() Report {
	r.Valid = len(r.Errors) == 0
	return r
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, "usage: pngdec <file|->")
		return 1
	}
	var data []byte
	var err error
	if args[0] == "-" {
		data, err = io.ReadAll(stdin)
	} else {
		data, err = os.ReadFile(args[0])
	}
	if err != nil {
		fmt.Fprintf(stderr, "pngdec: %v\n", err)
		return 1
	}

	r := Analyze(data)
	out, err := json.Marshal(r)
	if err != nil {
		fmt.Fprintf(stderr, "pngdec: encoding output: %v\n", err)
		return 1
	}
	stdout.Write(append(out, '\n'))
	if !r.Valid {
		fmt.Fprintf(stderr, "pngdec: malformed PNG: %s\n", r.Errors[0])
		return 2
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
