package bfgen_test

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/genkami/llm-lab/esobridge/internal/bfgen"
)

// batch builds a program that reads a count and then that many cases, each
// of in bytes, and runs body on every case; body may write output. Cases
// are fed in runs of at most 255.
type batch struct {
	g    *bfgen.Gen
	in   []int // one variable per input byte of a case
	size int
}

func newBatch(size int, body func(g *bfgen.Gen, in []int)) *batch {
	return newBatchOn(&bfgen.Gen{}, size, body)
}

// newBankedBatch is newBatch with the temporaries in banks among the
// variables.
func newBankedBatch(size int, body func(g *bfgen.Gen, in []int)) *batch {
	g := &bfgen.Gen{}
	g.Banks(3, 4)
	return newBatchOn(g, size, body)
}

func newBatchOn(g *bfgen.Gen, size int, body func(g *bfgen.Gen, in []int)) *batch {
	b := &batch{g: g, size: size}
	n := b.g.Var()
	for i := 0; i < size; i++ {
		b.in = append(b.in, b.g.Var())
	}
	b.g.In(n)
	b.g.While(n, func() {
		b.g.Add(n, -1)
		for _, c := range b.in {
			b.g.In(c)
		}
		body(b.g, b.in)
	})
	return b
}

// run feeds the cases and returns the concatenated output.
func (b *batch) run(t *testing.T, cases [][]byte) []byte {
	t.Helper()
	var out []byte
	for len(cases) > 0 {
		k := min(len(cases), 255)
		in := []byte{byte(k)}
		for _, c := range cases[:k] {
			if len(c) != b.size {
				t.Fatalf("case %v: want %d bytes", c, b.size)
			}
			in = append(in, c...)
		}
		out = append(out, run(t, b.g, string(in))...)
		cases = cases[k:]
	}
	return out
}

func allBytes() [][]byte {
	var cs [][]byte
	for x := 0; x < 256; x++ {
		cs = append(cs, []byte{byte(x)})
	}
	return cs
}

func TestAllocator(t *testing.T) {
	var g bfgen.Gen
	a, b := g.Var(), g.Var()
	g.Temps(2, func(tt []int) {
		if tt[0] != 2 || tt[1] != 3 {
			t.Errorf("temps at %v, want [2 3]", tt)
		}
		g.Temps(1, func(u []int) {
			if u[0] != 4 {
				t.Errorf("nested temp at %d, want 4", u[0])
			}
		})
	})
	c := g.Var()
	if a != 0 || b != 1 || c != 2 {
		t.Errorf("variables %d %d %d", a, b, c)
	}
	if g.Reserved() != 5 {
		t.Errorf("reserved %d, want 5", g.Reserved())
	}
	defer func() {
		if recover() == nil {
			t.Error("Var with a live temporary did not panic")
		}
	}()
	g.Temps(1, func([]int) { g.Var() })
}

func TestNibblesTopAndLt(t *testing.T) {
	nib := newBatch(1, func(g *bfgen.Gen, in []int) {
		hi, lo := g.Var(), g.Var()
		g.Nibbles(in[0], hi, lo)
		g.Out(hi)
		g.Out(lo)
		g.Out(in[0])
	})
	for i, o := 0, nib.run(t, allBytes()); i < 256; i++ {
		if o[3*i] != byte(i>>4) || o[3*i+1] != byte(i&15) || o[3*i+2] != 0 {
			t.Fatalf("Nibbles(%d) = %d, %d, rest %d", i, o[3*i], o[3*i+1], o[3*i+2])
		}
	}

	top := newBatch(1, func(g *bfgen.Gen, in []int) {
		d := g.Var()
		g.Top(d, in[0])
		g.Out(d)
		g.Out(in[0])
	})
	for i, o := 0, top.run(t, allBytes()); i < 256; i++ {
		want := byte(0)
		if i >= 128 {
			want = 1
		}
		if o[2*i] != want || o[2*i+1] != byte(i) {
			t.Fatalf("Top(%d) = %d, operand left as %d", i, o[2*i], o[2*i+1])
		}
	}

	lt := newBatch(2, func(g *bfgen.Gen, in []int) {
		d := g.Var()
		g.Lt(d, in[0], in[1])
		g.Out(d)
		g.Out(in[0])
		g.Out(in[1])
	})
	var cases [][]byte
	for _, a := range []int{0, 1, 2, 63, 64, 127, 128, 129, 200, 254, 255} {
		for _, b := range []int{0, 1, 2, 63, 64, 127, 128, 129, 200, 254, 255} {
			cases = append(cases, []byte{byte(a), byte(b)})
		}
	}
	rng := rand.New(rand.NewSource(1))
	for len(cases) < 2000 {
		cases = append(cases, []byte{byte(rng.Intn(256)), byte(rng.Intn(256))})
	}
	for i, o := 0, lt.run(t, cases); i < len(cases); i++ {
		a, b := cases[i][0], cases[i][1]
		want := byte(0)
		if a < b {
			want = 1
		}
		if o[3*i] != want || o[3*i+1] != a || o[3*i+2] != b {
			t.Fatalf("Lt(%d, %d) = %d, operands %d %d", a, b, o[3*i], o[3*i+1], o[3*i+2])
		}
	}
}

