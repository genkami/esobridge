package demo

import (
	"strconv"

	"github.com/genkami/llm-lab/esobridge/internal/bfgen"
	"github.com/genkami/llm-lab/esobridge/protocol"
)

// reader is a buffered byte source over a stream handle for generated
// code. Each refill is one read(h, max) call; its response is then
// consumed from standard input one byte per next, chunk header by chunk
// header, so the host is asked once per max bytes rather than once per
// byte.
//
// Between calls to next a response may be partly consumed. Before the
// program issues any other call it must call drain, which reads the rest
// of that response.
type reader struct {
	handle int // cell holding the handle to read
	b      int // receives the byte; 0 at end of input or on error
	avail  int // bytes left in the current chunk
	open   int // not zero while the current response has chunks left
	max    int // max argument of read

	t, u, v, w int // scratch, zero between calls
	emit       int // scratch of Emit, zero between calls

	// With ends set the reader remembers the end of the stream, so that b
	// = 0 can be told apart from a zero byte: end becomes 1 once a read
	// fails or returns nothing, cut becomes 1 if it failed (a timeout
	// included), and next does not read again after either. x is one more
	// scratch cell, zero between calls. Without ends, next reads again
	// each time the stream is used up.
	ends     bool
	end, cut int
	x        int
}

// next stores the next byte of the stream in b, or 0 at end of input (with
// ends, end tells the two apart).
func (r reader) next(g *bfgen.Gen) {
	g.Zero(r.b)
	r.isZero(g, r.avail, r.t)
	g.If(r.t, func() {
		// The current chunk is used up: move to the next one.
		g.Copy(r.open, r.u, r.v)
		g.If(r.u, func() {
			g.In(r.avail) // 0 terminates the response
			g.Copy(r.avail, r.open, r.v)
		})
		// The response is used up too: ask for more.
		r.isZero(g, r.avail, r.u)
		g.If(r.u, func() {
			if !r.ends {
				r.emitRead(g)
				r.receive(g)
				return
			}
			r.isZero(g, r.end, r.x)
			g.If(r.x, func() {
				r.emitRead(g)
				r.receive(g)
			})
		})
	})
	g.Copy(r.avail, r.t, r.u)
	g.If(r.t, func() {
		g.In(r.b)
		g.Add(r.avail, -1)
	})
}

// emitRead sends read(h, max). A program may send it ahead of time, before
// it reads the responses of earlier calls, and call receive once those are
// read; next then starts on that response.
func (r reader) emitRead(g *bfgen.Gen) {
	g.Emit(r.emit, protocol.OpRead)
	g.Out(r.handle)
	g.Emit(r.emit, []byte(strconv.Itoa(r.max)+"\n")...)
}

// receive reads the status and the first chunk header of the response to
// emitRead. On an error the stream reads as ended.
func (r reader) receive(g *bfgen.Gen) {
	g.In(r.v)
	g.IfElse(r.v, r.w, func() {
		if r.ends {
			g.Set(r.cut, 1)
		}
	}, func() {
		g.In(r.avail) // 0 at end of input
		g.Copy(r.avail, r.open, r.v)
	})
	if r.ends {
		// Nothing came: the read failed or the stream is at its end.
		r.isZero(g, r.open, r.x)
		g.If(r.x, func() { g.Set(r.end, 1) })
	}
}

// drain reads and discards the rest of the current response.
func (r reader) drain(g *bfgen.Gen) {
	g.While(r.open, func() {
		g.While(r.avail, func() {
			g.In(r.t)
			g.Add(r.avail, -1)
		})
		g.Zero(r.t)
		g.In(r.avail)
		g.Copy(r.avail, r.open, r.u)
	})
}

// isZero sets dst to 1 if src is zero and to 0 otherwise.
func (r reader) isZero(g *bfgen.Gen, src, dst int) {
	g.Set(dst, 1)
	g.Copy(src, r.w, r.v)
	g.If(r.w, func() { g.Zero(dst) })
}
