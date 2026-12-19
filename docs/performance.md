# Performance

This document reports how fast the Brainfuck HTTP servers run under esobridge, how the numbers were measured, and what made the servers fast.
The Go guest (`examples/httpd/go`), which serves the same files, is the reference.

## Results

`httpd.bf` serves a 20 KiB page 6,447 times per second on one connection, with a 95th percentile (p95) response time of 0.17 ms.
The Go guest reaches 7,047 requests per second and 0.16 ms. For a 1 MiB file, `httpd.bf` is faster than the Go guest.
No cell had an error.

| File | Connections | Metric | First version | `httpd.bf` | Go guest |
| --- | --- | --- | --- | --- | --- |
| page (20 KiB) | 1 | req/s | 294.3 | 6,447.0 | 7,047.4 |
| page | 1 | p95 | 3.54 ms | 0.17 ms | 0.16 ms |
| page | 8 | req/s | 303.2 | 8,524.2 | 9,215.2 |
| page | 8 | p95 | 27.09 ms | 0.99 ms | 0.93 ms |
| small (22 B) | 1 | p95 | 2.92 ms | 0.15 ms | 0.13 ms |
| small | 8 | p95 | 22.16 ms | 0.85 ms | 0.76 ms |
| large (1 MiB) | 1 | p95 | 32.24 ms | 0.93 ms | 1.08 ms |
| large | 8 | p95 | 255.69 ms | 6.88 ms | 8.17 ms |

The "First version" column is the Brainfuck server before the optimizations below (`docs/perf/baseline.json`). The other columns are from `docs/perf/final.json`.
The resident memory of the Brainfuck guest is 3.6 MB, against 11 MB for the Go guest. The host uses 9.4 to 10.0 MB. The median startup time is 7.1 ms.

The numbers are from one machine: Apple M4 (10 cores), 32 GB, macOS 15, Go 1.25.0.
Absolute values differ on another machine. Compare servers that you measured on the same machine in the same run.
On Linux (arm64 in Docker), the tests pass and a short run had no errors, but no table in this document is from Linux.

## Reproduce the measurement

```
make bench                                  # measure and write bin/bench.json
make bench-compare AFTER=bin/bench.json     # print docs/perf/baseline.json beside the new report
```

`make bench` builds the binaries, starts `httpd.bf`, the Go guest, and the demo site server under `esobridge run`, and measures them. It takes about 6 minutes.
The load generator is the Go program in `internal/bench`. It needs no external tool.
`BENCH_FLAGS` changes the conditions, for example `make bench BENCH_FLAGS='-trials 3 -duration 1s'`. `go run ./internal/bench run -h` lists the flags.

## Method

| Item | Value |
| --- | --- |
| Files | `small`: 22 bytes of text. `page`: 20 KiB of HTML like a documentation page. `large`: 1 MiB of binary data with every byte value |
| File contents | `internal/bench/fixtures.go` generates the same contents on every run from a fixed seed. The report records the SHA-256 of each file |
| Request | A `GET` of 483 bytes with the headers of a desktop browser navigation |
| Connections | 1 and 8 at a time. Each client reads the whole response before it sends the next request |
| Trials | For each cell (server, file, connections) the server starts again. After a warm-up of 0.5 seconds come 5 trials of 2 seconds. The servers take turns |
| CPU | `GOMAXPROCS=1` for all processes of the server (esobridge and the guest), `GOMAXPROCS=4` for the load generator |
| Verification | Every response must have status 200 and a body that is equal to the file byte for byte. A mismatch, a connection error, and a 60-second timeout count as errors |

The report contains these values:

- **Throughput.** Verified responses divided by elapsed time. The median, minimum, and maximum of the 5 trials.
- **p50 and p95 response time.** From the start of the connection to the end of the response, as nearest-rank percentiles over the requests of all 5 trials.
- **Error rate.** Errors divided by responses plus errors.
- **Peak memory.** The largest resident set size of the host and of the guest, sampled with `ps` every 100 ms.
- **Startup time.** From the start of `esobridge run` to the first correct response. It is reported apart from the steady state.

The Go guest serves as a control. When a change does not touch the host, a change in the numbers of the Go guest shows that the state of the machine changed between two runs.

### Target

The server is meant for one vCPU, which is why the server side runs with `GOMAXPROCS=1`.
A page view is one HTML page and a few small files. Browsers open about 6 connections per host, so 8 connections at a time happen even on a small site.
The server handles one connection at a time. With 8 connections, the last one waits for the other 7, and p95 is about 8 times the time of one request.

The targets for `page` were 1,000 requests per second, a p95 of 1.0 ms on 1 connection, and a p95 of 10 ms on 8 connections, with no errors.
With a p95 of 1 ms, 8 visitors who each send 5 requests get all responses within about 40 ms, less than one network round trip.

