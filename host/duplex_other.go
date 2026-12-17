//go:build !darwin && !linux

package host

import "io"

// newTransport returns r and a responseWriter: fileDuplex needs select(2)
// and non-blocking writes, which this platform's syscall package lacks.
func newTransport(r io.Reader, w io.Writer) (io.Reader, io.Writer) {
	return r, newResponseWriter(w)
}
