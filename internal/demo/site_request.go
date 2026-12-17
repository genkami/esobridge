package demo

import (
	"github.com/genkami/llm-lab/esobridge/internal/bfgen"
)

// Reading the request. Everything is one pass over the bytes of the
// connection: no byte is read twice and nothing but the few values below is
// kept. Names and values are recognised by shifting bytes into fixed
// registers and comparing the registers with constants.

// parseRequest reads the request line, the headers and, for the POST
// routes, the body.
func (s *site) parseRequest() {
	s.Comment("method: up to the first space; the first eight bytes are pushed into a register")
	s.Set(s.cont, 1)
	s.While(s.cont, func() {
		s.readByte()
		s.IfElseEq(s.b, 0, func() {
			s.zeroByte()
			s.Zero(s.cont)
		}, func() {
			s.IfElseEq(s.b, ' ', func() {
				s.IfEq(s.mlen, 0, func() { s.Set(s.badMethod, 1) })
				s.Zero(s.cont)
			}, func() {
				s.IfElseEq(s.mlen, len(s.meth), func() { s.tokenByte(s.b) }, func() {
					s.Shift(s.meth[:], s.b)
					s.Add(s.mlen, 1)
				})
			})
		})
	})
	s.methodID()
	// GET, HEAD and POST are tokens; only another method has its bytes in
	// the register checked (those past the register were checked as they
	// came).
	s.IfEq(s.method, mOther, func() {
		for _, c := range s.meth {
			s.IfNZ(c, func() { s.tokenByte(c) })
		}
	})
	s.IfEq(s.eof, 0, func() {
		s.readPath()
		s.matchRoute()
		s.Comment("headers: up to an empty line")
		s.readHeaders()
	})
	s.Comment("a zero byte in the request line or the headers, or a method that is not a token: 400")
	s.IfNZ(s.nul, func() { s.fail(k400) })
	s.IfNZ(s.badMethod, func() { s.fail(k400) })
	s.ifOK(s.readBody)
}

// tokenSeparators are the visible ASCII bytes that a token (RFC 9110,
// section 5.6.2) cannot hold.
const tokenSeparators = "\"(),/:;<=>?@[\\]{}"

// tokenByte sets badMethod if the byte in cell c cannot be part of a token:
// anything but visible ASCII, and the separators among those.
func (s *site) tokenByte(c int) {
	s.scratch(2, func(t []int) {
		d, ok := t[0], t[1]
		s.Copy(c, d, ok)
		s.Add(d, -'!')
		s.LtConst(ok, d, '~'-'!'+1)
		var cases []bfgen.Case
		for _, c := range []byte(tokenSeparators) {
			cases = append(cases, bfgen.Case{Val: int(c), Body: func() { s.Zero(ok) }})
		}
		s.Switch(c, cases, nil)
		s.IfEq(ok, 0, func() { s.Set(s.badMethod, 1) })
	})
}

// methodID sets method from the register. A token longer than the name
// leaves a byte in front of it, so the cells before the name must be zero.
func (s *site) methodID() {
	for _, m := range []struct {
		name string
		id   int
	}{{"GET", mGet}, {"HEAD", mHead}, {"POST", mPost}} {
		n := len(m.name)
		s.scratch(2, func(t []int) {
			s.MatchConst(t[0], s.meth[8-n:], m.name, false)
			s.AllZero(t[1], s.meth[:8-n])
			s.IfNZ(t[0], func() { s.IfNZ(t[1], func() { s.Set(s.method, m.id) }) })
		})
	}
}

// readPath reads the request target up to a space, a question mark or the
// end of the line, and keeps what the route and the file lookup need: the
// path itself (up to 255 bytes), whether it holds "..", its last byte and
// the extension.
func (s *site) readPath() {
	s.Comment("path: up to a space, a question mark or the end of the line")
	s.Set(s.cont, 1)
	s.While(s.cont, func() {
		s.readByte()
		stop := func(c byte) func() {
			return func() {
				s.Zero(s.cont)
				s.Set(s.stop, int(c))
			}
		}
		s.Switch(s.b, []bfgen.Case{
			{Val: 0, Body: func() {
				s.Zero(s.cont)
				s.zeroByte()
			}},
			{Val: ' ', Body: stop(' ')},
			{Val: '?', Body: stop('?')},
			{Val: '\r', Body: stop('\r')},
			{Val: '\n', Body: stop('\n')},
		}, s.pathByte)
	})
	s.IfEq(s.eof, 0, func() { s.IfNe(s.stop, '\n', s.skipLine) })
}

