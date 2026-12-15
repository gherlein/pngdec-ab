// Command pngdec reports the chunk structure of a PNG file as JSON.
//
// It is a structural decoder only: it parses the 8-byte signature and the
// sequence of chunks, and never decompresses or interprets image data.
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

// Report is the top-level JSON object. Field order is the JSON key order.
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

func isASCIILetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// parse inspects the PNG container structure of data. The returned errors are
// sorted by offset, so errs[0] is the first problem in the file.
func parse(data []byte) (Report, []parseError) {
	r := Report{Size: len(data), Chunks: []Chunk{}, Errors: []string{}}
	var errs []parseError
	addErr := func(off int, format string, args ...any) {
		errs = append(errs, parseError{off, fmt.Sprintf(format, args...)})
	}

	if len(data) < len(pngSignature) || !bytes.Equal(data[:8], pngSignature) {
		if len(data) == 0 {
			addErr(0, "empty input, missing PNG signature")
		} else {
			addErr(0, "invalid PNG signature")
		}
		return finish(r, errs)
	}
	r.SignatureValid = true

	pos := 8
	broken := false // a chunk failed to parse; parsing stopped there
	sawIEND := false
	for pos < len(data) {
		remaining := len(data) - pos
		if remaining < 8 {
			addErr(pos, "truncated chunk header: %d bytes remaining, need 8", remaining)
			broken = true
			break
		}
		length := binary.BigEndian.Uint32(data[pos : pos+4])
		typ := data[pos+4 : pos+8]
		for i, b := range typ {
			if !isASCIILetter(b) {
				addErr(pos+4+i, "invalid chunk type byte 0x%02x", b)
				broken = true
				break
			}
		}
		if broken {
			break
		}
		afterType := len(data) - (pos + 8)
		// Compare as uint64 so an absurd length (e.g. 0xFFFFFFFF) is rejected
		// before anything is sliced or allocated.
		if uint64(length) > uint64(afterType) {
			addErr(pos, "chunk %s declared length %d exceeds %d bytes remaining", typ, length, afterType)
			broken = true
			break
		}
		crcOff := pos + 8 + int(length)
		if len(data)-crcOff < 4 {
			addErr(crcOff, "chunk %s truncated: missing CRC", typ)
			broken = true
			break
		}
		stored := binary.BigEndian.Uint32(data[crcOff : crcOff+4])
		computed := crc32.ChecksumIEEE(data[pos+4 : crcOff])
		c := Chunk{
			Type:     string(typ),
			Offset:   pos,
			Length:   length,
			CRC:      fmt.Sprintf("%08x", stored),
			CRCValid: stored == computed,
		}
		if !c.CRCValid {
			addErr(crcOff, "chunk %s CRC mismatch: stored %08x, computed %08x", typ, stored, computed)
		}
		r.Chunks = append(r.Chunks, c)
		pos = crcOff + 4
		if c.Type == "IEND" {
			sawIEND = true
			break
		}
	}

	if len(r.Chunks) > 0 {
		first := r.Chunks[0]
		if first.Type != "IHDR" {
			addErr(first.Offset, "first chunk is %s, expected IHDR", first.Type)
		} else if first.Length != 13 {
			addErr(first.Offset, "IHDR declared length %d, expected 13", first.Length)
		}
	} else if !broken {
		addErr(8, "no chunks: missing IHDR")
	}

	if sawIEND {
		last := r.Chunks[len(r.Chunks)-1]
		if last.Length != 0 {
			addErr(last.Offset, "IEND declared length %d, expected 0", last.Length)
		}
		if pos < len(data) {
			addErr(pos, "%d bytes of trailing data after IEND", len(data)-pos)
		}
	} else if !broken && len(r.Chunks) > 0 {
		addErr(len(data), "missing IEND chunk")
	}

	return finish(r, errs)
}

func finish(r Report, errs []parseError) (Report, []parseError) {
	sort.SliceStable(errs, func(i, j int) bool { return errs[i].offset < errs[j].offset })
	for _, e := range errs {
		r.Errors = append(r.Errors, fmt.Sprintf("offset %d: %s", e.offset, e.msg))
	}
	r.Valid = len(errs) == 0
	return r, errs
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

	report, errs := parse(data)
	out, err := json.Marshal(report)
	if err != nil {
		fmt.Fprintf(stderr, "pngdec: %v\n", err)
		return 1
	}
	if _, err := stdout.Write(append(out, '\n')); err != nil {
		fmt.Fprintf(stderr, "pngdec: %v\n", err)
		return 1
	}
	if !report.Valid {
		fmt.Fprintf(stderr, "pngdec: malformed PNG: offset %d: %s\n", errs[0].offset, errs[0].msg)
		return 2
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
