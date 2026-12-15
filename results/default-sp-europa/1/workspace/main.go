// Command pngdec reports the chunk structure of a PNG file as compact JSON.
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

// Report is the top-level JSON object. Field order is the JSON key order.
type Report struct {
	Valid          bool     `json:"valid"`
	Size           int      `json:"size"`
	SignatureValid bool     `json:"signature_valid"`
	Chunks         []Chunk  `json:"chunks"`
	Errors         []string `json:"errors"`
}

func (r *Report) addErr(offset int, format string, args ...any) {
	r.Errors = append(r.Errors, fmt.Sprintf("offset %d: ", offset)+fmt.Sprintf(format, args...))
}

func isLetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// Parse analyses data as a PNG container.
func Parse(data []byte) *Report {
	r := &Report{Size: len(data), Chunks: []Chunk{}, Errors: []string{}}

	if len(data) == 0 {
		r.addErr(0, "empty input: missing PNG signature")
		return r
	}
	if len(data) < len(pngSignature) {
		r.addErr(0, "input too short for PNG signature (%d bytes)", len(data))
		return r
	}
	if bytes.Equal(data[:8], pngSignature) {
		r.SignatureValid = true
	} else {
		r.addErr(0, "invalid PNG signature")
	}

	pos := 8
	sawIEND := false
	for pos < len(data) {
		start := pos
		remaining := len(data) - pos
		if remaining < 8 {
			r.addErr(start, "truncated chunk header: need 8 bytes, %d remain", remaining)
			pos = len(data)
			break
		}
		length := binary.BigEndian.Uint32(data[pos : pos+4])
		typ := data[pos+4 : pos+8]
		afterType := remaining - 8
		if uint64(length) > uint64(afterType) {
			r.addErr(start, "declared chunk length %d exceeds %d bytes remaining", length, afterType)
			pos = len(data)
			break
		}
		if afterType-int(length) < 4 {
			r.addErr(start, "truncated chunk: missing CRC (%d of 4 bytes present)", afterType-int(length))
			pos = len(data)
			break
		}
		body := data[pos+4 : pos+8+int(length)]
		stored := binary.BigEndian.Uint32(data[pos+8+int(length) : pos+12+int(length)])
		computed := crc32.ChecksumIEEE(body)
		c := Chunk{
			Type:     string(typ),
			Offset:   start,
			Length:   length,
			CRC:      fmt.Sprintf("%08x", stored),
			CRCValid: stored == computed,
		}
		first := len(r.Chunks) == 0
		r.Chunks = append(r.Chunks, c)
		pos += 12 + int(length)

		for _, b := range typ {
			if !isLetter(b) {
				r.addErr(start, "invalid chunk type %q: must be four ASCII letters", typ)
				break
			}
		}
		if !c.CRCValid {
			r.addErr(start, "CRC mismatch in %q chunk: stored %08x, computed %08x", typ, stored, computed)
		}
		if first {
			if c.Type != "IHDR" {
				r.addErr(start, "first chunk is %q, expected \"IHDR\"", typ)
			} else if length != 13 {
				r.addErr(start, "IHDR chunk length is %d, expected 13", length)
			}
		}
		if c.Type == "IEND" {
			sawIEND = true
			if length != 0 {
				r.addErr(start, "IEND chunk length is %d, expected 0", length)
			}
			if pos < len(data) {
				r.addErr(pos, "%d unexpected bytes after IEND chunk", len(data)-pos)
			}
			break
		}
	}

	if !sawIEND {
		if len(r.Chunks) == 0 {
			r.addErr(pos, "no chunks: missing IHDR and IEND")
		} else {
			r.addErr(pos, "missing IEND chunk: last chunk is %q", r.Chunks[len(r.Chunks)-1].Type)
		}
	}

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

	r := Parse(data)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(r); err != nil {
		fmt.Fprintf(stderr, "pngdec: encoding output: %v\n", err)
		return 1
	}
	if _, err := stdout.Write(buf.Bytes()); err != nil {
		fmt.Fprintf(stderr, "pngdec: writing output: %v\n", err)
		return 1
	}
	if !r.Valid {
		fmt.Fprintf(stderr, "pngdec: malformed PNG: %s\n", r.Errors[0])
		return 2
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
