// Command pngdec reports the chunk structure of a PNG file as compact JSON.
//
// Usage:
//
//	pngdec <file>   read the named file
//	pngdec -        read standard input
//
// Exit status: 0 well-formed, 2 malformed, 1 usage or I/O error.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, "usage: pngdec <file|->")
		return 1
	}
	b, err := readInput(args[0], stdin)
	if err != nil {
		fmt.Fprintf(stderr, "pngdec: %v\n", err)
		return 1
	}
	r := parse(b)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(r); err != nil {
		fmt.Fprintf(stderr, "pngdec: encoding output: %v\n", err)
		return 1
	}
	if _, err := stdout.Write(buf.Bytes()); err != nil {
		fmt.Fprintf(stderr, "pngdec: writing output: %v\n", err)
		return 1
	}
	if !r.Valid {
		fmt.Fprintf(stderr, "pngdec: malformed PNG: %s\n", r.Errors[0])
		return 2
	}
	return 0
}

func readInput(name string, stdin io.Reader) ([]byte, error) {
	if name == "-" {
		b, err := io.ReadAll(stdin)
		if err != nil {
			return nil, fmt.Errorf("reading standard input: %w", err)
		}
		return b, nil
	}
	// os.ReadFile fails on directories ("is a directory"), missing and unreadable files.
	return os.ReadFile(name)
}
