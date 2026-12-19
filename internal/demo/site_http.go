package demo

import (
	"fmt"
	"strconv"

	"github.com/genkami/llm-lab/esobridge/internal/bfgen"
	"github.com/genkami/llm-lab/esobridge/protocol"
)

// dispatch hands the request to the handler of its route. A handler either
// sends a 200 itself and leaves kSent in resp, or leaves the kind of the
// answer for respond.
//
// A static file and the visitor's database go out through the same code,
// emitted once after the switch: their handlers only check that the
// request may have the file. No temporaries are added around the switch,
// because that would move every temporary of the TODO routes one cell
// further along the tape and lengthen site.bf by kilobytes.
func (s *site) dispatch() {
	s.ifOK(func() {
		s.scratch(3, func(t []int) {
			isRead, isPost, isMut := t[0], t[1], t[2]
			s.EqConst(isPost, s.method, mPost)
			s.IfEq(s.method, mGet, func() { s.Set(isRead, 1) })
			s.IfEq(s.method, mHead, func() { s.Set(isRead, 1) })
			s.routeIs(isMut, routeAdd, routeToggle, routeDelete)
			s.IfElseNZ(isPost, func() {
				s.IfElseNZ(isMut, s.mutate, func() { s.fail(k405) })
			}, func() {
				s.IfElseNZ(isRead, func() {
					s.Switch(s.route, []bfgen.Case{
						{Val: routeStatic, Body: s.static},
						{Val: routeList, Body: s.todoList},
						{Val: routeDownload, Body: s.download},
					}, func() { s.fail(k404) })
				}, func() { s.fail(k405) })
			})
		})
		s.ifOK(func() {
			s.scratch(2, func(t []int) {
				send, isDB := t[0], t[1]
				s.IfEq(s.route, routeStatic, func() { s.Set(send, 1) })
				s.IfEq(s.route, routeDownload, func() {
					s.Set(send, 1)
					s.Set(isDB, 1)
				})
				s.IfNZ(send, func() { s.serveFile(isDB) })
			})
		})
	})
}

// static checks that the path can name a file below /www.
func (s *site) static() {
	s.scratch(1, func(t []int) {
		ok := t[0]
		s.EqConst(ok, s.path.cell(0), '/')
		s.IfNZ(s.dotdot, func() { s.Zero(ok) })
		s.IfNZ(s.pathLong, func() { s.Zero(ok) })
		s.IfEq(ok, 0, func() { s.fail(k404) })
	})
}

// download checks that the request names a visitor. Without a valid cookie
// it sends the visitor back to /todo/ and makes no visitor.
func (s *site) download() {
	s.IfEq(s.haveVid, 0, func() { s.fail(k303) })
}

type contentType struct{ ext, mime string }

var contentTypes = []contentType{
	{"html", "text/html; charset=utf-8"},
	{"css", "text/css; charset=utf-8"},
	{"js", "text/javascript; charset=utf-8"},
	{"txt", "text/plain; charset=utf-8"},
	{"svg", "image/svg+xml; charset=utf-8"},
	{"png", "image/png"},
	{"json", "application/json; charset=utf-8"},
	{"bf", "text/plain; charset=utf-8"},
	{"ws", "text/plain; charset=utf-8"},
	{"wsa", "text/plain; charset=utf-8"},
	{"go", "text/plain; charset=utf-8"},
	{"md", "text/markdown; charset=utf-8"},
}

