# The esobridge protocol

This document specifies the bytes that a guest and the host exchange.

- The **host** is the runtime that `esobridge run` starts.
- The **guest** is the program that the host runs as a child process, for example `brainfuck run httpd.bf`.
- A **handle** is an integer from 0 to 255 that refers to a resource of the host, such as a file or a socket. It corresponds to a POSIX file descriptor.

The guest writes requests to its standard output and reads responses from its standard input.
The standard error of the guest goes to the standard error of the host unchanged.

## Design constraints

- **8-bit arithmetic is enough.** Every length, handle, and status is one byte, so that a Brainfuck program with 8-bit cells can handle it.
- **No lookahead and no buffer.** Data of variable length travels in chunks. A guest can send it one byte at a time without knowing the total length.
- **Large numbers are decimal text.** Many esoteric languages have instructions that read and write decimal numbers, such as `readnum` and `outnum` in Whitespace. A Brainfuck program can send a number as a constant string.
- **Synchronous and sequential.** One request has one response. The guest is always the client.

## Data types

| Type | Encoding |
| --- | --- |
| `u8` | One byte |
| `int` | ASCII decimal digits, with an optional leading `-`, followed by LF (`0x0A`). The range is a signed 64-bit integer. Example: `1234\n` |
| `bytes` | A sequence of chunks. Each chunk is a length `n` (`u8`, 1 to 255) followed by `n` bytes of data. A chunk of length 0 ends the value |

The value `"Hi"` is `02 48 69 00` or `01 48 01 69 00`. The empty value is `00`.
The sender chooses where to split the chunks.

A `bytes` value that is a name, such as a path or an address, is at most 4096 bytes long. A longer name fails with `EINVAL`.
The data of `write` has no limit.

## Requests and responses

```
request  := opcode:u8  arguments...
response := status:u8  [results...]      ; results only when status == 0
```

- The host reads one request, handles it, and writes the whole response before it handles the next request.
- `exit` has no response.
- The session ends when the guest closes its standard output or exits.
- An undefined opcode, a malformed `int`, and the end of input in the middle of a request are **protocol violations**. The host kills the guest and exits with code 125.

### Pipelining

A guest may start to send the next request before it has read the response to the previous one.

- When a response fits in 1024 bytes, the guest may send more requests without reading it. Examples are the responses of `write`, of `close`, and of a `read` with `max` of 1000 or less. The guest may send any number of requests while the unread responses total 1024 bytes or less.
- When a response is larger, the guest may send **one** more request before it has read that response. The host keeps reading the next request while it writes the large response. The host does not write the next response until the guest has read the large one, so the guest must finish reading the large response before it sends a third request.

These rules let a language without buffers forward the response of a `read` as the request of a `write` while the response arrives.
The `max` of a `read` can be up to 65535, so one exchange carries up to 64 KiB.

## Status codes

| Value | Name | Meaning |
| --- | --- | --- |
| 0 | `OK` | Success |
| 1 | `EINVAL` | Invalid argument |
| 2 | `EBADF` | Invalid handle |
| 3 | `ENOENT` | Does not exist |
| 4 | `EEXIST` | Already exists |
| 5 | `EACCES` | Not permitted. Covers a refusal by policy, a write to a read-only mount, and a reference outside the sandbox |
| 6 | `ENOTDIR` | Not a directory |
| 7 | `EISDIR` | Is a directory |
| 8 | `EMFILE` | No free handle. At most 256 handles are open at a time |
| 9 | `ENOTSUP` | The handle does not support the operation |
| 10 | `EIO` | Other I/O error |
| 11 | `ETIMEDOUT` | Timed out |
| 12 | `ECONNREFUSED` | Connection refused |
| 13 | `ECONNRESET` | Connection reset |
| 14 | `EADDRINUSE` | Address in use |
| 15 | `EPIPE` | The peer has closed |
| 16 | `ENOTEMPTY` | Directory not empty |

## Calls

| Opcode | Name | Arguments | Results |
| --- | --- | --- | --- |
| `0x01` | `exit` | `code:u8` | Does not return |
| `0x02` | `args_count` | | `n:u8` |
| `0x03` | `args_get` | `index:u8` | `value:bytes` |
| `0x04` | `env_get` | `name:bytes` | `value:bytes` |
| `0x05` | `clock_get` | `clock:u8` | `nanos:int` |
| `0x06` | `random` | `n:u8` | `data:bytes` |
| `0x07` | `sleep` | `millis:int` | |
| `0x10` | `read` | `h:u8, max:int` | `data:bytes` |
| `0x11` | `write` | `h:u8, data:bytes` | |
| `0x12` | `close` | `h:u8` | |
| `0x13` | `set_timeout` | `h:u8, millis:int` | |
| `0x20` | `open` | `path:bytes, flags:u8` | `h:u8` |
| `0x21` | `seek` | `h:u8, whence:u8, offset:int` | `position:int` |
| `0x22` | `stat` | `path:bytes` | `type:u8, size:int, mtime:int` |
| `0x23` | `readdir` | `h:u8` | `type:u8, name:bytes` |
| `0x24` | `mkdir` | `path:bytes` | |
| `0x25` | `remove` | `path:bytes` | |
| `0x26` | `rename` | `from:bytes, to:bytes` | |
| `0x30` | `listen` | `addr:bytes` | `h:u8` |
| `0x31` | `accept` | `h:u8` | `conn:u8` |
| `0x32` | `dial` | `addr:bytes` | `h:u8` |
| `0x33` | `shutdown` | `h:u8, how:u8` | |
| `0x34` | `addr` | `h:u8, which:u8` | `addr:bytes` |

