package bfgen

// Digits is a decimal number in five cells, most significant digit first.
type Digits [5]int

// NewDigits allocates five variables for a decimal number.
func (g *Gen) NewDigits() Digits {
	var d Digits
	for i := range d {
		d[i] = g.Var()
	}
	return d
}

// DivMod10 sets q and r to x / 10 and x % 10 and clears x.
//
// 16a + b = 10a + (6a + b), so splitting x into its nibbles gives a quotient
// of a and a remainder of at most 105, which splits the same way, and so on:
// three more rounds leave a remainder below 16, which one comparison
// finishes. Every round is a handful of closed-form loops.
func (g *Gen) DivMod10(x, q, r int) {
	g.Zero(q)
	g.Zero(r)
	g.Temps(2, func(t []int) {
		a, b := t[0], t[1]
		round := func() {
			g.Nibbles(x, a, b)
			g.While(a, func() {
				g.Add(a, -1)
				g.Add(q, 1)
				g.Add(r, 6)
			})
			g.Move(b, r)
		}
		round()
		for i := 0; i < 3; i++ {
			g.Move(r, x)
			round()
		}
		g.LtConst(a, r, 10)
		g.IfElse(a, b, nil, func() {
			g.Add(r, -10)
			g.Add(q, 1)
		})
	})
}

// WToDigits writes w, which must be below 16384, in decimal.
//
// The four nibbles of w are weighted by their decimal expansions (a nibble
// at 4096 contributes 4, 0, 9, 6 to the thousands, hundreds, tens and ones;
// at 256 it is 2, 5, 6; at 16 it is 1, 6; at 1 it is 1). Below 16384 no
// digit overflows a cell, so the digits are summed first and carried once,
// from the ones up.
func (g *Gen) WToDigits(w Wide, d Digits) {
	for _, c := range d {
		g.Zero(c)
	}
	thou, hund, tens, ones := d[1], d[2], d[3], d[4]
	g.Temps(7, func(t []int) {
		ah, bh, al, bl := t[0], t[1], t[2], t[3]
		x, q, r := t[4], t[5], t[6]
		g.Copy(w.Hi, x, q)
		g.Nibbles(x, ah, bh)
		g.Copy(w.Lo, x, q)
		g.Nibbles(x, al, bl)
		g.While(ah, func() {
			g.Add(ah, -1)
			g.Add(thou, 4)
			g.Add(tens, 9)
			g.Add(ones, 6)
		})
		g.While(bh, func() {
			g.Add(bh, -1)
			g.Add(hund, 2)
			g.Add(tens, 5)
			g.Add(ones, 6)
		})
		g.While(al, func() {
			g.Add(al, -1)
			g.Add(tens, 1)
			g.Add(ones, 6)
		})
		g.Move(bl, ones)
		for i := 4; i >= 1; i-- {
			g.Move(d[i], x)
			g.DivMod10(x, q, r)
			g.Move(r, d[i])
			g.Move(q, d[i-1])
		}
	})
}

// OutDigits writes the decimal digits as ASCII, five of them, using scratch
// (zero, and zero afterwards).
func (g *Gen) OutDigits(d Digits, scratch int) {
	for _, c := range d {
		g.Temps(1, func(t []int) {
			g.Copy(c, scratch, t[0])
			g.Add(scratch, '0')
			g.Out(scratch)
			g.Zero(scratch)
		})
	}
}