## What made it fast

The first version of `httpd.bf` needed about 530 exchanges with the host for one request: 483 calls of `read(conn, 1)` for the 483 request bytes, 21 pairs of `read(file, 1000)` and `write`, and 7 other calls.
One exchange cost about 6.4 µs. Both processes spent their time on pipe I/O and process switches, and almost none on Brainfuck commands.

Each row below is one change. The numbers are for `page` and `large` on 1 connection.

| Change | page req/s | page p95 | large p95 |
| --- | --- | --- | --- |
| First version | 294 | 3.54 ms | 32.2 ms |
| Read the request with `read(conn, 4096)` | 1,259 | 0.82 ms | 29.7 ms |
| Send the next `read` of the file right after the `write` | 1,572 | 0.66 ms | 22.0 ms |
| Use blocking I/O on the pipes between host and guest | 1,686 | 0.62 ms | 21.1 ms |
| Let the host read requests while it delivers a large response | 2,327 | 0.50 ms | 11.1 ms |
| Interpreter: fold pointer moves into offsets | 2,775 | 0.38 ms | 8.4 ms |
| Interpreter: run counted I/O loops in one step | 4,630 | 0.23 ms | 0.90 ms |
| Send fixed calls without waiting for their statuses | 5,153 | 0.21 ms | 0.89 ms |
| Append to the path in linear time | 5,936 | 0.18 ms | 0.85 ms |
| Fewer commands to skip a header byte | 6,534 | 0.17 ms | 0.90 ms |

**Read the request in one call.** `reader` in `internal/demo/bfio.go` sends one `read(conn, 4096)` and takes the bytes of the response from the chunks one at a time. It keeps two cells of state. This change alone met every target.

**One exchange per chunk of the file.** The server forwards the response of `read(file)` as the request `write(conn)`. The status of a `write` is one byte, within the 1024 bytes that a guest may leave unread. The server sends the next `read` right after the `write` and receives both responses in one exchange.

**Blocking pipes.** `os.Pipe` registers the pipe with the poller of the Go runtime. Each wait for the guest cost a failed read, a wait in `kevent`, and a second read. The protocol waits for the peer on every call, so plain blocking I/O is cheaper. The Go guest became 7 to 13% faster too.

