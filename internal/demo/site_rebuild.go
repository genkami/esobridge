package demo

import (
	"github.com/genkami/llm-lab/esobridge/internal/bfgen"
	"github.com/genkami/llm-lab/esobridge/protocol"
)

// Rebuilding the table's page into a temporary file.
//
// The new file is written with seeks: page 1 is copied (with the change
// counter increased), the cells go in from the end of the page downwards in
// rowid order, and the pointer array is appended through a second handle on
// the same file. The page header is written last, when the number of cells
// and the start of the content are known. Only the final rename touches the
// original.

// startOutput runs at the start of the second pass.
func (s *site) startOutput() {
	s.IfElseEq(s.route, routeList, s.listStart, s.rebuildStart)
}

// finishOutput runs after the second pass completed without error.
func (s *site) finishOutput() {
	s.IfElseEq(s.route, routeList, s.listFinish, s.rebuildFinish)
}

func (s *site) listFinish() { s.listEnd() }

// forwardResponse forwards the data of the read response that is next on
// the input into the write request being sent, and ends that request.
func (s *site) forwardResponse() {
	t := &s.td
	s.In(s.status)
	s.IfElseNZ(s.status, func() {
		s.Set(t.ioErr, 1)
		s.end()
	}, func() {
		s.In(s.cT)
		s.IfElseNZ(s.cT, s.forwardChunks, s.end)
	})
	s.Zero(s.cT)
}

// writeCounter writes the four cells of the change counter as a write
// request to the temporary file.
func (s *site) writeCounter() {
	s.call(protocol.OpWrite, s.hTmp)
	s.emit(4)
	for _, c := range s.td.cc {
		s.Out(c)
	}
	s.end()
}

// rebuildStart creates the temporary file, copies page 1 and increases
// the change counter.
func (s *site) rebuildStart() {
	t := &s.td
	s.Comment("temporary file: one handle for the cells, one for the pointer array")
	s.emit(protocol.OpOpen)
	s.dbPath(".tmp")
	s.emit(protocol.OpenWrite | protocol.OpenCreate | protocol.OpenTrunc)
	s.emit(protocol.OpOpen)
	s.dbPath(".tmp")
	s.emit(protocol.OpenWrite)
	s.In(s.status)
	s.IfElseNZ(s.status, func() { s.Set(t.ioErr, 1) }, func() {
		s.In(s.hTmp)
		s.Set(t.tmpMade, 1)
	})
	s.In(s.status)
	s.IfElseNZ(s.status, func() { s.Set(t.ioErr, 1) }, func() { s.In(s.hTmpPtr) })
	s.IfEq(t.ioErr, 0, func() {
		s.Comment("page 1 is copied: read(4096) forwarded into write")
		s.seekConst(s.hTmpPtr, protocol.SeekStart, dbPage+8)
		s.seekConst(s.hDB, protocol.SeekStart, 0)
		s.readReq(s.hDB, dbPage)
		s.call(protocol.OpWrite, s.hTmp)
		s.seekDone()
		s.seekDone()
		s.forwardResponse()
		s.check()

		s.Comment("change counter: read it, add one, write it at 24 and 92")
		s.seekConst(s.hDB, protocol.SeekStart, 24)
		s.readReq(s.hDB, 4)
		s.seekDone()
		s.In(s.status)
		s.IfElseNZ(s.status, func() { s.Set(t.ioErr, 1) }, func() {
			s.In(s.cT)
			s.IfEq(s.cT, 4, func() {
				for _, c := range t.cc {
					s.In(c)
				}
				s.In(s.cU)
			})
			s.Zero(s.cT)
		})
		s.Add(t.cc[3], 1)
		s.IfEq(t.cc[3], 0, func() {
			s.Add(t.cc[2], 1)
			s.IfEq(t.cc[2], 0, func() {
				s.Add(t.cc[1], 1)
				s.IfEq(t.cc[1], 0, func() { s.Add(t.cc[0], 1) })
			})
		})
		s.seekConst(s.hTmp, protocol.SeekStart, 24)
		s.writeCounter()
		s.seekConst(s.hTmp, protocol.SeekStart, 92)
		s.writeCounter()
		s.Comment("a zero in the last byte makes the file two pages long")
		s.seekConst(s.hTmp, protocol.SeekStart, dbSize-1)
		s.call(protocol.OpWrite, s.hTmp)
		s.emit(1, 0)
		s.end()
		for range 3 {
			s.seekDone()
			s.check()
		}
		s.WCopy(t.end, t.usable)
	})
}