// serveFile opens /www + path (+ index.html), or the visitor's database if
// isDB is set, and answers with its content. open and stat go out
// together, and the size from the stat response is forwarded into the
// Content-Length of the header, one digit at a time. A missing database is
// a 303 to /todo/ where a missing static file is a 404.
func (s *site) serveFile(isDB int) {
	s.scratch(1, func(t []int) {
		index := t[0]
		s.EqConst(index, s.last, '/')
		s.IfNZ(isDB, func() { s.Zero(index) })
		fileName := func() {
			s.IfElseNZ(isDB, func() { s.dbPath(".db") }, func() {
				s.str("/www")
				s.path.chunks(&s.Gen)
				s.IfNZ(index, func() { s.str("index.html") })
				s.end()
			})
		}
		missing := func() {
			s.IfElseNZ(isDB, func() { s.fail(k303) }, func() { s.fail(k404) })
		}
		s.Comment("open(file; READ) and stat(file), sent together")
		s.emit(protocol.OpOpen)
		fileName()
		s.emit(protocol.OpenRead)
		s.emit(protocol.OpStat)
		fileName()
		s.In(s.status)
		s.IfElseNZ(s.status, func() {
			s.Comment("not found: the status of stat follows")
			s.In(s.status)
			s.IfElseNZ(s.status, nil, func() {
				s.In(s.b)
				s.skipLine1()
				s.skipLine1()
			})
			missing()
		}, func() {
			s.In(s.hDB)
			s.In(s.status)
			s.IfElseNZ(s.status, func() {
				s.fail(k500)
				s.closeHandle(s.hDB)
			}, func() { s.sendFile(index, isDB, missing) })
		})
	})
}

// skipLine1 reads input up to and including a line feed (or the end).
func (s *site) skipLine1() {
	s.Set(s.cont, 1)
	s.While(s.cont, func() {
		s.In(s.b)
		s.lineStop()
	})
}

// lineStop clears cont if the byte in b ends a line (or the input) and
// leaves it set otherwise. b is cleared.
func (s *site) lineStop() {
	s.Zero(s.cont)
	s.While(s.b, func() { // not the end of the input
		s.Add(s.b, -'\n')
		s.While(s.b, func() { // not the line feed
			s.Set(s.cont, 1)
			s.Zero(s.b)
		})
	})
}

// forwardLine copies input up to a line feed into the chunks of the request
// being written, one byte per chunk.
func (s *site) forwardLine() {
	s.Set(s.cont, 1)
	s.While(s.cont, func() {
		s.In(s.b)
		s.IfElseEq(s.b, '\n', func() { s.Zero(s.cont) }, func() {
			s.IfElseEq(s.b, 0, func() { s.Zero(s.cont) }, func() {
				s.emit(1)
				s.Out(s.b)
			})
		})
	})
}

// closeHandle closes h; the status is read at once.
func (s *site) closeHandle(h int) {
	s.call(protocol.OpClose, h)
	s.In(s.status)
	s.Zero(h)
}

// sendFile writes the response for the file in hDB, whose stat response is
// the next thing on the input. Anything but a regular file (a directory
// named without its trailing slash) is missing.
func (s *site) sendFile(index, isDB int, missing func()) {
	s.In(s.b) // the type
	s.IfElseEq(s.b, protocol.TypeRegular, func() { s.sendRegular(index, isDB) }, func() {
		s.skipLine1()
		s.skipLine1()
		s.closeHandle(s.hDB)
		missing()
	})
	s.Zero(s.b)
}

func (s *site) sendRegular(index, isDB int) {
	s.Comment("write(conn; header), with the size of the file forwarded from the stat response")
	s.call(protocol.OpWrite, s.conn)
	s.str("HTTP/1.0 200 OK\r\nServer: " + serverName + "\r\nContent-Type: ")
	s.scratch(2, func(t []int) {
		hit, done := t[0], t[1]
		s.IfNZ(index, func() {
			s.str("text/html; charset=utf-8")
			s.Set(done, 1)
		})
		s.IfNZ(isDB, func() {
			s.str("application/vnd.sqlite3")
			s.Set(done, 1)
		})
		for _, ct := range contentTypes {
			cells := s.ext[len(s.ext)-len(ct.ext):]
			s.IfEq(done, 0, func() {
				s.IfEq(s.extLen, len(ct.ext), func() {
					s.MatchConst(hit, cells, ct.ext, false)
					s.IfNZ(hit, func() {
						s.str(ct.mime)
						s.Set(done, 1)
					})
				})
			})
		}
		s.IfEq(done, 0, func() { s.str("application/octet-stream") })
	})
	s.str("\r\nContent-Length: ")
	s.forwardLine()
	s.skipLine1()
	s.IfNZ(isDB, func() { s.str("\r\nCache-Control: no-store") })
	s.str("\r\nConnection: close\r\n\r\n")
	s.end()
	s.IfEq(s.method, mGet, func() { s.readFileReq(s.hDB) })
	s.In(s.status)
	s.IfEq(s.method, mGet, func() {
		s.Comment("copy the file: read(file; 65535) forwarded into write(conn) until it comes back empty")
		s.Set(s.more, 1)
		s.copyLoop(s.hDB, s.conn, -1)
	})
	s.Comment("close(file); its status is read at the end")
	s.call(protocol.OpClose, s.hDB)
	s.Add(s.pending, 1)
	s.Zero(s.hDB)
	s.Set(s.resp, kSent)
}

