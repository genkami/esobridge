package bfgen

import "sort"

// Arithmetic, comparisons and conditionals on top of the cell allocator.
//
// Unless a comment says otherwise, operations leave their operands intact
// and write booleans as 0 or 1. Loops that the interpreter turns into
// closed-form multiplications ([->+<], [->++<<+>]) are used wherever
// possible, because they cost one step however large the cell is.

func run(f func()) {
	if f != nil {
		f()
	}
}

// Move adds src to dst and clears src.
func (g *Gen) Move(src, dst int) {
	g.While(src, func() {
		g.Add(src, -1)
		g.Add(dst, 1)
	})
}

// AddCell adds src to dst.
func (g *Gen) AddCell(dst, src int) { g.AddMul(dst, src, 1) }

// SubCell subtracts src from dst.
func (g *Gen) SubCell(dst, src int) { g.AddMul(dst, src, -1) }

// AddMul adds k times src to dst.
func (g *Gen) AddMul(dst, src, k int) {
	g.Temps(1, func(t []int) {
		g.While(src, func() {
			g.Add(src, -1)
			g.Add(dst, k)
			g.Add(t[0], 1)
		})
		g.Move(t[0], src)
	})
}

// Not sets dst to 1 if src is zero and to 0 otherwise.
func (g *Gen) Not(dst, src int) {
	g.Set(dst, 1)
	g.Temps(2, func(t []int) {
		g.Copy(src, t[0], t[1])
		g.If(t[0], func() { g.Zero(dst) })
	})
}

// NonZero sets dst to 1 if src is not zero and to 0 otherwise.
func (g *Gen) NonZero(dst, src int) {
	g.Zero(dst)
	g.Temps(2, func(t []int) {
		g.Copy(src, t[0], t[1])
		g.If(t[0], func() { g.Set(dst, 1) })
	})
}

// And sets dst to 1 if neither a nor b is zero. dst must differ from a and b.
func (g *Gen) And(dst, a, b int) {
	g.Zero(dst)
	g.IfNZ(a, func() { g.IfNZ(b, func() { g.Set(dst, 1) }) })
}

// Or sets dst to 1 if a or b is not zero. dst must differ from a and b.
func (g *Gen) Or(dst, a, b int) {
	g.Zero(dst)
	g.IfNZ(a, func() { g.Set(dst, 1) })
	g.IfNZ(b, func() { g.Set(dst, 1) })
}

// IfNZ runs then if c is not zero. c is not changed.
func (g *Gen) IfNZ(c int, then func()) { g.IfElseNZ(c, then, nil) }

// IfElseNZ runs then if c is not zero and els otherwise. c is not changed.
func (g *Gen) IfElseNZ(c int, then, els func()) {
	g.Temps(2, func(t []int) {
		g.Copy(c, t[0], t[1])
		g.IfElse(t[0], t[1], func() { run(then) }, func() { run(els) })
	})
}

// IfEq runs then if cell c holds k. c is not changed.
func (g *Gen) IfEq(c, k int, then func()) { g.IfElseEq(c, k, then, nil) }

// IfNe runs then if cell c does not hold k. c is not changed.
func (g *Gen) IfNe(c, k int, then func()) { g.IfElseEq(c, k, nil, then) }

// IfElseEq runs then if cell c holds k and els otherwise. c is not changed.
func (g *Gen) IfElseEq(c, k int, then, els func()) {
	g.Temps(2, func(t []int) {
		g.Copy(c, t[0], t[1])
		g.Add(t[0], -k)
		// t[0] is zero when c == k: that is the "else" branch of IfElse.
		g.IfElse(t[0], t[1], func() { run(els) }, func() { run(then) })
	})
}

// EqConst sets dst to 1 if cell a holds k and to 0 otherwise.
func (g *Gen) EqConst(dst, a, k int) {
	g.Zero(dst)
	g.IfEq(a, k, func() { g.Set(dst, 1) })
}

// Eq sets dst to 1 if cells a and b hold the same value and to 0 otherwise.
func (g *Gen) Eq(dst, a, b int) {
	g.Temps(3, func(t []int) {
		g.Copy(a, t[0], t[2])
		g.AddMul(t[0], b, -1)
		g.Not(dst, t[0])
		g.Zero(t[0])
	})
}

// Case is one arm of Switch.
type Case struct {
	Val  int
	Body func()
}

