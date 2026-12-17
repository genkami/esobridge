package demo

import (
	"github.com/genkami/llm-lab/esobridge/internal/bfgen"
)

func nothing() {}

// header handles a header line whose first byte, a C, has been read. The
// name is shifted into a register up to the colon; the line is only parsed
// further if the register holds Content-Length or Cookie, in any case.
func (s *site) header() {
	s.Clear(s.hdr[:])
	s.Shift(s.hdr[:], s.b)
	s.Set(s.hlen, 1)
	s.Zero(s.found)
	s.Zero(s.lineEnd)
	s.Set(s.cont, 1)
	s.While(s.cont, func() {
		s.readByte()
		s.Switch(s.b, []bfgen.Case{
			{Val: 0, Body: func() {
				s.Set(s.eof, 1)
				s.Set(s.lineEnd, 1)
				s.Zero(s.cont)
			}},
			{Val: '\n', Body: func() {
				s.Set(s.lineEnd, 1)
				s.Zero(s.cont)
			}},
			{Val: ':', Body: func() {
				s.Set(s.found, 1)
				s.Zero(s.cont)
			}},
		}, func() {
			s.IfElseEq(s.hlen, len(s.hdr)-1, func() { s.Zero(s.cont) }, func() {
				s.Shift(s.hdr[:], s.b)
				s.Add(s.hlen, 1)
			})
		})
	})
	s.IfElseNZ(s.found, func() {
		s.scratch(2, func(t []int) {
			isLength, isCookie := t[0], t[1]
			s.IfEq(s.hlen, 14, func() { s.MatchConst(isLength, s.hdr[2:], "content-length", true) })
			s.IfEq(s.hlen, 6, func() { s.MatchConst(isCookie, s.hdr[10:], "cookie", true) })
			s.IfElseNZ(isLength, s.contentLength, func() {
				s.IfElseNZ(isCookie, s.cookie, s.skipLine)
			})
		})
	}, func() { s.IfEq(s.lineEnd, 0, s.skipLine) })
}

// contentLength reads the value of a Content-Length header: decimal digits
// between blanks. Anything else marks it bad, and a value above the limit
// marks it big without being accumulated further.
func (s *site) contentLength() {
	s.WClear(s.cl)
	s.Zero(s.clBad)
	s.Zero(s.clBig)
	s.Zero(s.clDigits)
	s.Set(s.cont, 1)
	s.While(s.cont, func() {
		s.readByte()
		s.Switch(s.b, []bfgen.Case{
			{Val: 0, Body: func() {
				s.Set(s.eof, 1)
				s.Zero(s.cont)
			}},
			{Val: '\n', Body: func() { s.Zero(s.cont) }},
			{Val: '\r', Body: nothing},
			{Val: ' ', Body: nothing},
			{Val: '\t', Body: nothing},
		}, func() {
			s.scratch(3, func(t []int) {
				d, isDigit, small := t[0], t[1], t[2]
				s.Copy(s.b, d, isDigit)
				s.Add(d, -'0')
				s.LtConst(isDigit, d, 10)
				s.IfElseNZ(isDigit, func() {
					s.Set(s.clDigits, 1)
					s.WLtConst(small, s.cl, 1000)
					s.IfElseNZ(small, func() {
						s.WMul10Add(s.cl, d)
						s.WLtConst(small, s.cl, siteBodyMax+1)
						s.IfElseNZ(small, nil, func() { s.Set(s.clBig, 1) })
					}, func() { s.Set(s.clBig, 1) })
				}, func() { s.Set(s.clBad, 1) })
			})
		})
	})
	s.IfEq(s.clDigits, 0, func() { s.Set(s.clBad, 1) })
}

// cookie reads the value of a Cookie header: pairs separated by semicolons.
// It is a small state machine: before a pair, matching "visitor=", reading
// the 32 characters, skipping a pair that is not the visitor's, and done.
const (
	ckStart = iota
	ckMatch
	ckValue
	ckSkip
	ckDone
)

func (s *site) cookie() {
	s.IfElseNZ(s.haveVid, s.skipLine, func() {
		s.Set(s.ckState, ckStart)
		s.Set(s.cont, 1)
		s.While(s.cont, func() {
			s.readByte()
			s.Switch(s.b, []bfgen.Case{
				{Val: 0, Body: func() {
					s.cookieLineEnd()
					s.Set(s.eof, 1)
					s.Zero(s.cont)
				}},
				{Val: '\n', Body: func() {
					s.cookieLineEnd()
					s.Zero(s.cont)
				}},
			}, s.cookieByte)
		})
	})
}

