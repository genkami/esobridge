// Package guest is the Go SDK for programs that run under Esobridge. It
// speaks the protocol of docs/SPEC.md over the process's standard input and
// output and exposes the calls as ordinary Go methods.
//
// A Client may be shared between goroutines, but calls are serialised: a
// blocking call such as Accept blocks every other call until it returns.
package guest

import (
	"errors"
	"io"
	"os"
	"sync"
	"time"

	"github.com/genkami/llm-lab/esobridge/protocol"
)

// Errno is the error type returned for failed calls. It matches the
// standard sentinels (fs.ErrNotExist, ...) under errors.Is.
type Errno = protocol.Errno

// Open flags, re-exported for convenience.
const (
	O_READ      = protocol.OpenRead
	O_WRITE     = protocol.OpenWrite
	O_CREATE    = protocol.OpenCreate
	O_TRUNC     = protocol.OpenTrunc
	O_APPEND    = protocol.OpenAppend
	O_EXCL      = protocol.OpenExcl
	O_DIRECTORY = protocol.OpenDirectory
)

// Client is a connection to the Esobridge host.
type Client struct {
	mu  sync.Mutex
	in  *protocol.Reader
	out *protocol.Writer
	err error // sticky transport error
}

// New returns a Client that sends requests to w and reads responses from r.
func New(r io.Reader, w io.Writer) *Client {
	return &Client{in: protocol.NewReader(r), out: protocol.NewWriter(w)}
}

var (
	defaultOnce   sync.Once
	defaultClient *Client
)

// Default returns the Client connected to the process's standard streams.
func Default() *Client {
	defaultOnce.Do(func() { defaultClient = New(os.Stdin, os.Stdout) })
	return defaultClient
}

// call sends one request and decodes its response. send must only use c.out
// and recv, which is skipped for failed calls, must only use c.in.
func (c *Client) call(send func(w *protocol.Writer), recv func(r *protocol.Reader) error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	send(c.out)
	if err := c.out.Flush(); err != nil {
		c.err = err
		return err
	}
	st, err := c.in.U8()
	if err != nil {
		c.err = err
		return err
	}
	if st != 0 {
		return Errno(st)
	}
	if recv != nil {
		if err := recv(c.in); err != nil {
			c.err = err
			return err
		}
	}
	return nil
}

// Exit ends the session and sets the exit code of the host. The caller
// should terminate right after it.
func (c *Client) Exit(code uint8) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	c.out.U8(protocol.OpExit)
	c.out.U8(code)
	c.err = c.out.Flush()
	if c.err == nil {
		c.err = errors.New("esobridge: session has exited")
		return nil
	}
	return c.err
}

// Args returns the arguments passed to the guest with --arg.
func (c *Client) Args() ([]string, error) {
	var n uint8
	err := c.call(
		func(w *protocol.Writer) { w.U8(protocol.OpArgsCount) },
		func(r *protocol.Reader) (err error) { n, err = r.U8(); return },
	)
	if err != nil {
		return nil, err
	}
	args := make([]string, n)
	for i := range args {
		args[i], err = c.stringCall(func(w *protocol.Writer) {
			w.U8(protocol.OpArgsGet)
			w.U8(uint8(i))
		})
		if err != nil {
			return nil, err
		}
	}
	return args, nil
}

// Getenv returns an environment variable exposed with --env. It fails with
// ENOENT if the variable is not set.
func (c *Client) Getenv(name string) (string, error) {
	return c.stringCall(func(w *protocol.Writer) {
		w.U8(protocol.OpEnvGet)
		w.String(name)
	})
}

// Now returns the host's wall-clock time.
func (c *Client) Now() (time.Time, error) {
	ns, err := c.intCall(func(w *protocol.Writer) {
		w.U8(protocol.OpClockGet)
		w.U8(protocol.ClockRealtime)
	})
	return time.Unix(0, ns), err
}

// Monotonic returns the time elapsed since the session started.
func (c *Client) Monotonic() (time.Duration, error) {
	ns, err := c.intCall(func(w *protocol.Writer) {
		w.U8(protocol.OpClockGet)
		w.U8(protocol.ClockMonotonic)
	})
	return time.Duration(ns), err
}

// Random fills p with cryptographically secure random bytes.
func (c *Client) Random(p []byte) error {
	for len(p) > 0 {
		n := min(len(p), protocol.MaxChunk)
		err := c.call(
			func(w *protocol.Writer) { w.U8(protocol.OpRandom); w.U8(uint8(n)) },
			func(r *protocol.Reader) error { _, err := r.ReadInto(p[:n]); return err },
		)
		if err != nil {
			return err
		}
		p = p[n:]
	}
	return nil
}