// wideVarint sets b1, b2 and n to the varint of w (below 16384).
func (s *site) wideVarint(w bfgen.Wide, b1, b2, n int) {
	s.scratch(3, func(c []int) {
		top, nz, two := c[0], c[1], c[2]
		s.Top(top, w.Lo)
		s.NonZero(nz, w.Hi)
		s.Or(two, nz, top)
		s.Zero(b1)
		s.Zero(b2)
		s.IfElseNZ(two, func() {
			s.Set(n, 2)
			s.Set(b1, 128)
			s.AddMul(b1, w.Hi, 2)
			s.AddCell(b1, top)
			s.AddCell(b2, w.Lo)
			s.IfNZ(top, func() { s.Add(b2, -128) })
		}, func() {
			s.Set(n, 1)
			s.AddCell(b1, w.Lo)
		})
	})
}

// chunk writes the byte in c as a one-byte chunk.
func (s *site) chunk(c int) {
	s.emit(1)
	s.Out(c)
}

// placeCell chooses the position of the cell for rid and a title of tl
// bytes: it derives the varints of the cell (SPEC 5.3, canonical form:
// payload length, rowid, record header length 3 + the size of the title
// type, the id type 0, the title type 13 + 2 * length, the completed type
// 8 or 9, the title), moves the end of the content area down by the size
// of the cell and counts the cell.
func (s *site) placeCell(rid, tl bfgen.Wide) {
	t := &s.td
	s.Temps(2, func(c []int) {
		w := bfgen.Wide{Hi: c[0], Lo: c[1]}
		s.WCopy(w, tl)
		s.WDouble(w)
		s.WAddConst(w, 13)
		s.wideVarint(w, t.sb1, t.sb2, t.nst)
		s.WCopy(w, tl)
		s.WAddConst(w, 3)
		s.WAddByte(w, t.nst)
		s.wideVarint(w, t.pb1, t.pb2, t.npl)
		s.wideVarint(rid, t.rb1, t.rb2, t.nr)
		s.WAddByte(w, t.npl)
		s.WAddByte(w, t.nr)
		s.WSub(t.end, w)
		s.WClear(w)
	})
	s.WInc(t.cnt)
	s.WCopy(t.scr, t.end)
	s.WAddConst(t.scr, dbPage)
}

// putPointer sends the seek to the cell's place in the new file and the
// append of its pointer; putPointerDone reads their answers.
func (s *site) putPointer() {
	t := &s.td
	s.seekWide(s.hTmp, t.scr)
	s.call(protocol.OpWrite, s.hTmpPtr)
	s.emit(2)
	s.Out(t.end.Hi)
	s.Out(t.end.Lo)
	s.end()
}

func (s *site) putPointerDone() {
	s.seekDone()
	s.check()
}

// cellHead writes, as part of the write request that is open, everything
// of the cell before the title.
func (s *site) cellHead() {
	t := &s.td
	s.chunk(t.pb1)
	s.IfEq(t.npl, 2, func() { s.chunk(t.pb2) })
	s.chunk(t.rb1)
	s.IfEq(t.nr, 2, func() { s.chunk(t.rb2) })
	s.emit(1)
	s.Copy(t.nst, s.cEmit, s.cT)
	s.Add(s.cEmit, 3)
	s.Out(s.cEmit)
	s.Zero(s.cEmit)
	s.emit(1, 0)
	s.chunk(t.sb1)
	s.IfEq(t.nst, 2, func() { s.chunk(t.sb2) })
	s.emit(1)
	s.Set(s.cEmit, 8)
	s.IfNZ(t.done, func() { s.Add(s.cEmit, 1) })
	s.Out(s.cEmit)
	s.Zero(s.cEmit)
}

