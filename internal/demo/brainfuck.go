// Package demo generates the Brainfuck demo programs in examples/.
//
// Brainfuck is written here the way it is usually written in practice: by a
// program. The generators below read like the pseudo-code of the demos; the
// bfgen builder turns them into the eight commands.
package demo

import (
	"github.com/genkami/llm-lab/esobridge/internal/bfgen"
	"github.com/genkami/llm-lab/esobridge/protocol"
)

// chunked returns the wire encoding of a bytes value.
func chunked(s string) []byte { return protocol.AppendBytes(nil, []byte(s)) }

// HelloBF returns a Brainfuck program that writes a greeting to the host's
// standard output.
func HelloBF() []byte {
	const scratch, status = 0, 1
	var g bfgen.Gen
	g.Comment("Hello World for Esobridge: write(stdout; \"Hello, World!\\n\"), then read the status byte")
	g.Emit(scratch, protocol.OpWrite, protocol.Stdout)
	g.Emit(scratch, chunked("Hello, World!\n")...)
	g.In(status)
	return g.Bytes()
}

// Tape layout of the HTTP server. Cells below pathBase are named variables.
// From pathBase on, the tape holds the request path as a zero-terminated
// array that uses every other cell:
//
//	pathBase  +1   +2   +3   +4   ...
//	   0       0   p[0]  0   p[1] ...
//
// The cell at pathBase is always zero and anchors scans to the left; the
// odd cells stay zero and serve as scratch space next to each element.
const (
	cListener = iota // handle of the listening socket
	cConn            // handle of the current connection
	cFile            // handle of the file being served
	cRun             // main loop flag
	cStatus          // status byte of the last response
	cByte            // byte returned by readByte, 0 at end of input
	cCont            // loop flag of the parsing loops
	cT               // temporaries
	cU
	cV
	cElse  // scratch of IfElse
	cLast  // last byte appended to the path
	cIndex // 1 if the path ends in a slash
	cLines // consecutive line feeds seen while skipping headers
	cMore  // 1 while the file has more data
	cEmit  // scratch of Emit
	cAvail // bytes left in the current chunk of the request
	cOpen  // not zero while a read response of the request has chunks left
	cW     // scratch of the request reader
	cX     // scratch of the file copy
	cDefer // number of responses (one status byte each) not read yet
	_      // keeps pathBase clear of the variables
	pathBase
)

const (
	bfOK = "HTTP/1.0 200 OK\r\n" +
		"Server: esobridge-brainfuck\r\n" +
		"Connection: close\r\n" +
		"\r\n"
	bfNotFound = "HTTP/1.0 404 Not Found\r\n" +
		"Server: esobridge-brainfuck\r\n" +
		"Content-Type: text/plain\r\n" +
		"Content-Length: 10\r\n" +
		"Connection: close\r\n" +
		"\r\n" +
		"Not Found\n"
)

// httpd wraps the builder with the building blocks of the server.
type httpd struct {
	bfgen.Gen
}

// emit writes constant bytes.
func (g *httpd) emit(data ...byte) { g.Emit(cEmit, data...) }

// request reads the HTTP request from the connection.
var request = reader{
	handle: cConn, b: cByte, avail: cAvail, open: cOpen, max: 4096,
	t: cT, u: cU, v: cV, w: cW, emit: cEmit,
}

// readByte reads the next byte of the request into cByte, which is 0 at
// end of input and on errors.
func (g *httpd) readByte() { request.next(&g.Gen) }

// byteIsNoneOf sets cCont to 1 if cByte is neither zero nor one of the
// given values, and to 0 otherwise.
func (g *httpd) byteIsNoneOf(values ...byte) {
	g.Zero(cCont)
	g.Copy(cByte, cT, cV)
	g.If(cT, func() {
		g.Set(cCont, 1)
		for _, v := range values {
			g.Copy(cByte, cU, cV)
			g.Add(cU, -int(v))
			g.IfElse(cU, cElse, func() {}, func() { g.Zero(cCont) })
		}
	})
}

// appendPath moves cByte (which must not be zero) to the end of the path.
// The byte is carried rightwards through the scratch cells, one element
// per step, and dropped into the first free element; each step is a
// multiply loop, so the cost is linear in the length of the path.
func (g *httpd) appendPath() {
	g.While(cByte, func() {
		g.Add(cByte, -1)
		g.Add(pathBase+1, 1)
	})
	g.Raw(pathBase, ">>[<[->>+<<]>>>]<[->+<]>[<<]")
}

