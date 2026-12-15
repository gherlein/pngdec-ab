// Command pngdec reports the chunk structure of a PNG file as JSON.
//
// Usage:
//
//	pngdec <file>   read the named file
//	pngdec -        read standard input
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

// chunk describes one successfully parsed chunk.
type chunk struct {
	Type     string
	Offset   int
	Length   uint32
	CRC      uint32
	CRCValid bool
}

// result is the full structural report for one input.
type result struct {
	Size           int
	SignatureValid bool
	Chunks         []chunk
	Errors         []string
}

func (r *result) addErr(offset int, format string, args ...any) {
	r.Errors = append(r.Errors, fmt.Sprintf("offset %d: ", offset)+fmt.Sprintf(format, args...))
}

func isASCIILetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// analyze parses the PNG container structure of data.
//
// Error offsets: signature problems are reported at 0; per-chunk problems at the
// chunk's start offset (its length field); trailing data at the first byte after
// the IEND CRC; a missing IEND at the end of input.
func analyze(data []byte) *result {
	r := &result{Size: len(data), Chunks: []chunk{}, Errors: []string{}}
	n := len(data)

	if n == 0 {
		r.addErr(0, "empty input: missing PNG signature")
		return r
	}
	if n < len(pngSignature) {
		r.addErr(0, "truncated PNG signature: %d of 8 bytes present", n)
		return r
	}
	r.SignatureValid = bytes.Equal(data[:8], pngSignature)
	if !r.SignatureValid {
		r.addErr(0, "invalid PNG signature")
	}

	// Chunk parsing proceeds from offset 8 even after a bad signature so the
	// report carries as much structure as can be recovered.
	pos := 8
	sawIEND := false
	fatal := false
	for pos < n && !fatal {
		start := pos
		if n-pos < 8 {
			r.addErr(start, "truncated chunk header: need 8 bytes for length and type, %d remaining", n-pos)
			fatal = true
			break
		}
		length := binary.BigEndian.Uint32(data[pos : pos+4])
		typ := data[pos+4 : pos+8]
		for _, b := range typ {
			if !isASCIILetter(b) {
				r.addErr(start, "invalid chunk type %s: must be four ASCII letters", strconv.Quote(string(typ)))
				fatal = true
				break
			}
		}
		if fatal {
			break
		}
		// Compare against what remains before allocating or slicing anything,
		// so absurd lengths such as 0xFFFFFFFF are rejected cheaply.
		remaining := uint64(n - (pos + 8))
		if uint64(length) > remaining {
			r.addErr(start, "chunk %s declared length %d exceeds %d bytes remaining", typ, length, remaining)
			fatal = true
			break
		}
		dataEnd := pos + 8 + int(length)
		if n-dataEnd < 4 {
			r.addErr(start, "chunk %s truncated: %d of 4 CRC bytes present", typ, n-dataEnd)
			fatal = true
			break
		}
		stored := binary.BigEndian.Uint32(data[dataEnd : dataEnd+4])
		computed := crc32.ChecksumIEEE(data[pos+4 : dataEnd])
		c := chunk{
			Type:     string(typ),
			Offset:   start,
			Length:   length,
			CRC:      stored,
			CRCValid: stored == computed,
		}
		r.Chunks = append(r.Chunks, c)
		if !c.CRCValid {
			r.addErr(start, "chunk %s CRC mismatch: stored %08x, computed %08x", typ, stored, computed)
		}
		if len(r.Chunks) == 1 && (c.Type != "IHDR" || c.Length != 13) {
			r.addErr(start, "first chunk must be IHDR with length 13, got %s with length %d", c.Type, c.Length)
		}
		pos = dataEnd + 4
		if c.Type == "IEND" {
			sawIEND = true
			if c.Length != 0 {
				r.addErr(start, "IEND chunk must have length 0, got %d", c.Length)
			}
			if pos < n {
				r.addErr(pos, "%d trailing bytes after IEND chunk", n-pos)
			}
			break
		}
	}

	if !fatal && !sawIEND {
		if len(r.Chunks) == 0 {
			r.addErr(pos, "no chunks: expected IHDR")
		} else {
			r.addErr(pos, "missing IEND chunk at end of input")
		}
	}
	return r
}

// JSON renders the result as compact JSON with the contract's key order.
func (r *result) JSON() string {
	var sb strings.Builder
	sb.WriteString(`{"valid":`)
	sb.WriteString(strconv.FormatBool(len(r.Errors) == 0))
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
		sb.WriteString(jsonString(e))
	}
	sb.WriteString(`]}`)
	return sb.String()
}

// jsonString encodes s as a JSON string literal, escaping every byte outside
// printable ASCII so the output is always valid JSON regardless of input.
func jsonString(s string) string {
	var sb strings.Builder
	sb.WriteByte('"')
	for i := 0; i < len(s); i++ {
		b := s[i]
		switch {
		case b == '"':
			sb.WriteString(`\"`)
		case b == '\\':
			sb.WriteString(`\\`)
		case b < 0x20 || b >= 0x7f:
			fmt.Fprintf(&sb, `\u%04x`, b)
		default:
			sb.WriteByte(b)
		}
	}
	sb.WriteByte('"')
	return sb.String()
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
	fmt.Fprintln(stdout, r.JSON())
	if len(r.Errors) > 0 {
		fmt.Fprintf(stderr, "pngdec: malformed PNG: %s\n", r.Errors[0])
		return 2
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