// rebuildCell copies the cell just parsed into the new page, unless it is
// the one to delete, with its completed state flipped if it is the one to
// toggle.
func (s *site) rebuildCell() {
	t := &s.td
	s.Zero(t.drop)
	s.Zero(t.flip)
	s.scratch(1, func(c []int) {
		s.WEq(c[0], t.rid, s.idv)
		s.IfNZ(c[0], func() {
			s.IfEq(s.route, routeDelete, func() { s.Set(t.drop, 1) })
			s.IfEq(s.route, routeToggle, func() { s.Set(t.flip, 1) })
		})
	})
	s.IfEq(t.drop, 0, func() {
		s.IfNZ(t.flip, func() {
			s.IfElseNZ(t.done, func() { s.Zero(t.done) }, func() { s.Set(t.done, 1) })
		})
		s.placeCell(t.rid, t.tl)
		s.putPointer()
		s.scratch(1, func(c []int) {
			s.WIsZero(c[0], t.tl)
			s.Not(t.take, c[0]) // there is a title to copy
		})
		s.Comment("the title: read from the old file and forwarded into the write")
		s.IfNZ(t.take, func() {
			s.seekWide(s.hDB, t.abs)
			s.call(protocol.OpRead, s.hDB)
			s.WToDigits(t.tl, t.dg)
			s.OutDigits(t.dg, s.cEmit)
			s.emit('\n')
		})
		s.call(protocol.OpWrite, s.hTmp)
		s.cellHead()
		s.putPointerDone()
		s.IfElseNZ(t.take, func() {
			s.seekDone()
			s.forwardResponse()
		}, s.end)
		s.Zero(t.take)
		s.check()
	})
}

// rebuildFinish adds the new item, writes the page header and replaces the
// database.
func (s *site) rebuildFinish() {
	t := &s.td
	s.IfEq(s.route, routeAdd, func() {
		s.WCopy(t.rid, t.prev)
		s.WInc(t.rid)
		s.WClear(t.tl)
		s.Copy(s.tcount, t.tl.Lo, s.cT)
		s.Zero(t.done)
		s.placeCell(t.rid, t.tl)
		s.putPointer()
		s.call(protocol.OpWrite, s.hTmp)
		s.cellHead()
		s.title.chunks(&s.Gen)
		s.end()
		s.putPointerDone()
		s.check()
	})
	s.Comment("the pointer array and the cells must not meet")
	s.scratch(1, func(c []int) {
		s.Temps(2, func(x []int) {
			need := bfgen.Wide{Hi: x[0], Lo: x[1]}
			s.WCopy(need, t.cnt)
			s.WDouble(need)
			s.WAddConst(need, 8)
			s.WLt(c[0], t.end, need)
			s.WClear(need)
		})
		s.IfNZ(c[0], func() { s.fail(k507) })
	})
	s.IfNZ(t.ioErr, func() { s.fail(k500) })
	s.ifOK(func() {
		s.Comment("page header: leaf table page, no freeblocks, cell count, start of content, no fragments")
		s.seekConst(s.hTmp, protocol.SeekStart, dbPage)
		s.call(protocol.OpWrite, s.hTmp)
		s.emit(8, 0x0d, 0, 0)
		s.Out(t.cnt.Hi)
		s.Out(t.cnt.Lo)
		s.Out(t.end.Hi)
		s.Out(t.end.Lo)
		s.emit(0)
		s.end()
		s.seekDone()
		s.check()
		s.Comment("close both handles, then replace the database")
		s.call(protocol.OpClose, s.hTmp)
		s.call(protocol.OpClose, s.hTmpPtr)
		s.check()
		s.check()
		s.Zero(s.hTmp)
		s.Zero(s.hTmpPtr)
		s.IfEq(t.ioErr, 0, func() {
			s.emit(protocol.OpRename)
			s.dbPath(".tmp")
			s.dbPath(".db")
			s.check()
			s.IfEq(t.ioErr, 0, func() {
				s.Set(t.renamed, 1)
				s.Set(s.resp, k303)
			})
		})
	})
}
