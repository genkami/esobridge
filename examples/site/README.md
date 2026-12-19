# The demo site

`site.bf` is an HTTP server written in Brainfuck that serves the website of esobridge.
Besides static pages, it serves a TODO list that it stores in a SQLite database file.

The Brainfuck program parses HTTP, decodes and encodes the SQLite records, rebuilds the database page, and builds the HTML.
The host gives it only the calls of the [protocol](../../docs/protocol.md).
At run time there is no SQLite library, no `sqlite3` command, and no service that handles the database for the program.

## Run the site

Run these commands in the root of the repository:

```
make build
mkdir -p /tmp/esobridge-data
bin/esobridge run \
    --dir examples/site/www:/www:ro \
    --dir examples/site/template:/template:ro \
    --dir /tmp/esobridge-data:/data \
    --allow-listen 127.0.0.1:8080 --arg 127.0.0.1:8080 -- \
    bin/brainfuck run examples/site/site.bf
```

Open `http://127.0.0.1:8080/` in a browser. The terminal shows one access log line per request.

| Guest path | Contents | Served to visitors |
| --- | --- | --- |
| `/www` | Static files, read-only | Yes |
| `/template/empty.db` | An empty TODO database, read-only | No |
| `/data` | One database per visitor, and temporary files | No |

### Run it in a container

The `Dockerfile` in the root of the repository builds an image of the site.

```
docker build -t esobridge-site .
docker run --rm -p 8080:8080 esobridge-site
```

The server listens on `0.0.0.0` at the port in the environment variable `PORT` (default 8080).
The TODO databases are in `/data` in the container. They are lost with the container unless you mount a volume there. The server runs as user 10001, which must be able to write to the volume.

## Files

| Path | Contents |
| --- | --- |
| `site.bf` | The server. Go code in `internal/demo` (the `site*.go` files) generates it |
| `pages/` | The sources of the static pages: `index.html`, `interpreter.html`, and `style.css` |
| `www/` | The static files that the server serves. `internal/sitegen` generates all of them |
| `template/empty.db` | The empty database that the server copies for a new visitor |

`make generate` writes `site.bf` and `www/` again. Do not edit them by hand.

The site has three pages:

| Path | Contents |
| --- | --- |
| `/` | States that a Brainfuck program served the page, and explains esobridge: the runtime, permissions, and the protocol |
| `/interpreter.html` | The Brainfuck interpreter: what it guarantees, which code runs fast, and a comparison with Go |
| `/todo/` | The TODO list, which `site.bf` builds for each request |

The site also serves the sources that the pages link to under `/src/<path in the repository>`.
A Go file is served as an HTML page at `<path>.html`. A `.go` file below `www` would become part of `go vet ./...` and `go test ./...`.

`template/empty.db` was created with the command below.
Pages 1 and 2 of the file differ a little between versions of `sqlite3`, for example in the reserved space. After you create the file again, run `go test ./cmd/esobridge` to check the format.

```
rm -f examples/site/template/empty.db
sqlite3 examples/site/template/empty.db "PRAGMA page_size=4096; CREATE TABLE todos (id INTEGER PRIMARY KEY, title TEXT NOT NULL, completed INTEGER NOT NULL);"
```

## HTTP behavior

### Routes

| Method | Path | Action |
| --- | --- | --- |
| `GET`, `HEAD` | `/todo/` | Return the TODO list of the visitor |
| `POST` | `/todo/add` | Add an item. The body is `title=<text>` |
| `POST` | `/todo/toggle` | Toggle the completed state of an item. The body is `id=<decimal>` |
| `POST` | `/todo/delete` | Delete an item. The body is `id=<decimal>` |
| `GET`, `HEAD` | `/todo/todo.db` | Return the database file of the visitor as it is |
| `GET`, `HEAD` | Any other path | Return the file at `/www` + path. For a path that ends in `/`, append `index.html` |
| Other | | `405 Method Not Allowed` |

Requests:

- The server ignores the query string. It does not decode `%XX` in the path of a static file.
- A request path is at most 255 bytes. A longer path, and a path that does not start with `/`, gets `404`.
- A path that contains `..` gets `404`, so that no request reaches outside `/www`, in particular `/data`.
- A path that starts with `/todo` is never resolved as a static file. `GET /todo` and `GET /todo/add` get `404`.
- An empty method, and a method with a byte that is not a token character of RFC 9110 section 5.6.2, gets `400`.
- A token method other than `GET`, `HEAD`, and `POST` gets `405`. So does a `POST` to a path that is not a route.
- A request with a NUL byte in the request line or in a header gets `400` before any other check.
- Header names are case-insensitive. The server uses only `Content-Length` and `Cookie`, and does not look at the HTTP version.

Responses:

- Responses have the form of `HTTP/1.0`. The server closes the connection after each request and handles one connection at a time.
- A static file response has a `Content-Length` and a `Content-Type` from the file extension. Known extensions are `.html`, `.css`, `.js`, `.txt`, `.svg`, `.png`, `.json`, `.bf`, `.ws`, `.wsa`, `.go`, and `.md`. Text types have `charset=utf-8`. Any other extension is `application/octet-stream`.
- Only regular files are served. A directory, which includes a directory path without a final `/`, and a missing path get `404`.
- A `HEAD` response has only the header. This is also true for error responses. `Content-Length` has the value of the `GET` response.
- The TODO list (`200`) has no `Content-Length`, because the server does not know the length in advance. The end of the connection ends the body. The response has `Cache-Control: no-store`.
- `/todo/todo.db` (`200`) is sent like a static file, with `Content-Type: application/vnd.sqlite3` and `Cache-Control: no-store`.
- A successful change returns `303 See Other` with `Location: /todo/`. A change to an `id` that does not exist changes nothing and also returns `303`.
- On an error, the server leaves the database unchanged and returns an HTML page that explains the status.

Timeouts and logging:

- Each connection has an I/O timeout of 10 seconds. The limit applies to each `read`, not to the whole connection.
- When a `read` of the request fails, which includes a timeout, the server closes the connection without a response and without a log line.
- When the client closes its sending side in the middle of a request, the server answers with what it has read.
- A connection that closes without sending a byte gets no response and no log line.
- The server writes one access log line `<method> <path> <status>` per request to handle 1. It writes at most the first 8 bytes of the method and the first 255 bytes of the path without the query. For a method that is not a token it writes `<invalid>`, so that a client cannot forge log lines with line breaks.

### Visitors and database files

- A visitor is identified by the cookie `visitor=<32 lowercase hexadecimal digits>`. The database of the visitor is `/data/<id>.db`.
- The server accepts a cookie value only if it is exactly 32 characters of `0-9a-f`. Any other value counts as no cookie, so that a cookie cannot inject a path. Of several `visitor` cookies, the first valid one is used.
- When `GET /todo/` has no valid cookie, or the database of the cookie does not exist, the server makes a new id from `random(16)`. It copies `/template/empty.db` to `/data/<id>.db` and returns `Set-Cookie: visitor=<id>; Path=/todo; Max-Age=604800; HttpOnly; SameSite=Lax`.
- When a `POST`, or a `GET` or `HEAD` of `/todo/todo.db`, has no valid cookie with a database, the server changes nothing and redirects to `/todo/` with `303 See Other`.
- `HEAD /todo/` does the same checks as `GET` and also issues the cookie. It only leaves out the body.
- A database is kept for 7 days after its last change. Before the server creates a database, it scans `/data` with `readdir` and removes each regular file whose `mtime` is more than 7 days before `clock_get(0)`.

The age check compares the first 8 digits of the decimal nanosecond values, which have a unit of about 100 seconds.
A file is old when the first 8 digits of its `mtime` are less than the first 8 digits of the clock minus 6048.
An `mtime` with fewer than 19 digits (before 2001) and a negative `mtime` count as old.
The scan skips entries with a name above 255 bytes and entries that are not regular files.

### Limits

| Input | Limit | Response when exceeded |
| --- | --- | --- |
| Request body | `Content-Length` at most 1024 bytes | `413`. The server does not read the body |
| Title | 1 to 120 bytes after decoding. No byte below `0x20` | `400` |
| Items | At most 20 in one database | `507` |
| Page capacity | The cells and the pointer array fit in page 2 after the rebuild | `507` |
| `id` | A decimal number from 1 to 16383 | `400` |
| New visitors | Fewer than 1024 entries of any kind remain in `/data` after the removal of old files | `503`. The server creates no database and no cookie |

