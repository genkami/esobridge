package demo

import (
	"github.com/genkami/esobridge/internal/bfgen"
	"github.com/genkami/esobridge/protocol"
)

// The TODO handlers: a session over the visitor's database file.
//
// Every handler walks the cells of the table's leaf page twice. The first
// pass only validates (so that an unsupported file is answered with 500
// before anything is sent or written); the second renders the list or
// rebuilds the page. Both run the same code for one cell, parse, which
// reads the cell through a seek and a short read, so the page itself is
// never held on the tape.

// Limits and sizes of the database format (examples/site/README.md).
const (
	dbPage     = 4096
	dbSize     = 2 * dbPage
	dbMaxCells = 2044 // the pointer array must fit in the page
	dbMaxItems = 20
	dbMaxRowid = 16383
)

// Sub-steps of the walk.
const (
	passCheck = 1
	passDo    = 2
)

// todoVars are the cells of a database session.
type todoVars struct {
	have, miss, bad, ioErr      int // a database is open; it does not exist; the file is unsupported; a call failed
	tmpMade, renamed            int
	pass, more, first, last, on int
	opErr                       int

	nn, left, ptr, pl, rid, st, tl, prev bfgen.Wide
	end, abs, scr, usable, cnt           bfgen.Wide
	rsv                                  int
	npl, nr, nst                         int
	pb1, pb2, rb1, rb2, sb1, sb2         int
	hb, idt, ct, c1, done                int
	found, drop, flip                    int
	kept                                 int        // the entry of /data being swept stays
	ents                                 bfgen.Wide // entries of /data that stay, up to siteVisitMax
	take                                 int
	rem                                  bfgen.Wide
	dg                                   bfgen.Digits
	cc                                   [4]int // change counter
	nf                                   int
}

func (s *site) newTodoVars() {
	v := s.Var
	t := &s.td
	t.have, t.miss, t.bad, t.ioErr = v(), v(), v(), v()
	t.tmpMade, t.renamed = v(), v()
	t.pass, t.more, t.first, t.last, t.opErr, t.on = v(), v(), v(), v(), v(), v()
	for _, w := range []*bfgen.Wide{&t.nn, &t.left, &t.ptr, &t.pl, &t.rid, &t.st, &t.tl, &t.prev,
		&t.end, &t.abs, &t.scr, &t.usable, &t.cnt, &t.rem} {
		*w = s.NewWide()
	}
	t.rsv = v()
	t.npl, t.nr, t.nst = v(), v(), v()
	t.pb1, t.pb2, t.rb1, t.rb2, t.sb1, t.sb2 = v(), v(), v(), v(), v(), v()
	t.hb, t.idt, t.ct, t.c1, t.done = v(), v(), v(), v(), v()
	t.found, t.drop, t.flip, t.take, t.nf = v(), v(), v(), v(), v()
	t.dg = s.NewDigits()
	for i := range t.cc {
		t.cc[i] = v()
	}
	t.kept, t.ents = v(), s.NewWide()
}

// Protocol helpers for the session.

// check reads the status of a call whose answer carries nothing else. A
// failure is remembered in ioErr.
func (s *site) check() {
	s.In(s.status)
	s.While(s.status, func() {
		s.Zero(s.status)
		s.Set(s.td.ioErr, 1)
	})
}

// seekSet starts a seek(h; start, offset) and writes the offset as decimal
// digits of the Wide value. The status and the position it returns are
// read by seekDone.
func (s *site) seekWide(h int, off bfgen.Wide) {
	s.call(protocol.OpSeek, h)
	s.emit(protocol.SeekStart)
	s.WToDigits(off, s.td.dg)
	s.OutDigits(s.td.dg, s.cEmit)
	s.emit('\n')
}

// seekConst is seekWide for a constant offset.
func (s *site) seekConst(h, whence, off int) {
	s.call(protocol.OpSeek, h)
	s.emit(byte(whence))
	s.intText(off)
}