// cookieLineEnd accepts a value that the end of the line ended.
func (s *site) cookieLineEnd() {
	s.IfEq(s.ckState, ckValue, func() {
		s.IfEq(s.ckCount, 32, func() { s.Set(s.haveVid, 1) })
	})
}

func (s *site) cookieByte() {
	s.Switch(s.ckState, []bfgen.Case{
		{Val: ckStart, Body: func() {
			s.Switch(s.b, []bfgen.Case{
				{Val: ' ', Body: nothing},
				{Val: '\t', Body: nothing},
				{Val: ';', Body: nothing},
				{Val: 'v', Body: func() {
					s.Set(s.ckState, ckMatch)
					s.Set(s.ckPos, 1)
				}},
			}, func() { s.Set(s.ckState, ckSkip) })
		}},
		{Val: ckMatch, Body: func() {
			const name = "visitor="
			s.scratch(1, func(t []int) {
				eq := t[0]
				var cases []bfgen.Case
				for k := 1; k < len(name); k++ {
					cases = append(cases, bfgen.Case{Val: k, Body: func() { s.EqConst(eq, s.b, int(name[k])) }})
				}
				s.Switch(s.ckPos, cases, nil)
				s.IfElseNZ(eq, func() {
					s.Add(s.ckPos, 1)
					s.IfEq(s.ckPos, len(name), func() {
						s.Set(s.ckState, ckValue)
						s.Zero(s.ckCount)
						s.Clear(s.vid[:])
					})
				}, func() {
					s.IfElseEq(s.b, ';', func() { s.Set(s.ckState, ckStart) }, func() { s.Set(s.ckState, ckSkip) })
				})
			})
		}},
		{Val: ckValue, Body: func() {
			s.scratch(1, func(t []int) {
				s.isLowerHex(t[0], s.b)
				s.IfElseNZ(t[0], func() {
					s.IfNe(s.ckCount, 33, func() {
						s.IfElseEq(s.ckCount, 32, func() { s.Set(s.ckCount, 33) }, func() {
							s.Shift(s.vid[:], s.b)
							s.Add(s.ckCount, 1)
						})
					})
				}, func() {
					end := func(bad int) func() {
						return func() {
							s.IfElseEq(s.ckCount, 32, func() {
								s.Set(s.haveVid, 1)
								s.Set(s.ckState, ckDone)
							}, func() { s.Set(s.ckState, bad) })
						}
					}
					s.Switch(s.b, []bfgen.Case{
						{Val: ';', Body: end(ckStart)},
						{Val: ' ', Body: end(ckSkip)},
						{Val: '\t', Body: end(ckSkip)},
						{Val: '\r', Body: end(ckSkip)},
					}, func() { s.Set(s.ckState, ckSkip) })
				})
			})
		}},
		{Val: ckSkip, Body: func() { s.IfEq(s.b, ';', func() { s.Set(s.ckState, ckStart) }) }},
		{Val: ckDone, Body: nothing},
	}, nil)
}

// isLowerHex sets dst to 1 if the byte in b is one of 0-9 a-f.
func (s *site) isLowerHex(dst, b int) {
	s.scratch(4, func(t []int) {
		d, e, r1, r2 := t[0], t[1], t[2], t[3]
		s.Copy(b, d, r1)
		s.Add(d, -'0')
		s.LtConst(r1, d, 10)
		s.Copy(b, e, r2)
		s.Add(e, -'a')
		s.LtConst(r2, e, 6)
		s.Or(dst, r1, r2)
	})
}

// hexValue sets ok to 1 and val to the value of the hexadecimal digit in b
// (either case), or ok to 0 if b is not one.
func (s *site) hexValue(val, ok, b int) {
	s.Zero(val)
	s.Zero(ok)
	s.scratch(3, func(t []int) {
		d, lt, tmp := t[0], t[1], t[2]
		for _, r := range []struct {
			base byte
			n    int
			add  int
		}{{'0', 10, 0}, {'a', 6, 10}, {'A', 6, 10}} {
			s.Copy(b, d, tmp)
			s.Add(d, -int(r.base))
			s.LtConst(lt, d, r.n)
			s.IfNZ(lt, func() {
				s.Set(ok, 1)
				s.Zero(val)
				s.AddCell(val, d)
				s.Add(val, r.add)
			})
			s.Zero(lt)
			s.Zero(d)
		}
	})
}
