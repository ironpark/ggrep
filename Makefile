GOEXPERIMENT ?= simd
BINARY ?= ggrep
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS ?= -s -w -X github.com/ironpark/ggrep/internal/cli.Version=$(VERSION)

.PHONY: build test bench install clean check-amd64 benchsuite-download benchsuite-linux benchsuite-subtitles benchsuite-all

build:
	GOEXPERIMENT=$(GOEXPERIMENT) go build -ldflags="$(LDFLAGS)" -o $(BINARY) ./cmd/ggrep

test:
	GOEXPERIMENT=$(GOEXPERIMENT) go test -v ./...

bench:
	GOEXPERIMENT=$(GOEXPERIMENT) go test -bench=. -benchmem ./internal/simdsearch ./internal/matcher

benchsuite-download:
	python3 benchsuite/benchsuite --download all

benchsuite-linux: build
	python3 benchsuite/benchsuite '^linux_'

benchsuite-subtitles: build
	python3 benchsuite/benchsuite '^subtitles_'

benchsuite-all: build
	python3 benchsuite/benchsuite

check-amd64:
	GOOS=linux GOARCH=amd64 GOEXPERIMENT=$(GOEXPERIMENT) go build ./...

install:
	GOEXPERIMENT=$(GOEXPERIMENT) go install -ldflags="$(LDFLAGS)" ./cmd/ggrep

clean:
	rm -f $(BINARY)