func TestComparisons(t *testing.T) {
	b := newBatch(2, func(g *bfgen.Gen, in []int) {
		d := g.Var()
		for _, f := range []func(){
			func() { g.Eq(d, in[0], in[1]) },
			func() { g.EqConst(d, in[0], 77) },
			func() { g.LtConst(d, in[0], 10) },
			func() { g.LtConst(d, in[0], 255) },
			func() { g.Not(d, in[0]) },
			func() { g.NonZero(d, in[0]) },
			func() { g.And(d, in[0], in[1]) },
			func() { g.Or(d, in[0], in[1]) },
		} {
			f()
			g.Out(d)
		}
		g.Out(in[0])
		g.Out(in[1])
	})
	rng := rand.New(rand.NewSource(2))
	cases := [][]byte{{0, 0}, {0, 1}, {1, 0}, {77, 77}, {9, 9}, {10, 10}, {254, 255}, {255, 255}}
	for len(cases) < 400 {
		cases = append(cases, []byte{byte(rng.Intn(256)), byte(rng.Intn(256))})
	}
	bool2 := func(v bool) byte {
		if v {
			return 1
		}
		return 0
	}
	o := b.run(t, cases)
	for i, c := range cases {
		a, bb := c[0], c[1]
		want := []byte{
			bool2(a == bb), bool2(a == 77), bool2(a < 10), bool2(a < 255),
			bool2(a == 0), bool2(a != 0), bool2(a != 0 && bb != 0), bool2(a != 0 || bb != 0),
			a, bb,
		}
		if got := o[i*10 : i*10+10]; string(got) != string(want) {
			t.Fatalf("a=%d b=%d: got %v, want %v", a, bb, got, want)
		}
	}
}

func TestSwitchAndIfEq(t *testing.T) {
	b := newBatch(1, func(g *bfgen.Gen, in []int) {
		s := g.Var()
		g.Switch(in[0], []bfgen.Case{
			{Val: 200, Body: func() { g.Emit(s, 'c') }},
			{Val: 5, Body: func() { g.Emit(s, 'a') }},
			{Val: 0, Body: func() {
				g.Add(in[0], 9) // bodies may change the switched cell
				g.Emit(s, 'z')
			}},
		}, func() { g.Emit(s, '?') })
		g.IfElseEq(in[0], 5, func() { g.Emit(s, 'T') }, func() { g.Emit(s, 'F') })
		g.IfEq(in[0], 9, func() { g.Emit(s, '9') })
		g.IfNe(in[0], 5, func() { g.Emit(s, 'N') })
		g.Out(s)
	})
	o := b.run(t, [][]byte{{5}, {200}, {0}, {1}, {255}})
	want := "a" + "T" + "\x00" + "c" + "F" + "N" + "\x00" + "z" + "F" + "9" + "N" + "\x00" + "?" + "F" + "N" + "\x00" + "?" + "F" + "N" + "\x00"
	if string(o) != want {
		t.Fatalf("got %q, want %q", o, want)
	}
}

