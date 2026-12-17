package bfgen_test

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/genkami/llm-lab/esobridge/internal/bfgen"
)

func b16(v int) []byte { return []byte{byte(v >> 8), byte(v)} }

func pairs() [][]byte {
	edges := []int{0, 1, 2, 15, 16, 127, 128, 255, 256, 257, 4095, 4096, 8191, 8192, 16383, 32767, 32768, 65534, 65535}
	var cases [][]byte
	for _, a := range edges {
		for _, b := range edges {
			cases = append(cases, append(b16(a), b16(b)...))
		}
	}
	rng := rand.New(rand.NewSource(3))
	for len(cases) < 1500 {
		cases = append(cases, append(b16(rng.Intn(65536)), b16(rng.Intn(65536))...))
	}
	return cases
}

func TestWideArithmetic(t *testing.T) {
	type op struct {
		name string
		gen  func(g *bfgen.Gen, a, b bfgen.Wide, in []int)
		want func(a, b int) int
	}
	ops := []op{
		{"add", func(g *bfgen.Gen, a, b bfgen.Wide, _ []int) { g.WAdd(a, b) }, func(a, b int) int { return (a + b) & 0xffff }},
		{"sub", func(g *bfgen.Gen, a, b bfgen.Wide, _ []int) { g.WSub(a, b) }, func(a, b int) int { return (a - b) & 0xffff }},
		{"addbyte", func(g *bfgen.Gen, a, b bfgen.Wide, _ []int) { g.WAddByte(a, b.Lo) }, func(a, b int) int { return (a + b&255) & 0xffff }},
		{"subbyte", func(g *bfgen.Gen, a, b bfgen.Wide, _ []int) { g.WSubByte(a, b.Lo) }, func(a, b int) int { return (a - b&255) & 0xffff }},
		{"addconst 300", func(g *bfgen.Gen, a, _ bfgen.Wide, _ []int) { g.WAddConst(a, 300) }, func(a, _ int) int { return (a + 300) & 0xffff }},
		{"addconst 2", func(g *bfgen.Gen, a, _ bfgen.Wide, _ []int) { g.WAddConst(a, 2) }, func(a, _ int) int { return (a + 2) & 0xffff }},
		{"addconst 4096", func(g *bfgen.Gen, a, _ bfgen.Wide, _ []int) { g.WAddConst(a, 4096) }, func(a, _ int) int { return (a + 4096) & 0xffff }},
		{"subconst 13", func(g *bfgen.Gen, a, _ bfgen.Wide, _ []int) { g.WSubConst(a, 13) }, func(a, _ int) int { return (a - 13) & 0xffff }},
		{"subconst 200", func(g *bfgen.Gen, a, _ bfgen.Wide, _ []int) { g.WSubConst(a, 200) }, func(a, _ int) int { return (a - 200) & 0xffff }},
		{"subconst 4096", func(g *bfgen.Gen, a, _ bfgen.Wide, _ []int) { g.WSubConst(a, 4096) }, func(a, _ int) int { return (a - 4096) & 0xffff }},
		{"inc", func(g *bfgen.Gen, a, _ bfgen.Wide, _ []int) { g.WInc(a) }, func(a, _ int) int { return (a + 1) & 0xffff }},
		{"dec", func(g *bfgen.Gen, a, _ bfgen.Wide, _ []int) { g.WDec(a) }, func(a, _ int) int { return (a - 1) & 0xffff }},
		{"double", func(g *bfgen.Gen, a, _ bfgen.Wide, _ []int) { g.WDouble(a) }, func(a, _ int) int { return (a * 2) & 0xffff }},
		{"mul10add", func(g *bfgen.Gen, a, b bfgen.Wide, _ []int) { g.WMul10Add(a, b.Lo) }, func(a, b int) int { return (a*10 + b&255) & 0xffff }},
		{"copy", func(g *bfgen.Gen, a, b bfgen.Wide, _ []int) { g.WCopy(a, b) }, func(_, b int) int { return b }},
	}
	for _, o := range ops {
		t.Run(o.name, func(t *testing.T) {
			var a, b bfgen.Wide
			bt := newBatch(4, func(g *bfgen.Gen, in []int) {
				a, b = bfgen.Wide{Hi: in[0], Lo: in[1]}, bfgen.Wide{Hi: in[2], Lo: in[3]}
				o.gen(g, a, b, in)
				g.Out(a.Hi)
				g.Out(a.Lo)
				g.Out(b.Hi)
				g.Out(b.Lo)
			})
			cases := pairs()
			out := bt.run(t, cases)
			for i, c := range cases {
				x, y := int(c[0])<<8|int(c[1]), int(c[2])<<8|int(c[3])
				got := int(out[4*i])<<8 | int(out[4*i+1])
				if want := o.want(x, y); got != want {
					t.Fatalf("%d, %d: got %d, want %d", x, y, got, want)
				}
				if o.name != "copy" && string(out[4*i+2:4*i+4]) != string(c[2:4]) {
					t.Fatalf("%d, %d: second operand changed to %v", x, y, out[4*i+2:4*i+4])
				}
			}
		})
	}
}

