package bfgen_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/genkami/llm-lab/esobridge/internal/bfgen"
	"github.com/genkami/llm-lab/esobridge/internal/brainfuck"
)

func run(t *testing.T, g *bfgen.Gen, input string) string {
	t.Helper()
	p, err := brainfuck.Compile(g.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := p.Run(strings.NewReader(input), &out, brainfuck.Options{}); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestEmit(t *testing.T) {
	var g bfgen.Gen
	data := []byte{0, 1, 255, 128, 127, 0, 200, 10, 'A'}
	g.Comment("a comment with [brackets], dots... and + - < > signs")
	g.Emit(3, data...)
	g.Out(3) // scratch is zero again
	if got := run(t, &g, ""); got != string(data)+"\x00" {
		t.Fatalf("got %q", got)
	}
}

func TestCopyAndConditionals(t *testing.T) {
	const a, b, tmp, els, s = 0, 1, 2, 3, 4
	var g bfgen.Gen
	g.In(a)
	g.Set(b, 99)
	g.Copy(a, b, tmp)
	g.Out(a)
	g.Out(b)
	g.Out(tmp)
	// Echo "Y" for 'y', "N" otherwise, with a nested IfElse on the same tmp.
	g.Add(b, -'y')
	g.IfElse(b, els, func() {
		g.Copy(a, b, tmp)
		g.Add(b, -'x')
		g.IfElse(b, els, func() { g.Emit(s, 'N') }, func() { g.Emit(s, 'X') })
	}, func() {
		g.Emit(s, 'Y')
	})
	g.Out(b)
	g.Out(els)
	for in, want := range map[string]string{"y": "yy\x00Y\x00\x00", "x": "xx\x00X\x00\x00", "q": "qq\x00N\x00\x00"} {
		if got := run(t, &g, in); got != want {
			t.Errorf("input %q: got %q, want %q", in, got, want)
		}
	}
}

func TestWhileAndIf(t *testing.T) {
	var g bfgen.Gen
	g.Set(0, 3)
	g.While(0, func() {
		g.Add(0, -1)
		g.Emit(5, '*')
	})
	g.Set(1, 7)
	g.If(1, func() { g.Emit(5, '!') })
	g.If(1, func() { g.Emit(5, '?') })
	if got := run(t, &g, ""); got != "***!" {
		t.Fatalf("got %q", got)
	}
}

func TestWrapping(t *testing.T) {
	var g bfgen.Gen
	g.Comment(strings.Repeat("long comment ", 20))
	g.Add(0, 100)
	g.Add(0, 100)
	for _, line := range strings.Split(string(g.Bytes()), "\n") {
		if strings.ContainsAny(line, "+-") && len(line) > 72 {
			t.Fatalf("code line of %d columns", len(line))
		}
	}
}
