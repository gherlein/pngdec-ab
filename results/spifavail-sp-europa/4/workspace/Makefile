.PHONY: build test clean

build:
	go build -o pngdec .

test: build
	go vet ./...
	PNGDEC_BIN=$${PNGDEC_BIN:-$(CURDIR)/pngdec} go test -count=1 ./...

clean:
	rm -f pngdec
