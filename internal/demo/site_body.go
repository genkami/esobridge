package demo

import (
	"github.com/genkami/llm-lab/esobridge/internal/bfgen"
)

// Form decoding for the three POST routes.
//
// The body is an application/x-www-form-urlencoded string. The one field the
// route wants (title for add, id for toggle and delete) is decoded as it
// arrives: into the title array, or into a number. Everything else is
// skipped.

// Decoder states, kept in bodyState.
const (
	bsKey   = iota // reading a field name
	bsValue        // reading the value of the wanted field
	bsSkip         // reading the value of another field
	bsPct1         // after a percent sign
	bsPct2         // after the first hexadecimal digit
)

// routeIs sets dst to 1 if the route is one of routes.
func (s *site) routeIs(dst int, routes ...int) {
	s.Zero(dst)
	for _, r := range routes {
		s.IfEq(s.route, r, func() { s.Set(dst, 1) })
	}
}

// wideNonZero sets dst to 1 if w is not zero.
func (s *site) wideNonZero(dst int, w bfgen.Wide) {
	s.scratch(1, func(t []int) {
		s.WIsZero(t[0], w)
		s.Not(dst, t[0])
	})
}

// readBody reads the body of an add, toggle or delete request, and
// settles the answer to a request that is wrong already (413, 400).
func (s *site) readBody() {
	s.IfEq(s.method, mPost, func() {
		s.scratch(1, func(t []int) {
			s.routeIs(t[0], routeAdd, routeToggle, routeDelete)
			s.IfNZ(t[0], func() {
				s.IfElseNZ(s.clBig, func() { s.fail(k413) }, func() {
					s.IfNZ(s.clBad, func() { s.fail(k400) })
					s.ifOK(s.decodeBody)
				})
			})
		})
	})
}

func (s *site) decodeBody() {
	s.Set(s.keyOK, 1)
	s.Zero(s.keyPos)
	s.Set(s.bodyState, bsKey)
	s.wideNonZero(s.cont, s.cl)
	s.While(s.cont, func() {
		s.readByte()
		s.IfEq(s.b, 0, func() {
			s.IfElseNZ(s.eof, func() {
				// The body ended before its Content-Length.
				s.Set(s.bad, 1)
				s.WClear(s.cl)
			}, func() {
				// A zero byte of the body is data. It goes on as 1, which
				// the decoder treats the same way: a control byte.
				s.Set(s.b, 1)
			})
		})
		s.IfNZ(s.b, func() {
			s.WDec(s.cl)
			s.formByte()
		})
		s.wideNonZero(s.cont, s.cl)
	})
	s.IfEq(s.bodyState, bsValue, func() { s.Set(s.gotField, 1) })
	s.IfEq(s.bodyState, bsPct1, func() { s.Set(s.bad, 1) })
	s.IfEq(s.bodyState, bsPct2, func() { s.Set(s.bad, 1) })
	s.IfEq(s.gotField, 0, func() { s.Set(s.bad, 1) })
	s.IfEq(s.route, routeAdd, func() { s.IfEq(s.tcount, 0, func() { s.Set(s.bad, 1) }) })
	s.IfNe(s.route, routeAdd, func() {
		s.IfEq(s.idDigits, 0, func() { s.Set(s.bad, 1) })
		s.scratch(1, func(t []int) {
			s.WIsZero(t[0], s.idv)
			s.IfNZ(t[0], func() { s.Set(s.bad, 1) })
		})
	})
	s.IfNZ(s.bad, func() { s.fail(k400) })
}

// nextField starts a new field name.
func (s *site) nextField() {
	s.Set(s.bodyState, bsKey)
	s.Zero(s.keyPos)
	s.Set(s.keyOK, 1)
}

