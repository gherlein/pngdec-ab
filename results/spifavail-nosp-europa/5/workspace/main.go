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

func (r *report) addErr(off int, format string, args ...any) {
	r.Errors = append(r.Errors, fmt.Sprintf("offset %d: ", off)+fmt.Sprintf(format, args...))
}

func isLetters(b []byte) bool {
	for _, c := range b {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z') {
			return false
		}
	}
	return true
}

// analyze parses the PNG container structure in data.
func analyze(data []byte) report {
	r := report{Size: len(data), Chunks: []chunk{}, Errors: []string{}}
	if len(data) < len(pngSignature) {
		r.addErr(0, "file too short for PNG signature (%d bytes)", len(data))
		r.Valid = false
		return r
	}
	r.SignatureValid = bytes.Equal(data[:8], pngSignature)
	if !r.SignatureValid {
		r.addErr(0, "invalid PNG signature")
	}

	pos := 8
	truncated := false
	sawIEND := false
	for pos < len(data) {
		off := pos
		remaining := len(data) - pos
		if remaining < 8 {
			r.addErr(off, "truncated chunk header: need 8 bytes, %d remaining", remaining)
			truncated = true
			break
		}
		length := binary.BigEndian.Uint32(data[pos : pos+4])
		typ := data[pos+4 : pos+8]
		afterType := uint64(remaining - 8)
		if uint64(length) > afterType {
			r.addErr(off, "chunk length %d exceeds %d bytes remaining", length, afterType)
			truncated = true
			break
		}
		if uint64(length)+4 > afterType {
			r.addErr(off, "chunk CRC truncated: need 4 bytes, %d remaining", afterType-uint64(length))
			truncated = true
			break
		}
		dataEnd := pos + 8 + int(length)
		stored := binary.BigEndian.Uint32(data[dataEnd : dataEnd+4])
		computed := crc32.ChecksumIEEE(data[pos+4 : dataEnd])
		c := chunk{
			Type:     string(typ),
			Offset:   off,
			Length:   length,
			CRC:      fmt.Sprintf("%08x", stored),
			CRCValid: stored == computed,
		}
		r.Chunks = append(r.Chunks, c)
		if !isLetters(typ) {
			r.addErr(off, "invalid chunk type %q", typ)
		}
		if !c.CRCValid {
			r.addErr(off, "CRC mismatch: stored %08x, computed %08x", stored, computed)
		}
		if len(r.Chunks) == 1 {
			if c.Type != "IHDR" {
				r.addErr(off, "first chunk is %q, expected IHDR", typ)
			} else if length != 13 {
				r.addErr(off, "IHDR length %d, expected 13", length)
			}
		}
		pos = dataEnd + 4
		if c.Type == "IEND" {
			sawIEND = true
			if length != 0 {
				r.addErr(off, "IEND length %d, expected 0", length)
			}
			if pos < len(data) {
				r.addErr(pos, "%d trailing bytes after IEND", len(data)-pos)
			}
			break
		}
	}
	if !truncated && !sawIEND {
		if len(r.Chunks) == 0 {
			r.addErr(pos, "no chunks found")
		}
		r.addErr(pos, "missing IEND chunk")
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
	stdout.Write(append(out, '\n'))
	if !r.Valid {
		fmt.Fprintf(stderr, "pngdec: %s\n", r.Errors[0])
		return 2
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
