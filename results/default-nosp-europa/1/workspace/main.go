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
	"sort"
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

// Report is the top-level output object. Field order is the JSON key order.
type Report struct {
	Valid          bool     `json:"valid"`
	Size           int      `json:"size"`
	SignatureValid bool     `json:"signature_valid"`
	Chunks         []Chunk  `json:"chunks"`
	Errors         []string `json:"errors"`
}

type parseError struct {
	offset int
	msg    string
}

type errorList []parseError

func (l *errorList) add(off int, format string, a ...any) {
	*l = append(*l, parseError{off, fmt.Sprintf(format, a...)})
}

func isASCIILetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// analyze parses the PNG container structure in data.
func analyze(data []byte) Report {
	r := Report{Size: len(data), Chunks: []Chunk{}, Errors: []string{}}
	var errs errorList

	switch {
	case len(data) == 0:
		errs.add(0, "empty input; missing PNG signature")
	case len(data) < len(pngSignature):
		errs.add(0, "input too short for PNG signature (%d bytes)", len(data))
	case !bytes.Equal(data[:8], pngSignature):
		errs.add(0, "invalid PNG signature")
	default:
		r.SignatureValid = true
	}

	// Even with a bad signature, report whatever chunk structure follows it so
	// the output is as informative as possible.
	if len(data) >= len(pngSignature) {
		r.Chunks = parseChunks(data, &errs)
	}

	sort.SliceStable(errs, func(i, j int) bool { return errs[i].offset < errs[j].offset })
	for _, e := range errs {
		r.Errors = append(r.Errors, fmt.Sprintf("offset %d: %s", e.offset, e.msg))
	}
	r.Valid = len(r.Errors) == 0
	return r
}

// parseChunks walks the chunk sequence starting at offset 8.
func parseChunks(data []byte, errs *errorList) []Chunk {
	chunks := []Chunk{}
	pos := 8

	for pos < len(data) {
		start := pos
		remaining := len(data) - pos
		if remaining < 8 {
			errs.add(start, "truncated chunk header: need 8 bytes for length and type, %d remaining", remaining)
			return chunks
		}
		length := binary.BigEndian.Uint32(data[pos : pos+4])
		typ := data[pos+4 : pos+8]
		for _, b := range typ {
			if !isASCIILetter(b) {
				errs.add(start, "invalid chunk type %q: must be four ASCII letters", typ)
				return chunks
			}
		}
		afterType := pos + 8
		left := uint64(len(data) - afterType)
		if uint64(length) > left {
			errs.add(start, "chunk %s declared length %d exceeds %d bytes remaining", typ, length, left)
			return chunks
		}
		dataEnd := afterType + int(length)
		if len(data)-dataEnd < 4 {
			errs.add(start, "chunk %s truncated: missing CRC (%d of 4 bytes present)", typ, len(data)-dataEnd)
			return chunks
		}
		stored := binary.BigEndian.Uint32(data[dataEnd : dataEnd+4])
		computed := crc32.ChecksumIEEE(data[pos+4 : dataEnd])
		c := Chunk{
			Type:     string(typ),
			Offset:   start,
			Length:   length,
			CRC:      fmt.Sprintf("%08x", stored),
			CRCValid: stored == computed,
		}
		if !c.CRCValid {
			errs.add(start, "chunk %s CRC mismatch: stored %08x, computed %08x", typ, stored, computed)
		}
		if len(chunks) == 0 {
			if c.Type != "IHDR" {
				errs.add(start, "first chunk is %s, expected IHDR", c.Type)
			} else if length != 13 {
				errs.add(start, "IHDR declared length %d, expected 13", length)
			}
		}
		chunks = append(chunks, c)
		pos = dataEnd + 4

		if c.Type == "IEND" {
			if length != 0 {
				errs.add(start, "IEND declared length %d, expected 0", length)
			}
			if pos < len(data) {
				errs.add(pos, "%d trailing bytes after IEND chunk", len(data)-pos)
			}
			return chunks
		}
	}

	// Reached end of input cleanly without seeing IEND.
	if len(chunks) == 0 {
		errs.add(pos, "no chunks after signature; expected IHDR")
	}
	errs.add(pos, "missing IEND chunk at end of input")
	return chunks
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

	r := analyze(data)
	out, err := json.Marshal(r)
	if err != nil {
		fmt.Fprintf(stderr, "pngdec: %v\n", err)
		return 1
	}
	out = append(out, '\n')
	if _, err := stdout.Write(out); err != nil {
		fmt.Fprintf(stderr, "pngdec: %v\n", err)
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
