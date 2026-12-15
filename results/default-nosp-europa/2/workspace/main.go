// Command pngdec reports the chunk structure of a PNG file as JSON.
package main

import (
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
	Offset   int    `json:"offset"`
	Length   uint64 `json:"length"`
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

type problem struct {
	offset int
	msg    string
}

func isLetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// analyze parses the PNG container structure in data. It never allocates
// based on a declared chunk length; it only slices the input.
func analyze(data []byte) report {
	r := report{Size: len(data), Chunks: []chunk{}, Errors: []string{}}
	var probs []problem
	add := func(off int, format string, args ...any) {
		probs = append(probs, problem{off, fmt.Sprintf(format, args...)})
	}

	switch {
	case len(data) < 8:
		add(0, "file too short for PNG signature (%d bytes)", len(data))
	case string(data[:8]) == string(pngSignature):
		r.SignatureValid = true
	default:
		add(0, "invalid PNG signature")
	}

	// Even with a bad signature, keep parsing chunks from offset 8 so the
	// report shows as much structure as possible.
	parseFailed := len(data) < 8
	sawIEND := false
	pos := 8
	for !parseFailed && pos < len(data) {
		start := pos
		remaining := len(data) - pos
		if remaining < 8 {
			add(start, "truncated chunk header: need 8 bytes for length and type, have %d", remaining)
			parseFailed = true
			break
		}
		length := uint64(binary.BigEndian.Uint32(data[pos : pos+4]))
		typ := data[pos+4 : pos+8]
		if !(isLetter(typ[0]) && isLetter(typ[1]) && isLetter(typ[2]) && isLetter(typ[3])) {
			add(start+4, "invalid chunk type bytes %q (must be four ASCII letters)", string(typ))
			parseFailed = true
			break
		}
		afterType := uint64(len(data) - (pos + 8))
		if length > afterType {
			add(start, "chunk %s declared length %d exceeds %d bytes remaining", string(typ), length, afterType)
			parseFailed = true
			break
		}
		crcOff := pos + 8 + int(length)
		if len(data)-crcOff < 4 {
			add(crcOff, "chunk %s truncated: missing CRC (%d of 4 bytes present)", string(typ), len(data)-crcOff)
			parseFailed = true
			break
		}
		stored := binary.BigEndian.Uint32(data[crcOff : crcOff+4])
		computed := crc32.ChecksumIEEE(data[pos+4 : crcOff])
		c := chunk{
			Type:     string(typ),
			Offset:   start,
			Length:   length,
			CRC:      fmt.Sprintf("%08x", stored),
			CRCValid: stored == computed,
		}
		if !c.CRCValid {
			add(crcOff, "chunk %s CRC mismatch: stored %08x, computed %08x", c.Type, stored, computed)
		}
		if len(r.Chunks) == 0 {
			if c.Type != "IHDR" {
				add(start, "first chunk is %s, expected IHDR", c.Type)
			} else if length != 13 {
				add(start, "IHDR declared length %d, expected 13", length)
			}
		}
		r.Chunks = append(r.Chunks, c)
		pos = crcOff + 4
		if c.Type == "IEND" {
			sawIEND = true
			if length != 0 {
				add(start, "IEND declared length %d, expected 0", length)
			}
			if pos < len(data) {
				add(pos, "%d trailing bytes after IEND chunk", len(data)-pos)
			}
			break
		}
	}

	if !parseFailed && !sawIEND {
		if len(r.Chunks) == 0 {
			add(pos, "no chunks: missing IHDR and IEND")
		} else {
			add(pos, "missing IEND chunk at end of file")
		}
	}

	sort.SliceStable(probs, func(i, j int) bool { return probs[i].offset < probs[j].offset })
	for _, p := range probs {
		r.Errors = append(r.Errors, fmt.Sprintf("offset %d: %s", p.offset, p.msg))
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
	r := analyze(data)
	out, err := json.Marshal(r)
	if err != nil {
		fmt.Fprintf(stderr, "pngdec: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "%s\n", out)
	if !r.Valid {
		fmt.Fprintf(stderr, "pngdec: malformed PNG: %s\n", r.Errors[0])
		return 2
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
