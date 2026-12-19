// Package whitespace implements the Whitespace programming language: a
// parser, a virtual machine, and an assembler / disassembler for a readable
// textual form of the same instruction set.
package whitespace

import (
	"fmt"
	"strings"
)

// Op identifies an instruction.
type Op uint8

const (
	OpPush Op = iota
	OpDup
	OpCopy
	OpSwap
	OpDrop
	OpSlide
	OpAdd
	OpSub
	OpMul
	OpDiv
	OpMod
	OpStore
	OpLoad
	OpLabel
	OpCall
	OpJmp
	OpJz
	OpJn
	OpRet
	OpEnd
	OpOutC
	OpOutN
	OpReadC
	OpReadN
	numOps
)

type argKind uint8

const (
	argNone argKind = iota
	argNumber
	argLabel
)

// opInfo describes one instruction. code spells its encoding with the
// letters S (space), T (tab) and L (line feed).
type opInfo struct {
	name string
	code string
	arg  argKind
}

var opTable = [numOps]opInfo{
	OpPush:  {"push", "SS", argNumber},
	OpDup:   {"dup", "SLS", argNone},
	OpCopy:  {"copy", "STS", argNumber},
	OpSwap:  {"swap", "SLT", argNone},
	OpDrop:  {"drop", "SLL", argNone},
	OpSlide: {"slide", "STL", argNumber},
	OpAdd:   {"add", "TSSS", argNone},
	OpSub:   {"sub", "TSST", argNone},
	OpMul:   {"mul", "TSSL", argNone},
	OpDiv:   {"div", "TSTS", argNone},
	OpMod:   {"mod", "TSTT", argNone},
	OpStore: {"store", "TTS", argNone},
	OpLoad:  {"load", "TTT", argNone},
	OpLabel: {"label", "LSS", argLabel},
	OpCall:  {"call", "LST", argLabel},
	OpJmp:   {"jmp", "LSL", argLabel},
	OpJz:    {"jz", "LTS", argLabel},
	OpJn:    {"jn", "LTT", argLabel},
	OpRet:   {"ret", "LTL", argNone},
	OpEnd:   {"end", "LLL", argNone},
	OpOutC:  {"outc", "TLSS", argNone},
	OpOutN:  {"outn", "TLST", argNone},
	OpReadC: {"readc", "TLTS", argNone},
	OpReadN: {"readn", "TLTT", argNone},
}

var (
	opByCode = map[string]Op{}
	opByName = map[string]Op{}
	// codePrefix holds every proper prefix of an instruction code.
	codePrefix = map[string]bool{}
)

func init() {
	for op, info := range opTable {
		opByCode[info.code] = Op(op)
		opByName[info.name] = Op(op)
		for i := 1; i < len(info.code); i++ {
			codePrefix[info.code[:i]] = true
		}
	}
	delete(opByName, "label") // labels are written "name:" in assembly
}

func (op Op) String() string { return opTable[op].name }

// Instr is one instruction. Number arguments are in Arg; label arguments
// are in Label, which is an arbitrary name: the sequence of 's' and 't'
// read from Whitespace source, or an identifier from assembly.
type Instr struct {
	Op    Op
	Arg   int64
	Label string
}

func (in Instr) String() string {
	switch opTable[in.Op].arg {
	case argNumber:
		return fmt.Sprintf("%s %d", in.Op, in.Arg)
	case argLabel:
		if in.Op == OpLabel {
			return in.Label + ":"
		}
		return fmt.Sprintf("%s %s", in.Op, in.Label)
	}
	return in.Op.String()
}

// SyntaxError reports invalid Whitespace source or assembly.
type SyntaxError struct {
	Line int
	Msg  string
}

func (e *SyntaxError) Error() string { return fmt.Sprintf("line %d: %s", e.Line, e.Msg) }

// Parse decodes Whitespace source into instructions. Every character other
// than space, tab and line feed is a comment.
func Parse(src []byte) ([]Instr, error) {
	p := parser{src: src, line: 1}
	var out []Instr
	for {
		start := p.line
		var code []byte
		for {
			c, ok := p.next()
			if !ok {
				if len(code) == 0 {
					return out, nil
				}
				return nil, &SyntaxError{start, "truncated instruction"}
			}
			code = append(code, c)
			if _, ok := opByCode[string(code)]; ok {
				break
			}
			if !codePrefix[string(code)] {
				return nil, &SyntaxError{start, fmt.Sprintf("unknown instruction %q", code)}
			}
		}
		in := Instr{Op: opByCode[string(code)]}
		var err error
		switch opTable[in.Op].arg {
		case argNumber:
			in.Arg, err = p.number()
		case argLabel:
			in.Label, err = p.label()
		}
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
}

type parser struct {
	src  []byte
	pos  int
	line int
}

// next returns the next token as 'S', 'T' or 'L'.
func (p *parser) next() (byte, bool) {
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		p.pos++
		switch c {
		case ' ':
			return 'S', true
		case '\t':
			return 'T', true
		case '\n':
			p.line++
			return 'L', true
		}
	}
	return 0, false
}

func (p *parser) number() (int64, error) {
	line := p.line
	sign, ok := p.next()
	if !ok {
		return 0, &SyntaxError{line, "truncated number"}
	}
	if sign == 'L' {
		return 0, nil // an empty number is zero
	}
	var v uint64
	for {
		c, ok := p.next()
		if !ok {
			return 0, &SyntaxError{line, "truncated number"}
		}
		if c == 'L' {
			break
		}
		if v>>62 != 0 {
			return 0, &SyntaxError{line, "number does not fit in 64 bits"}
		}
		v <<= 1
		if c == 'T' {
			v |= 1
		}
	}
	if sign == 'T' {
		return -int64(v), nil
	}
	return int64(v), nil
}

func (p *parser) label() (string, error) {
	line := p.line
	var b strings.Builder
	for {
		c, ok := p.next()
		if !ok {
			return "", &SyntaxError{line, "truncated label"}
		}
		if c == 'L' {
			return b.String(), nil
		}
		b.WriteByte(c | 0x20) // lower case
	}
}

// Encode renders instructions as Whitespace source. Label names are mapped
// to short bit strings in order of first appearance.
func Encode(prog []Instr) []byte {
	var out []byte
	emit := func(code string) {
		for i := 0; i < len(code); i++ {
			switch code[i] {
			case 'S':
				out = append(out, ' ')
			case 'T':
				out = append(out, '\t')
			default:
				out = append(out, '\n')
			}
		}
	}
	bits := func(v uint64, minLen int) {
		n := minLen
		for n < 64 && v>>uint(n) != 0 {
			n++
		}
		for i := n - 1; i >= 0; i-- {
			if v>>uint(i)&1 == 1 {
				out = append(out, '\t')
			} else {
				out = append(out, ' ')
			}
		}
		out = append(out, '\n')
	}
	labels := map[string]uint64{}
	for _, in := range prog {
		info := opTable[in.Op]
		emit(info.code)
		switch info.arg {
		case argNumber:
			if in.Arg < 0 {
				out = append(out, '\t')
				bits(-uint64(in.Arg), 1)
			} else {
				out = append(out, ' ')
				bits(uint64(in.Arg), 1)
			}
		case argLabel:
			id, ok := labels[in.Label]
			if !ok {
				id = uint64(len(labels))
				labels[in.Label] = id
			}
			bits(id, 1)
		}
	}
	return out
}