// Sleep pauses for at least d, rounded up to a millisecond.
func (c *Client) Sleep(d time.Duration) error {
	ms := int64((d + time.Millisecond - 1) / time.Millisecond)
	return c.call(func(w *protocol.Writer) { w.U8(protocol.OpSleep); w.Int(ms) }, nil)
}

func (c *Client) stringCall(send func(w *protocol.Writer)) (string, error) {
	var s string
	err := c.call(send, func(r *protocol.Reader) error {
		b, _, err := r.Bytes(-1)
		s = string(b)
		return err
	})
	return s, err
}

func (c *Client) intCall(send func(w *protocol.Writer)) (int64, error) {
	var v int64
	err := c.call(send, func(r *protocol.Reader) (err error) { v, err = r.Int(); return })
	return v, err
}

func (c *Client) handleCall(send func(w *protocol.Writer)) (Handle, error) {
	h := Handle{c: c}
	err := c.call(send, func(r *protocol.Reader) (err error) { h.id, err = r.U8(); return })
	return h, err
}

// Handle is the common part of files, connections and listeners.
type Handle struct {
	c  *Client
	id uint8
}

// Stdin, Stdout and Stderr return the handles for the host's own standard
// streams.
func (c *Client) Stdin() *File  { return &File{Handle{c, protocol.Stdin}} }
func (c *Client) Stdout() *File { return &File{Handle{c, protocol.Stdout}} }
func (c *Client) Stderr() *File { return &File{Handle{c, protocol.Stderr}} }

// ID returns the handle number.
func (h Handle) ID() uint8 { return h.id }

// Read implements io.Reader.
func (h Handle) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	max := min(len(p), protocol.MaxRead)
	var n int
	err := h.c.call(
		func(w *protocol.Writer) { w.U8(protocol.OpRead); w.U8(h.id); w.Int(int64(max)) },
		func(r *protocol.Reader) (err error) { n, err = r.ReadInto(p[:max]); return },
	)
	if err == nil && n == 0 {
		err = io.EOF
	}
	return n, err
}

// Write implements io.Writer.
func (h Handle) Write(p []byte) (int, error) {
	err := h.c.call(func(w *protocol.Writer) { w.U8(protocol.OpWrite); w.U8(h.id); w.Bytes(p) }, nil)
	if err != nil {
		return 0, err
	}
	return len(p), nil
}

// WriteString implements io.StringWriter.
func (h Handle) WriteString(s string) (int, error) {
	err := h.c.call(func(w *protocol.Writer) { w.U8(protocol.OpWrite); w.U8(h.id); w.String(s) }, nil)
	if err != nil {
		return 0, err
	}
	return len(s), nil
}

// Close implements io.Closer.
func (h Handle) Close() error {
	return h.c.call(func(w *protocol.Writer) { w.U8(protocol.OpClose); w.U8(h.id) }, nil)
}

// SetTimeout bounds every later read, write and accept on the handle; zero
// removes the bound. Only sockets support it.
func (h Handle) SetTimeout(d time.Duration) error {
	ms := int64((d + time.Millisecond - 1) / time.Millisecond)
	return h.c.call(func(w *protocol.Writer) { w.U8(protocol.OpSetTimeout); w.U8(h.id); w.Int(ms) }, nil)
}

func (h Handle) addr(which uint8) (string, error) {
	return h.c.stringCall(func(w *protocol.Writer) { w.U8(protocol.OpAddr); w.U8(h.id); w.U8(which) })
}

// File is an open file or directory.
type File struct{ Handle }

// FileInfo is the result of Stat.
type FileInfo struct {
	Type    uint8 // protocol.TypeRegular, TypeDir or TypeOther
	Size    int64
	ModTime time.Time
}

// IsDir reports whether the file is a directory.
func (fi FileInfo) IsDir() bool { return fi.Type == protocol.TypeDir }

// IsRegular reports whether the file is a regular file.
func (fi FileInfo) IsRegular() bool { return fi.Type == protocol.TypeRegular }

// DirEntry is one entry returned by ReadDir.
type DirEntry struct {
	Name string
	Type uint8
}

// Open opens a file with the given O_* flags.
func (c *Client) Open(path string, flags uint8) (*File, error) {
	h, err := c.handleCall(func(w *protocol.Writer) { w.U8(protocol.OpOpen); w.String(path); w.U8(flags) })
	if err != nil {
		return nil, err
	}
	return &File{h}, nil
}

