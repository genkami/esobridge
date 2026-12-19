.PHONY: build test generate clean bench bench-compare

build:
	go build -o bin/ ./cmd/...
	go build -o bin/httpd-go ./examples/httpd/go

test:
	go vet ./...
	go test ./...

generate:
	go generate ./examples

clean:
	rm -rf bin

# Measures the Brainfuck and Go HTTP servers (see docs/performance.md).
BENCH_OUT ?= bin/bench.json
BENCH_FLAGS ?=
bench: build
	go run ./internal/bench run -out $(BENCH_OUT) $(BENCH_FLAGS)

# Prints two reports side by side: make bench-compare BEFORE=a.json AFTER=b.json
BEFORE ?= docs/perf/baseline.json
AFTER ?= $(BENCH_OUT)
bench-compare:
	go run ./internal/bench compare $(BEFORE) $(AFTER)
