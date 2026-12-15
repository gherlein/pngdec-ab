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
		fmt.Fprintln(stderr, "usage: pngdec <file>|-")
		return 1
	}
	var data []byte
	var err error
	if args[0] == "-" {
		data, err = io.ReadAll(stdin)
	} else {
		data, err = os.ReadFile(args[0])
	}
	if err != nil {
		fmt.Fprintf(stderr, "pngdec: %v\n", err)
		return 1
	}
	res := parse(data)
	out, err := json.Marshal(res)
	if err != nil {
		fmt.Fprintf(stderr, "pngdec: encoding output: %v\n", err)
		return 1
	}
	if _, err := fmt.Fprintf(stdout, "%s\n", out); err != nil {
		return 1
	}
	if !res.Valid {
		fmt.Fprintf(stderr, "pngdec: malformed PNG: %s\n", res.Errors[0])
		return 2
	}
	return 0
}
