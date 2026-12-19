package demo

import (
	"github.com/genkami/esobridge/internal/bfgen"
)

// Reading one cell of the table's leaf page (examples/site/README.md, "The supported SQLite format").
//
//	cell   = [payload length][rowid][record]
//	record = [header length][0][title type][completed type][title][completed value?]
//
// Lengths, rowids and the title type are varints of one or two bytes.

// readVarint reads a varint of one or two bytes from the cell reader into
// b1, b2 (zero for a one-byte varint) and n, and its value into w. A
// varint that SQLite would not write (a second byte of 128 or more, or a
// two-byte varint below 128) marks the file unsupported.
func (s *site) readVarint(w bfgen.Wide, n, b1, b2 int) {
	t := &s.td
	s.cellR.next(&s.Gen)
	s.Zero(b1)
	s.Move(s.b, b1)
	s.Zero(b2)
	s.scratch(1, func(c []int) {
		s.Top(c[0], b1)
		s.IfElseNZ(c[0], func() {
			s.Set(n, 2)
			s.cellR.next(&s.Gen)
			s.Move(s.b, b2)
			s.Top(c[0], b2)
			s.IfNZ(c[0], func() { s.Set(t.bad, 1) })
			s.EqConst(c[0], b1, 128)
			s.IfNZ(c[0], func() { s.Set(t.bad, 1) })
			// (b1 - 128) * 128 + b2: the high part is half of b1 - 128, the low
			// part has its lowest bit in the top bit.
			s.Temps(2, func(x []int) {
				s.Copy(b1, x[0], x[1])
				s.Add(x[0], -128)
				s.Half(x[0], w.Hi, x[1])
				s.Copy(b2, w.Lo, x[0])
				s.IfNZ(x[1], func() { s.Add(w.Lo, 128) })
				s.Zero(x[1])
			})
		}, func() {
			s.Set(n, 1)
			s.WFromByte(w, b1)
		})
	})
}

// parseCell reads the pointer of the next cell and the cell, checks it and
// leaves its values in the session variables: rid, tl (title length), ct,
// and abs (file position of the title).
func (s *site) parseCell() {
	t := &s.td
	s.Comment("the next pointer, from its own handle")
	s.readReq(s.hPtr, 2)
	s.In(s.status)
	s.IfElseNZ(s.status, func() { s.Set(t.ioErr, 1) }, func() {
		s.In(s.cT)
		s.In(t.ptr.Hi)
		s.In(t.ptr.Lo)
		s.In(s.cU)
		s.Zero(s.cT)
		s.Zero(s.cU)
	})
	s.scratch(1, func(c []int) {
		s.LtConst(c[0], t.ptr.Hi, dbPage>>8)
		s.IfEq(c[0], 0, func() { s.Set(t.bad, 1) })
		s.WLtConst(c[0], t.ptr, 8)
		s.IfNZ(c[0], func() { s.Set(t.bad, 1) })
	})
	s.WCopy(t.abs, t.ptr)
	s.WAddConst(t.abs, dbPage)

	s.Comment("the first nine bytes of the cell")
	s.seekWide(s.hDB, t.abs)
	s.cellR.emitRead(&s.Gen)
	s.seekDone()
	s.cellR.receive(&s.Gen)
	s.readVarint(t.pl, t.npl, t.pb1, t.pb2)
	s.readVarint(t.rid, t.nr, t.rb1, t.rb2)
	s.cellR.next(&s.Gen)
	s.Zero(t.hb)
	s.Move(s.b, t.hb)
	s.cellR.next(&s.Gen)
	s.Zero(t.idt)
	s.Move(s.b, t.idt)
	s.readVarint(t.st, t.nst, t.sb1, t.sb2)
	s.cellR.next(&s.Gen)
	s.Zero(t.ct)
	s.Move(s.b, t.ct)
	s.cellR.drain(&s.Gen)

	s.validateCell()
}

