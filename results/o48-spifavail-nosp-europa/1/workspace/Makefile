BINARY := pngdec

.PHONY: build test clean

# build produces the binary at ./pngdec
build:
	go build -o $(BINARY) .

# test builds the binary (the suite drives it as a subprocess) then runs the suite
test: build
	go test -count=1 ./...

clean:
	rm -f $(BINARY)
