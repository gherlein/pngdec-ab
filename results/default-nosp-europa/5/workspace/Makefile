GO ?= go
BIN := pngdec

.PHONY: build test clean

build:
	$(GO) build -o ./$(BIN) .

test: build
	PNGDEC_BIN=$${PNGDEC_BIN:-./$(BIN)} $(GO) test -count=1 ./...

clean:
	rm -f ./$(BIN)
