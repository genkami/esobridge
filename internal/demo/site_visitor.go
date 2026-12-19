package demo

import (
	"github.com/genkami/esobridge/internal/bfgen"
	"github.com/genkami/esobridge/protocol"
)

// A new visitor: an identifier from random(16), a sweep of the data
// directory, and a copy of the template database.

// retention is the age at which a database is swept, in units of the
// eight leading digits of a nanosecond timestamp (10^11 ns, about 100 s):
// 7 days are 6048 of them.
const retention = 6048

// newVisitorDB creates a database for a visitor who has none, and leaves
// the new identifier in vid. Failure is a 500. If siteVisitMax entries of
// /data stay after the sweep, nothing is created and the answer is a 503.
func (s *site) newVisitorDB() {
	t := &s.td
	s.Set(s.newVisitor, 1)
	s.makeID()
	s.IfEq(t.ioErr, 0, s.sweep)
	s.IfEq(t.ioErr, 0, func() {
		s.IfEq(t.ents.Hi, siteVisitMax>>8, func() { s.fail(k503) })
		s.ifOK(s.copyTemplate)
	})
	s.IfNZ(t.ioErr, func() { s.fail(k500) })
}

// makeID fills vid with 32 lower-case hexadecimal digits.
func (s *site) makeID() {
	t := &s.td
	s.emit(protocol.OpRandom, 16)
	s.In(s.status)
	s.IfElseNZ(s.status, func() { s.Set(t.ioErr, 1) }, func() {
		s.In(s.cT)
		s.IfNe(s.cT, 16, func() { s.Set(t.ioErr, 1) })
		s.Clear(s.vid[:])
		s.Set(t.nf, 16)
		s.While(t.nf, func() {
			s.Add(t.nf, -1)
			s.Temps(3, func(c []int) {
				x, hi, lo := c[0], c[1], c[2]
				s.In(x)
				s.Nibbles(x, hi, lo)
				for _, nib := range []int{hi, lo} {
					s.scratch(1, func(f []int) {
						s.LtConst(f[0], nib, 10)
						s.IfEq(f[0], 0, func() { s.Add(nib, 'a'-'0'-10) })
						s.Add(nib, '0')
					})
					s.Shift(s.vid[:], nib)
					s.Zero(nib)
				}
			})
		})
		s.In(s.cT) // the end of the bytes value
		s.Zero(s.cT)
	})
}

// copyTemplate copies /template/empty.db to /data/<id>.db, which must not
// exist yet.
func (s *site) copyTemplate() {
	t := &s.td
	s.Comment("open the template and the new database, copy, close")
	s.emit(protocol.OpOpen)
	s.str("/template/empty.db")
	s.end()
	s.emit(protocol.OpenRead)
	s.emit(protocol.OpOpen)
	s.dbPath(".db")
	s.emit(protocol.OpenWrite | protocol.OpenCreate | protocol.OpenExcl)
	s.In(s.status)
	s.IfElseNZ(s.status, func() { s.Set(t.ioErr, 1) }, func() { s.In(s.hDB) })
	s.In(s.status)
	s.IfElseNZ(s.status, func() { s.Set(t.ioErr, 1) }, func() {
		s.In(s.hTmp)
		s.Set(t.tmpMade, 1)
	})
	s.IfEq(t.ioErr, 0, func() {
		s.readFileReq(s.hDB)
		s.Set(s.more, 1)
		s.copyLoop(s.hDB, s.hTmp, t.ioErr)
	})
	for _, h := range []int{s.hDB, s.hTmp} {
		s.IfNZ(h, func() {
			s.call(protocol.OpClose, h)
			s.check()
			s.Zero(h)
		})
	}
	// A copy that failed is not left behind.
	s.IfNZ(t.ioErr, func() {
		s.IfNZ(t.tmpMade, func() {
			s.emit(protocol.OpRemove)
			s.dbPath(".db")
			s.In(s.status)
		})
	})
	s.Zero(t.tmpMade)
}

// readLine reads a line of decimal text, up to the line feed. It keeps
// the first eight digits in d (as values 0 to 9), the number of digits in
// n, and sets neg if the line starts with a minus sign.
func (s *site) readLine(d []int, n, neg int) {
	t := &s.td
	s.Clear(d)
	s.Zero(n)
	s.Zero(neg)
	s.Set(s.cont, 1)
	s.While(s.cont, func() {
		s.In(s.b)
		s.Switch(s.b, []bfgen.Case{
			{Val: 0, Body: func() { s.Zero(s.cont) }},
			{Val: '\n', Body: func() { s.Zero(s.cont) }},
			{Val: '-', Body: func() { s.Set(neg, 1) }},
		}, func() {
			s.Add(s.b, -'0')
			var cases []bfgen.Case
			for i := range d {
				cases = append(cases, bfgen.Case{Val: i, Body: func() { s.Copy(s.b, d[i], s.cT) }})
			}
			s.Copy(n, t.take, s.cT)
			s.Switch(t.take, cases, nil)
			s.Zero(t.take)
			s.IfNe(n, 255, func() { s.Add(n, 1) })
		})
		s.Zero(s.b)
	})
}

// sweep removes the regular files of /data that were last written more
// than seven days ago (examples/site/README.md, "Visitors and database files"). Times are compared
// as the first eight digits of their decimal text, so that they fit the
// arithmetic of the generated code.
func (s *site) sweep() {
	t := &s.td
	thr := s.hdr[:8]
	md := s.hdr[8:]
	s.Comment("the threshold: the first eight digits of the clock, minus seven days")
	s.emit(protocol.OpClockGet, protocol.ClockRealtime)
	s.In(s.status)
	s.IfElseNZ(s.status, func() { s.Set(t.ioErr, 1) }, func() {
		s.readLine(thr, t.nf, s.lineEnd)
		s.subtractDigits(thr, retention)
	})
	s.IfEq(t.ioErr, 0, func() { s.sweepDir(thr, md) })
}

