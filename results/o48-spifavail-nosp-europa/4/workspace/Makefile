BINARY := pngdec
PNGDEC_BIN ?= ./$(BINARY)

.PHONY: build test clean

build:
	go build -o $(BINARY) .

# Tests drive the built binary as a subprocess via PNGDEC_BIN; build first so
# the binary exists. The test code itself never builds the binary.
test: build
	PNGDEC_BIN=$(PNGDEC_BIN) go test -count=1 ./...

clean:
	rm -f $(BINARY)
