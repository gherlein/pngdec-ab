BIN := pngdec
export PNGDEC_BIN := ./$(BIN)

.PHONY: build test clean

build:
	go build -o $(BIN) .

test: build
	go test -count=1 ./...

clean:
	rm -f $(BIN)
