package main_test

// Black-box tests: every test drives the built binary as a subprocess.
// Binary path comes from PNGDEC_BIN (default ./pngdec). Fixtures are built in code.

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var pngSig = []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}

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
		t.Fatalf("binary not found at %s (run make build): %v", abs, err)
	}
	return abs
}

// mkChunk builds length+type+data+correct CRC.
func mkChunk(typ string, data []byte) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.BigEndian, uint32(len(data)))
	b.WriteString(typ)
	b.Write(data)
	binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(typ), data...)))
	return b.Bytes()
}

func ihdr() []byte { return mkChunk("IHDR", make([]byte, 13)) }
func iend() []byte { return mkChunk("IEND", nil) }

func cat(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func png(chunks ...[]byte) []byte { return cat(append([][]byte{pngSig}, chunks...)...) }

type chunkOut struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int64  `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type out struct {
	Valid          bool       `json:"valid"`
	Size           int        `json:"size"`
	SignatureValid bool       `json:"signature_valid"`
	Chunks         []chunkOut `json:"chunks"`
	Errors         []string   `json:"errors"`
}

func runArgs(t *testing.T, stdin []byte, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(binPath(t), args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("run: %v", err)
		}
		code = ee.ExitCode()
	}
	return so.String(), se.String(), code
}

// runBin writes input to a temp file and runs the binary on it.
func runBin(t *testing.T, input []byte) (string, string, int) {
	t.Helper()
	f := filepath.Join(t.TempDir(), "in.png")
	if err := os.WriteFile(f, input, 0o644); err != nil {
		t.Fatal(err)
	}
	return runArgs(t, nil, f)
}

func decode(t *testing.T, stdout string) out {
	t.Helper()
	if !strings.HasSuffix(stdout, "\n") || strings.Count(stdout, "\n") != 1 {
		t.Fatalf("stdout must be one line ending in newline: %q", stdout)
	}
	var o out
	dec := json.NewDecoder(strings.NewReader(stdout))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&o); err != nil {
		t.Fatalf("bad JSON %q: %v", stdout, err)
	}
	if o.Chunks == nil || o.Errors == nil {
		t.Fatalf("chunks and errors must be arrays, not null: %q", stdout)
	}
	return o
}

func TestMinimalValid(t *testing.T) {
	in := png(ihdr(), iend())
	so, se, code := runBin(t, in)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, se)
	}
	ihdrCRC := crc32.ChecksumIEEE(append([]byte("IHDR"), make([]byte, 13)...))
	want := `{"valid":true,"size":45,"signature_valid":true,"chunks":[` +
		`{"type":"IHDR","offset":8,"length":13,"crc":"` + hex8(ihdrCRC) + `","crc_valid":true},` +
		`{"type":"IEND","offset":33,"length":0,"crc":"ae426082","crc_valid":true}],"errors":[]}` + "\n"
	if so != want {
		t.Fatalf("stdout\n got %q\nwant %q", so, want)
	}
	if se != "" {
		t.Fatalf("stderr should be empty, got %q", se)
	}
}

func hex8(v uint32) string {
	const d = "0123456789abcdef"
	b := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		b[i] = d[v&0xf]
		v >>= 4
	}
	return string(b)
}
