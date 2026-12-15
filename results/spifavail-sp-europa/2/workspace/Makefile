.PHONY: build test clean

build:
	go build -o pngdec .

test:
	go vet ./...
	go test -count=1 ./...

clean:
	rm -f pngdec
