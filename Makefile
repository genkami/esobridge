.PHONY: build test generate clean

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
