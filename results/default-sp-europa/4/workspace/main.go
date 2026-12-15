// Command pngdec reports the chunk structure of a PNG file as compact JSON.
//
// It is a structural decoder only: it parses the 8-byte signature and the
// sequence of length/type/data/CRC chunks, and never decompresses image data.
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

type chunk struct {
	Type     string `json:"type"`
	Offset   int64  `json:"offset"`
	Length   uint32 `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type report struct {
	Valid          bool     `json:"valid"`
	Size           int64    `json:"size"`
	SignatureValid bool     `json:"signature_valid"`
	Chunks         []chunk  `json:"chunks"`
	Errors         []string `json:"errors"`
}

type problem struct {
	offset int64
	msg    string
}

func isLetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// analyze parses the PNG container structure of data. It returns the report
// and the list of problems found, ordered by byte offset.
func analyze(data []byte) (report, []problem) {
	size := int64(len(data))
	r := report{Size: size, Chunks: []chunk{}, Errors: []string{}}
	var probs []problem
	add := func(off int64, format string, args ...any) {
		probs = append(probs, problem{off, fmt.Sprintf(format, args...)})
	}

	if size < 8 {
		add(0, "file too short for PNG signature (%d bytes, need 8)", size)
		return finish(r, probs)
	}
	r.SignatureValid = bytes.Equal(data[:8], pngSignature)
	if !r.SignatureValid {
		add(0, "invalid PNG signature")
	}

	// Chunks are parsed from offset 8 even when the signature is wrong, so the
	// report still shows whatever structure is present.
	pos := int64(8)
	sawIEND := false
	parseFailed := false
	for pos < size {
		start := pos
		remaining := size - pos
		if remaining < 8 {
			add(start, "truncated chunk header: %d bytes remain, need 8 for length and type", remaining)
			parseFailed = true
			break
		}
		length := binary.BigEndian.Uint32(data[pos : pos+4])
		typ := data[pos+4 : pos+8]
		afterType := remaining - 8
		// Compare in int64 before touching data, so an absurd declared length
		// such as 0xFFFFFFFF is reported without any allocation or slicing.
		if int64(length) > afterType {
			add(start, "chunk %q declared length %d exceeds %d bytes remaining after type field", typ, length, afterType)
			parseFailed = true
			break
		}
		if afterType-int64(length) < 4 {
			add(start, "chunk %q CRC truncated: %d of 4 CRC bytes present", typ, afterType-int64(length))
			parseFailed = true
			break
		}
		dataEnd := pos + 8 + int64(length)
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

		for _, b := range typ {
			if !isLetter(b) {
				add(start, "invalid chunk type %q: must be four ASCII letters", typ)
				break
			}
		}
		if !c.CRCValid {
			add(start, "CRC mismatch in %q chunk: stored %08x, computed %08x", typ, stored, computed)
		}
		if len(r.Chunks) == 1 {
			if c.Type != "IHDR" {
				add(start, "first chunk is %q, expected IHDR", typ)
			} else if length != 13 {
				add(start, "IHDR chunk length is %d, expected 13", length)
			}
		}
		pos = dataEnd + 4
		if c.Type == "IEND" {
			sawIEND = true
			if length != 0 {
				add(start, "IEND chunk length is %d, expected 0", length)
			}
			if pos < size {
				add(pos, "%d trailing bytes after IEND chunk", size-pos)
			}
			break
		}
	}

	if !parseFailed {
		if len(r.Chunks) == 0 {
			add(8, "no chunks: expected IHDR at offset 8")
		}
		if !sawIEND {
			add(pos, "missing IEND chunk: file ends without IEND")
		}
	}
	return finish(r, probs)
}

func finish(r report, probs []problem) (report, []problem) {
	sort.SliceStable(probs, func(i, j int) bool { return probs[i].offset < probs[j].offset })
	for _, p := range probs {
		r.Errors = append(r.Errors, fmt.Sprintf("offset %d: %s", p.offset, p.msg))
	}
	r.Valid = len(probs) == 0
	return r, probs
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

	r, probs := analyze(data)
	out, err := json.Marshal(r)
	if err != nil {
		fmt.Fprintf(stderr, "pngdec: encoding output: %v\n", err)
		return 1
	}
	out = append(out, '\n')
	if _, err := stdout.Write(out); err != nil {
		fmt.Fprintf(stderr, "pngdec: writing output: %v\n", err)
		return 1
	}
	if !r.Valid {
		fmt.Fprintf(stderr, "pngdec: malformed PNG: offset %d: %s\n", probs[0].offset, probs[0].msg)
		return 2
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
