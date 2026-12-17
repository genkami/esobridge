//go:build darwin || linux

package host

import (
	"errors"
	"io"
	"os"
	"syscall"
)

// fileDuplex is the transport of a session whose streams are operating
// system files, as they are under esobridge run. Like responseWriter it
// keeps the host reading requests while a large response is still being
// delivered, but on the goroutine that runs Serve: the unwritten tail of
// such a response is written from Read, which waits with select(2) until
// the guest has sent more of its request or has made room for more of the
// response. A second goroutine would cost a scheduler handoff for every
// large response, and with GOMAXPROCS=1 a goroutine that becomes runnable
// while Serve is blocked in a read waits for the runtime to take the P back
// from that system call.
//
// The response stream is switched to non-blocking mode and written with
// raw system calls; the request stream is read through its *os.File.
type fileDuplex struct {
	r        *os.File
	rfd, wfd int
	buf      []byte // backing store of pending
	pending  []byte // unwritten tail of the last response
	err      error  // first write error, sticky
}

// newTransport returns the streams Serve reads requests from and writes
// responses to: a fileDuplex when r and w are files that select(2) can
// watch, and otherwise r and a responseWriter.
func newTransport(r io.Reader, w io.Writer) (io.Reader, io.Writer) {
	if d := newFileDuplex(r, w); d != nil {
		return d, d
	}
	return r, newResponseWriter(w)
}

// newFileDuplex returns nil if r and w are not files that select(2) can
// watch.
func newFileDuplex(r io.Reader, w io.Writer) *fileDuplex {
	rf, ok := r.(*os.File)
	wf, ok2 := w.(*os.File)
	if !ok || !ok2 {
		return nil
	}
	rfd, err := rawFD(rf)
	if err != nil {
		return nil
	}
	wfd, err := rawFD(wf)
	if err != nil || rfd >= maxSelectFD || wfd >= maxSelectFD {
		return nil
	}
	if syscall.SetNonblock(wfd, true) != nil {
		return nil
	}
	return &fileDuplex{r: rf, rfd: rfd, wfd: wfd}
}

func rawFD(f *os.File) (int, error) {
	rc, err := f.SyscallConn()
	if err != nil {
		return 0, err
	}
	fd := -1
	if err := rc.Control(func(u uintptr) { fd = int(u) }); err != nil {
		return 0, err
	}
	return fd, nil
}

// Read reads requests. While a response is pending it also writes it, as
// far as the guest makes room for it.
func (d *fileDuplex) Read(p []byte) (int, error) {
	for len(d.pending) > 0 {
		readable, writable, err := d.wait(true)
		if err != nil {
			return 0, err
		}
		if writable {
			d.writePending()
		}
		if readable {
			break
		}
	}
	return d.r.Read(p)
}

// Write writes one response. A response up to syncLimit bytes is written
// in full before Write returns; of a larger one, what the pipe does not
// take at once is left pending for Read to finish.
func (d *fileDuplex) Write(p []byte) (int, error) {
	if err := d.flush(); err != nil {
		return 0, err
	}
	n, err := d.writeSome(p)
	if err != nil {
		d.err = err
		return n, err
	}
	if n < len(p) {
		d.buf = append(d.buf[:0], p[n:]...)
		d.pending = d.buf
		if len(p) <= syncLimit {
			if err := d.flush(); err != nil {
				return n, err
			}
		}
	}
	return len(p), nil
}

// flush blocks until no response is pending.
func (d *fileDuplex) flush() error {
	for len(d.pending) > 0 && d.err == nil {
		if _, _, err := d.wait(false); err != nil {
			return err
		}
		d.writePending()
	}
	return d.err
}

func (d *fileDuplex) writePending() {
	n, err := d.writeSome(d.pending)
	d.pending = d.pending[n:]
	if err != nil {
		d.err = err
		d.pending = nil // the guest is gone; nobody will read the rest
	}
}

// writeSome writes as much of b as the pipe takes without blocking.
func (d *fileDuplex) writeSome(b []byte) (int, error) {
	done := 0
	for done < len(b) {
		n, err := syscall.Write(d.wfd, b[done:])
		switch {
		case errors.Is(err, syscall.EINTR):
			continue
		case errors.Is(err, syscall.EAGAIN):
			return done, nil
		case err != nil:
			return done, err
		}
		done += n
	}
	return done, nil
}

// wait blocks until the response stream can take more data or, if
// alsoRead is set, the request stream has data (or has ended).
func (d *fileDuplex) wait(alsoRead bool) (readable, writable bool, err error) {
	for {
		var rs, ws syscall.FdSet
		fdSet(&ws, d.wfd)
		rp := (*syscall.FdSet)(nil)
		if alsoRead {
			fdSet(&rs, d.rfd)
			rp = &rs
		}
		err := selectFDs(max(d.rfd, d.wfd)+1, rp, &ws)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return false, false, os.NewSyscallError("select", err)
		}
		return alsoRead && fdIsSet(&rs, d.rfd), fdIsSet(&ws, d.wfd), nil
	}
}