func TestSwitchWithoutDefault(t *testing.T) {
	var g bfgen.Gen
	c, s := g.Var(), g.Var()
	g.In(c)
	g.Switch(c, []bfgen.Case{{Val: 1, Body: func() { g.Emit(s, 'x') }}}, nil)
	g.Out(c)
	if got := run(t, &g, "\x01"); got != "x\x01" {
		t.Fatalf("got %q", got)
	}
	if got := run(t, &g, "\x02"); got != "\x02" {
		t.Fatalf("got %q", got)
	}
}

func TestSwitchTempsAreReleased(t *testing.T) {
	// A program that uses a variable declared after a Switch must see zero.
	var g bfgen.Gen
	c := g.Var()
	g.In(c)
	g.Switch(c, []bfgen.Case{{Val: 3, Body: func() {}}}, func() {})
	after := g.Var()
	g.Out(after)
	g.Temps(4, func(tt []int) {
		for _, x := range tt {
			g.Out(x)
		}
	})
	if got := run(t, &g, "\x03"); got != strings.Repeat("\x00", 5) {
		t.Fatalf("got %q", got)
	}
}

func TestHalf(t *testing.T) {
	half := newBatch(1, func(g *bfgen.Gen, in []int) {
		q, r := g.Var(), g.Var()
		g.Half(in[0], q, r)
		g.Out(q)
		g.Out(r)
		g.Out(in[0])
	})
	for i, o := 0, half.run(t, allBytes()); i < 256; i++ {
		if o[3*i] != byte(i/2) || o[3*i+1] != byte(i%2) || o[3*i+2] != 0 {
			t.Fatalf("Half(%d) = %d, %d, rest %d", i, o[3*i], o[3*i+1], o[3*i+2])
		}
	}
}

// With banks the temporaries sit among the variables, next to where the
// data pointer is, and operations work the same.
func TestBanks(t *testing.T) {
	var g bfgen.Gen
	g.Banks(4, 3)
	var vars []int
	for i := 0; i < 10; i++ {
		vars = append(vars, g.Var())
	}
	// Four variables, then three cells of a bank, and so on.
	if want := []int{0, 1, 2, 3, 7, 8, 9, 10, 14, 15}; fmt.Sprint(vars) != fmt.Sprint(want) {
		t.Fatalf("variables at %v, want %v", vars, want)
	}
	g.Set(vars[8], 1) // the pointer is now at 14
	g.Temps(4, func(c []int) {
		if want := []int{11, 12, 13, 18}; fmt.Sprint(c) != fmt.Sprint(want) {
			t.Errorf("temporaries at %v, want %v (the nearest bank, then the next nearest with room)", c, want)
		}
	})
	g.Temps(1, func(c []int) {
		if c[0] != 11 {
			t.Errorf("a freed temporary was not reused: %d", c[0])
		}
	})
	g.Zero(vars[8])

	// Operations give the same results as without banks.
	b := newBankedBatch(2, func(g *bfgen.Gen, in []int) {
		d := g.Var()
		g.Lt(d, in[0], in[1])
		g.Out(d)
		w := bfgen.Wide{Hi: g.Var(), Lo: g.Var()}
		g.WFromByte(w, in[0])
		g.WAddByte(w, in[1])
		g.Out(w.Hi)
		g.Out(w.Lo)
		g.WClear(w)
	})
	var cases [][]byte
	for _, a := range []int{0, 1, 100, 127, 128, 200, 255} {
		for _, c := range []int{0, 1, 99, 128, 129, 255} {
			cases = append(cases, []byte{byte(a), byte(c)})
		}
	}
	for i, o := 0, b.run(t, cases); i < len(cases); i++ {
		a, c := int(cases[i][0]), int(cases[i][1])
		want := []byte{0, byte((a + c) >> 8), byte(a + c)}
		if a < c {
			want[0] = 1
		}
		if string(o[3*i:3*i+3]) != string(want) {
			t.Fatalf("%d, %d: got %v, want %v", a, c, o[3*i:3*i+3], want)
		}
	}
}