Handles 0, 1, and 2 are the standard input, standard output, and standard error of the host. They are open when the session starts.

### Process and environment

- **`exit(code)`** ends the session and makes `code` the exit code of `esobridge run`. It has no response. The guest must exit soon after the call.
- **`args_count()`** and **`args_get(index)`** return the arguments that `--arg` passed. An `index` out of range fails with `EINVAL`.
- **`env_get(name)`** returns an environment variable that `--env` exposed. An undefined name fails with `ENOENT`.
- **`clock_get(clock)`** returns a time in nanoseconds. Clock 0 is the wall-clock time since the Unix epoch. Clock 1 is the monotonic time since the start of the session. Any other clock fails with `EINVAL`.
- **`random(n)`** returns `n` cryptographically secure random bytes.
- **`sleep(millis)`** waits for the given number of milliseconds. A negative value fails with `EINVAL`.

### Stream I/O

- **`read(h, max)`** reads at most `max` bytes. It blocks until at least one byte is available or the stream ends. At the end of the stream it returns an empty `bytes` with status `OK`. A `max` of 0 or less fails with `EINVAL`. A `max` above 65535 is treated as 65535.
- **`write(h, data)`** writes all of `data`. The guest never sees a partial write.
- **`close(h)`** closes the handle. The guest can close handles 0 to 2. The host keeps its own standard streams open.
- **`set_timeout(h, millis)`** limits the time of each later `read`, `write`, and `accept` on the handle. A call that exceeds the limit fails with `ETIMEDOUT`. A value of 0 removes the limit. Only sockets (connections and listeners) support the call. Other handles fail with `ENOTSUP`.

### File system

The file system of the guest consists of the mounts that `--dir` defines.
Paths use `/` as the separator and always start from `/`. A relative path is relative to `/`, and `..` does not lead above `/`.
The host selects the mount with the longest matching prefix. A path that belongs to no mount fails with `ENOENT`.
A symbolic link that leads outside the mounted directory fails with `EACCES`.

- **`open(path, flags)`** opens a file or a directory. `flags` is the sum of these bits:

  | Bit | Name | Meaning |
  | --- | --- | --- |
  | `0x01` | `READ` | Read |
  | `0x02` | `WRITE` | Write |
  | `0x04` | `CREATE` | Create the file if it does not exist. Requires `WRITE` |
  | `0x08` | `TRUNC` | Truncate the file to length 0. Requires `WRITE` |
  | `0x10` | `APPEND` | Always write at the end. Requires `WRITE` |
  | `0x20` | `EXCL` | With `CREATE`, fail with `EEXIST` if the file exists |
  | `0x40` | `DIRECTORY` | Open a directory for `readdir`. Cannot be combined with `WRITE` or the bits that require it |

  The call fails with `EINVAL` when none of `READ`, `WRITE`, and `DIRECTORY` is set, or when an undefined bit is set.
  A directory opened without `DIRECTORY` fails with `EISDIR`. Anything else opened with `DIRECTORY` fails with `ENOTDIR`.
  The new handle is the lowest free number.
- **`seek(h, whence, offset)`** moves the position of a file and returns the new position. `whence` 0 is from the start, 1 from the current position, and 2 from the end. A handle that is not a file fails with `ENOTSUP`.
- **`stat(path)`** returns the `type` (1 regular file, 2 directory, 3 other), the `size` in bytes, and the `mtime` in nanoseconds since the Unix epoch.
- **`readdir(h)`** returns the next entry of a directory handle. `type` has the same values as in `stat`, and a symbolic link is 3. At the end it returns `type=0` and an empty `name`. The order is unspecified. `.` and `..` are not included.
- **`mkdir(path)`** creates a directory.
- **`remove(path)`** removes a file or an empty directory.
- **`rename(from, to)`** renames within one mount. A rename across mounts fails with `EINVAL`.

A mount point itself cannot be removed or renamed (`EINVAL`).

### Network (TCP)

An address is a string of the form `HOST:PORT`. An address that matches no `--allow-listen` or `--allow-dial` pattern fails with `EACCES`.

- **`listen(addr)`** creates a TCP listener.
- **`accept(h)`** blocks until a connection arrives and returns its handle.
- **`dial(addr)`** opens a TCP connection. The host gives up after 30 seconds.
- **`shutdown(h, how)`** closes one or both directions of a connection. `how` 0 is the read side, 1 the write side, and 2 both.
- **`addr(h, which)`** returns an address of a socket. `which` 0 is the local address. `which` 1 is the remote address, for connections only.

## Not in version 1

The protocol has no UDP, no TLS, no call that waits on several handles (`poll`), and no non-blocking I/O.
The intended guest is a single-threaded program. `set_timeout` keeps it from blocking for long.
