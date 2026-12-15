BINARY := pngdec

.PHONY: build test clean

build:
	go build -o ./$(BINARY) .

test: build
	PNGDEC_BIN=$(CURDIR)/$(BINARY) go test -count=1 ./...

clean:
	rm -f ./$(BINARY)
