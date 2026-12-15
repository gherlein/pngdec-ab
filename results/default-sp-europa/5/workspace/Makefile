GO ?= go
BIN := pngdec

.PHONY: all build test vet clean

all: build

build:
	$(GO) build -o ./$(BIN) .

test: build
	PNGDEC_BIN=$(CURDIR)/$(BIN) $(GO) test -count=1 ./...

vet:
	$(GO) vet ./...

clean:
	rm -f ./$(BIN)
