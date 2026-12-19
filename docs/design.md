# Design

This document explains how the runtime and the interpreters work, and why they are built this way.
The design of the demo site server is in [its own document](../examples/site/README.md#how-the-server-works).

## Overview

```
                 ┌──────────────────────── esobridge run ────────────────────────┐
                 │                                                               │
 ┌────────┐ stdout│  ┌──────────┐   ┌──────────────┐   ┌───────────────────────┐ │
 │ guest  ├──────┼─▶│ protocol │──▶│ host.Host    │──▶│ handle table (0..255) │ │
 │ process│◀─────┼──│ codec    │◀──│ (dispatcher) │   │ stdio / file / dir /  │ │
 └────────┘ stdin │  └──────────┘   └──────┬───────┘   │ conn / listener       │ │
                 │                         │           └───────────────────────┘ │
                 │                 ┌───────┴────────┐                            │
                 │                 │ vfs (os.Root)  │  netPolicy                 │
                 │                 └────────────────┘                            │
                 └───────────────────────────────────────────────────────────────┘
```

The guest writes requests to its standard output and reads responses from its standard input.
The host handles them one at a time. The host has no concurrency except for cancellation.

Dependencies point one way: `cmd` imports `host`, `guest`, and the interpreters, and those import `protocol`.
Nothing depends on a module outside the Go standard library.

## The protocol package

`protocol.Reader` and `protocol.Writer` encode and decode `u8`, `int`, and `bytes`, and nothing else. The host and the Go guest SDK share them.

- `Reader.NextChunk` returns a `bytes` value chunk by chunk. A caller handles data of unlimited length, such as the data of `write`, in constant memory.
- `Reader.Bytes(limit)` reads a whole value up to a limit. When the value exceeds the limit, the reader discards the rest of the value before it reports the error, so the stream stays in sync.
- Input that cannot be recovered from, a malformed `int` or the end of input in the middle of a value, is returned as `ErrMalformed` or `io.ErrUnexpectedEOF`. The host treats both as protocol violations.

## The host package

`host.New(Config)` creates a `Host` with fixed permissions: mounts, network policy, arguments, and environment variables.
`Host.Serve(ctx, r, w)` handles one session.
The transport is an `io.Reader` and an `io.Writer`. The same code serves a child process over pipes in the command and an in-process interpreter over `io.Pipe` in the tests.

### Dispatch

The host looks up the handler of an opcode in a table of 256 entries.
Each handler reads all its arguments, performs the call, and then writes the status and the results.
A handler reads all its arguments even when it already knows that the call fails. Otherwise the stream would lose sync.
The host flushes the response once per handler.

### Handles

A `handle` only has to implement `io.Closer`.
For each operation the host asserts a small interface, such as `io.Reader`, `io.Writer`, `io.Seeker`, or `deadliner`. A handle that does not implement the interface fails with `ENOTSUP`.

| Kind | Backed by | Operations |
| --- | --- | --- |
| `stdioHandle` | Standard input, output, or error of the host | read, write |
| `fileHandle` | `*os.File` | read, write, seek |
| `dirHandle` | `*os.File` of a directory | readdir |
| `connHandle` | `*net.TCPConn` and a read buffer | read, write, shutdown, addr, set_timeout |
| `listenerHandle` | `*net.TCPListener` | accept, addr, set_timeout |

A new handle gets the lowest free number.
Socket reads go through a `bufio.Reader`, so that a guest that reads one byte per `read` does not cause one system call per byte.

### File system

Each mount has one `os.Root`.
The host cleans a guest path with `path.Clean("/" + p)`, which keeps `..` from leading above `/`.
It then selects the mount with the longest matching prefix and passes the rest of the path to `os.Root`.
`os.Root` prevents an escape from the mount through symbolic links or races at the level of the OS.
The file system layer refuses writes to a read-only mount.

### Network policy

Before `listen` and `dial`, the host compares the string that the guest passed with the allowed patterns.
It does not compare resolved addresses. The allow list states which names the guest may use, and the result must not depend on DNS.

### Cancellation and termination

`Serve` watches `ctx`. When the context is cancelled, `Serve` closes every handle.
A call that blocks in `accept` or `read` then returns an error, and the loop ends with `ctx.Err()`.
The handle table is protected by a mutex for this purpose only.

### Status codes

`toErrno` converts every Go error to a status code in one place. It uses `errors.Is` for values such as `fs.ErrNotExist` and `syscall.Errno`, and `net.Error.Timeout()`.
An error that it cannot classify becomes `EIO`.

## Why pipelining works

The host writes responses in order, one at a time.
It writes a response of 1024 bytes or less immediately. Such a response is much smaller than the pipe buffer of the OS (64 KiB on Linux, at least 16 KiB on macOS), so the write does not block even when the guest is not reading.

For a response above 1024 bytes, the host keeps the part that the pipe did not accept as pending, and `Serve` returns to read the next request.
Without this rule a deadlock is possible. A guest that forwards a large `read` response as a `write` request writes the request while the host writes the response. Both pipes fill up, and each side waits for the other.

When the transport is a pair of OS files, `fileDuplex` (`host/duplex.go`) does the work inside the read of the next request.
It waits in `select(2)` until the guest has sent request bytes or the response pipe accepts more bytes, and writes the pending part as the pipe allows.
All of this runs on the goroutine of `Serve`.
An earlier version wrote the pending part from a second goroutine. With `GOMAXPROCS=1`, waking a goroutine during a blocking read waits for the scheduler to take the P back, and each large response was delayed by tens of microseconds.
For other transports, such as `io.Pipe` in tests, `responseWriter` (`host/respwriter.go`) writes from a second goroutine.

Both implementations finish the pending part before they write the next response. The order of responses is kept, and at most one large response of about 64 KiB is pending.
The host must hand a response to the transport in a single `Write`, so the buffer of `protocol.Writer` is larger than the largest response.

### How the Brainfuck servers use it

The Brainfuck HTTP server sends `read(file, 65535)` and forwards the response as the request `write(conn, ...)` while it reads it. The contents of the file are never stored on the tape.
After it has written the `write` request, the server sends the next `read(file, 65535)` before it reads the one-byte status of the `write`.
The `write` response is under 1024 bytes and the `read` is the one request ahead that the rules allow. One exchange with the host carries up to 64 KiB.
When the `write` fails, the server discards the response of the `read` that it already sent, and closes the connection.

The server also reduces the fixed exchanges of a request in the same way.
It sends `read(conn)` right after `set_timeout`, `open` right after the `write` of the access log, and the first `read(file)` right after the `write` of the response header. Each pair returns in one exchange.
It counts the statuses of `close(file)`, `close(conn)`, and the `write` of a 404 response in a cell, and reads them together at the end.
A request for a small file takes 6 exchanges.

## The esobridge command

`esobridge run` does the following:

1. It builds a `host.Config` from the flags.
2. It starts the child process and connects its standard input and output to `Host.Serve` through pipes. The standard error is inherited.
3. It converts SIGINT and SIGTERM to a cancellation of the context.
4. It cleans up the child and selects the exit code from the result of `Serve`: a call to `exit`, the end of input, a protocol violation, or a cancellation.

The host side of the pipes stays in blocking mode.
`os.Pipe` registers a pipe with the poller of the Go runtime. Each read that waits for the guest then costs a failed read, a wait in the poller, and a second read.
The protocol is a strict exchange that waits for the guest on every call, so plain blocking I/O needs fewer system calls per exchange.

The guest runs in its own process group, and the host sends signals to the group.
A guest that was started through `sh -c` would otherwise leave grandchildren behind. This is why esobridge supports only Unix-like systems.
When the guest exits first, the host gives the session one second to handle the requests that are still in the pipe, typically a final `exit`, and then ends the session.

## The Brainfuck interpreter

The interpreter compiles the source to an intermediate representation (IR) once and then runs the IR.

- A run of `+` and `-`, or of `<` and `>`, becomes one instruction.
- `[-]` and `[+]` become `clear`.
- A loop that only moves the pointer, such as `[>]` or `[<<]`, becomes `scan`.
- A loop that takes 1 from the current cell on each turn and adds constants to other cells, such as `[->+>++<<]`, becomes a list of `mul` instructions and a `clear`.
- Pointer moves in straight-line code, between loop boundaries and scans, are folded into offsets. Each instruction addresses its cell at an offset from the pointer. The pointer moves once, before the next jump or scan and at the end of the program. `[->,.<]` takes 4 instructions per turn instead of 7.
- A counted I/O loop becomes `ioloop`. After folding, the body of such a loop takes 1 from its test cell and otherwise only reads into or writes other cells with `,` and `.`. The loop is equal to repeating that I/O `tape[ptr]` times and then setting `tape[ptr]` to 0. The interpreter runs the I/O sequence n times without dispatching each instruction.
- An `ioloop` whose only I/O is `,` and `.` on one cell copies n bytes from input to output. The interpreter copies all the input that is already buffered in one step. The HTTP servers forward `read` responses to `write` requests with this loop.
- Brackets are matched at compile time, and each jump holds its target.

The optimizations keep the behavior of the original commands.
After runs are merged, the pointer in straight-line code visits only cells that some instruction accesses, and the last position. The interpreter checks the bounds at each access and at the final move, so an out-of-range error occurs at the same place as before folding.
The byte-by-byte path of `ioloop`, which flushes the output before it reads, runs only when the input buffer is empty. The handling of the end of input, the time of each flush, and the errors are the same as for the plain loop.

The tape is a `[]byte` that doubles when the program accesses a cell past its right end, up to a limit.

`Program.String` lists the IR, one instruction per line. The tests use it to check that each optimization takes effect, for example that `[-]` compiles to one `clear`.

## The Whitespace interpreter

- The parser turns the source into a list of instructions and resolves each label to an instruction index. It reports undefined and duplicate labels.
- The virtual machine has a stack of `int64`, a call stack, and a heap. The heap is a dense array for small non-negative addresses and a map for the rest.
- The assembler uses the same instruction table to convert between assembly text, instructions, and Whitespace source.

## How the examples are made

- **Brainfuck.** `Gen` in `internal/bfgen` writes Brainfuck while it tracks the position of the pointer by cell number. It offers constructs such as `While`, `IfElse`, `Copy`, and constant output. `internal/demo` uses it to generate `hello.bf`, `httpd.bf`, and `site.bf`.
- **Whitespace.** The readable assembly file (`.wsa`) is the source. `whitespace asm` produces the `.ws` file.
- The generated `.bf` and `.ws` files are committed. Tests check that a new generation gives the same files.

The Brainfuck HTTP server stores the request path on the right of the tape in every second cell. It uses the free cell next to each byte to write the chunk length `0x01` when it sends the path.
To append a byte, the server carries the value to the right through the free cells, one element per multiply loop, and drops it into the first free element. The cost is proportional to the length of the path.

The server reads a request through `reader` (`internal/demo/bfio.go`).
`reader` sends one `read(conn, 4096)` and takes the bytes of the response chunks one at a time. It keeps two cells of state, the number of bytes left in the chunk and whether the response continues. It never stores the data on the tape.
When the response is used up, `reader` sends the next `read`. When the server stops parsing early, `drain` discards the rest of the response before the next call.

## Tests

- `protocol`: round trips of the encoder and decoder, and malformed input.
- `host`: every opcode and the borders of the sandbox (path escape, read-only mounts, refused network calls), with the Go guest SDK as the client.
- `brainfuck`, `whitespace`: unit tests for each instruction, and tests that each optimization behaves like the plain commands.
- `examples`: each demo connected to a host in process, with requests from a real HTTP client.
- `cmd/esobridge`: end-to-end tests that build the real binaries and run them as child processes.
- `internal/sitegen`: the committed pages of the demo site are equal to the generated ones.
