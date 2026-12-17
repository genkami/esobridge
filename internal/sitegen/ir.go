package sitegen

import (
	"cmp"
	"slices"
	"strings"

	"github.com/genkami/llm-lab/esobridge/internal/brainfuck"
)

// The interpreter page shows what the compiler of internal/brainfuck makes
// of Brainfuck: the IR of small examples, written in the page source, and
// the instruction counts of site.bf. Both come from the compiler itself, so
// the page changes when an optimisation does.

// IRExample is a piece of Brainfuck and its compiled listing.
type IRExample struct {
	Src     string
	Listing string
}

// IR compiles the Brainfuck program src for the page.
func (d *Data) IR(src string) (IRExample, error) {
	p, err := brainfuck.Compile([]byte(src))
	if err != nil {
		return IRExample{}, err
	}
	return IRExample{src, strings.TrimSuffix(p.String(), "\n")}, nil
}

// IRCount is what a program compiles to.
type IRCount struct {
	Commands Count // the Brainfuck commands of the source
	Instrs   Count // the reachable IR instructions
	Ops      []OpCount
}

// OpCount is the number of instructions of one kind.
type OpCount struct {
	Op string
	N  Count
}

// countIR counts the commands of src and the instructions of its program,
// most frequent kind first.
func countIR(src []byte, p *brainfuck.Program) IRCount {
	var c IRCount
	for _, b := range src {
		if strings.IndexByte("+-<>[].,", b) >= 0 {
			c.Commands++
		}
	}
	n := map[string]Count{}
	for line := range strings.Lines(p.String()) {
		// "pc op operands"
		f := strings.Fields(line)
		n[f[1]]++
		c.Instrs++
	}
	for op, k := range n {
		c.Ops = append(c.Ops, OpCount{op, k})
	}
	slices.SortFunc(c.Ops, func(a, b OpCount) int {
		return cmp.Or(cmp.Compare(b.N, a.N), cmp.Compare(a.Op, b.Op))
	})
	return c
}
