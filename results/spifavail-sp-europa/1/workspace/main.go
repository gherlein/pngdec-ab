// Command pngdec reports the chunk structure of a PNG file as JSON.
package main

import (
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
	data, err := readInput(args[0], stdin)
	if err != nil {
		fmt.Fprintf(stderr, "pngdec: %v\n", err)
		return 1
	}
	r := parse(data)
	out, err := json.Marshal(r)
	if err != nil {
		fmt.Fprintf(stderr, "pngdec: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "%s\n", out)
	if !r.Valid {
		fmt.Fprintf(stderr, "pngdec: malformed PNG: %s\n", r.Errors[0])
		return 2
	}
	return 0
}

func readInput(name string, stdin io.Reader) ([]byte, error) {
	if name == "-" {
		return io.ReadAll(stdin)
	}
	return os.ReadFile(name)
}
