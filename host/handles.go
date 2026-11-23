package host

import (
	"bufio"
	"io"
	"net"
	"os"
	"time"
)

// handle is a resource owned by the guest. What a handle can do is
// discovered by asserting it to io.Reader, io.Writer, io.Seeker and the
// interfaces below.
type handle interface {
	io.Closer
}

// timeouter is implemented by handles that support set_timeout.
type timeouter interface {
	setTimeout(d time.Duration)
}

// addresser is implemented by handles that have network addresses.
type addresser interface {
	localAddr() net.Addr
	remoteAddr() net.Addr // nil if not connected
}

// inputHandle and outputHandle wrap the host's own standard streams. Closing
// them only frees the guest's handle.
type inputHandle struct{ r io.Reader }

func (h *inputHandle) Read(p []byte) (int, error) { return h.r.Read(p) }
func (h *inputHandle) Close() error               { return nil }

type outputHandle struct{ w io.Writer }

func (h *outputHandle) Write(p []byte) (int, error) { return h.w.Write(p) }
func (h *outputHandle) Close() error                { return nil }

type fileHandle struct{ f *os.File }

func (h *fileHandle) Read(p []byte) (int, error)           { return h.f.Read(p) }
func (h *fileHandle) Write(p []byte) (int, error)          { return h.f.Write(p) }
func (h *fileHandle) Seek(off int64, w int) (int64, error) { return h.f.Seek(off, w) }
func (h *fileHandle) Close() error                         { return h.f.Close() }

type dirHandle struct {
	f       *os.File
	pending []os.DirEntry
	done    bool
}

// next returns the next directory entry, or nil at the end.
func (h *dirHandle) next() (os.DirEntry, error) {
	if len(h.pending) == 0 {
		if h.done {
			return nil, nil
		}
		ents, err := h.f.ReadDir(128)
		if err == io.EOF {
			h.done = true
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		h.pending = ents
	}
	e := h.pending[0]
	h.pending = h.pending[1:]
	return e, nil
}

func (h *dirHandle) Close() error { return h.f.Close() }

// connHandle is a TCP connection. Reads are buffered so that guests reading
// a byte at a time do not cost a system call per byte.
type connHandle struct {
	c       *net.TCPConn
	br      *bufio.Reader
	timeout time.Duration
}

func newConnHandle(c *net.TCPConn) *connHandle {
	return &connHandle{c: c, br: bufio.NewReaderSize(c, 16<<10)}
}

func (h *connHandle) arm() {
	if h.timeout > 0 {
		h.c.SetDeadline(time.Now().Add(h.timeout))
	}
}

func (h *connHandle) Read(p []byte) (int, error) {
	if h.br.Buffered() == 0 {
		h.arm()
	}
	return h.br.Read(p)
}

func (h *connHandle) Write(p []byte) (int, error) {
	h.arm()
	return h.c.Write(p)
}

func (h *connHandle) setTimeout(d time.Duration) {
	h.timeout = d
	if d == 0 {
		h.c.SetDeadline(time.Time{})
	}
}

func (h *connHandle) localAddr() net.Addr  { return h.c.LocalAddr() }
func (h *connHandle) remoteAddr() net.Addr { return h.c.RemoteAddr() }
func (h *connHandle) Close() error         { return h.c.Close() }

type listenerHandle struct {
	l       *net.TCPListener
	timeout time.Duration
}

func (h *listenerHandle) accept() (*net.TCPConn, error) {
	if h.timeout > 0 {
		h.l.SetDeadline(time.Now().Add(h.timeout))
	}
	return h.l.AcceptTCP()
}

func (h *listenerHandle) setTimeout(d time.Duration) {
	h.timeout = d
	if d == 0 {
		h.l.SetDeadline(time.Time{})
	}
}

func (h *listenerHandle) localAddr() net.Addr  { return h.l.Addr() }
func (h *listenerHandle) remoteAddr() net.Addr { return nil }
func (h *listenerHandle) Close() error         { return h.l.Close() }