// subtractDigits subtracts k from the decimal number in d (one digit per
// cell, most significant first), digit by digit with a borrow.
func (s *site) subtractDigits(d []int, k int) {
	t := &s.td
	s.Zero(t.take) // the borrow
	for i := len(d) - 1; i >= 0; i-- {
		sub := k % 10
		k /= 10
		s.Add(d[i], 10-sub)
		s.SubCell(d[i], t.take)
		s.scratch(1, func(c []int) {
			s.LtConst(c[0], d[i], 10)
			s.IfElseNZ(c[0], func() { s.Set(t.take, 1) }, func() {
				s.Add(d[i], -10)
				s.Zero(t.take)
			})
		})
	}
	s.Zero(t.take)
}

// compareDigits sets state to 1 if the number in a is less than the number
// in b (digits as in subtractDigits), and leaves it 0 otherwise.
func (s *site) compareDigits(state int, a, b []int) {
	s.Zero(state)
	for i := range a {
		s.IfEq(state, 0, func() {
			s.Temps(3, func(c []int) {
				// 10 + a[i] - b[i] is below 10 if a[i] < b[i], above 10 if
				// a[i] > b[i].
				s.Copy(a[i], c[0], c[2])
				s.Add(c[0], 10)
				s.SubCell(c[0], b[i])
				s.LtConst(c[1], c[0], 10)
				s.IfElseNZ(c[1], func() { s.Set(state, 1) }, func() {
					s.IfNe(c[0], 10, func() { s.Set(state, 2) })
				})
				s.Zero(c[0])
				s.Zero(c[1])
			})
		})
	}
}

// sweepDir walks the directory and counts in ents the entries that stay,
// up to siteVisitMax.
func (s *site) sweepDir(thr, md []int) {
	if siteVisitMax%256 != 0 {
		panic("site: siteVisitMax must be a multiple of 256")
	}
	t := &s.td
	s.WClear(t.ents)
	s.emit(protocol.OpOpen)
	s.str("/data")
	s.end()
	s.emit(protocol.OpenRead | protocol.OpenDirectory)
	s.In(s.status)
	s.IfElseNZ(s.status, func() { s.Set(t.ioErr, 1) }, func() { s.In(s.hTail) })
	s.IfEq(t.ioErr, 0, func() {
		s.Set(t.on, 1)
		s.While(t.on, func() {
			s.call(protocol.OpReaddir, s.hTail)
			s.In(s.status)
			s.IfElseNZ(s.status, func() {
				s.Set(t.ioErr, 1)
				s.Zero(t.on)
			}, func() {
				s.In(t.ct) // the type
				s.title.clear(&s.Gen)
				s.readName()
				s.IfElseEq(t.ct, protocol.TypeNone, func() { s.Zero(t.on) }, func() {
					s.Set(t.kept, 1)
					s.IfEq(t.ct, protocol.TypeRegular, func() {
						s.IfEq(t.opErr, 0, func() { s.sweepEntry(thr, md) })
					})
					s.IfNZ(t.kept, func() {
						s.IfNe(t.ents.Hi, siteVisitMax>>8, func() { s.WInc(t.ents) })
					})
					s.Zero(t.kept)
				})
			})
		})
		s.title.clear(&s.Gen)
		s.call(protocol.OpClose, s.hTail)
		s.In(s.status)
		s.Zero(s.hTail)
	})
	s.Zero(t.ct)
}

// readName reads a bytes value into the title array. A name of more than
// 255 bytes is not kept: opErr is set.
func (s *site) readName() {
	t := &s.td
	s.Zero(t.opErr)
	s.Zero(t.nf)
	s.In(s.cT)
	s.While(s.cT, func() {
		s.While(s.cT, func() {
			s.Add(s.cT, -1)
			s.In(s.b)
			s.IfElseEq(t.nf, sitePathMax, func() { s.Set(t.opErr, 1) }, func() {
				s.Add(t.nf, 1)
				s.title.push(&s.Gen, s.b)
			})
			s.Zero(s.b)
		})
		s.In(s.cT)
	})
}

// sweepEntry removes /data/<name> if its modification time is old. A file
// it removes clears kept.
func (s *site) sweepEntry(thr, md []int) {
	t := &s.td
	s.emit(protocol.OpStat)
	s.str("/data/")
	s.title.chunks(&s.Gen)
	s.end()
	s.In(s.status)
	s.IfEq(s.status, 0, func() {
		s.In(s.b) // the type
		s.Zero(s.b)
		s.skipLine1()
		s.readLine(md, t.nf, t.flip)
		s.Zero(t.drop)
		s.scratch(2, func(c []int) {
			// Older than 2001, or before 1970.
			s.LtConst(c[0], t.nf, 19)
			s.IfNZ(c[0], func() { s.Set(t.drop, 1) })
			s.IfNZ(t.flip, func() { s.Set(t.drop, 1) })
			// Of 19 digits: compare the first eight with the threshold.
			s.IfEq(t.nf, 19, func() {
				s.compareDigits(c[1], md, thr)
				s.IfEq(c[1], 1, func() { s.Set(t.drop, 1) })
				s.Zero(c[1])
			})
			s.Zero(c[0])
		})
		s.IfNZ(t.drop, func() {
			s.emit(protocol.OpRemove)
			s.str("/data/")
			s.title.chunks(&s.Gen)
			s.end()
			s.In(s.status)
			s.IfEq(s.status, 0, func() { s.Zero(t.kept) })
		})
		s.Zero(t.drop)
		s.Zero(t.flip)
	})
}
