package bfgen

// Cell allocation.
//
// Named variables are handed out by Var in declaration order, so a generator
// never writes a cell number. Temporaries live on a stack right behind the
// last variable: Tmp takes the next cell and Free gives the most recent ones
// back. A temporary is zero when taken and must be zero when freed, which
// every operation in this package guarantees for the temporaries it uses.
// Because they sit directly behind the variables, a variable declared later
// simply takes the place of a free temporary.

// Var returns a new variable cell. It must not be called while temporaries
// are live, because the variable would take the place of one of them.
func (g *Gen) Var() int {
	if g.tmps != 0 {
		panic("bfgen: Var called while temporaries are live")
	}
	c := g.vars
	g.vars++
	g.top = max(g.top, g.vars)
	return c
}

// Vars returns the first of n consecutive new variable cells.
func (g *Gen) Vars(n int) int {
	c := g.Var()
	for i := 1; i < n; i++ {
		g.Var()
	}
	return c
}

// Tmp takes the next temporary cell.
func (g *Gen) Tmp() int {
	c := g.vars + g.tmps
	g.tmps++
	g.top = max(g.top, g.vars+g.tmps)
	return c
}

// Free gives back the n most recent temporaries.
func (g *Gen) Free(n int) {
	if n > g.tmps {
		panic("bfgen: Free of more temporaries than are live")
	}
	g.tmps -= n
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
