package main_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func expectedMinimal() string {
	return fmt.Sprintf(`{"valid":true,"size":61,"signature_valid":true,"chunks":[`+
		`{"type":"IHDR","offset":8,"length":13,"crc":"%08x","crc_valid":true},`+
		`{"type":"IDAT","offset":33,"length":4,"crc":"%08x","crc_valid":true},`+
		`{"type":"IEND","offset":49,"length":0,"crc":"%08x","crc_valid":true}],"errors":[]}`+"\n",
		crcOf("IHDR", ihdrData()), crcOf("IDAT", []byte{1, 2, 3, 4}), crcOf("IEND", nil))
}

func TestValidMinimal(t *testing.T) {
	_, raw, stderr, code := runBytes(t, minimalPNG())
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if raw != expectedMinimal() {
		t.Fatalf("stdout mismatch\n got: %q\nwant: %q", raw, expectedMinimal())
	}
}

func TestIENDCRCKnownValue(t *testing.T) {
	out, _, _, _ := runBytes(t, minimalPNG())
	if got := out.Chunks[2].CRC; got != "ae426082" {
		t.Fatalf("IEND crc = %q, want ae426082", got)
	}
}

func TestCRCZeroPadded(t *testing.T) {
	// Find data whose CRC has a leading zero nibble, so padding is exercised.
	var data []byte
	for i := 0; ; i++ {
		data = []byte(fmt.Sprintf("x%d", i))
		if crcOf("tEXt", data) < 0x10000000 {
			break
		}
	}
	b := cat(pngSig, mkChunk("IHDR", ihdrData()), mkChunk("tEXt", data), mkChunk("IEND", nil))
	out, _, _, code := runBytes(t, b)
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	want := fmt.Sprintf("%08x", crcOf("tEXt", data))
	if out.Chunks[1].CRC != want || len(out.Chunks[1].CRC) != 8 || want[0] != '0' {
		t.Fatalf("crc = %q, want %q", out.Chunks[1].CRC, want)
	}
}

func TestCompactJSON(t *testing.T) {
	_, raw, _, _ := runBytes(t, minimalPNG())
	if !strings.HasSuffix(raw, "\n") || strings.Count(raw, "\n") != 1 {
		t.Fatalf("want exactly one trailing newline: %q", raw)
	}
	if strings.ContainsAny(strings.TrimSuffix(raw, "\n"), " \t\r") {
		t.Fatalf("output not compact: %q", raw)
	}
}

func TestStdin(t *testing.T) {
	stdout, stderr, code := run(t, minimalPNG(), "-")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if stdout != expectedMinimal() {
		t.Fatalf("stdin output mismatch\n got: %q\nwant: %q", stdout, expectedMinimal())
	}
}

func TestUsageNoArgs(t *testing.T) {
	stdout, stderr, code := run(t, nil)
	if code != 1 || stdout != "" || stderr == "" {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestUsageTwoArgs(t *testing.T) {
	stdout, stderr, code := run(t, nil, "a", "b")
	if code != 1 || stdout != "" || stderr == "" {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestMissingFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "nope.png")
	stdout, stderr, code := run(t, nil, p)
	if code != 1 || stdout != "" || stderr == "" {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestDirectoryArg(t *testing.T) {
	stdout, stderr, code := run(t, nil, t.TempDir())
	if code != 1 || stdout != "" || stderr == "" {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestUnreadableFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read anything")
	}
	p := filepath.Join(t.TempDir(), "locked.png")
	if err := os.WriteFile(p, minimalPNG(), 0o000); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := run(t, nil, p)
	if code != 1 || stdout != "" || stderr == "" {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}
