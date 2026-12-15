package main

import (
	"strings"
	"testing"
)

func TestEncodeValid(t *testing.T) {
	s := string(encode(parse(assemble(ihdr(), iend()))))
	if !strings.HasPrefix(s, `{"valid":true,"size":`) {
		t.Fatalf("bad prefix: %s", s)
	}
	if !strings.Contains(s, `"signature_valid":true,"chunks":[{"type":"IHDR","offset":8,"length":13,"crc":"`) {
		t.Fatalf("bad IHDR chunk encoding: %s", s)
	}
	// IEND chunk: independent CRC anchor + closes chunks then empty errors.
	if !strings.Contains(s, `"crc":"ae426082","crc_valid":true}],"errors":[]}`) {
		t.Fatalf("bad IEND/errors encoding: %s", s)
	}
	if !strings.HasSuffix(s, "}\n") {
		t.Fatalf("want trailing newline: %q", s)
	}
	if strings.Count(s, "\n") != 1 {
		t.Fatalf("want exactly one newline, got %d: %q", strings.Count(s, "\n"), s)
	}
}

func TestEncodeEmptyChunks(t *testing.T) {
	s := string(encode(parse(nil)))
	if !strings.Contains(s, `"chunks":[],"errors":["offset 0: `) {
		t.Fatalf("want empty chunks and offset-0 error: %s", s)
	}
}