// validateCell checks what parseCell read and derives the title length.
func (s *site) validateCell() {
	t := &s.td
	s.Zero(t.c1)
	s.Switch(t.ct, []bfgen.Case{
		{Val: 1, Body: func() { s.Set(t.c1, 1) }},
		{Val: 8, Body: nothing},
		{Val: 9, Body: nothing},
	}, func() { s.Set(t.bad, 1) })
	s.IfNZ(t.idt, func() { s.Set(t.bad, 1) })
	s.scratch(3, func(c []int) {
		eq, lt, tmp := c[0], c[1], c[2]
		// rowid: strictly increasing, from 1
		s.WIsZero(lt, t.rid)
		s.IfNZ(lt, func() { s.Set(t.bad, 1) })
		s.WLt(lt, t.prev, t.rid)
		s.IfEq(lt, 0, func() { s.Set(t.bad, 1) })
		// record header length: the type byte, the id type, the title type
		s.Copy(t.nst, tmp, lt)
		s.Add(tmp, 3)
		s.Eq(eq, tmp, t.hb)
		s.IfEq(eq, 0, func() { s.Set(t.bad, 1) })
		s.Zero(tmp)
	})
	s.Comment("title type 13 + 2 * length, so payload length = header + length (+ 1 for a type-1 value)")
	s.Temps(4, func(c []int) {
		lhs := bfgen.Wide{Hi: c[0], Lo: c[1]}
		rhs := bfgen.Wide{Hi: c[2], Lo: c[3]}
		s.scratch(1, func(f []int) {
			s.WLtConst(f[0], t.st, 13)
			s.IfNZ(f[0], func() { s.Set(t.bad, 1) })
			s.WCopy(lhs, t.pl)
			s.WDouble(lhs)
			s.WCopy(rhs, t.st)
			s.IfElseEq(t.nst, 1, func() { s.WSubConst(rhs, 5) }, func() { s.WSubConst(rhs, 3) })
			s.IfNZ(t.c1, func() { s.WAddConst(rhs, 2) })
			s.WEq(f[0], lhs, rhs)
			s.IfEq(f[0], 0, func() { s.Set(t.bad, 1) })
		})
		s.WClear(lhs)
		s.WClear(rhs)
	})
	s.WCopy(t.tl, t.pl)
	s.WSubConst(t.tl, 3)
	s.WSubByte(t.tl, t.nst)
	s.IfNZ(t.c1, func() { s.WDec(t.tl) })
	s.Comment("the cell ends inside the page")
	s.WCopy(t.scr, t.ptr)
	s.WAddByte(t.scr, t.npl)
	s.WAddByte(t.scr, t.nr)
	s.WAdd(t.scr, t.pl)
	s.scratch(1, func(c []int) {
		s.WLtConst(c[0], t.scr, dbPage+1)
		s.IfEq(c[0], 0, func() { s.Set(t.bad, 1) })
	})
	s.Comment("position of the title")
	s.WAddByte(t.abs, t.npl)
	s.WAddByte(t.abs, t.nr)
	s.WAddByte(t.abs, t.hb)
}

// completed sets done for the cell just parsed. A type-1 value sits behind
// the title: one byte read through the third handle.
func (s *site) completed() {
	t := &s.td
	s.Zero(t.done)
	s.IfEq(t.ct, 9, func() { s.Set(t.done, 1) })
	s.IfNZ(t.c1, func() {
		s.WCopy(t.scr, t.abs)
		s.WAdd(t.scr, t.tl)
		s.seekWide(s.hTail, t.scr)
		s.readReq(s.hTail, 1)
		s.seekDone()
		s.In(s.status)
		s.IfElseNZ(s.status, func() { s.Set(t.ioErr, 1) }, func() {
			s.In(s.cT)
			s.IfEq(s.cT, 1, func() {
				s.In(s.cU)
				s.IfNZ(s.cU, func() { s.Set(t.done, 1) })
				s.Zero(s.cU)
				s.In(s.cT) // the end of the bytes value
			})
			s.Zero(s.cT)
		})
	})
}
