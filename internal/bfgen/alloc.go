package bfgen

// Cell allocation.
//
// Named variables are handed out by Var in declaration order, so a generator
// never writes a cell number. Temporaries live on a stack: Tmp takes the
// next cell and Free gives the most recent ones back. A temporary is zero
// when taken and must be zero when freed, which every operation in this
// package guarantees for the temporaries it uses.
//
// By default the temporaries sit directly behind the last variable, so a
// variable declared later simply takes the place of a free temporary.
//
// A program with many variables spends most of its code moving the data
// pointer between a variable and a temporary. Banks shorten those moves:
// the tape is then divided into periods of a few variables followed by a
// bank of cells for temporaries, and Tmp takes its cells from the bank
// nearest to where the data pointer is.

type alloc struct {
	vars   int // variables given out
	tmps   int // temporaries live
	top    int // cells in use at the most
	period int // cells per period, or 0 without banks
	every  int // variables per period
	used   []int
	live   []int // the bank of every live temporary, in order of taking
}

// Banks lays the tape out in periods of every variables and a bank of size
// cells for temporaries. It must be called before the first Var or Tmp.
func (g *Gen) Banks(every, size int) {
	if g.vars != 0 || g.tmps != 0 {
		panic("bfgen: Banks called after Var or Tmp")
	}
	g.every = every
	g.period = every + size
}

// Var returns a new variable cell. It must not be called while temporaries
// are live, because without banks the variable would take the place of one
// of them.
func (g *Gen) Var() int {
	if g.tmps != 0 {
		panic("bfgen: Var called while temporaries are live")
	}
	c := g.vars
	if g.period != 0 {
		c = g.vars/g.every*g.period + g.vars%g.every
	}
	g.vars++
	g.top = max(g.top, c+1)
	return c
}

// Vars returns the first of n consecutive new variable cells (consecutive
// without banks only).
func (g *Gen) Vars(n int) int {
	c := g.Var()
	for i := 1; i < n; i++ {
		g.Var()
	}
	return c
}

// Tmp takes the next temporary cell.
func (g *Gen) Tmp() int {
	if g.period == 0 {
		c := g.vars + g.tmps
		g.tmps++
		g.top = max(g.top, g.vars+g.tmps)
		return c
	}
	size := g.period - g.every
	// The bank nearest to the data pointer that has a free cell, among the
	// banks next to variables (and beyond them only if those are full).
	last := max(0, (g.vars-1)/g.every)
	best, bestDist := -1, 0
	for b := 0; b <= last || best < 0; b++ {
		if b >= len(g.used) {
			g.used = append(g.used, 0)
		}
		if g.used[b] >= size {
			continue
		}
		d := b*g.period + g.every + size/2 - g.pos
		if d < 0 {
			d = -d
		}
		if best >= 0 && d > bestDist {
			break
		}
		best, bestDist = b, d
	}
	c := best*g.period + g.every + g.used[best]
	g.used[best]++
	g.live = append(g.live, best)
	g.tmps++
	g.top = max(g.top, c+1)
	return c
}

// Free gives back the n most recent temporaries.
func (g *Gen) Free(n int) {
	if n > g.tmps {
		panic("bfgen: Free of more temporaries than are live")
	}
	g.tmps -= n
	if g.period != 0 {
		for range n {
			last := len(g.live) - 1
			g.used[g.live[last]]--
			g.live = g.live[:last]
		}
	}
}

// Temps runs body with n temporaries and frees them afterwards.
func (g *Gen) Temps(n int, body func(t []int)) {
	t := make([]int, n)
	for i := range t {
		t[i] = g.Tmp()
	}
	body(t)
	g.Free(n)
}

// Reserved returns the number of cells that variables and temporaries have
// needed so far. Cells from there on are free for fixed arrays.
func (g *Gen) Reserved() int { return g.top }
