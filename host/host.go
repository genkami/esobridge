// Package host implements the Esobridge runtime: it serves the system-call
// protocol described in docs/SPEC.md to a single guest over a pair of byte
// streams.
package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/genkami/llm-lab/esobridge/protocol"
)

// Mount exposes a host directory to the guest.
type Mount struct {
	HostPath  string // directory on the host
	GuestPath string // absolute, slash-separated path seen by the guest
	ReadOnly  bool
}

// Config describes everything a guest is allowed to see and do. The zero
// value grants nothing.
type Config struct {
	Mounts      []Mount
	AllowListen []string // HOST:PORT patterns, "*" matches anything
	AllowDial   []string
	Args        []string
	Env         map[string]string

	// Stdin, Stdout and Stderr back handles 0, 1 and 2. A nil stream behaves
	// like an empty input or a discarding output.
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer

	// Trace, if not nil, receives one line per call.
	Trace io.Writer
}

// Result describes how a session ended.
type Result struct {
	// Exited is true if the guest called exit; Code is then its argument.
	Exited bool
	Code   uint8
}

// ProtocolError reports that the guest violated the wire protocol. The
// session cannot continue after it.
type ProtocolError struct {
	Err error
}

func (e *ProtocolError) Error() string { return "protocol violation: " + e.Err.Error() }
func (e *ProtocolError) Unwrap() error { return e.Err }

// Host is the runtime state for one guest session.
type Host struct {
	fs     *vfs
	listen []addrPattern
	dial   []addrPattern
	args   []string
	env    map[string]string
	trace  io.Writer
	start  time.Time

	mu      sync.Mutex // guards handles and closed
	handles [protocol.MaxHandles]handle
	closed  bool

	// Session state, owned by the goroutine running Serve.
	ctx      context.Context
	in       *protocol.Reader
	out      *protocol.Writer
	rbuf     []byte
	wbuf     []byte
	status   protocol.Errno
	traceBuf []byte
}

// New validates cfg and returns a Host ready to serve one session.
func New(cfg Config) (*Host, error) {
	if len(cfg.Args) > 255 {
		return nil, fmt.Errorf("too many guest arguments: %d (max 255)", len(cfg.Args))
	}
	h := &Host{
		args:  cfg.Args,
		env:   cfg.Env,
		trace: cfg.Trace,
		start: time.Now(),
	}
	var err error
	if h.listen, err = parseAddrPatterns(cfg.AllowListen); err != nil {
		return nil, err
	}
	if h.dial, err = parseAddrPatterns(cfg.AllowDial); err != nil {
		return nil, err
	}
	if h.fs, err = newVFS(cfg.Mounts); err != nil {
		return nil, err
	}
	stdin, stdout, stderr := cfg.Stdin, cfg.Stdout, cfg.Stderr
	if stdin == nil {
		stdin = eofReader{}
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	h.handles[protocol.Stdin] = &inputHandle{r: stdin}
	h.handles[protocol.Stdout] = &outputHandle{w: stdout}
	h.handles[protocol.Stderr] = &outputHandle{w: stderr}
	return h, nil
}

type eofReader struct{}

func (eofReader) Read([]byte) (int, error) { return 0, io.EOF }

// Close releases every handle and mount. It is safe to call more than once.
func (h *Host) Close() error {
	h.closeHandles()
	return h.fs.close()
}

// Serve runs the session: it reads requests from r and writes responses to w
// until the guest calls exit, r reaches EOF, the guest violates the protocol
// (a *ProtocolError), or ctx is cancelled (ctx.Err()). Serve must be called
// at most once.
func (h *Host) Serve(ctx context.Context, r io.Reader, w io.Writer) (Result, error) {
	h.ctx = ctx
	// Both transports keep reading requests while a large response is
	// being delivered (docs/SPEC.md, "pipelining").
	var out io.Writer
	if d := newFileDuplex(r, w); d != nil {
		r, out = d, d
	} else {
		out = newResponseWriter(w)
	}
	h.in = protocol.NewReader(r)
	h.out = protocol.NewWriterSize(out, responseBufSize)
	h.rbuf = make([]byte, protocol.MaxRead)

	// Closing the handles is what unblocks a call that is waiting in accept
	// or read when the context is cancelled.
	stop := context.AfterFunc(ctx, h.closeHandles)
	defer stop()

	for {
		op, err := h.in.Op()
		if err != nil {
			if ctx.Err() != nil {
				return Result{}, ctx.Err()
			}
			if err == io.EOF || isClosedPipe(err) {
				return Result{}, nil
			}
			return Result{}, fmt.Errorf("reading request: %w", err)
		}
		if op == protocol.OpExit {
			code, err := h.in.U8()
			if err != nil {
				return Result{}, h.violation(ctx, "exit", err)
			}
			if h.trace != nil {
				fmt.Fprintf(h.trace, "esobridge: exit(code=%d)\n", code)
			}
			return Result{Exited: true, Code: code}, nil
		}
		info := &ops[op]
		if info.fn == nil {
			return Result{}, &ProtocolError{fmt.Errorf("unknown opcode 0x%02x", op)}
		}
		h.traceBuf = h.traceBuf[:0]
		if err := info.fn(h); err != nil {
			return Result{}, h.violation(ctx, info.name, err)
		}
		if h.trace != nil {
			fmt.Fprintf(h.trace, "esobridge: %s(%s) = %s\n", info.name, h.traceBuf, h.status.String())
		}
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		if err := h.out.Flush(); err != nil {
			// The guest stopped reading: it is gone or about to be.
			return Result{}, nil
		}
	}
}

func (h *Host) violation(ctx context.Context, op string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return &ProtocolError{fmt.Errorf("%s: %w", op, err)}
}

func isClosedPipe(err error) bool {
	return errors.Is(err, io.ErrClosedPipe) || errors.Is(err, os.ErrClosed) || errors.Is(err, syscall.EPIPE)
}

// reply starts a response with the given status. Results, if any, are
// written by the caller right after it.
func (h *Host) reply(e protocol.Errno) error {
	h.status = e
	h.out.U8(byte(e))
	return nil
}

// note appends to the trace line of the current call.
func (h *Host) note(format string, args ...any) {
	if h.trace == nil {
		return
	}
	if len(h.traceBuf) > 0 {
		h.traceBuf = append(h.traceBuf, ' ')
	}
	h.traceBuf = fmt.Appendf(h.traceBuf, format, args...)
}

// get returns the handle with the given number, or nil.
func (h *Host) get(id uint8) handle {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.handles[id]
}

// alloc stores hd in the lowest free slot.
func (h *Host) alloc(hd handle) (uint8, protocol.Errno) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.closed {
		for i := range h.handles {
			if h.handles[i] == nil {
				h.handles[i] = hd
				return uint8(i), protocol.OK
			}
		}
	}
	hd.Close()
	return 0, protocol.EMFILE
}

// release removes and returns the handle with the given number.
func (h *Host) release(id uint8) handle {
	h.mu.Lock()
	defer h.mu.Unlock()
	hd := h.handles[id]
	h.handles[id] = nil
	return hd
}

func (h *Host) closeHandles() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for i, hd := range h.handles {
		if hd != nil {
			hd.Close()
			h.handles[i] = nil
		}
	}
}
