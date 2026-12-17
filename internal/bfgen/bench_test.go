package bfgen_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/genkami/llm-lab/esobridge/internal/bfgen"
	"github.com/genkami/llm-lab/esobridge/internal/brainfuck"
)

// benchOp measures body, run 255 times per iteration on the same operands.
func benchOp(b *testing.B, size int, in []byte, body func(g *bfgen.Gen, in []int)) {
	bt := newBatch(size, body)
	p, err := brainfuck.Compile(bt.g.Bytes())
	if err != nil {
		b.Fatal(err)
	}
	input := []byte{255}
	for i := 0; i < 255; i++ {
		input = append(input, in...)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := p.Run(bytes.NewReader(input), io.Discard, brainfuck.Options{}); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/255, "ns/op")
}

func BenchmarkWToDigits(b *testing.B) {
	benchOp(b, 2, b16(8000), func(g *bfgen.Gen, in []int) {
		d := g.NewDigits()
		g.WToDigits(bfgen.Wide{Hi: in[0], Lo: in[1]}, d)
	})
}

func BenchmarkWAdd(b *testing.B) {
	benchOp(b, 4, append(b16(8000), b16(77)...), func(g *bfgen.Gen, in []int) {
		g.WAdd(bfgen.Wide{Hi: in[0], Lo: in[1]}, bfgen.Wide{Hi: in[2], Lo: in[3]})
	})
}

func BenchmarkWLt(b *testing.B) {
	benchOp(b, 4, append(b16(8000), b16(8100)...), func(g *bfgen.Gen, in []int) {
		d := g.Var()
		g.WLt(d, bfgen.Wide{Hi: in[0], Lo: in[1]}, bfgen.Wide{Hi: in[2], Lo: in[3]})
	})
}

func BenchmarkTop(b *testing.B) {
	benchOp(b, 1, []byte{200}, func(g *bfgen.Gen, in []int) {
		d := g.Var()
		g.Top(d, in[0])
	})
}
