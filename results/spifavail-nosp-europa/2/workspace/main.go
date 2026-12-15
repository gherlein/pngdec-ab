// Command pngdec reports the chunk structure of a PNG file as JSON.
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

type chunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   uint32 `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type report struct {
	Valid          bool     `json:"valid"`
	Size           int      `json:"size"`
	SignatureValid bool     `json:"signature_valid"`
	Chunks         []chunk  `json:"chunks"`
	Errors         []string `json:"errors"`
}

func (r *report) errorf(offset int, format string, args ...any) {
	r.Errors = append(r.Errors, fmt.Sprintf("offset %d: ", offset)+fmt.Sprintf(format, args...))
}

func isLetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// parse inspects the PNG container structure of data.
func parse(data []byte) *report {
	r := &report{Size: len(data), Chunks: []chunk{}, Errors: []string{}}
	n := len(data)

	if n < len(pngSignature) {
		r.errorf(0, "file too short for PNG signature (%d bytes)", n)
		return r
	}
	r.SignatureValid = bytes.Equal(data[:8], pngSignature)
	if !r.SignatureValid {
		r.errorf(0, "invalid PNG signature")
	}

	pos := 8
	sawIEND := false
	for pos < n {
		start := pos
		if n-pos < 8 {
			r.errorf(start, "truncated chunk header: %d bytes remaining, need 8", n-pos)
			return r
		}
		length := binary.BigEndian.Uint32(data[pos : pos+4])
		typ := data[pos+4 : pos+8]
		remaining := uint64(n - (pos + 8))
		if uint64(length) > remaining {
			r.errorf(start, "chunk length %d exceeds %d bytes remaining", length, remaining)
			return r
		}
		if uint64(length)+4 > remaining {
			r.errorf(start, "chunk CRC truncated: %d bytes remaining after data, need 4", remaining-uint64(length))
			return r
		}
		dataEnd := pos + 8 + int(length)
		stored := binary.BigEndian.Uint32(data[dataEnd : dataEnd+4])
		computed := crc32.ChecksumIEEE(data[pos+4 : dataEnd])
		c := chunk{
			Type:     string(typ),
			Offset:   start,
			Length:   length,
			CRC:      fmt.Sprintf("%08x", stored),
			CRCValid: stored == computed,
		}
		r.Chunks = append(r.Chunks, c)
		pos = dataEnd + 4

		if !(isLetter(typ[0]) && isLetter(typ[1]) && isLetter(typ[2]) && isLetter(typ[3])) {
			r.errorf(start, "invalid chunk type %q", typ)
		}
		if !c.CRCValid {
			r.errorf(start, "CRC mismatch for %s chunk: stored %08x, computed %08x", c.Type, stored, computed)
		}
		if len(r.Chunks) == 1 {
			if c.Type != "IHDR" {
				r.errorf(start, "first chunk is %q, expected IHDR", c.Type)
			} else if length != 13 {
				r.errorf(start, "IHDR length %d, expected 13", length)
			}
		}
		if c.Type == "IEND" {
			sawIEND = true
			if length != 0 {
				r.errorf(start, "IEND length %d, expected 0", length)
			}
			if pos < n {
				r.errorf(pos, "%d bytes of trailing data after IEND", n-pos)
			}
			break
		}
	}

	if len(r.Chunks) == 0 {
		r.errorf(pos, "no chunks: missing IHDR")
	} else if !sawIEND {
		r.errorf(pos, "missing IEND chunk")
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

	r := parse(data)
	out, err := json.Marshal(r)
	if err != nil {
		fmt.Fprintf(stderr, "pngdec: %v\n", err)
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
