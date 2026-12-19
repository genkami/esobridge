# Command-line reference

## esobridge

```
esobridge run [flags] [--] <command> [args...]
esobridge version
```

`run` starts `<command> [args...]` as a child process and serves it the [esobridge protocol](protocol.md) over its standard input and output.
The standard error of the guest goes to the standard error of the host.

| Flag | Meaning |
| --- | --- |
| `--dir HOST[:GUEST[:ro]]` | Mount the host directory `HOST` at the guest path `GUEST` (default `/`). `:ro` makes the mount read-only |
| `--allow-listen HOST:PORT` | Let the guest listen on addresses that match the pattern |
| `--allow-dial HOST:PORT` | Let the guest connect to addresses that match the pattern |
| `--arg VALUE` | Pass an argument to the guest, which reads it with `args_get`. At most 255 arguments |
| `--env KEY=VALUE` | Expose an environment variable to the guest, which reads it with `env_get` |
| `--trace` | Log every call to standard error |

You can repeat each flag that takes a value.

Without flags, a guest has no permissions. Its file system is empty, every network call is refused, and no environment variable is defined.
It can use only handles 0, 1, and 2, which are the standard input, standard output, and standard error of the host.

In an address pattern `HOST:PORT`, `*` matches any host or any port.
The host compares the pattern with the string that the guest passes. The comparison of host names ignores case. The host does not resolve names before it compares.

### Exit codes

| Situation | Exit code |
| --- | --- |
| The guest called `exit(code)` | `code` |
| The guest ended without a call to `exit` | The exit code of the guest process. For a guest that a signal killed, 128 + the signal number |
| Protocol violation, internal error of the runtime, or wrong flags | 125 |
| The command cannot be started | 126 if it is not executable, 127 if it is not found |
| The host received SIGINT or SIGTERM | 128 + the signal number |

### Signals and termination

The guest runs in its own process group. The host sends signals to the whole group, which includes the descendants of the guest.

- After `exit`, the host closes the pipes to the guest and waits. If the guest has not ended after 3 seconds, the host sends SIGKILL.
- When the host receives SIGINT or SIGTERM, it sends SIGTERM to the guest. If the guest has not ended after 3 seconds, the host sends SIGKILL.
- After a protocol violation, the host sends SIGKILL immediately.

## brainfuck

```
brainfuck run [--cells N] [--eof 0|255|unchanged] <file.bf>
```

- A cell holds 8 bits and wraps around.
- The tape grows to the right as the program uses it, up to `--cells` cells (default 16,777,216). A move outside the tape is a runtime error.
- `--eof` selects what `,` stores at the end of input: `0` (default), `255`, or `unchanged`, which leaves the cell as it is.
- Every character that is not one of the eight commands is a comment. An unmatched bracket is an error before the program runs.
- The exit code is 0 for success, 1 for an error in the program or while it runs, and 2 for a wrong command line.

## whitespace

```
whitespace run <file.ws>
whitespace asm [-o out.ws] <file.wsa>
whitespace disasm <file.ws>
```

`run` runs a Whitespace program. `asm` translates the assembly language below to Whitespace. `disasm` translates Whitespace to assembly.

- All instructions of Whitespace 0.2 are supported: stack, arithmetic, heap, flow control, and I/O. This includes `copy` and `slide`.
- A number is a signed 64-bit integer. Arithmetic wraps around on overflow. A number literal that does not fit in 64 bits is a syntax error.
- Division and modulo round toward negative infinity, as in the reference implementation. Division by zero is a runtime error.
- `readchar` reads one byte and stores -1 at the end of input. `readnum` reads one line up to LF as a decimal integer. Invalid input and the end of input are runtime errors.
- `outchar` writes the low 8 bits of the value as one byte.
- A jump to an undefined label, a duplicate label, and an invalid instruction are errors before the program runs.

### Assembly language

A `.wsa` file has one instruction per line. A comment starts with `;`.

| Syntax | Meaning |
| --- | --- |
| `name:` | Define a label |
| `.equ NAME value` | Define a constant |
| `push V`, `dup`, `copy N`, `swap`, `drop`, `slide N` | Stack |
| `add`, `sub`, `mul`, `div`, `mod` | Arithmetic |
| `store`, `load` | Heap |
| `call L`, `jmp L`, `jz L`, `jn L`, `ret`, `end` | Flow control |
| `outc`, `outn`, `readc`, `readn` | I/O |
| `outs "text"` | Pseudo-instruction. Write each byte of the string with `push` and `outc` |
| `outlps "text"` | Pseudo-instruction. Write one length byte and then the string (1 to 255 bytes). The output is one chunk of an esobridge `bytes` value |

A value `V` is a decimal integer, a hexadecimal integer with `0x`, a character literal (`'A'`, `'\n'`), or a name that `.equ` defined.
A string accepts the escapes `\n`, `\r`, `\t`, `\\`, `\"`, `\0`, and `\xHH`.

## I/O of both interpreters

Both interpreters read and write bytes.
They buffer output and flush it just before the program waits for input and when the program ends.
A request to the host therefore always reaches the host before the guest waits for the response.
When the output is closed, the interpreter stops with an error.
