GOEXPERIMENT ?= simd
BINARY ?= gg
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS ?= -s -w -X github.com/ironpark/ggrep/internal/cli.Version=$(VERSION)

.PHONY: build test bench bench-fd bench-find bench-grep bench-rg-ext bench-regexp-ecosystem bench-charts install clean check-amd64 benchsuite-download benchsuite-linux benchsuite-subtitles benchsuite-all

build:
	GOEXPERIMENT=$(GOEXPERIMENT) go build -ldflags="$(LDFLAGS)" -o $(BINARY) ./cmd/gg

test:
	GOEXPERIMENT=$(GOEXPERIMENT) go test -v ./...

bench:
	GOEXPERIMENT=$(GOEXPERIMENT) go test -run=^$$ -bench=. -benchmem ./internal/simdsearch ./internal/dfa ./internal/backref ./internal/ignore ./internal/printer ./internal/searcher ./internal/index ./internal/types ./internal/walker ./regexp
	GOEXPERIMENT=$(GOEXPERIMENT) go test -run=^$$ -bench='^Benchmark(Prefilter|MatcherStrategies)' -benchmem ./internal/matcher

bench-fd: build
	python3 bench/bench_fd.py --gg ./$(BINARY) --cache

bench-find: build
	python3 bench/bench_find.py --gg ./$(BINARY)

bench-grep: build
	python3 bench/bench_grep.py --gg ./$(BINARY)

bench-rg-ext: build
	python3 bench/bench_rg_ext.py --gg ./$(BINARY) $(EXTRA)

bench-regexp-ecosystem:
	cd bench/regexp && GOEXPERIMENT=$(GOEXPERIMENT) go test -run=^$$ -bench=. -benchmem

bench-charts:
	python3 bench/gen_svgs.py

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
	GOEXPERIMENT=$(GOEXPERIMENT) go install -ldflags="$(LDFLAGS)" ./cmd/gg

clean:
	rm -f $(BINARY)