// emitPath writes the path as chunks of one byte each, without the
// terminator. The scratch cell left of each element produces the length.
func (g *httpd) emitPath() {
	g.Raw(pathBase, ">>[<+.->.>>]<<[<<]")
}

// clearPath empties the path.
func (g *httpd) clearPath() {
	g.Raw(pathBase, ">>[>>]<<[[-]<<]")
}

// copyBytes copies a bytes value from input to output, chunk by chunk and
// including the terminator. It sets cMore to 1 if the value is not empty.
//
// This is how data moves between two calls without being stored: the
// response of one call is forwarded as the argument of the next while it is
// still being read (see "pipelining" in docs/SPEC.md).
func (g *httpd) copyBytes() {
	g.In(cT)
	g.While(cT, func() {
		g.Set(cMore, 1)
		g.Out(cT)
		g.While(cT, func() {
			g.Add(cT, -1)
			g.In(cU)
			g.Out(cU)
		})
		g.In(cT)
	})
	g.emit(0)
}

// readFile sends read(file; 65535), the largest read. The protocol lets
// one more request go out before a large response is read, which is what
// forwarding it into write(conn) needs.
func (g *httpd) readFile() {
	g.emit(protocol.OpRead)
	g.Out(cFile)
	g.emit([]byte("65535\n")...)
}

// forwardChunks copies the rest of a bytes value from input to output,
// including the terminator. cT holds the length of its first chunk, which
// must not be zero.
func (g *httpd) forwardChunks() {
	g.While(cT, func() {
		g.Out(cT)
		g.While(cT, func() {
			g.Add(cT, -1)
			g.In(cU)
			g.Out(cU)
		})
		g.In(cT)
	})
	g.Zero(cU)
	g.emit(0)
}

// abandonRead takes the response of a read(file) in flight and discards it.
func (g *httpd) abandonRead() {
	g.In(cStatus)
	g.IfElse(cStatus, cElse, func() {}, g.skipBytes)
}

// skipBytes reads a bytes value and discards it.
func (g *httpd) skipBytes() {
	g.In(cT)
	g.While(cT, func() {
		g.While(cT, func() {
			g.Add(cT, -1)
			g.In(cU)
		})
		g.In(cT)
	})
	g.Zero(cU)
}

// HTTPDBF returns a Brainfuck program that serves static files over HTTP.
// Its behaviour is specified in docs/SPEC.md.
func HTTPDBF() []byte {
	g := &httpd{}

	g.Comment("Static file HTTP server for Esobridge; generated by internal/demo: do not edit")
	g.Comment("listen(args_get(0)): the address is forwarded straight from one call to the other")
	g.emit(protocol.OpArgsGet, 0)
	g.In(cStatus)
	g.IfElse(cStatus, cElse, func() {
		g.emit(protocol.OpExit, 2)
	}, func() {
		g.emit(protocol.OpListen)
		g.copyBytes()
		g.In(cStatus)
		g.IfElse(cStatus, cElse, func() {
			g.emit(protocol.OpExit, 1)
		}, func() {
			g.In(cListener)
			g.Set(cRun, 1)
			g.While(cRun, g.serveOne)
		})
	})
	return g.Bytes()
}