func TestWideComparisons(t *testing.T) {
	bt := newBatch(4, func(g *bfgen.Gen, in []int) {
		a, b := bfgen.Wide{Hi: in[0], Lo: in[1]}, bfgen.Wide{Hi: in[2], Lo: in[3]}
		d := g.Var()
		g.WLt(d, a, b)
		g.Out(d)
		g.WEq(d, a, b)
		g.Out(d)
		g.WEqConst(d, a, 4096)
		g.Out(d)
		g.WLtConst(d, a, 20)
		g.Out(d)
		g.WLtConst(d, a, 8192)
		g.Out(d)
		g.WIsZero(d, a)
		g.Out(d)
		for _, c := range in {
			g.Out(c)
		}
	})
	cases := pairs()
	cases = append(cases, []byte{0, 4, 0, 4}, []byte{0x10, 0, 0x10, 0}, []byte{0, 19, 0, 0}, []byte{0, 20, 0, 0}, []byte{0x1f, 0xff, 0, 0}, []byte{0x20, 0, 0, 0})
	out := bt.run(t, cases)
	bool2 := func(v bool) byte {
		if v {
			return 1
		}
		return 0
	}
	for i, c := range cases {
		x, y := int(c[0])<<8|int(c[1]), int(c[2])<<8|int(c[3])
		want := []byte{bool2(x < y), bool2(x == y), bool2(x == 4096), bool2(x < 20), bool2(x < 8192), bool2(x == 0), c[0], c[1], c[2], c[3]}
		if got := out[10*i : 10*i+10]; string(got) != string(want) {
			t.Fatalf("%d, %d: got %v, want %v", x, y, got, want)
		}
	}
}

func TestDivMod10(t *testing.T) {
	bt := newBatch(1, func(g *bfgen.Gen, in []int) {
		q, r := g.Var(), g.Var()
		g.DivMod10(in[0], q, r)
		g.Out(q)
		g.Out(r)
		g.Out(in[0])
	})
	out := bt.run(t, allBytes())
	for x := 0; x < 256; x++ {
		if out[3*x] != byte(x/10) || out[3*x+1] != byte(x%10) || out[3*x+2] != 0 {
			t.Fatalf("DivMod10(%d) = %d, %d, rest %d", x, out[3*x], out[3*x+1], out[3*x+2])
		}
	}
}

func TestDecimal(t *testing.T) {
	var cases [][]byte
	for v := 0; v < 16384; v++ {
		if v < 700 || v%37 == 0 || v > 16000 || v&255 == 255 || v&255 == 0 {
			cases = append(cases, b16(v))
		}
	}
	bt := newBatch(2, func(g *bfgen.Gen, in []int) {
		w := bfgen.Wide{Hi: in[0], Lo: in[1]}
		d := g.NewDigits()
		s := g.Var()
		g.WToDigits(w, d)
		g.OutDigits(d, s)
		g.Out(in[0])
		g.Out(in[1])
	})
	out := bt.run(t, cases)
	for i, c := range cases {
		v := int(c[0])<<8 | int(c[1])
		if got, want := string(out[7*i:7*i+5]), fmt.Sprintf("%05d", v); got != want {
			t.Fatalf("%d: got %q, want %q", v, got, want)
		}
		if string(out[7*i+5:7*i+7]) != string(c) {
			t.Fatalf("%d: operand changed", v)
		}
	}
}

func TestShiftAndMatch(t *testing.T) {
	var g bfgen.Gen
	cells := make([]int, 6)
	for i := range cells {
		cells[i] = g.Var()
	}
	b, m, n, z := g.Var(), g.Var(), g.Var(), g.Var()
	for _, c := range []byte("Cookie") {
		g.Set(b, int(c))
		g.Shift(cells, b)
	}
	g.MatchConst(m, cells, "Cookie", false)
	g.Out(m)
	g.MatchConst(m, cells, "cookie", false)
	g.Out(m)
	g.MatchConst(m, cells, "cOOKIE", true)
	g.Out(m)
	g.MatchConst(m, cells, "Cookiz", true)
	g.Out(m)
	g.Set(b, '!')
	g.Shift(cells, b)
	g.MatchConst(m, cells[3:], "ie!", false)
	g.Out(m)
	g.MatchConst(m, cells[:3], "ook", false)
	g.Out(m)
	g.Clear(cells)
	g.AllZero(n, cells)
	g.Out(n)
	g.AllZero(z, cells[:0])
	g.Out(z)
	g.Out(b) // the pushed byte is still there
	if got := run(t, &g, ""); got != "\x01\x00\x01\x00\x01\x01\x01\x01!" {
		t.Fatalf("got %q", got)
	}
}
