.PHONY: build test

build:
	go build -o pngdec .

test: build
	go vet ./...
	go test -count=1 ./...
