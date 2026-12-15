BIN := pngdec

.PHONY: build test clean

build:
	go build -o ./$(BIN) .

test: build
	go vet ./...
	PNGDEC_BIN=$(CURDIR)/$(BIN) go test -count=1 ./...

clean:
	rm -f ./$(BIN)
