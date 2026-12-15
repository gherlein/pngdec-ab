.PHONY: build test

build:
	go build -o pngdec .

test: build
	PNGDEC_BIN=$${PNGDEC_BIN:-./pngdec} go test -count=1 ./...
