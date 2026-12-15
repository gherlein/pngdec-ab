package main_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func expectValid(t *testing.T, in []byte) out {
	t.Helper()
	so, se, code := runBin(t, in)
	if code != 0 {
		t.Fatalf("exit %d, want 0; stdout %q stderr %q", code, so, se)
	}
	o := decode(t, so)
	if !o.Valid || !o.SignatureValid || len(o.Errors) != 0 || o.Size != len(in) {
		t.Fatalf("not valid: %s", so)
	}
	if se != "" {
		t.Fatalf("stderr %q", se)
	}
	for _, c := range o.Chunks {
		if !c.CRCValid {
			t.Fatalf("crc_valid false: %+v", c)
		}
	}
	return o
}

func TestZeroLengthIDAT(t *testing.T) {
	o := expectValid(t, png(ihdr(), mkChunk("IDAT", nil), iend()))
	if o.Chunks[1].Type != "IDAT" || o.Chunks[1].Length != 0 || o.Chunks[1].Offset != 33 {
		t.Fatalf("%+v", o.Chunks[1])
	}
}

func TestNULInText(t *testing.T) {
	data := []byte("Comment\x00hello\x00\x00world")
	o := expectValid(t, png(ihdr(), mkChunk("tEXt", data), iend()))
	if o.Chunks[1].Length != int64(len(data)) {
		t.Fatalf("length %d, want %d", o.Chunks[1].Length, len(data))
	}
}

func TestMultipleIDAT(t *testing.T) {
	o := expectValid(t, png(ihdr(), mkChunk("IDAT", []byte{1, 2}), mkChunk("IDAT", []byte{3}), mkChunk("IDAT", make([]byte, 300)), iend()))
	if types(o) != "IHDR,IDAT,IDAT,IDAT,IEND" {
		t.Fatalf("%s", types(o))
	}
	wantOff := []int{8, 33, 47, 60, 372}
	for i, c := range o.Chunks {
		if c.Offset != wantOff[i] {
			t.Fatalf("chunk %d offset %d want %d", i, c.Offset, wantOff[i])
		}
	}
	if o.Chunks[3].Length != 300 {
		t.Fatalf("length %d", o.Chunks[3].Length)
	}
}

func TestUnknownType(t *testing.T) {
	o := expectValid(t, png(ihdr(), mkChunk("zZqQ", []byte{7}), iend()))
	if o.Chunks[1].Type != "zZqQ" {
		t.Fatalf("%+v", o.Chunks[1])
	}
}

func TestCRCHexFormat(t *testing.T) {
	// Search for chunk data whose CRC has a leading zero nibble, to check padding.
	var c []byte
	for i := 0; i < 1<<16; i++ {
		c = mkChunk("tEXt", []byte{byte(i), byte(i >> 8)})
		if c[len(c)-4] == 0 {
			break
		}
	}
	o := expectValid(t, png(ihdr(), c, iend()))
	got := o.Chunks[1].CRC
	if len(got) != 8 || !strings.HasPrefix(got, "00") || strings.ToLower(got) != got {
		t.Fatalf("crc %q not 8 lowercase zero-padded hex digits", got)
	}
	if o.Chunks[2].CRC != "ae426082" {
		t.Fatalf("IEND crc %q", o.Chunks[2].CRC)
	}
}

func TestStdin(t *testing.T) {
	in := png(ihdr(), iend())
	so, se, code := runArgs(t, in, "-")
	if code != 0 {
		t.Fatalf("exit %d stderr %q", code, se)
	}
	if o := decode(t, so); o.Size != 45 || !o.Valid {
		t.Fatalf("%s", so)
	}
}

func TestStdinMalformed(t *testing.T) {
	so, se, code := runArgs(t, []byte{}, "-")
	if code != 2 || !strings.Contains(se, "offset 0") {
		t.Fatalf("exit %d stderr %q", code, se)
	}
	if o := decode(t, so); o.Size != 0 || o.Valid {
		t.Fatalf("%s", so)
	}
}

func expectExit1(t *testing.T, args ...string) {
	t.Helper()
	so, se, code := runArgs(t, nil, args...)
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if so != "" {
		t.Fatalf("stdout must be empty, got %q", so)
	}
	if strings.TrimSpace(se) == "" {
		t.Fatal("stderr must have a diagnostic")
	}
}

func TestUsageNoArgs(t *testing.T) { expectExit1(t) }

func TestUsageTwoArgs(t *testing.T) {
	f := filepath.Join(t.TempDir(), "a.png")
	os.WriteFile(f, png(ihdr(), iend()), 0o644)
	expectExit1(t, f, f)
}

func TestMissingFile(t *testing.T) {
	expectExit1(t, filepath.Join(t.TempDir(), "does-not-exist.png"))
}

func TestDirectory(t *testing.T) { expectExit1(t, t.TempDir()) }

func TestUnreadableFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read mode-000 files")
	}
	f := filepath.Join(t.TempDir(), "x.png")
	os.WriteFile(f, png(ihdr(), iend()), 0o000)
	expectExit1(t, f)
}