// serveOne accepts one connection and answers one request.
func (g *httpd) serveOne() {
	g.Comment("accept(listener)")
	g.emit(protocol.OpAccept)
	g.Out(cListener)
	g.In(cStatus)
	g.IfElse(cStatus, cElse, func() {
		g.Zero(cRun)
		g.emit(protocol.OpExit, 1)
	}, func() {
		g.In(cConn)

		g.Comment("set_timeout(conn; 10000), and the first read of the request right behind it")
		g.emit(protocol.OpSetTimeout)
		g.Out(cConn)
		g.emit([]byte("10000\n")...)
		request.emitRead(&g.Gen)
		g.In(cStatus)
		request.receive(&g.Gen)

		g.Comment("skip the method: read up to the first space")
		g.Set(cCont, 1)
		g.While(cCont, func() {
			g.readByte()
			g.byteIsNoneOf(' ')
		})

		g.Comment("read the path: up to a space, a question mark or the end of the line")
		g.Zero(cLast)
		g.Set(cCont, 1)
		g.While(cCont, func() {
			g.readByte()
			g.byteIsNoneOf(' ', '?', '\r', '\n')
			g.Copy(cCont, cT, cV)
			g.If(cT, func() {
				g.Copy(cByte, cLast, cV)
				g.appendPath()
			})
		})

		g.Comment("skip the rest of the request: up to an empty line or the end of input")
		g.Zero(cLines)
		g.Copy(cByte, cT, cV)
		g.Add(cT, -'\n')
		g.IfElse(cT, cElse, func() {}, func() { g.Add(cLines, 1) })
		g.Copy(cByte, cCont, cV)
		g.While(cCont, func() {
			g.readByte()
			// Go on while there is input, unless this is the second line
			// feed of an empty line. cByte is consumed by the tests.
			g.Copy(cByte, cCont, cV)
			g.Add(cByte, -'\n')
			g.IfElse(cByte, cElse, func() {
				// Not a line feed: anything but a carriage return means
				// the line is not empty.
				g.Add(cByte, '\n'-'\r')
				g.If(cByte, func() { g.Zero(cLines) })
			}, func() {
				g.Add(cLines, 1)
				g.Copy(cLines, cU, cV)
				g.Add(cU, -2)
				g.IfElse(cU, cElse, func() {}, func() { g.Zero(cCont) })
			})
		})

		g.Comment("discard what is left of the last read of the request")
		request.drain(&g.Gen)

		g.Comment("a path that ends in a slash gets index.html appended")
		g.Zero(cIndex)
		g.Copy(cLast, cT, cV)
		g.Add(cT, -'/')
		g.IfElse(cT, cElse, func() {}, func() { g.Set(cIndex, 1) })

		g.Comment("access log: write(stdout; \"GET \" path \"\\n\")")
		g.emit(protocol.OpWrite, protocol.Stdout)
		g.emit(4, 'G', 'E', 'T', ' ')
		g.emitPath()
		g.emit(1, '\n', 0)

		g.Comment("open(path; READ), sent before the status of the log write is read")
		g.emit(protocol.OpOpen)
		g.emitPath()
		g.If(cIndex, func() {
			index := chunked("index.html")
			g.emit(index[:len(index)-1]...)
		})
		g.emit(0, protocol.OpenRead)
		g.clearPath()
		g.In(cStatus) // write(stdout)
		g.In(cStatus) // open
		g.IfElse(cStatus, cElse, func() {
			g.Comment("not found: write(conn; 404 response); its status is read at the end")
			g.emit(protocol.OpWrite)
			g.Out(cConn)
			g.emit(chunked(bfNotFound)...)
			g.Add(cDefer, 1)
		}, func() {
			g.In(cFile)

			g.Comment("write(conn; 200 response header), and the first read(file) right behind it")
			g.emit(protocol.OpWrite)
			g.Out(cConn)
			g.emit(chunked(bfOK)...)
			g.readFile()
			g.Set(cMore, 1)
			g.In(cStatus)
			g.If(cStatus, func() {
				g.abandonRead()
				g.Zero(cMore)
			})

			g.Comment("copy the file: read(file; 65535) forwarded into write(conn) until it comes back empty;" +
				" the next read is sent along with each write, so one exchange with the host moves one chunk")
			g.While(cMore, func() {
				g.Comment("a read(file) is in flight")
				g.In(cStatus)
				g.Zero(cMore)
				g.IfElse(cStatus, cElse, func() {}, func() {
					g.In(cT) // first chunk length, 0 at end of file
					g.Copy(cT, cMore, cV)
					g.Copy(cMore, cX, cV)
					g.If(cX, func() {
						g.emit(protocol.OpWrite)
						g.Out(cConn)
						g.forwardChunks()
						g.readFile()
						g.In(cStatus)
						g.If(cStatus, func() {
							g.Comment("the write failed: take the response of the read in flight and stop")
							g.abandonRead()
							g.Zero(cMore)
						})
					})
				})
			})

			g.Comment("close(file); its status is read at the end")
			g.emit(protocol.OpClose)
			g.Out(cFile)
			g.Add(cDefer, 1)
		})

		g.Comment("close(conn), then the statuses of the calls sent without waiting")
		g.emit(protocol.OpClose)
		g.Out(cConn)
		g.Add(cDefer, 1)
		g.While(cDefer, func() {
			g.Add(cDefer, -1)
			g.In(cStatus)
		})
		g.Zero(cStatus)
	})
}
