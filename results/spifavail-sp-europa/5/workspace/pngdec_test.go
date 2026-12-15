package main_test

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var sig = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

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

// rawChunk builds a chunk with an explicit declared length and CRC.
func rawChunk(length uint32, typ string, data []byte, crc uint32) []byte {
	b := binary.BigEndian.AppendUint32(nil, length)
	b = append(b, typ...)
	b = append(b, data...)
	return binary.BigEndian.AppendUint32(b, crc)
}

func crcOf(typ string, data []byte) uint32 {
	return crc32.ChecksumIEEE(append([]byte(typ), data...))
}

// chunk builds a correct chunk.
func chunk(typ string, data []byte) []byte {
	return rawChunk(uint32(len(data)), typ, data, crcOf(typ, data))
}

func ihdr() []byte { return chunk("IHDR", make([]byte, 13)) }
func iend() []byte { return chunk("IEND", nil) }

func png(chunks ...[]byte) []byte {
	b := append([]byte{}, sig...)
	for _, c := range chunks {
		b = append(b, c...)
	}
	return b
}

type outChunk struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int64  `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type output struct {
	Valid          bool       `json:"valid"`
	Size           int        `json:"size"`
	SignatureValid bool       `json:"signature_valid"`
	Chunks         []outChunk `json:"chunks"`
	Errors         []string   `json:"errors"`
}

type result struct {
	stdout, stderr string
	code           int
}

func run(t *testing.T, stdin []byte, args ...string) result {
	t.Helper()
	cmd := exec.Command(binPath(t), args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("binary timed out")
	}
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return result{out.String(), errb.String(), code}
}

func writeTemp(t *testing.T, b []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "in.png")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

var errRe = regexp.MustCompile(`^offset (\d+): .+`)

// decode checks the output contract shape and returns the parsed JSON.
func decode(t *testing.T, r result) output {
	t.Helper()
	if !strings.HasSuffix(r.stdout, "\n") || strings.Count(r.stdout, "\n") != 1 {
		t.Fatalf("stdout must be one line ending in newline: %q", r.stdout)
	}
	line := strings.TrimSuffix(r.stdout, "\n")
	var buf bytes.Buffer
	if err := json.Compact(&buf, []byte(line)); err != nil {
		t.Fatalf("invalid JSON %q: %v", line, err)
	}
	if buf.String() != line {
		t.Fatalf("JSON not compact: %q", line)
	}
	if !strings.HasPrefix(line, `{"valid":`) || !strings.Contains(line, `,"size":`) {
		t.Fatalf("bad key order: %q", line)
	}
	var o output
	dec := json.NewDecoder(strings.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&o); err != nil {
		t.Fatalf("decode %q: %v", line, err)
	}
	if o.Chunks == nil || o.Errors == nil {
		t.Fatalf("chunks/errors must be arrays, not null: %q", line)
	}
	for _, e := range o.Errors {
		if !errRe.MatchString(e) {
			t.Fatalf("error %q does not match 'offset N: ...'", e)
		}
	}
	return o
}

func runFile(t *testing.T, b []byte) (result, output) {
	t.Helper()
	r := run(t, nil, writeTemp(t, b))
	return r, decode(t, r)
}

func expectValid(t *testing.T, b []byte) output {
	t.Helper()
	r, o := runFile(t, b)
	if r.code != 0 || !o.Valid || len(o.Errors) != 0 || !o.SignatureValid {
		t.Fatalf("want valid exit 0; got code %d stdout %q stderr %q", r.code, r.stdout, r.stderr)
	}
	if o.Size != len(b) {
		t.Fatalf("size %d want %d", o.Size, len(b))
	}
	return o
}

// expectMalformed asserts exit 2 and that the first error is at firstOffset.
func expectMalformed(t *testing.T, b []byte, firstOffset int) output {
	t.Helper()
	r, o := runFile(t, b)
	if r.code != 2 || o.Valid {
		t.Fatalf("want malformed exit 2; got code %d stdout %q", r.code, r.stdout)
	}
	if len(o.Errors) == 0 {
		t.Fatalf("malformed output has no errors: %q", r.stdout)
	}
	want := fmt.Sprintf("offset %d: ", firstOffset)
	if !strings.HasPrefix(o.Errors[0], want) {
		t.Fatalf("first error %q, want prefix %q (all: %q)", o.Errors[0], want, o.Errors)
	}
	if !strings.Contains(r.stderr, fmt.Sprintf("offset %d", firstOffset)) {
		t.Fatalf("stderr %q should name offset %d", r.stderr, firstOffset)
	}
	if o.Size != len(b) {
		t.Fatalf("size %d want %d", o.Size, len(b))
	}
	return o
}

func types(o output) []string {
	var s []string
	for _, c := range o.Chunks {
		s = append(s, c.Type)
	}
	return s
}

func TestMinimalValidExactOutput(t *testing.T) {
	idat := chunk("IDAT", []byte{1, 2, 3})
	b := png(ihdr(), idat, iend())
	r := run(t, nil, writeTemp(t, b))
	want := fmt.Sprintf(`{"valid":true,"size":%d,"signature_valid":true,"chunks":[`+
		`{"type":"IHDR","offset":8,"length":13,"crc":"%08x","crc_valid":true},`+
		`{"type":"IDAT","offset":33,"length":3,"crc":"%08x","crc_valid":true},`+
		`{"type":"IEND","offset":48,"length":0,"crc":"ae426082","crc_valid":true}],"errors":[]}`+"\n",
		len(b), crcOf("IHDR", make([]byte, 13)), crcOf("IDAT", []byte{1, 2, 3}))
	if r.code != 0 || r.stdout != want || r.stderr != "" {
		t.Fatalf("code %d\nstdout %q\nwant   %q\nstderr %q", r.code, r.stdout, want, r.stderr)
	}
}
