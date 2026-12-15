.PHONY: build test clean

build:
	go build -o pngdec .

test: build
	go test ./...

clean:
	rm -f pngdec
