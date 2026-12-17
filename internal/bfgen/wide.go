package bfgen

// Wide is an unsigned 16-bit value kept in two cells.
type Wide struct{ Hi, Lo int }

// NewWide allocates a Wide variable.
func (g *Gen) NewWide() Wide { return Wide{Hi: g.Var(), Lo: g.Var()} }

// WSet stores the constant v (0 to 65535).
func (g *Gen) WSet(w Wide, v int) {
	g.Set(w.Hi, v>>8)
	g.Set(w.Lo, v&255)
}

// WCopy sets dst to src.
func (g *Gen) WCopy(dst, src Wide) {
	g.Temps(1, func(t []int) {
		g.Copy(src.Hi, dst.Hi, t[0])
		g.Copy(src.Lo, dst.Lo, t[0])
	})
}

// WClear sets w to zero.
func (g *Gen) WClear(w Wide) {
	g.Zero(w.Hi)
	g.Zero(w.Lo)
}

// WFromByte sets w to the value of the byte in b.
func (g *Gen) WFromByte(w Wide, b int) {
	g.Zero(w.Hi)
	g.Temps(1, func(t []int) { g.Copy(b, w.Lo, t[0]) })
}

// WInc adds one.
func (g *Gen) WInc(w Wide) {
	g.Add(w.Lo, 1)
	g.IfEq(w.Lo, 0, func() { g.Add(w.Hi, 1) })
}

// WDec subtracts one.
func (g *Gen) WDec(w Wide) {
	g.IfEq(w.Lo, 0, func() { g.Add(w.Hi, -1) })
	g.Add(w.Lo, -1)
}

// carryAdd adds the byte in b to w.Lo and carries into w.Hi. A carry
// happened exactly when the wrapped sum is less than the addend.
func (g *Gen) carryAdd(w Wide, b int) {
	g.Temps(2, func(t []int) {
		g.AddCell(w.Lo, b)
		g.Lt(t[0], w.Lo, b)
		g.AddCell(w.Hi, t[0])
		g.Zero(t[0])
	})
}

// WAdd adds src to dst (modulo 65536).
func (g *Gen) WAdd(dst, src Wide) {
	g.carryAdd(dst, src.Lo)
	g.AddCell(dst.Hi, src.Hi)
}

// WAddByte adds the byte in b to w.
func (g *Gen) WAddByte(w Wide, b int) { g.carryAdd(w, b) }

// WSub subtracts src from dst (modulo 65536).
func (g *Gen) WSub(dst, src Wide) {
	g.Temps(1, func(t []int) {
		g.Lt(t[0], dst.Lo, src.Lo) // borrow
		g.SubCell(dst.Lo, src.Lo)
		g.SubCell(dst.Hi, src.Hi)
		g.SubCell(dst.Hi, t[0])
		g.Zero(t[0])
	})
}

// WSubByte subtracts the byte in b from w.
func (g *Gen) WSubByte(w Wide, b int) {
	g.Temps(1, func(t []int) {
		g.Lt(t[0], w.Lo, b)
		g.SubCell(w.Lo, b)
		g.SubCell(w.Hi, t[0])
		g.Zero(t[0])
	})
}

// WAddConst adds the constant k (0 to 65535).
func (g *Gen) WAddConst(w Wide, k int) {
	g.Add(w.Hi, k>>8)
	if k&255 == 0 {
		return
	}
	g.Temps(1, func(t []int) {
		g.Add(w.Lo, k&255)
		g.ltConst(t[0], w.Lo, k&255)
		g.AddCell(w.Hi, t[0])
		g.Zero(t[0])
	})
}

// WSubConst subtracts the constant k (0 to 65535).
func (g *Gen) WSubConst(w Wide, k int) {
	g.Add(w.Hi, -(k >> 8))
	if k&255 == 0 {
		return
	}
	g.Temps(1, func(t []int) {
		g.ltConst(t[0], w.Lo, k&255)
		g.Add(w.Lo, -(k & 255))
		g.SubCell(w.Hi, t[0])
		g.Zero(t[0])
	})
}

// ltConst is LtConst for any constant 1 to 255: small ones count, large
// ones compare through a cell.
func (g *Gen) ltConst(dst, a, k int) {
	if k <= 24 {
		g.LtConst(dst, a, k)
		return
	}
	g.Temps(1, func(t []int) {
		g.Set(t[0], k)
		g.Lt(dst, a, t[0])
		g.Zero(t[0])
	})
}

// WDouble sets w to 2w (modulo 65536).
func (g *Gen) WDouble(w Wide) {
	g.Temps(2, func(t []int) {
		c := Wide{t[0], t[1]}
		g.WCopy(c, w)
		g.WAdd(w, c)
		g.WClear(c)
	})
}

// WLt sets dst to 1 if a < b.
func (g *Gen) WLt(dst int, a, b Wide) {
	g.Temps(2, func(t []int) {
		eq, lo := t[0], t[1]
		g.Lt(dst, a.Hi, b.Hi)
		g.Eq(eq, a.Hi, b.Hi)
		g.If(eq, func() {
			g.Lt(lo, a.Lo, b.Lo)
			g.If(lo, func() { g.Set(dst, 1) })
		})
	})
}

// WEq sets dst to 1 if a == b.
func (g *Gen) WEq(dst int, a, b Wide) {
	g.Temps(2, func(t []int) {
		g.Eq(t[0], a.Hi, b.Hi)
		g.Eq(t[1], a.Lo, b.Lo)
		g.And(dst, t[0], t[1])
		g.Zero(t[0])
		g.Zero(t[1])
	})
}

// WEqConst sets dst to 1 if w == k.
func (g *Gen) WEqConst(dst int, w Wide, k int) {
	g.Temps(2, func(t []int) {
		g.EqConst(t[0], w.Hi, k>>8)
		g.EqConst(t[1], w.Lo, k&255)
		g.And(dst, t[0], t[1])
		g.Zero(t[0])
		g.Zero(t[1])
	})
}

// WLtConst sets dst to 1 if w < k.
func (g *Gen) WLtConst(dst int, w Wide, k int) {
	g.Temps(2, func(t []int) {
		c := Wide{t[0], t[1]}
		g.WSet(c, k)
		g.WLt(dst, w, c)
		g.WClear(c)
	})
}

// WIsZero sets dst to 1 if w is zero.
func (g *Gen) WIsZero(dst int, w Wide) { g.WEqConst(dst, w, 0) }

// WMul10Add sets w to 10*w + the byte in d (modulo 65536).
func (g *Gen) WMul10Add(w Wide, d int) {
	g.Temps(2, func(t []int) {
		c := Wide{t[0], t[1]}
		g.WCopy(c, w)
		g.WDouble(c)  // 2w
		g.WDouble(c)  // 4w
		g.WAdd(c, w)  // 5w
		g.WDouble(c)  // 10w
		g.WCopy(w, c) // w = 10w
		g.WAddByte(w, d)
		g.WClear(c)
	})
}
