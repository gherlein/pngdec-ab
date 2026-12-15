// Command pngdec reports the chunk structure of a PNG file as JSON.
//
// It is a *structural* decoder: it parses the PNG container (the 8-byte
// signature and the sequence of chunks) and emits a single compact JSON
// object describing the chunks. It does not decompress image data, validate
// pixel formats, or render anything.
package main

import (
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"sort"
)

const prog = "pngdec"

// pngSignature is the 8-byte PNG signature that must begin every well-formed
// file: 89 50 4E 47 0D 0A 1A 0A.
var pngSignature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

// Chunk mirrors one element of the "chunks" array. Field order here defines
// the JSON key order, which the output contract pins exactly.
type Chunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int    `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

// Result mirrors the top-level JSON object. Field order defines key order.
type Result struct {
	Valid          bool     `json:"valid"`
	Size           int      `json:"size"`
	SignatureValid bool     `json:"signature_valid"`
	Chunks         []Chunk  `json:"chunks"`
	Errors         []string `json:"errors"`
}

// parseError records a problem together with the byte offset where it was
// detected, so the error list can be ordered by offset.
type parseError struct {
	offset int
	msg    string
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// run executes the tool and returns the process exit code. It is factored out
// of main so the I/O streams are explicit.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintf(stderr, "%s: usage: %s <file>\n", prog, prog)
		return 1
	}

	var (
		data []byte
		err  error
	)
	if args[0] == "-" {
		data, err = io.ReadAll(stdin)
		if err != nil {
			fmt.Fprintf(stderr, "%s: reading standard input: %v\n", prog, err)
			return 1
		}
	} else {
		data, err = os.ReadFile(args[0])
		if err != nil {
			fmt.Fprintf(stderr, "%s: %v\n", prog, err)
			return 1
		}
	}

	result, firstErr := parse(data)

	if err := writeJSON(stdout, result); err != nil {
		fmt.Fprintf(stderr, "%s: writing output: %v\n", prog, err)
		return 1
	}

	if !result.Valid {
		fmt.Fprintf(stderr, "%s: %s\n", prog, firstErr)
		return 2
	}
	return 0
}

// parse decodes the chunk structure of data and returns the Result plus the
// first error message (by byte offset) for the stderr diagnostic. The Result's
// Valid field is true iff no errors were recorded.
func parse(data []byte) (Result, string) {
	size := len(data)
	sigValid := size >= len(pngSignature) && equal(data[:len(pngSignature)], pngSignature)

	chunks := []Chunk{}
	var errs []parseError
	add := func(offset int, msg string) {
		errs = append(errs, parseError{offset, msg})
	}

	if !sigValid {
		add(0, "invalid PNG signature")
	} else {
		parseChunks(data, &chunks, add)
	}

	// Order errors by the offset at which they were detected so the first
	// reported problem is the earliest one in the file. A stable sort keeps
	// insertion order among errors sharing an offset.
	sort.SliceStable(errs, func(i, j int) bool { return errs[i].offset < errs[j].offset })

	errStrings := make([]string, 0, len(errs))
	for _, e := range errs {
		errStrings = append(errStrings, fmt.Sprintf("offset %d: %s", e.offset, e.msg))
	}

	result := Result{
		Valid:          len(errStrings) == 0,
		Size:           size,
		SignatureValid: sigValid,
		Chunks:         chunks,
		Errors:         errStrings,
	}
	first := ""
	if len(errStrings) > 0 {
		first = errStrings[0]
	}
	return result, first
}

// parseChunks walks the chunk sequence starting just past a valid signature,
// appending every successfully parsed chunk and recording errors via add. It
// assumes the signature has already been validated.
func parseChunks(data []byte, chunks *[]Chunk, add func(int, string)) {
	size := len(data)
	pos := len(pngSignature)
	hardErr := false
	sawIEND := false

	for pos < size {
		chunkOffset := pos

		// length field (4 bytes, big-endian)
		if size-pos < 4 {
			add(pos, "truncated chunk: expected 4-byte length field")
			hardErr = true
			break
		}
		length := beUint32(data[pos : pos+4])

		// type field (4 bytes)
		if size-(pos+4) < 4 {
			add(pos+4, "truncated chunk: expected 4-byte type field")
			hardErr = true
			break
		}
		typeBytes := data[pos+4 : pos+8]
		if !allLetters(typeBytes) {
			add(pos+4, "invalid chunk type: not four ASCII letters")
			hardErr = true
			break
		}
		typeStr := string(typeBytes)

		// data must fit in the bytes after the type field, and 4 CRC bytes
		// must follow it. Compare declared length against remaining bytes
		// first so an absurd length (e.g. 0xFFFFFFFF) is reported rather than
		// used to size an allocation.
		bytesAfterType := size - (pos + 8)
		if uint64(length) > uint64(bytesAfterType) {
			add(pos, fmt.Sprintf("declared length %d exceeds %d bytes remaining", length, bytesAfterType))
			hardErr = true
			break
		}
		crcOffset := pos + 8 + int(length)
		if size-crcOffset < 4 {
			add(crcOffset, "truncated chunk: expected 4-byte CRC")
			hardErr = true
			break
		}

		storedCRC := beUint32(data[crcOffset : crcOffset+4])
		computedCRC := crc32.ChecksumIEEE(data[pos+4 : pos+8+int(length)]) // type then data
		crcValid := storedCRC == computedCRC

		*chunks = append(*chunks, Chunk{
			Type:     typeStr,
			Offset:   chunkOffset,
			Length:   int(length),
			CRC:      fmt.Sprintf("%08x", storedCRC),
			CRCValid: crcValid,
		})

		if !crcValid {
			add(chunkOffset, fmt.Sprintf("CRC mismatch for chunk %q: stored %08x, computed %08x", typeStr, storedCRC, computedCRC))
		}

		pos = crcOffset + 4

		if typeStr == "IEND" {
			sawIEND = true
			break
		}
	}

	// Structural rules that depend on the chunk sequence as a whole. Skip them
	// after a hard parse error, where the sequence is already truncated and
	// further complaints would only be noise.
	if hardErr {
		return
	}

	if len(*chunks) == 0 {
		add(len(pngSignature), "no chunks found: missing IHDR")
		return
	}

	first := (*chunks)[0]
	if first.Type != "IHDR" || first.Length != 13 {
		add(first.Offset, "first chunk must be IHDR with length 13")
	}

	if sawIEND {
		last := (*chunks)[len(*chunks)-1]
		if last.Length != 0 {
			add(last.Offset, "IEND chunk must have length 0")
		}
		if pos != size {
			add(pos, fmt.Sprintf("%d bytes after IEND chunk", size-pos))
		}
	} else {
		add(size, "missing IEND chunk")
	}
}

// writeJSON emits the result as a single compact JSON object followed by one
// newline, without HTML escaping.
func writeJSON(w io.Writer, r Result) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(r)
}

func beUint32(b []byte) uint32 {
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

func allLetters(b []byte) bool {
	for _, c := range b {
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) {
			return false
		}
	}
	return true
}

func equal(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
