# esobridge

[Try the demo](https://esobridge.oyasumi.club/)

Esobridge is a runtime that gives files and sockets to programs that can only read standard input and write standard output.
It does for esoteric languages such as Brainfuck and Whitespace what WASI does for WebAssembly.

```
$ esobridge run -- brainfuck run examples/hello/hello.bf
Hello, World!
```

`esobridge run` starts a guest program as a child process.
The guest writes a request to its standard output, for example "open this file" or "accept a connection".
Esobridge performs the call and writes the result to the standard input of the guest.
The language needs no extension. A Brainfuck program that prints the right bytes can serve HTTP.

The repository contains:

- `esobridge`, the runtime.
- `brainfuck` and `whitespace`, interpreters that are fast enough to run servers.
- Go packages for the wire protocol, the runtime, a guest SDK, and both interpreters.
- Demos: HTTP servers in Brainfuck, Whitespace, and Go, and a website with a TODO list that a Brainfuck program stores in a real SQLite file.

## Install

You need Go 1.25 or later and a Unix-like OS. Esobridge has no dependencies outside the Go standard library.

```
go install github.com/genkami/esobridge/cmd/...@latest
```

This command installs `esobridge`, `brainfuck`, and `whitespace`.

## Run a guest

A guest starts with no permissions. It sees no files, cannot use the network, and has no environment variables.
Each flag of `esobridge run` grants one permission.

```
git clone https://github.com/genkami/esobridge
cd esobridge

esobridge run \
    --dir examples/httpd/www:/:ro \
    --allow-listen 127.0.0.1:8080 \
    --arg 127.0.0.1:8080 -- \
    brainfuck run examples/httpd/brainfuck/httpd.bf
```

This guest is a static file server written in Brainfuck.
It can read `examples/httpd/www` and listen on `127.0.0.1:8080`, and nothing else.
Run `curl -i http://127.0.0.1:8080/` in another terminal to send it a request.
Add `--trace` to log every call that the guest makes.

The interpreters also run programs that do not use esobridge.

```
brainfuck run program.bf
whitespace run program.ws
whitespace asm -o program.ws program.wsa
```

## Write a guest

A guest in any language follows the [protocol](docs/protocol.md).
A request is one opcode byte and its arguments. A response is one status byte and the results.
These bytes write `Hi` to the standard output of the host:

```
guest to host   11 01 02 48 69 00     write(h=1, "Hi")
host to guest   00                    OK
```

A guest in Go uses the `guest` package:

```go
package main

import (
	"fmt"

	"github.com/genkami/esobridge/guest"
)

func main() {
	c := guest.Default()
	fmt.Fprintln(c.Stdout(), "Hello, World!")
	c.Exit(0)
}
```

## Go packages

| Package | Contents |
| --- | --- |
| [`protocol`](protocol) | Opcodes, status codes, and the encoder and decoder of the wire format |
| [`host`](host) | The runtime as a library. It serves one guest over an `io.Reader` and an `io.Writer` |
| [`guest`](guest) | The SDK for guests written in Go |
| [`brainfuck`](brainfuck) | The Brainfuck compiler and virtual machine |
| [`whitespace`](whitespace) | The Whitespace parser, virtual machine, assembler, and disassembler |

## Documentation

- [The protocol](docs/protocol.md): types, calls, status codes, and the pipelining rules.
- [Command-line reference](docs/cli.md): `esobridge`, `brainfuck`, `whitespace`, and the Whitespace assembly language.
- [Examples](examples/README.md): Hello World and the three HTTP servers.
- [The demo site](examples/site/README.md): the website that a Brainfuck program serves, with its SQLite TODO list.
- [Design](docs/design.md): how the runtime and the interpreters work, and why.
- [Performance](docs/performance.md): how fast the Brainfuck servers run and how to measure them.

## Development

```
make build      # build esobridge, brainfuck, whitespace, and httpd-go into ./bin
make test       # go vet and all tests, which include end-to-end tests of the real binaries
make generate   # write the generated examples (.bf, .ws, and the pages of the demo site) again
make bench      # measure the HTTP servers (see docs/performance.md)
```

Go code in `internal/demo` generates the Brainfuck programs in `examples/`.
`internal/sitegen` generates the pages in `examples/site/www` from `examples/site/pages`.
Do not edit a generated file. Change its source, run `make generate`, and commit the result.
The tests fail when a committed file differs from the generated one.

Some tests of the demo site use the `sqlite3` command to check the database files that the Brainfuck program writes.

| Directory | Contents |
| --- | --- |
| `cmd/` | The three commands |
| `protocol/`, `host/`, `guest/`, `brainfuck/`, `whitespace/` | The public Go packages |
| `examples/` | The demos and the files that they serve |
| `internal/bfgen/` | A builder for Brainfuck code: named cells, comparisons, 16-bit arithmetic, decimal conversion |
| `internal/demo/` | The generators of `hello.bf`, `httpd.bf`, and `site.bf` |
| `internal/sitegen/` | The generator of the pages of the demo site |
| `internal/e2e/` | Test helpers that connect a guest to a real host |
| `internal/bench/` | The load generator behind `make bench` |
| `docs/` | Reference and design documents. `docs/perf/` holds the benchmark reports |