// seekDone reads the answer to a seek and drops the position.
func (s *site) seekDone() {
	s.In(s.status)
	s.IfElseNZ(s.status, func() { s.Set(s.td.ioErr, 1) }, s.skipLine1)
}

// readReq sends read(h; n) for a constant n.
func (s *site) readReq(h, n int) {
	s.call(protocol.OpRead, h)
	s.intText(n)
}

// skipN discards n bytes of a response.
func (s *site) skipN(n int) {
	s.Set(s.cT, n)
	s.While(s.cT, func() {
		s.Add(s.cT, -1)
		s.In(s.cU)
	})
	s.Zero(s.cU)
}

// expect reads one byte and marks the file unsupported if it differs.
func (s *site) expect(k int) {
	s.In(s.cU)
	s.Add(s.cU, -k)
	s.If(s.cU, func() { s.Set(s.td.bad, 1) })
}

// endResponse reads the end of a bytes value that holds nothing more.
func (s *site) endResponse() {
	s.In(s.cU)
	s.IfNZ(s.cU, func() { s.Set(s.td.bad, 1) })
	s.Zero(s.cU)
}

// failIO and failFormat settle the answer: both are a 500.
func (s *site) settle() {
	s.IfNZ(s.td.bad, func() { s.fail(k500) })
	s.IfNZ(s.td.ioErr, func() { s.fail(k500) })
}

// dbPath writes /data/<id><ext> as one bytes value of a single chunk.
func (s *site) dbPath(ext string) {
	prefix := "/data/"
	s.emit(append([]byte{byte(len(prefix) + len(s.vid) + len(ext))}, prefix...)...)
	for _, c := range s.vid {
		s.Out(c)
	}
	s.emit([]byte(ext)...)
	s.end()
}

// todoSession is the common start of the three TODO routes: find the
// visitor's database, creating one for a new visitor of a GET or HEAD.
func (s *site) todoSession() {
	t := &s.td
	s.IfNZ(s.haveVid, s.openDB)
	s.ifOK(func() {
		s.IfElseEq(s.method, mPost, func() {
			s.IfEq(t.have, 0, func() { s.fail(k303) })
		}, func() {
			s.IfEq(t.have, 0, func() {
				s.newVisitorDB()
				s.ifOK(s.openDB)
			})
		})
	})
	s.ifOK(func() {
		s.IfNZ(t.have, s.session)
	})
	s.closeAll()
	s.settle()
}

// openDB opens the database file three times: for random access, for the
// pointer array and for the one-byte lookup of a type-1 value.
func (s *site) openDB() {
	t := &s.td
	s.Zero(t.miss)
	handles := []int{s.hDB, s.hPtr, s.hTail}
	for range handles {
		s.emit(protocol.OpOpen)
		s.dbPath(".db")
		s.emit(protocol.OpenRead)
	}
	for _, h := range handles {
		s.In(s.status)
		s.IfElseNZ(s.status, func() {
			s.IfEq(s.status, int(protocol.ENOENT), func() { s.Set(t.miss, 1) })
			s.IfNe(s.status, int(protocol.ENOENT), func() { s.Set(t.ioErr, 1) })
		}, func() { s.In(h) })
	}
	s.IfElseNZ(s.status, func() {
		s.Zero(t.have)
	}, func() { s.Set(t.have, 1) })
	// A missing file is not a failure.
	s.IfNZ(t.miss, func() { s.Zero(t.ioErr) })
	s.IfNZ(t.ioErr, func() { s.fail(k500) })
}

// closeAll closes every handle the session still holds and removes an
// unfinished temporary file. The statuses are read at the end of the
// request together with the other deferred ones.
func (s *site) closeAll() {
	for _, h := range []int{s.hDB, s.hPtr, s.hTail, s.hTmp, s.hTmpPtr} {
		s.IfNZ(h, func() {
			s.call(protocol.OpClose, h)
			s.Add(s.pending, 1)
			s.Zero(h)
		})
	}
	t := &s.td
	s.IfNZ(t.tmpMade, func() {
		s.IfEq(t.renamed, 0, func() {
			s.emit(protocol.OpRemove)
			s.dbPath(".tmp")
			s.Add(s.pending, 1)
		})
	})
}