// pathByte takes in one byte of the request target.
func (s *site) pathByte() {
	// ".." anywhere in the path
	s.IfElseEq(s.b, '.', func() {
		s.Add(s.dots, 1)
		s.IfEq(s.dots, 2, func() {
			s.Set(s.dotdot, 1)
			s.Zero(s.dots)
		})
	}, func() { s.Zero(s.dots) })
	// the extension: what follows the last dot of the last segment
	s.IfElseEq(s.b, '.', func() {
		s.Clear(s.ext[:])
		s.Zero(s.extLen)
		s.Set(s.hasDot, 1)
	}, func() {
		s.IfElseEq(s.b, '/', func() {
			s.Clear(s.ext[:])
			s.Zero(s.extLen)
			s.Zero(s.hasDot)
		}, func() {
			s.IfNZ(s.hasDot, func() {
				s.Shift(s.ext[:], s.b)
				s.IfNe(s.extLen, len(s.ext), func() { s.Add(s.extLen, 1) })
			})
		})
	})
	s.Temps(1, func(t []int) { s.Copy(s.b, s.last, t[0]) })
	s.IfElseEq(s.plen, sitePathMax, func() { s.Set(s.pathLong, 1) }, func() {
		s.Add(s.plen, 1)
		s.path.push(&s.Gen, s.b)
	})
}

// skipLine reads up to and including the next line feed.
func (s *site) skipLine() {
	s.Set(s.cont, 1)
	s.While(s.cont, func() {
		s.readByte()
		s.IfEq(s.b, 0, func() {
			s.zeroByte()
			s.Zero(s.cont)
		})
		s.IfEq(s.b, '\n', func() { s.Zero(s.cont) })
	})
}

// matchRoute classifies the path. Paths below /todo are never static files.
func (s *site) matchRoute() {
	pathCells := func(from, n int) []int {
		c := make([]int, n)
		for i := range c {
			c[i] = s.path.cell(from + i)
		}
		return c
	}
	s.scratch(2, func(t []int) {
		hit, end := t[0], t[1]
		s.MatchConst(hit, pathCells(0, 5), "/todo", false)
		s.IfNZ(hit, func() {
			s.Set(s.route, routeTodoOther)
			// The cell after "/todo" decides: the end of the path is not a
			// route, a slash goes on to the name of the route.
			s.EqConst(hit, s.path.cell(5), '/')
			s.IfNZ(hit, func() {
				route := func(rest string, r int) func() {
					return func() {
						s.MatchConst(hit, pathCells(7, len(rest)), rest, false)
						s.EqConst(end, s.path.cell(7+len(rest)), 0)
						s.IfNZ(hit, func() { s.IfNZ(end, func() { s.Set(s.route, r) }) })
					}
				}
				s.Switch(s.path.cell(6), []bfgen.Case{
					{Val: 0, Body: func() { s.Set(s.route, routeList) }},
					{Val: 'a', Body: route("dd", routeAdd)},
					{Val: 't', Body: route("oggle", routeToggle)},
					{Val: 'd', Body: route("elete", routeDelete)},
				}, nil)
			})
		})
	})
}

// readHeaders reads header lines until the empty line. Only Content-Length
// and Cookie are looked at; every other line is skipped, and most of those
// after one byte, because the name has to start with a C to be of interest.
func (s *site) readHeaders() {
	s.Set(s.more, 1)
	s.While(s.more, func() {
		s.readByte()
		s.Switch(s.b, []bfgen.Case{
			{Val: 0, Body: func() {
				s.zeroByte()
				s.Zero(s.more)
			}},
			{Val: '\n', Body: func() { s.Zero(s.more) }},
			{Val: '\r', Body: func() {
				s.readByte()
				s.Switch(s.b, []bfgen.Case{
					{Val: 0, Body: func() {
						s.zeroByte()
						s.Zero(s.more)
					}},
					{Val: '\n', Body: func() { s.Zero(s.more) }},
				}, s.skipLine)
			}},
		}, func() {
			s.IfEq(s.b, 'C', func() { s.Set(s.b, 'c') })
			s.IfElseEq(s.b, 'c', s.header, s.skipLine)
		})
		s.IfNZ(s.eof, func() { s.Zero(s.more) })
	})
}
