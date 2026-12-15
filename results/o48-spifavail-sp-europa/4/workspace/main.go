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

// signature is the 8-byte PNG file signature.
var signature = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

// typeIsLetters reports whether all four type bytes are ASCII letters.
func typeIsLetters(t []byte) bool {
	for _, b := range t {
		if !((b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')) {
			return false
		}
	}
	return true
}

// Chunk describes one successfully-parsed PNG chunk. Field order is the
// JSON key order required by the output contract.
type Chunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int    `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

// Output is the top-level JSON object. Field order is the required key order.
type Output struct {
	Valid          bool     `json:"valid"`
	Size           int      `json:"size"`
	SignatureValid bool     `json:"signature_valid"`
	Chunks         []Chunk  `json:"chunks"`
	Errors         []string `json:"errors"`
}

// parseError records a problem and the decimal byte offset where it was detected.
type parseError struct {
	offset int
	msg    string
}

// parse reads the whole input slice and reports its chunk structure.
func parse(data []byte) Output {
	size := len(data)
	chunks := []Chunk{}
	var errs []parseError

	sigValid := len(data) >= 8 && bytes.Equal(data[:8], signature)
	if !sigValid {
		// Chunk offsets are only defined for a valid signature, so do not
		// attempt to parse chunks; report a single error at offset 0.
		errs = append(errs, parseError{0, "invalid PNG signature"})
		return assemble(size, sigValid, chunks, errs)
	}

	off := 8
	structuralFailure := false
	sawIEND := false
	for off < size {
		chunkStart := off

		if size-off < 4 {
			errs = append(errs, parseError{chunkStart, "truncated chunk: not enough bytes for the length field"})
			structuralFailure = true
			break
		}
		// Keep the declared length as uint32 until the bounds check passes, so
		// the comparison is correct regardless of int width (a narrow int would
		// turn 0xFFFFFFFF negative and defeat the check).
		lengthU := binary.BigEndian.Uint32(data[off : off+4])

		if size-(off+4) < 4 {
			errs = append(errs, parseError{chunkStart, "truncated chunk: not enough bytes for the type field"})
			structuralFailure = true
			break
		}
		typeBytes := data[off+4 : off+8]

		// Bounds check before any slicing keyed on the declared length, so an
		// absurd length (e.g. 0xFFFFFFFF) is reported, never allocated.
		need := uint64(lengthU) + 4 // data bytes + 4 CRC bytes
		avail := uint64(size - (off + 8))
		if need > avail {
			errs = append(errs, parseError{chunkStart,
				fmt.Sprintf("declared length %d exceeds %d bytes remaining for data and CRC", lengthU, avail)})
			structuralFailure = true
			break
		}

		// Safe to narrow now: lengthU <= avail-4 <= size, which fits in int.
		length := int(lengthU)
		dataStart := off + 8
		chunkData := data[dataStart : dataStart+length]
		crcOff := dataStart + length
		stored := binary.BigEndian.Uint32(data[crcOff : crcOff+4])

		h := crc32.NewIEEE()
		h.Write(typeBytes)
		h.Write(chunkData)
		computed := h.Sum32()

		typeStr := string(typeBytes)
		chunks = append(chunks, Chunk{
			Type:     typeStr,
			Offset:   chunkStart,
			Length:   length,
			CRC:      fmt.Sprintf("%08x", stored),
			CRCValid: stored == computed,
		})

		if !typeIsLetters(typeBytes) {
			errs = append(errs, parseError{chunkStart,
				fmt.Sprintf("chunk type %q is not four ASCII letters", typeStr)})
		}
		if stored != computed {
			errs = append(errs, parseError{chunkStart,
				fmt.Sprintf("CRC mismatch: stored %08x, computed %08x", stored, computed)})
		}

		off = crcOff + 4
		if typeStr == "IEND" {
			sawIEND = true
			break
		}
	}

	// Rule 5: the first chunk must be IHDR with declared length 13.
	if len(chunks) > 0 {
		c0 := chunks[0]
		if !(c0.Type == "IHDR" && c0.Length == 13) {
			errs = append(errs, parseError{c0.Offset, "first chunk must be IHDR with declared length 13"})
		}
	} else if !structuralFailure {
		errs = append(errs, parseError{off, "no chunks present: missing IHDR"})
	}

	// Rules 6 & 7: the last chunk must be IEND with length 0, and nothing may
	// follow its CRC.
	if sawIEND {
		last := chunks[len(chunks)-1]
		if last.Length != 0 {
			errs = append(errs, parseError{last.Offset, "IEND chunk must have declared length 0"})
		}
		if off != size {
			errs = append(errs, parseError{off, "unexpected bytes after IEND chunk"})
		}
	} else if !structuralFailure && len(chunks) > 0 {
		errs = append(errs, parseError{size, "missing IEND chunk"})
	}

	return assemble(size, sigValid, chunks, errs)
}

// assemble sorts errors by offset (stably, so the earliest problem is first),
// renders them as "offset <N>: <msg>" strings, and builds the Output.
func assemble(size int, sigValid bool, chunks []Chunk, errs []parseError) Output {
	sort.SliceStable(errs, func(i, j int) bool { return errs[i].offset < errs[j].offset })
	errStrings := []string{}
	for _, e := range errs {
		errStrings = append(errStrings, fmt.Sprintf("offset %d: %s", e.offset, e.msg))
	}
	return Output{
		Valid:          len(errStrings) == 0,
		Size:           size,
		SignatureValid: sigValid,
		Chunks:         chunks,
		Errors:         errStrings,
	}
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: pngdec <file>|-")
		os.Exit(1)
	}

	var data []byte
	var err error
	if os.Args[1] == "-" {
		data, err = io.ReadAll(os.Stdin)
	} else {
		if fi, statErr := os.Stat(os.Args[1]); statErr == nil && fi.IsDir() {
			fmt.Fprintf(os.Stderr, "pngdec: %s: is a directory\n", os.Args[1])
			os.Exit(1)
		}
		data, err = os.ReadFile(os.Args[1])
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "pngdec: %v\n", err)
		os.Exit(1)
	}

	out := parse(data)

	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	enc.Encode(out)

	if out.Valid {
		os.Exit(0)
	}
	fmt.Fprintf(os.Stderr, "pngdec: %s\n", out.Errors[0])
	os.Exit(2)
}
