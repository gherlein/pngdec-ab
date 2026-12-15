package main_test

import (
	"path/filepath"
	"testing"
)

func expectIOError(t *testing.T, r result) {
	t.Helper()
	if r.code != 1 || r.stdout != "" || r.stderr == "" {
		t.Fatalf("want exit 1, empty stdout, stderr diagnostic; got code %d stdout %q stderr %q", r.code, r.stdout, r.stderr)
	}
}

func TestNoArgs(t *testing.T)  { expectIOError(t, run(t, nil)) }
func TestTwoArgs(t *testing.T) { expectIOError(t, run(t, nil, "a", "b")) }

func TestMissingFile(t *testing.T) {
	expectIOError(t, run(t, nil, filepath.Join(t.TempDir(), "nope.png")))
}

func TestDirectory(t *testing.T) { expectIOError(t, run(t, nil, t.TempDir())) }

func TestStdinValid(t *testing.T) {
	b := png(ihdr(), chunk("IDAT", []byte{7}), iend())
	r := run(t, b, "-")
	o := decode(t, r)
	if r.code != 0 || !o.Valid || o.Size != len(b) || len(o.Chunks) != 3 {
		t.Fatalf("code %d stdout %q stderr %q", r.code, r.stdout, r.stderr)
	}
}

func TestStdinEmpty(t *testing.T) {
	r := run(t, []byte{}, "-")
	o := decode(t, r)
	if r.code != 2 || o.Size != 0 || o.SignatureValid || len(o.Chunks) != 0 || len(o.Errors) == 0 {
		t.Fatalf("code %d stdout %q", r.code, r.stdout)
	}
}
