// Command pngdec reports the chunk structure of a PNG file as JSON.
package main

import (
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

func (r *report) addError(off int64, format string, args ...any) {
	r.Errors = append(r.Errors, fmt.Sprintf("offset %d: ", off)+fmt.Sprintf(format, args...))
}

func isLetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// parse analyses data as a PNG container and returns the report.
func parse(data []byte) *report {
	r := &report{Size: int64(len(data)), Chunks: []chunk{}, Errors: []string{}}
	size := int64(len(data))

	if len(data) == 0 {
		r.addError(0, "empty input: missing PNG signature")
		return r
	}
	if len(data) < len(pngSignature) {
		r.addError(0, "input too short for PNG signature (%d bytes)", len(data))
		return r
	}
	r.SignatureValid = true
	for i, b := range pngSignature {
		if data[i] != b {
			r.SignatureValid = false
			break
		}
	}
	if !r.SignatureValid {
		r.addError(0, "invalid PNG signature")
	}

	off := int64(len(pngSignature))
	sawIEND := false
	for off < size {
		remaining := size - off
		if remaining < 8 {
			r.addError(off, "truncated chunk header: need 8 bytes, %d remaining", remaining)
			return finish(r)
		}
		length := binary.BigEndian.Uint32(data[off : off+4])
		typ := data[off+4 : off+8]
		for _, b := range typ {
			if !isLetter(b) {
				r.addError(off+4, "invalid chunk type bytes %q", string(typ))
				return finish(r)
			}
		}
		afterType := size - (off + 8)
		if int64(length) > afterType {
			r.addError(off, "chunk %s declared length %d exceeds %d bytes remaining", typ, length, afterType)
			return finish(r)
		}
		crcOff := off + 8 + int64(length)
		if size-crcOff < 4 {
			r.addError(crcOff, "chunk %s truncated: missing CRC (%d of 4 bytes present)", typ, size-crcOff)
			return finish(r)
		}
		stored := binary.BigEndian.Uint32(data[crcOff : crcOff+4])
		computed := crc32.ChecksumIEEE(data[off+4 : crcOff])
		c := chunk{
			Type:     string(typ),
			Offset:   off,
			Length:   length,
			CRC:      fmt.Sprintf("%08x", stored),
			CRCValid: stored == computed,
		}
		if len(r.Chunks) == 0 {
			if c.Type != "IHDR" {
				r.addError(off, "first chunk is %s, expected IHDR", c.Type)
			} else if length != 13 {
				r.addError(off, "IHDR declared length %d, expected 13", length)
			}
		}
		if !c.CRCValid {
			r.addError(crcOff, "chunk %s CRC mismatch: stored %08x, computed %08x", c.Type, stored, computed)
		}
		r.Chunks = append(r.Chunks, c)
		off = crcOff + 4
		if c.Type == "IEND" {
			sawIEND = true
			if length != 0 {
				r.addError(c.Offset, "IEND declared length %d, expected 0", length)
			}
			if off < size {
				r.addError(off, "%d trailing bytes after IEND", size-off)
			}
			break
		}
	}
	if !sawIEND {
		r.addError(off, "missing IEND chunk at end of file")
	}
	return finish(r)
}

func finish(r *report) *report {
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