// session validates the file and runs the route's two passes.
func (s *site) session() {
	t := &s.td
	s.validateHeader()
	s.IfEq(t.bad, 0, func() {
		s.IfEq(t.ioErr, 0, func() {
			s.Set(t.pass, passCheck)
			s.While(t.pass, func() {
				s.beginPass()
				s.walk()
				s.endPass()
			})
		})
	})
}

// validateHeader checks the fixed parts of the file (examples/site/README.md,
// "The supported SQLite format") and loads the number of cells and the usable size.
func (s *site) validateHeader() {
	t := &s.td
	s.Zero(t.bad)
	s.Comment("the file has to be exactly two pages")
	s.seekConst(s.hDB, protocol.SeekEnd, 0)
	s.In(s.status)
	s.IfElseNZ(s.status, func() { s.Set(t.ioErr, 1) }, func() {
		s.Clear(s.hdr[:])
		s.Set(s.cont, 1)
		s.While(s.cont, func() {
			s.In(s.b)
			s.IfElseEq(s.b, '\n', func() { s.Zero(s.cont) }, func() {
				s.IfElseEq(s.b, 0, func() { s.Zero(s.cont) }, func() { s.Shift(s.hdr[:], s.b) })
			})
		})
		s.scratch(2, func(c []int) {
			s.AllZero(c[0], s.hdr[:12])
			s.MatchConst(c[1], s.hdr[12:], "8192", false)
			s.IfElseNZ(c[0], func() { s.IfEq(c[1], 0, func() { s.Set(t.bad, 1) }) }, func() { s.Set(t.bad, 1) })
		})
	})
	s.IfEq(t.bad, 0, func() {
		s.IfEq(t.ioErr, 0, func() {
			s.seekConst(s.hDB, protocol.SeekStart, 0)
			s.readReq(s.hDB, 100)
			s.seekConst(s.hDB, protocol.SeekStart, dbPage)
			s.readReq(s.hDB, 5)
			s.seekDone()
			s.In(s.status)
			s.IfElseNZ(s.status, func() { s.Set(t.ioErr, 1) }, func() {
				s.In(s.cT)
				s.IfNe(s.cT, 100, func() { s.Set(t.bad, 1) })
				s.IfElseEq(s.cT, 100, s.headerBytes, s.skipChunks)
				s.Zero(s.cT)
			})
			s.seekDone()
			s.In(s.status)
			s.IfElseNZ(s.status, func() { s.Set(t.ioErr, 1) }, func() {
				s.In(s.cT)
				s.IfNe(s.cT, 5, func() { s.Set(t.bad, 1) })
				s.IfElseEq(s.cT, 5, func() {
					s.expect(0x0d)
					s.skipN(2)
					s.In(t.nn.Hi)
					s.In(t.nn.Lo)
					s.endResponse()
				}, s.skipChunks)
				s.Zero(s.cT)
			})
		})
	})
	s.IfEq(t.bad, 0, func() {
		s.IfEq(t.ioErr, 0, func() {
			s.scratch(1, func(c []int) {
				s.WLtConst(c[0], t.nn, dbMaxCells+1)
				s.IfEq(c[0], 0, func() { s.Set(t.bad, 1) })
			})
			s.WSet(t.usable, dbPage)
			s.WSubByte(t.usable, t.rsv)
		})
	})
}

// skipChunks discards the rest of a response whose first chunk length is
// in cT.
func (s *site) skipChunks() {
	s.While(s.cT, func() {
		s.While(s.cT, func() {
			s.Add(s.cT, -1)
			s.In(s.cU)
		})
		s.In(s.cT)
	})
	s.Zero(s.cU)
}

