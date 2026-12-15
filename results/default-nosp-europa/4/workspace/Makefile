GO ?= go
BIN := pngdec

.PHONY: build test vet clean

build:
	$(GO) build -o ./$(BIN) .

test: build
	PNGDEC_BIN=$(CURDIR)/$(BIN) $(GO) test -count=1 ./...

vet:
	$(GO) vet ./...

clean:
	rm -f ./$(BIN)
