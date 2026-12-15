// Command pngdec reports the chunk structure of a PNG file as JSON.
//
// It is a *structural* decoder: it parses the 8-byte PNG signature and the
// sequence of chunks (length, type, data, CRC). It does not decompress image
// data, validate pixel formats, or render anything. A file whose chunk
// structure is intact is "well-formed" for this tool even if the image it
// encodes is nonsense.
//
// See VISION.md for the full contract.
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

// pngSignature is the 8-byte PNG file signature.
var pngSignature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

// Chunk describes a single structurally-complete chunk. The struct field
// order is the exact JSON key order required by the output contract.
type Chunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int    `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

// Result is the top-level JSON object. The struct field order is the exact
// JSON key order required by the output contract.
type Result struct {
	Valid          bool     `json:"valid"`
	Size           int      `json:"size"`
	SignatureValid bool     `json:"signature_valid"`
	Chunks         []Chunk  `json:"chunks"`
	Errors         []string `json:"errors"`
}

// parseError is an internal, pre-formatting error record: an offset and a
// free-form message. The final error string is "offset <N>: <msg>".
type parseError struct {
	offset int
	msg    string
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// run is the testable entry point. It returns the process exit code.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, "pngdec: usage: pngdec <file>|-")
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

	res := parse(data)

	// Every run that reaches the parser writes the JSON object to stdout.
	if err := writeJSON(stdout, res); err != nil {
		fmt.Fprintf(stderr, "pngdec: %v\n", err)
		return 1
	}

	if res.Valid {
		return 0
	}
	// Malformed: name the decimal byte offset of the first problem on stderr.
	if len(res.Errors) > 0 {
		fmt.Fprintf(stderr, "pngdec: %s\n", res.Errors[0])
	}
	return 2
}

// writeJSON writes res as a single compact JSON object followed by one
// newline, without HTML escaping.
func writeJSON(w io.Writer, res Result) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(res); err != nil {
		return err
	}
	_, err := w.Write(buf.Bytes())
	return err
}

// parse analyses the raw bytes and produces the Result. It never allocates a
// buffer for a declared length; it only slices regions already confirmed to
// fit within the input.
func parse(data []byte) Result {
	size := len(data)
	res := Result{
		Size:   size,
		Chunks: []Chunk{},
		Errors: []string{},
	}
	var errs []parseError

	// Rule 1: the first 8 bytes must be the PNG signature. Without a valid
	// signature the chunk stream cannot be reliably located, so we stop.
	if size < 8 || !bytes.Equal(data[:8], pngSignature) {
		res.SignatureValid = false
		errs = append(errs, parseError{0, "invalid PNG signature"})
		return finalize(res, errs)
	}
	res.SignatureValid = true

	pos := 8
	sawIEND := false
	stopped := false // true if a structural failure or IEND ended parsing

	for pos < size {
		remaining := size - pos

		// Need at least 4 bytes (length) + 4 bytes (type) to begin a chunk.
		if remaining < 8 {
			errs = append(errs, parseError{pos, fmt.Sprintf(
				"truncated chunk: %d bytes remain, need at least 8 for length and type", remaining)})
			stopped = true
			break
		}

		length := binary.BigEndian.Uint32(data[pos : pos+4])
		// Total bytes this chunk needs: 4 length + 4 type + length data + 4 CRC.
		// Computed in int64 to avoid any overflow with a huge declared length.
		need := int64(8) + int64(length) + int64(4)
		if int64(remaining) < need {
			errs = append(errs, parseError{pos, fmt.Sprintf(
				"declared length %d exceeds %d bytes remaining after type field", length, remaining-8)})
			stopped = true
			break
		}

		// From here the whole chunk is confirmed to fit; int(length) is safe.
		typeBytes := data[pos+4 : pos+8]
		dataEnd := pos + 8 + int(length)
		storedCRC := binary.BigEndian.Uint32(data[dataEnd : dataEnd+4])
		computedCRC := crc32.ChecksumIEEE(data[pos+4 : dataEnd]) // over type then data
		crcValid := storedCRC == computedCRC

		res.Chunks = append(res.Chunks, Chunk{
			Type:     string(typeBytes),
			Offset:   pos,
			Length:   int(length),
			CRC:      fmt.Sprintf("%08x", storedCRC),
			CRCValid: crcValid,
		})

		// Rule 3: every chunk type is four ASCII letters.
		if !isFourLetters(typeBytes) {
			errs = append(errs, parseError{pos, "chunk type is not four ASCII letters"})
		}
		// Rule 4: stored CRC must match computed CRC.
		if !crcValid {
			errs = append(errs, parseError{pos, fmt.Sprintf(
				"chunk CRC mismatch: stored %08x, computed %08x", storedCRC, computedCRC)})
		}

		isIEND := string(typeBytes) == "IEND"
		pos += int(need)

		// Rule 6/7: IEND must be the last chunk with nothing after its CRC.
		if isIEND {
			sawIEND = true
			if pos < size {
				errs = append(errs, parseError{pos, fmt.Sprintf(
					"%d trailing bytes after IEND chunk", size-pos)})
			}
			stopped = true
			break
		}
	}

	// Rule 5: the first chunk must be IHDR with declared length 13. Only
	// evaluated when the first chunk's type is itself four ASCII letters;
	// otherwise the type-letter error above already flags the chunk.
	if len(res.Chunks) > 0 {
		first := res.Chunks[0]
		if isFourLetters([]byte(first.Type)) {
			if first.Type != "IHDR" {
				errs = append(errs, parseError{first.Offset, fmt.Sprintf(
					"first chunk is %s, expected IHDR", first.Type)})
			} else if first.Length != 13 {
				errs = append(errs, parseError{first.Offset, fmt.Sprintf(
					"first chunk IHDR has declared length %d, expected 13", first.Length)})
			}
		}
	}

	// Rule 6: the last chunk must be IEND with declared length 0.
	if sawIEND {
		last := res.Chunks[len(res.Chunks)-1]
		if last.Length != 0 {
			errs = append(errs, parseError{last.Offset, fmt.Sprintf(
				"IEND chunk has declared length %d, expected 0", last.Length)})
		}
	} else if !stopped {
		// Reached the end of the input cleanly without ever seeing IEND.
		// (If a structural failure stopped us, that error already explains it.)
		errs = append(errs, parseError{size, "missing IEND chunk"})
	}

	return finalize(res, errs)
}

// finalize sorts the collected errors by offset, formats them, and sets the
// Valid flag (true iff there were no errors).
func finalize(res Result, errs []parseError) Result {
	sort.SliceStable(errs, func(i, j int) bool { return errs[i].offset < errs[j].offset })
	for _, e := range errs {
		res.Errors = append(res.Errors, fmt.Sprintf("offset %d: %s", e.offset, e.msg))
	}
	res.Valid = len(errs) == 0
	return res
}

// isFourLetters reports whether b is exactly four bytes, each an ASCII letter
// (A-Z or a-z).
func isFourLetters(b []byte) bool {
	if len(b) != 4 {
		return false
	}
	for _, c := range b {
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) {
			return false
		}
	}
	return true
}