- A missing `Content-Length` counts as 0. A value that is not decimal digits, with optional spaces around them, gets `400`. The server does not interpret `Transfer-Encoding`.
- The server parses the body as `application/x-www-form-urlencoded`: `+` is a space and `%XX` is a byte. A `%` that is not followed by two hexadecimal digits gets `400`.
- Of the fields that `&` separates, `/todo/add` reads the first `title`, and `/todo/toggle` and `/todo/delete` read the first `id`. The server ignores the other fields.
- A body that ends before `Content-Length` bytes because the client closed its sending side gets `400`.
- The server checks a `POST` in this order: `413`, `400`, `303` when the cookie or the database is missing, validation of the database (`500`), number of items (`507`), and then the change.
- The server stores a title as its UTF-8 bytes. When it shows a title, it escapes `&`, `<`, `>`, `"`, and `'`.

## The supported SQLite format

The server handles one fixed schema. It is not a general SQL engine.

```sql
CREATE TABLE todos (
    id INTEGER PRIMARY KEY,
    title TEXT NOT NULL,
    completed INTEGER NOT NULL
);
```

### Reading

When the server reads a database, it checks the following. A file that fails a check is an unsupported format: the server returns `500` and does not change the file.

| Position | Contents | Requirement |
| --- | --- | --- |
| File length | | Exactly 8192 bytes, which is 2 pages of 4096 bytes |
| 0 to 15 | Magic | `SQLite format 3\0` |
| 16 to 17 | Page size | 4096 |
| 18, 19 | Write and read version | 1, 1 (rollback journal, not WAL) |
| 20 | Reserved space at the end of each page | Any. The usable size is `U = 4096 - reserved`. The `sqlite3` of Apple uses 12, others use 0 |
| 56 to 59 | Text encoding | 1 (UTF-8) |
| 4096 | Type of page 2 | `0x0D` (table leaf) |
| 4099 to 4100 | Number of cells | At most 2044, the number for which the pointer array fits in page 2. Every cell has the form below |

The server does not check the contents of `sqlite_schema` in page 1. It assumes that the root of `todos` is page 2.

The server visits the cells in the order of the pointer array, which is ascending rowid order.
It skips free blocks and fragmented bytes, so it can read a file in which `sqlite3` deleted or updated rows.
Each pointer must point at byte 8 of page 2 or later. Each cell must end at or before the end of page 2. The rowids must increase strictly in the order of the pointer array.

Each cell must have this form:

| Element | Supported range |
| --- | --- |
| Payload length (varint) | 1 to 2 bytes. No overflow pages |
| Rowid (varint) | 1 to 2 bytes (1 to 16383), in the shortest form, as SQLite writes it. The `id` column is restored from the rowid |
| Record header length (varint) | 1 byte |
| Type of the `id` column | 0 (NULL, the alias of the rowid) |
| Type of the `title` column (varint) | An odd number of 13 or more (TEXT), in 1 to 2 bytes. The length of the title is `(type - 13) / 2`. The payload length and the header length must agree with it |
| Type of the `completed` column | 8 (value 0), 9 (value 1), or 1 (a 1-byte integer, where any value other than 0 means completed) |

`sqlite3` moves a value that does not fit in a 4 KiB page to an overflow page. Such a file fails the file length check.

### Writing

Every write rebuilds the whole of page 2.

1. The server places the cells that stay, with the added or changed cell, in ascending rowid order from the end of the usable area `U` toward the front, without gaps. It does not copy a cell from the old file. It builds each cell again in canonical form from the rowid, the completed state, and the title: header length `3 + length of the type varint`, `id` type 0, and `completed` type 8 or 9. The size of a cell therefore follows from a formula.
2. The server writes the pointer array, the number of cells, and the start of the cell content area. It sets the first free block and the number of fragmented bytes to 0, and fills the rest of the page with zeros.
3. A new item gets the largest rowid plus 1, or 1 in an empty table. A rowid above 16383 gets `507`.
4. The server copies page 1 as it is, adds 1 to the file change counter (bytes 24 to 27), and writes the same value to version-valid-for (bytes 92 to 95).
5. The server writes everything to `/data/<id>.tmp`, closes the file, and replaces `/data/<id>.db` with `rename`. If a step fails, the server removes the temporary file and the database stays as it was.

