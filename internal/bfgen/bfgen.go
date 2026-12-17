// Package bfgen is a small builder for Brainfuck programs. It tracks the
// position of the data pointer so that code can refer to cells by number,
// and offers the usual structured idioms (loops, conditionals, copies,
// constant output) on top of that.
package bfgen

import (
	"bytes"
	"strings"
)

// Gen accumulates Brainfuck code. Cells are numbered from 0, the cell the
// program starts on.
type Gen struct {
	buf bytes.Buffer
	pos int

	vars, tmps int // cells given out by Var and Tmp, see alloc.go
	top        int // most cells in use by variables and temporaries at once
}

// To moves the data pointer to cell c.
func (g *Gen) To(c int) {
	for ; g.pos < c; g.pos++ {
		g.buf.WriteByte('>')
	}
	for ; g.pos > c; g.pos-- {
		g.buf.WriteByte('<')
	}
}

// Raw emits code verbatim at cell c. The code must leave the data pointer
// where it found it; Gen cannot check that.
func (g *Gen) Raw(c int, code string) {
	g.To(c)
	g.buf.WriteString(code)
}

// Comment emits a line of commentary. Characters that are Brainfuck
// commands are replaced so that the comment cannot change the program.
func (g *Gen) Comment(text string) {
	text = strings.Map(func(r rune) rune {
		switch r {
		case '+', '-', '<', '>', '[', ']', '.', ',':
			return '_'
		case '\n':
			return ' '
		}
		return r
	}, text)
	g.buf.WriteString("\n\n" + text + "\n")
}

// Add adds n (modulo 256) to cell c.
func (g *Gen) Add(c, n int) {
	g.To(c)
	n = ((n % 256) + 256) % 256
	if n <= 128 {
		g.buf.WriteString(strings.Repeat("+", n))
	} else {
		g.buf.WriteString(strings.Repeat("-", 256-n))
	}
}

// Zero clears cell c.
func (g *Gen) Zero(c int) { g.Raw(c, "[-]") }

// Set stores the constant n in cell c.
func (g *Gen) Set(c, n int) {
	g.Zero(c)
	g.Add(c, n)
}

// In reads a byte into cell c.
func (g *Gen) In(c int) { g.Raw(c, ",") }

// Out writes cell c.
func (g *Gen) Out(c int) { g.Raw(c, ".") }

// While repeats body for as long as cell c is not zero.
func (g *Gen) While(c int, body func()) {
	g.Raw(c, "[")
	body()
	g.Raw(c, "]")
}

// If runs body once if cell c is not zero. Cell c is zero afterwards.
func (g *Gen) If(c int, body func()) {
	g.While(c, func() {
		body()
		g.Zero(c)
	})
}

// IfElse runs then if cell c is not zero and els otherwise (either may be
// nil). Cell c and the scratch cell tmp are zero afterwards. The same tmp may be used by nested
// IfElse calls inside either branch.
func (g *Gen) IfElse(c, tmp int, then, els func()) {
	g.Set(tmp, 1)
	g.If(c, func() {
		run(then)
		g.Zero(tmp)
	})
	g.If(tmp, func() { run(els) })
}

// Copy sets dst to the value of src, using tmp as scratch. tmp is zero
// afterwards.
func (g *Gen) Copy(src, dst, tmp int) {
	g.Zero(dst)
	g.Zero(tmp)
	g.While(src, func() {
		g.Add(src, -1)
		g.Add(dst, 1)
		g.Add(tmp, 1)
	})
	g.While(tmp, func() {
		g.Add(tmp, -1)
		g.Add(src, 1)
	})
}

// Emit writes constant bytes, using scratch (which must be zero and is zero
// afterwards) to build them.
func (g *Gen) Emit(scratch int, data ...byte) {
	cur := 0
	for _, b := range data {
		d := int(b) - cur
		if d > 128 {
			d -= 256
		} else if d < -128 {
			d += 256
		}
		g.Add(scratch, d)
		g.Out(scratch)
		cur = int(b)
	}
	if cur != 0 {
		g.Zero(scratch)
	}
}

// Bytes returns the program, wrapped to 72 columns.
func (g *Gen) Bytes() []byte {
	var out bytes.Buffer
	for _, line := range strings.Split(strings.TrimLeft(g.buf.String(), "\n"), "\n") {
		for len(line) > 72 && !isComment(line) {
			out.WriteString(line[:72])
			out.WriteByte('\n')
			line = line[72:]
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	return out.Bytes()
}

func isComment(line string) bool {
	return !strings.ContainsAny(line, "+-<>[].,")
}
