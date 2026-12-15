.PHONY: build test vet clean

build:
	go build -o pngdec .

# Tests drive the built binary as a subprocess (PNGDEC_BIN, default ./pngdec).
test: build
	go test -count=1 ./...

vet:
	go vet ./...

clean:
	rm -f pngdec