Not supported: use of the file by another process such as `sqlite3` at the same time, durability on power loss, indexes, overflow pages, WAL, views, and triggers.
Operations on one database are serialized because the server handles one connection at a time.

## How the server works

### Use the file as memory

A Brainfuck program can address its tape only at a cost proportional to the distance that the pointer moves.
With a 4096-byte page on the tape, each record would cost thousands of cell moves.
The server therefore leaves the data in the file. It moves to a position with `seek` and transfers only the bytes that it needs with `read` and `write`.
The tape holds small fixed-size variables and short buffers of at most 255 bytes.

- **Reading.** The server reads the pointer array in order through a second handle on the same file. For each record it moves the first handle to the start of the cell with `seek` and reads only the first 9 bytes: lengths, rowid, and record header. When `completed` has type 1, its value is after the title, so the server reads it first through a third handle. The title follows the header. The server receives it with `read` in parts of at most 255 bytes, escapes it byte by byte, and forwards it to the `write` on the connection. It never buffers the page.
- **Writing.** The server creates the temporary file with `TRUNC`, copies page 1 with a changed counter, and places the records of page 2 with `seek`. Records go from the end toward the front in ascending rowid order, so a second handle can append the pointer array in order. The page header is written last, when the number of cells and the start of the content are known. A title is forwarded from the `read` response to the `write` request, as in [pipelining](../../docs/protocol.md#pipelining). Only the title of a new item comes from a buffer on the tape.
- **Two passes.** The list must validate every record before it returns `200`, so the server scans the records twice. The first pass validates. The second pass renders or rebuilds. The code that interprets one record exists once and branches on the pass and the kind of operation. A subroutine in its place would add that many brackets.

### Numbers

- **Cells have 8 bits.** Lengths, offsets, and rowids need 16 bits. `Wide` in `internal/bfgen` holds them in two cells, `hi` and `lo`. Addition and subtraction detect the carry in the low byte and pass it to the high byte.
- **The top bit comes from a split into nibbles.** Multiplying `x` by 16 wraps around to `16·(x mod 16)`. Counting how often 16 can be subtracted from that value gives the low nibble in at most 15 turns, and the same count on the rest of `x` gives the high nibble. `x ≥ 128` is "high nibble ≥ 8". Comparison, decimal conversion, and the decoding of 2-byte varints build on this split. It relies on the interpreter running `[->++<]` in one step.
- **Binary to decimal.** The protocol takes the offset of `seek` and the length of `read` as decimal text. The server splits a `Wide` into 4 nibbles, adds the decimal weight of each nibble (4096, 256, 16, 1) to per-digit cells, and then divides by 10 from the lowest digit up. It prints 5 fixed digits, because the host reads `00123` as 123. Only the ids in the HTML drop the leading zeros.
- **Decimal to binary.** For `Content-Length`, `id`, and file sizes, the server computes `v = v*10 + d` on a `Wide` and sets a saturation flag when the value leaves the range.

### The tape

| Area | Contents |
| --- | --- |
| Variables and temporary cells | Named cells that `Gen.Var` assigns in order of declaration: handles, statuses, flags, `Wide` values, and counters. After every 16 variables come 8 temporary cells, a bank. An operation takes temporary cells from the nearest bank and returns them as 0 |
| Fixed-length arrays | The method (8 cells), the extension (5), the header name (16), the visitor id (32), and decimal digits. They work as shift registers that take one byte at a time |
| Arrays in every second cell | To the right of the variables: the request path (at most 255 bytes), and the title to add (at most 120 bytes) or a directory entry name |

Temporary cells in one place would make the pointer travel far for every operation. With banks, most operations stay near the variables that they use. This reduces both the size of `site.bf` and its run time.

The server matches strings (header names, routes, extensions) with generated comparisons of fixed cells against constants.
It matches routes in place on the request path. For each byte it copies the value to the free cell beside it and compares it with the constant. On a mismatch it sets a mark in a free cell, and it moves to the variables only once at the end.
A match that visits the variables for every byte makes `site.bf` much longer: changing four routes to the in-place form made the program 53 KB shorter.

### Responses and errors

A handler returns the kind of response in one cell: `303`, `400`, `404`, `405`, `413`, `500`, `507`, or a `200` that is already sent.
One place writes all responses that are constants and then writes the access log.
On every path, the server closes the handles that it opened and removes the temporary file if there is one.
The only step that changes the database is the final `rename`, so the old file survives every error.

### Static files

The server sends `open` and `stat` together, as pipelining allows. It forwards the size line of the `stat` response as the value of `Content-Length`, and then serves the file with the same copy loop as `httpd.bf`.
While the server reads the path, it pushes the characters after the last `.` into the extension array and clears the array at each `/`. At the end it compares the array with the known extensions to select the `Content-Type`.
The download of the database uses the same code. One cell switches the file name, the `Content-Type`, `Cache-Control: no-store`, and the response when the file is missing (`303` instead of `404`).

### Alternatives considered

| Alternative | Decision | Reason |
| --- | --- | --- |
| Hold the whole 4096-byte page on the tape | Rejected | The cost of an access is proportional to the pointer distance. Each record would need thousands of cell moves, and the rebuild would pay the same again |
| Validate and render in one pass | Rejected | After a `200` is sent, the server cannot switch to `500`. Collecting the output in a temporary file would create and delete a file on every `GET` |
| Compute positions and lengths as arrays of decimal digits | Rejected | The pointers in the file are binary 2-byte numbers, so a conversion is needed anyway |
| Let the host convert positions to decimal, by writing N bytes and forwarding the result of `seek` | Rejected | Each conversion would write up to 8 KiB |
| Convert to decimal by counting in steps of 1 | Rejected | Up to 255 turns. The nibble split needs about a dozen |
| Read the pointer array through a second handle | Adopted | The `seek` for each record does not lose the position in the pointer array |
| `seek` for each record when writing the new database | Adopted | The position only decreases from the end, and no sorting is needed |

### How the pages are generated

`make generate` runs two steps. The first writes `site.bf`. The second, `internal/sitegen`, writes `www/`.

- Each page in `pages/` is an `html/template` that defines the templates `title` and `content`. The frame of a page (`<head>`, the navigation, and the footer) is a set of constants in `internal/demo/site_page.go`. `site.bf` builds the TODO list from the same bytes, so a change of the frame changes both.
- All styling is in `pages/style.css`. The effects use pseudo-elements and background images, so they add no markup to the pages that `site.bf` builds. Each byte of string output costs about 140 bytes of Brainfuck.
- The numbers on the top page (bytes, lines, and commands of `site.bf`) and the excerpt come from the committed `site.bf`.
- The performance table on the interpreter page comes from `docs/perf/final.json`.
- `wire.svg`, the rotating icosahedron behind every page, is computed by `internal/sitegen/wire.go`. The output is the same on every run.
- The pages use no JavaScript, no external fonts, and nothing loaded from another host. The only link that leaves the site is the link to the repository.

The tests check that the committed `www/` is equal to a new generation. `cmd/esobridge/site_crawl_test.go` follows every link of the site through the real server.

## Known limitations

### One slow connection blocks all others

The server handles one connection at a time, and the 10-second timeout applies to each `read`.
A client that sends one byte every few seconds can hold the connection for as long as it likes, and every other client waits.

A fix needs one of these changes:

- A deadline for the whole connection. The host would need a call that sets an absolute deadline, or the guest would compute the remaining time with `clock_get` before each `read`. One connection could then block the others for at most 10 seconds.
- Several connections at a time. The protocol would need a call like `poll`, and the request parser of the guest would need state per connection. Starting one guest per connection instead would break the assumption that sequential handling serializes the operations on a database.

### The TODO list is slower than static pages

A `GET /todo/` with 10 items needs about 110 calls to the host, about 9 per item, because the server scans the cells twice.
It reaches about 550 to 780 requests per second, against several thousand for a static page. See [performance](../../docs/performance.md#the-demo-site-server).
A faster list needs a different way to read: one `read` of the whole page onto the tape, or a single pass that validates and renders.
