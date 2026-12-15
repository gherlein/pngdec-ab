// Command pngdec reports the chunk structure of a PNG file as compact JSON.
//
// Usage:
//
//	pngdec <file>   read the named file
//	pngdec -        read all of standard input
//
// Exit codes: 0 well-formed, 2 malformed (JSON still printed), 1 usage/I/O error.
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"strconv"
	"strings"
)

var pngSignature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

const (
	exitOK        = 0
	exitIOError   = 1
	exitMalformed = 2
)

// chunk describes one successfully parsed chunk.
type chunk struct {
	Type     []byte
	Offset   int
	Length   uint32
	CRC      uint32
	CRCValid bool
}

// result is the full structural report for an input.
type result struct {
	Size           int
	SignatureValid bool
	Chunks         []chunk
	Errors         []string
}

func (r *result) addErr(offset int, format string, args ...any) {
	r.Errors = append(r.Errors, "offset "+strconv.Itoa(offset)+": "+fmt.Sprintf(format, args...))
}

func (r *result) valid() bool { return len(r.Errors) == 0 }

func isLetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// parse performs the structural decode of data.
func parse(data []byte) *result {
	r := &result{Size: len(data), Chunks: []chunk{}, Errors: []string{}}
	n := len(data)

	if n >= len(pngSignature) && bytes.Equal(data[:len(pngSignature)], pngSignature) {
		r.SignatureValid = true
	} else {
		if n == 0 {
			r.addErr(0, "empty input: missing PNG signature")
		} else {
			r.addErr(0, "invalid PNG signature")
		}
	}
	if n < len(pngSignature) {
		return r
	}

	off := len(pngSignature)
	aborted := false
	sawIEND := false
	for off < n {
		remaining := n - off
		if remaining < 8 {
			r.addErr(off, "truncated chunk header: %d bytes remaining, need 8", remaining)
			aborted = true
			break
		}
		length := binary.BigEndian.Uint32(data[off : off+4])
		typ := data[off+4 : off+8]
		afterType := uint64(n - (off + 8))
		if uint64(length) > afterType {
			r.addErr(off, "chunk declared length %d exceeds %d bytes remaining", length, afterType)
			aborted = true
			break
		}
		if uint64(length)+4 > afterType {
			r.addErr(off, "chunk CRC truncated: %d of 4 bytes present", afterType-uint64(length))
			aborted = true
			break
		}
		dataEnd := off + 8 + int(length)
		stored := binary.BigEndian.Uint32(data[dataEnd : dataEnd+4])
		computed := crc32.ChecksumIEEE(data[off+4 : dataEnd])
		c := chunk{
			Type:     append([]byte(nil), typ...),
			Offset:   off,
			Length:   length,
			CRC:      stored,
			CRCValid: stored == computed,
		}
		r.Chunks = append(r.Chunks, c)

		for _, b := range typ {
			if !isLetter(b) {
				r.addErr(off, "invalid chunk type %q: must be four ASCII letters", string(typ))
				break
			}
		}
		if len(r.Chunks) == 1 {
			if string(typ) != "IHDR" {
				r.addErr(off, "first chunk is %q, expected \"IHDR\"", string(typ))
			} else if length != 13 {
				r.addErr(off, "IHDR declared length %d, expected 13", length)
			}
		}
		if !c.CRCValid {
			r.addErr(off, "CRC mismatch for chunk %q: stored %08x, computed %08x", string(typ), stored, computed)
		}

		off = dataEnd + 4
		if string(typ) == "IEND" {
			sawIEND = true
			if length != 0 {
				r.addErr(c.Offset, "IEND declared length %d, expected 0", length)
			}
			if off < n {
				r.addErr(off, "%d trailing bytes after IEND", n-off)
			}
			break
		}
	}

	if !aborted && !sawIEND {
		if len(r.Chunks) == 0 {
			r.addErr(off, "no chunks: expected \"IHDR\"")
		}
		r.addErr(off, "missing IEND chunk at end of input")
	}
	return r
}

// jsonString encodes s as a JSON string literal. Bytes are mapped one-to-one
// onto code points U+0000..U+00FF so arbitrary type bytes are representable.
func jsonString(b []byte) string {
	var sb strings.Builder
	sb.WriteByte('"')
	for _, c := range b {
		switch {
		case c == '"':
			sb.WriteString(`\"`)
		case c == '\\':
			sb.WriteString(`\\`)
		case c < 0x20 || c >= 0x7f:
			fmt.Fprintf(&sb, `\u%04x`, c)
		default:
			sb.WriteByte(c)
		}
	}
	sb.WriteByte('"')
	return sb.String()
}

func jsonText(s string) string { return jsonString([]byte(s)) }

// encode renders r as a single compact JSON object with fixed key order.
func (r *result) encode() string {
	var sb strings.Builder
	sb.WriteString(`{"valid":`)
	sb.WriteString(strconv.FormatBool(r.valid()))
	sb.WriteString(`,"size":`)
	sb.WriteString(strconv.Itoa(r.Size))
	sb.WriteString(`,"signature_valid":`)
	sb.WriteString(strconv.FormatBool(r.SignatureValid))
	sb.WriteString(`,"chunks":[`)
	for i, c := range r.Chunks {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(`{"type":`)
		sb.WriteString(jsonString(c.Type))
		sb.WriteString(`,"offset":`)
		sb.WriteString(strconv.Itoa(c.Offset))
		sb.WriteString(`,"length":`)
		sb.WriteString(strconv.FormatUint(uint64(c.Length), 10))
		fmt.Fprintf(&sb, `,"crc":"%08x"`, c.CRC)
		sb.WriteString(`,"crc_valid":`)
		sb.WriteString(strconv.FormatBool(c.CRCValid))
		sb.WriteByte('}')
	}
	sb.WriteString(`],"errors":[`)
	for i, e := range r.Errors {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(jsonText(e))
	}
	sb.WriteString("]}")
	return sb.String()
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, "usage: pngdec <file|->")
		return exitIOError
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
		return exitIOError
	}

	r := parse(data)
	fmt.Fprintln(stdout, r.encode())
	if !r.valid() {
		fmt.Fprintf(stderr, "pngdec: malformed PNG: %s\n", r.Errors[0])
		return exitMalformed
	}
	return exitOK
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
