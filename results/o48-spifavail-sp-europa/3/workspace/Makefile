.PHONY: build test

build:
	go build -o pngdec .

test: build
	PNGDEC_BIN=./pngdec go test ./...
