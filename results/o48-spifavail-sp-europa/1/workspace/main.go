package main

import (
	"fmt"
	"io"
	"os"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: pngdec <file>|-")
		os.Exit(1)
	}

	var (
		data []byte
		err  error
	)
	if os.Args[1] == "-" {
		data, err = io.ReadAll(os.Stdin)
	} else {
		data, err = os.ReadFile(os.Args[1])
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "pngdec: %v\n", err)
		os.Exit(1)
	}

	r := parse(data)
	out, encErr := r.encode()
	if encErr != nil {
		fmt.Fprintf(os.Stderr, "pngdec: %v\n", encErr)
		os.Exit(1)
	}
	os.Stdout.Write(out)

	if !r.Valid {
		fmt.Fprintln(os.Stderr, r.Errors[0])
		os.Exit(2)
	}
	os.Exit(0)
}