// Switch runs the body of the case whose Val equals cell c, or def if there
// is none. Values must be distinct. c is not changed, and bodies may change
// it.
func (g *Gen) Switch(c int, cases []Case, def func()) {
	sorted := append([]Case(nil), cases...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Val < sorted[j].Val })
	g.Temps(4, func(t []int) {
		cur, miss, flag, test := t[0], t[1], t[2], t[3]
		g.Copy(c, cur, flag)
		g.Set(miss, 1)
		prev := 0
		for _, cs := range sorted {
			g.Add(cur, -(cs.Val - prev))
			prev = cs.Val
			cs := cs
			// cur is zero exactly when c == cs.Val.
			g.Copy(cur, test, flag)
			g.IfElse(test, flag, nil, func() {
				g.Zero(miss)
				cs.Body()
			})
		}
		g.Zero(cur)
		if def != nil {
			g.If(miss, def)
		} else {
			g.Zero(miss)
		}
	})
}

// LtConst sets dst to 1 if cell a holds less than k (0 < k < 256) and to 0
// otherwise. It takes k steps, so it is meant for small constants.
func (g *Gen) LtConst(dst, a, k int) {
	g.Zero(dst)
	g.Temps(3, func(t []int) {
		cur, left, flag := t[0], t[1], t[2]
		g.Copy(a, cur, flag)
		g.Set(left, k)
		g.While(left, func() {
			g.Add(left, -1)
			g.IfElseNZ(cur, func() { g.Add(cur, -1) }, func() {
				g.Set(dst, 1)
				g.Zero(left)
			})
		})
		g.Zero(cur)
	})
}

// Nibbles splits the byte in x into its high and low four bits: hi gets
// x >> 4 and lo gets x & 15. x is cleared.
//
// A byte times 16 wraps around to 16 * (x & 15), which counts the low nibble
// in at most 15 steps; what is left of x then counts the high nibble in at
// most 15 more. The multiplications are closed-form loops, so the whole
// split costs a few dozen steps instead of up to 255.
func (g *Gen) Nibbles(x, hi, lo int) {
	g.Zero(hi)
	g.Zero(lo)
	g.Temps(2, func(t []int) {
		y, keep := t[0], t[1]
		g.While(x, func() {
			g.Add(x, -1)
			g.Add(y, 16)
			g.Add(keep, 1)
		})
		g.Move(keep, x)
		g.While(y, func() {
			g.Add(y, -16)
			g.Add(lo, 1)
			g.Add(x, -1)
		})
		g.While(x, func() {
			g.Add(x, -16)
			g.Add(hi, 1)
		})
	})
}

// Half sets q and r to x / 2 and x % 2 and clears x.
func (g *Gen) Half(x, q, r int) {
	g.Zero(q)
	g.Zero(r)
	g.Temps(2, func(t []int) {
		hi, lo := t[0], t[1]
		g.Nibbles(x, hi, lo)
		g.AddMul(q, hi, 8)
		g.Zero(hi)
		// lo is at most 15: count it down two at a time.
		g.While(lo, func() {
			g.Add(lo, -1)
			g.IfElseNZ(lo, func() {
				g.Add(lo, -1)
				g.Add(q, 1)
			}, func() { g.Set(r, 1) })
		})
	})
}

// Top sets dst to 1 if cell x holds 128 or more and to 0 otherwise.
func (g *Gen) Top(dst, x int) {
	g.Temps(4, func(t []int) {
		cur, hi, lo, lt := t[0], t[1], t[2], t[3]
		g.Copy(x, cur, lo)
		g.Nibbles(cur, hi, lo)
		g.Zero(lo)
		g.LtConst(lt, hi, 8)
		g.Not(dst, lt)
		g.Zero(hi)
		g.Zero(lt)
	})
}

// Lt sets dst to 1 if the byte in a is less than the byte in b.
//
// With d = a - b (mod 256), a < b exactly when the top bits of a and b
// differ and b's is set, or they agree and d's is set.
func (g *Gen) Lt(dst, a, b int) {
	g.Temps(4, func(t []int) {
		d, ta, tb, td := t[0], t[1], t[2], t[3]
		g.Copy(a, d, ta)
		g.SubCell(d, b)
		g.Top(ta, a)
		g.Top(tb, b)
		g.Top(td, d)
		g.Zero(d)
		g.Zero(dst)
		g.IfElseNZ(ta, func() {
			g.IfElseNZ(tb, func() { g.Copy(td, dst, d) }, nil)
		}, func() {
			g.IfElseNZ(tb, func() { g.Set(dst, 1) }, func() { g.Copy(td, dst, d) })
		})
		g.Zero(ta)
		g.Zero(tb)
		g.Zero(td)
	})
}
