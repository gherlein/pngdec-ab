// Command pngdec reports the chunk structure of a PNG file as compact JSON.
//
// Usage:
//
//	pngdec <file>   read the named file
//	pngdec -        read standard input
//
// Exit codes: 0 well-formed, 2 malformed (JSON still written), 1 usage/I-O error.
package main

import (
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
	var (
		data []byte
		err  error
	)
	if args[0] == "-" {
		data, err = io.ReadAll(stdin)
	} else {
		data, err = os.ReadFile(args[0])
	}
	if err != nil {
		fmt.Fprintf(stderr, "pngdec: %v\n", err)
		return 1
	}

	res := Parse(data)
	if _, err := stdout.Write(append(res.JSON(), '\n')); err != nil {
		fmt.Fprintf(stderr, "pngdec: writing output: %v\n", err)
		return 1
	}
	if res.Valid() {
		return 0
	}
	for _, e := range res.Errors {
		fmt.Fprintf(stderr, "pngdec: %s\n", e)
	}
	return 2
}