// readFileReq sends read(h; 65535), the largest read. The protocol lets one
// more request go out before a large response is read, which is what
// forwarding it into write(conn) needs.
func (s *site) readFileReq(h int) {
	s.call(protocol.OpRead, h)
	s.emit([]byte("65535\n")...)
}

// copyLoop copies a file into a handle. A read(src) must be in flight and
// more must be 1; every response is read before it returns. A failed call
// sets errCell (unless it is negative).
//
// Each write(dst) goes out right behind the response it forwards, and the
// next read(src) right behind that write, so one exchange with the host
// moves one chunk of up to 64 KiB.
func (s *site) copyLoop(src, dst, errCell int) {
	fail := func() {
		if errCell >= 0 {
			s.Set(errCell, 1)
		}
	}
	s.While(s.more, func() {
		s.Comment("a read(src) is in flight")
		s.In(s.status)
		s.Zero(s.more)
		s.IfElseNZ(s.status, fail, func() {
			s.In(s.cT) // first chunk length, 0 at end of file
			s.NonZero(s.more, s.cT)
			s.IfNZ(s.more, func() {
				s.call(protocol.OpWrite, dst)
				s.forwardChunks()
				s.readFileReq(src)
				s.In(s.status)
				s.IfNZ(s.status, func() {
					fail()
					s.abandonRead()
					s.Zero(s.more)
				})
			})
		})
	})
}

// forwardChunks copies the rest of a bytes value from input to output,
// including the terminator. cT holds the length of its first chunk, which
// must not be zero.
func (s *site) forwardChunks() {
	s.While(s.cT, func() {
		s.Out(s.cT)
		s.While(s.cT, func() {
			s.Add(s.cT, -1)
			s.In(s.cU)
			s.Out(s.cU)
		})
		s.In(s.cT)
	})
	s.Zero(s.cU)
	s.emit(0)
}

// abandonRead takes the response of a read in flight and discards it.
func (s *site) abandonRead() {
	s.In(s.status)
	s.IfElseNZ(s.status, nil, s.skipBytes)
}

// skipBytes reads a bytes value and discards it.
func (s *site) skipBytes() {
	s.In(s.cT)
	s.While(s.cT, func() {
		s.While(s.cT, func() {
			s.Add(s.cT, -1)
			s.In(s.cU)
		})
		s.In(s.cT)
	})
	s.Zero(s.cU)
}

// answer is a response that is the same every time: the head ends with the
// blank line, and the body is left out for HEAD.
type answer struct {
	code       int
	head, body string
}

// httpAnswer builds a response with a Content-Length.
func httpAnswer(code int, reason, headers, body string) answer {
	return answer{code, fmt.Sprintf("HTTP/1.0 %d %s\r\nServer: %s\r\n%sContent-Type: text/html; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n",
		code, reason, serverName, headers, len(body)), body}
}

func errorPage(code int, reason, text string) answer {
	return httpAnswer(code, reason, "", errorBody(code, reason, text))
}

