package main

import (
	"encoding/json"
	"fmt"
)

type chunkJSON struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int    `json:"length"`
	CRC      string `json:"crc"`
	CRCValid bool   `json:"crc_valid"`
}

type resultJSON struct {
	Valid          bool        `json:"valid"`
	Size           int         `json:"size"`
	SignatureValid bool        `json:"signature_valid"`
	Chunks         []chunkJSON `json:"chunks"`
	Errors         []string    `json:"errors"`
}

// encode renders the result as a single compact JSON object followed by one newline.
func encode(r result) []byte {
	out := resultJSON{
		Valid:          r.valid,
		Size:           r.size,
		SignatureValid: r.signatureValid,
		Chunks:         make([]chunkJSON, 0, len(r.chunks)),
		Errors:         r.errors,
	}
	if out.Errors == nil {
		out.Errors = []string{}
	}
	for _, c := range r.chunks {
		out.Chunks = append(out.Chunks, chunkJSON{
			Type:     c.typ,
			Offset:   c.offset,
			Length:   c.length,
			CRC:      fmt.Sprintf("%08x", c.crc),
			CRCValid: c.crcValid,
		})
	}
	b, err := json.Marshal(out)
	if err != nil {
		// Our inputs (ASCII type strings, hex CRCs, ASCII error messages) never
		// fail to marshal; treat an error as fatal programmer mistake.
		panic(err)
	}
	b = append(b, '\n')
	return b
}
