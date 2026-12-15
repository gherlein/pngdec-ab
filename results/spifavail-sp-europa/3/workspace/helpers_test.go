package main_test

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Fixtures are built in code; the binary is driven as a subprocess only.

var pngSig = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

type chunkOut struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int    `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type output struct {
	Valid          bool       `json:"valid"`
	Size           int        `json:"size"`
	SignatureValid bool       `json:"signature_valid"`
	Chunks         []chunkOut `json:"chunks"`
	Errors         []string   `json:"errors"`
}

func binPath(t *testing.T) string {
	t.Helper()
	p := os.Getenv("PNGDEC_BIN")
	if p == "" {
		p = "./pngdec"
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(abs); err != nil {
		t.Fatalf("binary not found at %s (set PNGDEC_BIN or run make build): %v", abs, err)
	}
	return abs
}

// crcOf returns the IEEE CRC over type+data.
func crcOf(typ string, data []byte) uint32 {
	return crc32.ChecksumIEEE(append([]byte(typ), data...))
}

// rawChunk builds a chunk with an explicit declared length and CRC.
func rawChunk(length uint32, typ string, data []byte, crc uint32) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.BigEndian, length)
	b.WriteString(typ)
	b.Write(data)
	binary.Write(&b, binary.BigEndian, crc)
	return b.Bytes()
}

// mkChunk builds a correct chunk.
func mkChunk(typ string, data []byte) []byte {
	return rawChunk(uint32(len(data)), typ, data, crcOf(typ, data))
}

func ihdrData() []byte {
	return []byte{0, 0, 0, 1, 0, 0, 0, 1, 8, 2, 0, 0, 0}
}

func cat(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// minimalPNG: signature + IHDR(13) + IDAT(4) + IEND(0).
func minimalPNG() []byte {
	return cat(pngSig,
		mkChunk("IHDR", ihdrData()),
		mkChunk("IDAT", []byte{1, 2, 3, 4}),
		mkChunk("IEND", nil))
}

// run executes the binary with args and optional stdin.
func run(t *testing.T, stdin []byte, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(binPath(t), args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	code = 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("running binary: %v", err)
		}
		code = ee.ExitCode()
	}
	return o.String(), e.String(), code
}

// runBytes writes b to a temp file and runs the binary on it.
func runBytes(t *testing.T, b []byte) (out output, raw, stderr string, code int) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "in.png")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	raw, stderr, code = run(t, nil, p)
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%q", err, raw)
	}
	return out, raw, stderr, code
}