// Stat describes the file at path.
func (c *Client) Stat(path string) (FileInfo, error) {
	var fi FileInfo
	err := c.call(
		func(w *protocol.Writer) { w.U8(protocol.OpStat); w.String(path) },
		func(r *protocol.Reader) (err error) {
			if fi.Type, err = r.U8(); err != nil {
				return err
			}
			if fi.Size, err = r.Int(); err != nil {
				return err
			}
			ns, err := r.Int()
			fi.ModTime = time.Unix(0, ns)
			return err
		},
	)
	return fi, err
}

// Mkdir creates a directory.
func (c *Client) Mkdir(path string) error {
	return c.call(func(w *protocol.Writer) { w.U8(protocol.OpMkdir); w.String(path) }, nil)
}

// Remove deletes a file or an empty directory.
func (c *Client) Remove(path string) error {
	return c.call(func(w *protocol.Writer) { w.U8(protocol.OpRemove); w.String(path) }, nil)
}

// Rename moves a file within one mount.
func (c *Client) Rename(from, to string) error {
	return c.call(func(w *protocol.Writer) { w.U8(protocol.OpRename); w.String(from); w.String(to) }, nil)
}

// ReadFile returns the contents of the file at path.
func (c *Client) ReadFile(path string) ([]byte, error) {
	f, err := c.Open(path, O_READ)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// WriteFile replaces the contents of the file at path, creating it if
// necessary.
func (c *Client) WriteFile(path string, data []byte) error {
	f, err := c.Open(path, O_WRITE|O_CREATE|O_TRUNC)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Seek implements io.Seeker.
func (f *File) Seek(offset int64, whence int) (int64, error) {
	if whence < 0 || whence > 2 {
		return 0, protocol.EINVAL
	}
	return f.c.intCall(func(w *protocol.Writer) {
		w.U8(protocol.OpSeek)
		w.U8(f.id)
		w.U8(uint8(whence))
		w.Int(offset)
	})
}

// ReadDir returns the next entry of a directory opened with O_DIRECTORY, or
// io.EOF after the last one.
func (f *File) ReadDir() (DirEntry, error) {
	var e DirEntry
	err := f.c.call(
		func(w *protocol.Writer) { w.U8(protocol.OpReaddir); w.U8(f.id) },
		func(r *protocol.Reader) (err error) {
			if e.Type, err = r.U8(); err != nil {
				return err
			}
			b, _, err := r.Bytes(-1)
			e.Name = string(b)
			return err
		},
	)
	if err == nil && e.Type == protocol.TypeNone {
		err = io.EOF
	}
	return e, err
}

// Listener is a listening TCP socket.
type Listener struct{ Handle }

// Conn is a TCP connection.
type Conn struct{ Handle }

// Listen starts listening on a HOST:PORT address.
func (c *Client) Listen(addr string) (*Listener, error) {
	h, err := c.handleCall(func(w *protocol.Writer) { w.U8(protocol.OpListen); w.String(addr) })
	if err != nil {
		return nil, err
	}
	return &Listener{h}, nil
}

// Dial connects to a HOST:PORT address.
func (c *Client) Dial(addr string) (*Conn, error) {
	h, err := c.handleCall(func(w *protocol.Writer) { w.U8(protocol.OpDial); w.String(addr) })
	if err != nil {
		return nil, err
	}
	return &Conn{h}, nil
}

// Accept waits for the next connection.
func (l *Listener) Accept() (*Conn, error) {
	h, err := l.c.handleCall(func(w *protocol.Writer) { w.U8(protocol.OpAccept); w.U8(l.id) })
	if err != nil {
		return nil, err
	}
	return &Conn{h}, nil
}

// Addr returns the address the listener is bound to.
func (l *Listener) Addr() (string, error) { return l.addr(protocol.AddrLocal) }

// LocalAddr returns the local address of the connection.
func (c *Conn) LocalAddr() (string, error) { return c.addr(protocol.AddrLocal) }

// RemoteAddr returns the address of the peer.
func (c *Conn) RemoteAddr() (string, error) { return c.addr(protocol.AddrRemote) }

// CloseRead shuts down the reading side of the connection.
func (c *Conn) CloseRead() error { return c.shutdown(protocol.ShutdownRead) }

// CloseWrite shuts down the writing side of the connection.
func (c *Conn) CloseWrite() error { return c.shutdown(protocol.ShutdownWrite) }

func (c *Conn) shutdown(how uint8) error {
	return c.c.call(func(w *protocol.Writer) { w.U8(protocol.OpShutdown); w.U8(c.id); w.U8(how) }, nil)
}