// errorBody is a short page: it shares the style sheet of the site but not
// the header and footer, which would cost every error page about 700 bytes
// of string output in the program.
func errorBody(code int, reason, text string) string {
	title := fmt.Sprintf("%d %s", code, reason)
	return fmt.Sprintf("%s%s - esobridge</title>\n</head>\n<body>\n<main>\n<h1>%s</h1>\n<p>%s</p>\n<p><a href=\"/\">Back to the esobridge home page</a></p>\n</main>\n</body>\n</html>\n",
		PageHead, title, title, text)
}

// answers are the constant responses, by kind.
var answers = map[int]answer{
	k303: {303, "HTTP/1.0 303 See Other\r\nServer: " + serverName + "\r\nLocation: /todo/\r\nContent-Length: 0\r\nConnection: close\r\n\r\n", ""},
	k400: errorPage(400, "Bad Request", "The request is not valid. A title must be 1 to 120 bytes, and an id a number from 1 to 16383."),
	k404: errorPage(404, "Not Found", "There is no page here."),
	k405: httpAnswer(405, "Method Not Allowed", "Allow: GET, HEAD, POST\r\n",
		errorBody(405, "Method Not Allowed", "This method is not allowed.")),
	k413: errorPage(413, "Payload Too Large", "The request body is too large (1024 bytes at most)."),
	k500: errorPage(500, "Internal Server Error", "The TODO list file could not be read or written. Its format is not supported, or saving it failed."),
	k503: errorPage(503, "Service Unavailable", "The server already holds the maximum of 1024 TODO lists, so it cannot create a new one. A list is deleted 7 days after its last update, so try again later."),
	k507: errorPage(507, "Insufficient Storage", "No more items can be added (at most 20, and only as many as fit in one page)."),
}

// respond sends the answer that is a constant of its kind.
func (s *site) respond() {
	s.Comment("answers that are constants")
	var cases []bfgen.Case
	for kind, a := range answers {
		cases = append(cases, bfgen.Case{Val: kind, Body: func() {
			s.call(protocol.OpWrite, s.conn)
			s.str(a.head)
			if a.body != "" {
				s.IfNe(s.method, mHead, func() { s.str(a.body) })
			}
			s.end()
			s.Add(s.pending, 1)
		}})
	}
	s.Switch(s.resp, cases, nil)
}

// badMethodLog stands for a method that is not a token in the access log.
// It holds separators, so no token can look like it.
const badMethodLog = "<invalid>"

// logLine writes the access log line.
func (s *site) logLine() {
	s.Comment("access log: write(stdout; method path status)")
	s.emit(protocol.OpWrite, protocol.Stdout)
	// A method that is not a token may hold a line feed or other control
	// bytes; it is never written as it is.
	s.IfElseNZ(s.badMethod, func() { s.str(badMethodLog) }, func() {
		for _, c := range s.meth {
			s.IfNZ(c, func() {
				s.emit(1)
				s.Out(c)
			})
		}
	})
	s.str(" ")
	s.path.chunks(&s.Gen)
	var cases []bfgen.Case
	cases = append(cases, bfgen.Case{Val: kSent, Body: func() { s.str(" 200\n") }})
	for kind, a := range answers {
		cases = append(cases, bfgen.Case{Val: kind, Body: func() { s.str(" " + strconv.Itoa(a.code) + "\n") }})
	}
	s.Switch(s.resp, cases, func() { s.str(" 000\n") })
	s.end()
	s.Add(s.pending, 1)
}

// finish closes the connection and reads the statuses of the calls that
// were sent without waiting.
func (s *site) finish() {
	s.Comment("close(conn), then the statuses of the calls sent without waiting")
	s.call(protocol.OpClose, s.conn)
	s.Add(s.pending, 1)
	s.While(s.pending, func() {
		s.Add(s.pending, -1)
		s.In(s.status)
	})
	s.Zero(s.status)
}

// todoList and mutate are the TODO handlers.
func (s *site) todoList() { s.todoSession() }
func (s *site) mutate()   { s.todoSession() }
