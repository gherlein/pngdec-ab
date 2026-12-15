package main

import (
	"fmt"
	"io"
	"os"
)

func main() {
	args := os.Args[1:]
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: pngdec <file> | pngdec -")
		os.Exit(1)
	}

	var (
		buf []byte
		err error
	)
	if args[0] == "-" {
		buf, err = io.ReadAll(os.Stdin)
	} else {
		buf, err = os.ReadFile(args[0])
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "pngdec: %v\n", err)
		os.Exit(1)
	}

	r := parse(buf)
	os.Stdout.Write(encode(r))
	if r.valid {
		os.Exit(0)
	}
	// Malformed: first error (with its offset) also goes to stderr.
	if len(r.errors) > 0 {
		fmt.Fprintln(os.Stderr, r.errors[0])
	}
	os.Exit(2)
}
