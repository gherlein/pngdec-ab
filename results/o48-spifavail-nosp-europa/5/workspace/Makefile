BINARY := pngdec

.PHONY: build test clean

build:
	go build -o $(BINARY) .

# Tests drive the built binary as a subprocess via PNGDEC_BIN; build it first.
test: build
	PNGDEC_BIN=$(CURDIR)/$(BINARY) go test -count=1 ./...

clean:
	rm -f $(BINARY)
