package bfgen

// Fixed arrays are runs of cells at known positions, so indexing them is
// free: the generator just names cell i. They hold strings that are
// recognised by comparing cells with constants.

// Shift moves every cell of cells one place to the left, dropping the
// first, and puts a copy of the byte in v into the last. Pushing the bytes
// of a string one by one leaves that string in the cells, right-aligned.
func (g *Gen) Shift(cells []int, v int) {
	for i := 0; i+1 < len(cells); i++ {
		g.Zero(cells[i])
		g.Move(cells[i+1], cells[i])
	}
	g.Temps(1, func(t []int) { g.Copy(v, cells[len(cells)-1], t[0]) })
}

// Clear zeroes every cell.
func (g *Gen) Clear(cells []int) {
	for _, c := range cells {
		g.Zero(c)
	}
}

// MatchConst sets dst to 1 if cells hold exactly the bytes of s, and to 0
// otherwise. With fold, an ASCII letter in s also matches its other case.
func (g *Gen) MatchConst(dst int, cells []int, s string, fold bool) {
	if len(cells) != len(s) {
		panic("bfgen: MatchConst with cells and string of different lengths")
	}
	g.Set(dst, 1)
	for i := 0; i < len(s); i++ {
		c := s[i]
		g.Temps(2, func(t []int) {
			g.EqConst(t[0], cells[i], int(c))
			if fold && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
				g.EqConst(t[1], cells[i], int(c^0x20))
				g.AddCell(t[0], t[1])
				g.Zero(t[1])
			}
			g.IfElse(t[0], t[1], nil, func() { g.Zero(dst) })
		})
	}
}

// AllZero sets dst to 1 if every cell is zero.
func (g *Gen) AllZero(dst int, cells []int) {
	g.Set(dst, 1)
	for _, c := range cells {
		g.IfNZ(c, func() { g.Zero(dst) })
	}
}
