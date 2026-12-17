package host

import (
	"io"

	"github.com/genkami/llm-lab/esobridge/protocol"
)

// syncLimit is the largest response written in place. The protocol lets a
// guest leave any number of responses up to this size unread while it
// sends more requests (docs/SPEC.md, "pipelining").
const syncLimit = 1024

// responseBufSize holds the largest response in one buffer, so that each
// response reaches responseWriter as a single Write: a read of
// protocol.MaxRead bytes, its chunk headers, terminator and status.
const responseBufSize = 2 * protocol.MaxRead

// responseWriter is the transport-independent way to keep that promise,
// used when the streams are not operating system files (fileDuplex is
// cheaper for those). It delivers responses to the guest in order. A response
// larger than syncLimit is written by a goroutine, and Write returns at
// once, so that Serve can read the guest's next request while the guest is
// still reading the response. That is what lets a guest stream a large
// read straight into the next write without either side blocking on a full
// pipe. Each Write first waits for the write before it, so at most one
// response is in flight.
type responseWriter struct {
	w    io.Writer
	buf  []byte     // the response in flight
	done chan error // receives the result of the write in flight
	busy bool
	err  error // first write error, sticky
}

func newResponseWriter(w io.Writer) *responseWriter {
	return &responseWriter{w: w, done: make(chan error, 1)}
}

func (rw *responseWriter) Write(p []byte) (int, error) {
	if err := rw.wait(); err != nil {
		return 0, err
	}
	if len(p) <= syncLimit {
		n, err := rw.w.Write(p)
		rw.err = err
		return n, err
	}
	rw.buf = append(rw.buf[:0], p...)
	rw.busy = true
	go func(b []byte) {
		_, err := rw.w.Write(b)
		rw.done <- err
	}(rw.buf)
	return len(p), nil
}

// wait blocks until the write in flight, if any, is done.
func (rw *responseWriter) wait() error {
	if rw.busy {
		rw.busy = false
		if err := <-rw.done; err != nil && rw.err == nil {
			rw.err = err
		}
	}
	return rw.err
}