// headerBytes reads the first 100 bytes of the file.
func (s *site) headerBytes() {
	t := &s.td
	for _, c := range []byte("SQLite format 3\x00") {
		s.expect(int(c))
	}
	for _, c := range []int{0x10, 0x00, 1, 1} { // page size 4096, rollback journal
		s.expect(c)
	}
	s.In(t.rsv)
	s.skipN(35)
	for _, c := range []int{0, 0, 0, 1} { // UTF-8
		s.expect(c)
	}
	s.skipN(40)
	s.endResponse()
}

// beginPass runs once per pass, before the cells.
func (s *site) beginPass() {
	t := &s.td
	s.WCopy(t.left, t.nn)
	s.WClear(t.prev)
	s.WClear(t.cnt)
	s.Zero(t.found)
	s.WSet(t.abs, dbPage+8)
	s.seekWide(s.hPtr, t.abs)
	s.seekDone()
	s.IfEq(t.pass, passDo, s.startOutput)
}

// walk visits every cell of the pointer array.
func (s *site) walk() {
	t := &s.td
	s.Zero(t.on)
	s.scratch(1, func(c []int) {
		s.WIsZero(c[0], t.left)
		s.Not(t.on, c[0])
	})
	s.IfNZ(t.ioErr, func() { s.Zero(t.on) })
	s.While(t.on, func() {
		s.WDec(t.left)
		s.cell()
		s.IfNZ(t.bad, func() { s.Zero(t.on) })
		s.IfNZ(t.ioErr, func() { s.Zero(t.on) })
		s.IfNZ(t.on, func() {
			s.scratch(1, func(c []int) {
				s.WIsZero(c[0], t.left)
				s.IfNZ(c[0], func() { s.Zero(t.on) })
			})
		})
	})
}

// cell handles one cell: parse it, then count it (first pass) or render or
// copy it (second pass).
func (s *site) cell() {
	t := &s.td
	s.parseCell()
	s.IfEq(t.bad, 0, func() {
		s.IfEq(t.ioErr, 0, func() {
			s.IfElseEq(t.pass, passCheck, func() {
				s.WInc(t.cnt)
				s.scratch(1, func(c []int) {
					s.WEq(c[0], t.rid, s.idv)
					s.IfNZ(c[0], func() { s.Set(t.found, 1) })
				})
			}, func() {
				s.completed()
				s.IfElseEq(s.route, routeList, s.listItem, s.rebuildCell)
			})
			s.WCopy(t.prev, t.rid)
		})
	})
}

// endPass settles the answer after a pass and chooses the next.
func (s *site) endPass() {
	t := &s.td
	s.IfNZ(t.bad, func() { s.Zero(t.pass) })
	s.IfNZ(t.ioErr, func() { s.Zero(t.pass) })
	s.IfElseEq(t.pass, passCheck, func() {
		s.Zero(t.pass)
		s.IfEq(t.bad, 0, func() {
			s.IfEq(t.ioErr, 0, func() {
				s.precheck()
				s.ifOK(func() {
					s.IfElseEq(s.method, mHead, func() {
						s.listStart()
						s.Set(s.resp, kSent)
					}, func() { s.Set(t.pass, passDo) })
				})
			})
		})
	}, func() {
		s.IfEq(t.pass, passDo, func() {
			s.Zero(t.pass)
			s.finishOutput()
		})
	})
}

// precheck applies the rules that need the whole first pass: a missing id,
// a full list.
func (s *site) precheck() {
	t := &s.td
	s.IfEq(s.route, routeAdd, func() {
		s.scratch(2, func(c []int) {
			s.WLtConst(c[0], t.cnt, dbMaxItems)
			s.IfEq(c[0], 0, func() { s.fail(k507) })
			s.WLtConst(c[1], t.prev, dbMaxRowid)
			s.IfEq(c[1], 0, func() { s.fail(k507) })
		})
	})
	s.scratch(1, func(c []int) {
		s.Not(c[0], t.found)
		s.IfNZ(c[0], func() {
			s.IfEq(s.route, routeToggle, func() { s.fail(k303) })
			s.IfEq(s.route, routeDelete, func() { s.fail(k303) })
		})
	})
}