// formByte takes in one byte of the body.
func (s *site) formByte() {
	s.Switch(s.bodyState, []bfgen.Case{
		{Val: bsKey, Body: func() {
			s.Switch(s.b, []bfgen.Case{
				{Val: '=', Body: func() {
					s.scratch(2, func(t []int) {
						keyLen, done := t[0], t[1]
						s.Set(keyLen, 2)
						s.IfEq(s.route, routeAdd, func() { s.Set(keyLen, 5) })
						s.Eq(done, s.keyPos, keyLen)
						s.IfElseNZ(done, func() {
							s.IfElseNZ(s.keyOK, func() {
								s.IfElseNZ(s.gotField, func() { s.Set(s.bodyState, bsSkip) }, func() { s.Set(s.bodyState, bsValue) })
							}, func() { s.Set(s.bodyState, bsSkip) })
						}, func() { s.Set(s.bodyState, bsSkip) })
					})
				}},
				{Val: '&', Body: s.nextField},
			}, s.keyByte)
		}},
		{Val: bsValue, Body: func() {
			s.Switch(s.b, []bfgen.Case{
				{Val: '&', Body: func() {
					s.Set(s.gotField, 1)
					s.nextField()
				}},
				{Val: '+', Body: func() {
					s.Set(s.b, ' ')
					s.sink()
				}},
				{Val: '%', Body: func() { s.Set(s.bodyState, bsPct1) }},
			}, s.sink)
		}},
		{Val: bsSkip, Body: func() { s.IfEq(s.b, '&', s.nextField) }},
		{Val: bsPct1, Body: func() {
			s.scratch(2, func(t []int) {
				val, ok := t[0], t[1]
				s.hexValue(val, ok, s.b)
				s.IfElseNZ(ok, func() {
					s.Zero(s.nib)
					s.AddCell(s.nib, val)
					s.Set(s.bodyState, bsPct2)
				}, func() { s.Set(s.bad, 1) })
			})
		}},
		{Val: bsPct2, Body: func() {
			s.scratch(2, func(t []int) {
				val, ok := t[0], t[1]
				s.hexValue(val, ok, s.b)
				s.IfElseNZ(ok, func() {
					s.Zero(s.b)
					s.AddMul(s.b, s.nib, 16)
					s.AddCell(s.b, val)
					s.Set(s.bodyState, bsValue)
					s.sink()
				}, func() { s.Set(s.bad, 1) })
			})
		}},
	}, nil)
}

// keyByte advances the match of the field name against the one the route
// wants: "title" for add, "id" otherwise.
func (s *site) keyByte() {
	s.scratch(2, func(t []int) {
		want, eq := t[0], t[1]
		keyChars := func(name string) func() {
			return func() {
				var cases []bfgen.Case
				for i := range name {
					cases = append(cases, bfgen.Case{Val: i, Body: func() { s.Set(want, int(name[i])) }})
				}
				s.Switch(s.keyPos, cases, nil)
			}
		}
		s.IfElseEq(s.route, routeAdd, keyChars("title"), keyChars("id"))
		s.IfElseNZ(s.keyOK, func() {
			s.Eq(eq, s.b, want)
			s.IfElseNZ(eq, func() { s.Add(s.keyPos, 1) }, func() { s.Zero(s.keyOK) })
		}, nil)
	})
}

// sink takes in one decoded byte of the wanted value, held in b.
func (s *site) sink() {
	s.IfElseEq(s.route, routeAdd, func() {
		// a title: bytes below 0x20 are refused, at most 120 bytes
		s.scratch(1, func(t []int) {
			s.LtConst(t[0], s.b, 0x20)
			s.IfNZ(t[0], func() { s.Set(s.bad, 1) })
		})
		s.IfElseEq(s.tcount, siteTitleMax, func() { s.Set(s.bad, 1) }, func() {
			s.IfEq(s.bad, 0, func() {
				s.Add(s.tcount, 1)
				s.title.push(&s.Gen, s.b)
			})
		})
	}, func() {
		// an id: decimal digits, 1 to 16383. 10 * id + digit stays in range
		// while id is at most 1638 (Hi < 6, or Hi = 6 and Lo < 103), and the
		// result is in range below 16384 (Hi < 64).
		s.scratch(5, func(t []int) {
			d, isDigit, small, eq, lo := t[0], t[1], t[2], t[3], t[4]
			s.Copy(s.b, d, isDigit)
			s.Add(d, -'0')
			s.LtConst(isDigit, d, 10)
			s.IfElseNZ(isDigit, func() {
				s.Set(s.idDigits, 1)
				s.LtConst(small, s.idv.Hi, 6)
				s.EqConst(eq, s.idv.Hi, 6)
				s.LtConst(lo, s.idv.Lo, 103)
				s.IfNZ(eq, func() { s.IfNZ(lo, func() { s.Set(small, 1) }) })
				s.IfElseNZ(small, func() {
					s.WMul10Add(s.idv, d)
					s.LtConst(small, s.idv.Hi, 64)
					s.IfElseNZ(small, nil, func() { s.Set(s.bad, 1) })
				}, func() { s.Set(s.bad, 1) })
			}, func() { s.Set(s.bad, 1) })
		})
	})
}