**64 KiB per exchange.** The limit of 1000 bytes per `read` came from the 1024-byte rule. The protocol gained a second rule: a guest may send one request before it has read a response of any size. The host keeps the unwritten part of a large response pending and waits in `select(2)` for request bytes or for room in the response pipe. `httpd.bf` now uses `read(file, 65535)` and moves 1 MiB in 17 exchanges instead of about 2,100. [Design](design.md#why-pipelining-works) describes the mechanism.

**Folded pointer moves.** After the previous change the guest used 94% of the time for `large`, and half of that was the fetch and dispatch of instructions. The interpreter now addresses cells at offsets and moves the pointer once before each jump. The copy loop `[->,.<]` takes 4 instructions per turn instead of 7.

**Counted I/O loops.** A loop that takes 1 from its test cell per turn and otherwise only does `,` and `.` on other cells has a closed form, like `[-]` and multiply loops. The interpreter runs it as one instruction. When `,` and `.` use one cell, it copies all buffered input in one step. A copy of 1 MiB went from 6.8 ms to 0.086 ms.

**Fewer exchanges per request.** The server sends `read(conn)` right after `set_timeout`, `open` right after the log `write`, and the first `read(file)` right after the header `write`. It counts the statuses of the two `close` calls and reads them at the end. A small file takes 6 exchanges instead of 10.

**Fewer commands per request byte.** An in-process benchmark of the Brainfuck code alone (`BenchmarkServeRequest`) showed 69 µs per request. Appending a byte to the path cost "byte value × path length" and now costs the path length. The loop that skips header bytes ran 74 instructions per byte and now runs 53. The request takes 35 µs.

None of these changes depends on a particular page, path, or benchmark. The Brainfuck program still parses HTTP and builds the response, and the file contents still pass through the tape. The protocol has no call like `sendfile`.

### Changes that did not help

| Change | Result | Reason |
| --- | --- | --- |
| A Unix domain socket pair in place of the pipes | page −5%, `large` of the Go guest −54% | Slower for both guests |
| Write large responses from a second goroutine | Brainfuck +17%, Go guest −30 to −63% | With `GOMAXPROCS=1`, the handover of the P delays each large response by about 57 µs. Replaced by the `select(2)` loop |
| Interpreter: merge a clear and the add that follows it | −6% in process, no difference end to end | About 3 µs per request, less than the variation between runs |
| Test "bytes left in the chunk" once per request byte | No difference | The estimate of the instruction count was wrong. The header skip loop was the main cost |

### Notes on measuring

- The CPU profile on macOS reported almost all guest time inside `write(2)`. The CPU time from `ps` and a benchmark without system calls showed that the time was in the interpreter loop. Check a profile against CPU time and an in-process benchmark.
- The variation between the trials of one run was about ±2% per cell. Between runs it was up to 4% for the Go guest. A smaller difference counts as no difference.

## The demo site server

The same benchmark measured `examples/site/site.bf` together with `httpd.bf` and the Go guest (`docs/perf/site.json`).
This run was measured before the pages gained the link to the repository. `site.bf` had 2,365,224 bytes, and the top page had 11,900 bytes.

| File | Connections | Metric | `site.bf` | `httpd.bf` | Go guest |
| --- | --- | --- | --- | --- | --- |
| page (20 KiB) | 1 | req/s | 2,731.3 | 3,120.0 | 3,323.9 |
| page | 1 | p95 | 0.46 ms | 0.44 ms | 0.43 ms |
| page | 8 | req/s | 3,472.2 | 4,137.1 | 4,399.3 |
| page | 8 | p95 | 3.93 ms | 3.37 ms | 3.72 ms |
| sitepage (11,900 B) | 1 | p95 | 0.40 ms | 0.37 ms | 0.34 ms |
| sitepage | 8 | p95 | 3.49 ms | 3.86 ms | 4.36 ms |
| small (22 B) | 1 | p95 | 0.39 ms | 0.36 ms | 0.33 ms |
| large (1 MiB) | 1 | p95 | 4.02 ms | 3.87 ms | 5.04 ms |
| todo (10 items, 5,045 B) | 1 | req/s | 549.4 | | |
| todo | 1 | p95 | 2.50 ms | | |
| todo | 8 | req/s | 589.6 | | |
| todo | 8 | p95 | 16.45 ms | | |

No cell had an error. The median startup time is 16.7 ms for `site.bf`, 8.6 ms for `httpd.bf`, and 9.8 ms for the Go guest. The guest uses 16.4 MB for `site.bf` and 3.7 MB for `httpd.bf`.

**Do not compare the absolute values of this table with the first table.**
The machine was under load from other processes during this run, with a load average of 5 to 7.
`httpd.bf` and the Go guest, whose code was the same in both runs, were 27 to 36% slower than in an earlier run of the same benchmark.
Compare `site.bf` with `httpd.bf` within this run.

What the cells measure:

- `sitepage` is the top page of the demo site, `examples/site/www/index.html`. All three servers serve it.
- `todo` is `GET /todo/` for a visitor with 10 items. 3 items are completed, and one title needs HTML escaping. Before each measurement the benchmark creates the visitor and the items over HTTP and checks the list. Every later response must be equal to that body.

How to read the results:

- **Static files meet the targets.** `site.bf` serves 3 to 16% fewer requests per second than `httpd.bf`. It makes one more call per connection, the `stat` for `Content-Length` (12 calls against 11, counted with `--trace`). We think that the rest of the difference is the cost of parsing: `site.bf` compares every header name with `Cookie` and `Content-Length` and matches routes and extensions. An in-process benchmark has not confirmed this.
- **The TODO list does not meet the targets for static pages.** One view makes 20 calls with no items, 29 with 1 item, and 110 with 10 items. Each item adds about 9 calls, because the server scans the cells twice. Measured with `curl` on a quiet machine, the median was 0.37 ms for 0 items, 1.38 ms for 10, and 2.42 ms for 20, the maximum. [The demo site document](../examples/site/README.md#known-limitations) describes what a fix needs.
- **Startup** takes about 8 ms longer for `site.bf` than for `httpd.bf`. We think that the time goes to reading 2.4 MB of source and compiling it to about 120,000 instructions. The compiled program is also why the guest uses more memory. Startup happens once and does not affect page views.

## Open work

- The servers handle one connection at a time. On 8 connections, p95 is about 8 times the time of one request. Handling several connections needs a call like `poll` or several guest processes.
- Of the 0.13 ms for a small file, about 35 µs is Brainfuck execution, mostly the header skip loop at 53 instructions per byte. The rest is host work and 6 exchanges between the processes.
- `Copy` and `If` in `internal/bfgen` do not know which cells are 0 and emit a clear every time. Tracking known zeros in the generator would remove about half of the instructions in the header skip loop.
- Sending `accept` together with the `close` of the previous connection would reduce a small request from 6 exchanges to 5.
- No detailed measurement exists for Linux or for a real one-vCPU machine.

`BenchmarkServeRequest` in `internal/demo` and `BenchmarkCopyLoop` in `brainfuck` measure the generated code and the interpreter without a host.
