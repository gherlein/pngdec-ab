GO ?= go
BIN := pngdec

.PHONY: build test vet clean

build:
	$(GO) build -o $(BIN) .

# Tests drive the built binary as a subprocess (PNGDEC_BIN, default ./pngdec).
test: build
	PNGDEC_BIN=$${PNGDEC_BIN:-./$(BIN)} $(GO) test -count=1 ./...

vet:
	$(GO) vet ./...

clean:
	$(GO) clean
	rm -f $(BIN)
