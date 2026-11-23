// Package brainfuck implements an optimising Brainfuck interpreter.
//
// Source is compiled once into a compact intermediate representation
// (run-length encoded arithmetic, clear / scan / multiply loops, resolved
// jumps) that is then executed by a small virtual machine.
package brainfuck

import (
	"bufio"
	"errors"
	"fmt"
	"io"
)

// EOFMode selects what the "," command does at end of input.
type EOFMode int

const (
	EOFZero      EOFMode = iota // store 0
	EOFMinusOne                 // store 255
	EOFUnchanged                // leave the cell alone
)

// DefaultMaxCells is the default limit on the tape length.
const DefaultMaxCells = 1 << 24

// Options configures Run. The zero value is ready to use.
type Options struct {
	EOF      EOFMode
	MaxCells int // 0 means DefaultMaxCells
}

type opcode uint8

const (
	opAdd   opcode = iota // cell += arg
	opMove                // ptr += arg
	opOut                 // write cell
	opIn                  // read cell
	opJz                  // if cell == 0 jump to arg
	opJnz                 // if cell != 0 jump to arg
	opClear               // cell = 0
	opScan                // while cell != 0 { ptr += arg }
	opMul                 // tape[ptr+off] += cell * arg
)

type instr struct {
	op  opcode
	off int32 // opMul only
	arg int32
}

// Program is a compiled Brainfuck program.
type Program struct {
	code []instr
}

// SyntaxError reports unbalanced brackets.
type SyntaxError struct {
	Line, Col int
	Msg       string
}

func (e *SyntaxError) Error() string { return fmt.Sprintf("%d:%d: %s", e.Line, e.Col, e.Msg) }

// RuntimeError reports a failure while executing a program.
type RuntimeError struct{ Msg string }

func (e *RuntimeError) Error() string { return "brainfuck: " + e.Msg }

// Compile translates Brainfuck source. Every byte that is not one of the
// eight commands is a comment.
func Compile(src []byte) (*Program, error) {
	type open struct{ pc, line, col int }
	var (
		code  []instr
		stack []open
	)
	line, col := 1, 0
	for _, c := range src {
		col++
		switch c {
		case '\n':
			line, col = line+1, 0
		case '+', '-':
			d := int32(1)
			if c == '-' {
				d = -1
			}
			if n := len(code); n > 0 && code[n-1].op == opAdd {
				code[n-1].arg += d
			} else {
				code = append(code, instr{op: opAdd, arg: d})
			}
		case '>', '<':
			d := int32(1)
			if c == '<' {
				d = -1
			}
			if n := len(code); n > 0 && code[n-1].op == opMove {
				code[n-1].arg += d
			} else {
				code = append(code, instr{op: opMove, arg: d})
			}
		case '.':
			code = append(code, instr{op: opOut})
		case ',':
			code = append(code, instr{op: opIn})
		case '[':
			stack = append(stack, open{len(code), line, col})
			code = append(code, instr{op: opJz})
		case ']':
			if len(stack) == 0 {
				return nil, &SyntaxError{line, col, "unmatched ]"}
			}
			start := stack[len(stack)-1].pc
			stack = stack[:len(stack)-1]
			if repl, ok := simplifyLoop(code[start+1:]); ok {
				code = append(code[:start], repl...)
				continue
			}
			code = append(code, instr{op: opJnz, arg: int32(start + 1)})
			code[start].arg = int32(len(code))
		}
	}
	if len(stack) > 0 {
		o := stack[len(stack)-1]
		return nil, &SyntaxError{o.line, o.col, "unmatched ["}
	}
	return &Program{code: code}, nil
}

// simplifyLoop recognises loop bodies that have a closed form.
func simplifyLoop(body []instr) ([]instr, bool) {
	// [-] and [+]: an odd step always reaches zero.
	if len(body) == 1 && body[0].op == opAdd && body[0].arg&1 == 1 {
		return []instr{{op: opClear}}, true
	}
	// [>], [<<], ...
	if len(body) == 1 && body[0].op == opMove && body[0].arg != 0 {
		return []instr{{op: opScan, arg: body[0].arg}}, true
	}
	// Loops made only of + - < > that return to where they started and
	// decrement the start cell by one per iteration add a multiple of that
	// cell to other cells.
	var (
		off   int32
		order []int32
		delta = map[int32]int32{}
	)
	for _, in := range body {
		switch in.op {
		case opAdd:
			if _, seen := delta[off]; !seen {
				order = append(order, off)
			}
			delta[off] += in.arg
		case opMove:
			off += in.arg
		default:
			return nil, false
		}
	}
	if off != 0 || delta[0] != -1 {
		return nil, false
	}
	var out []instr
	for _, o := range order {
		if o != 0 && delta[o]&0xff != 0 {
			out = append(out, instr{op: opMul, off: o, arg: delta[o]})
		}
	}
	return append(out, instr{op: opClear}), true
}

var errPointer = &RuntimeError{"data pointer moved left of the first cell"}

// Run executes the program. Output is buffered and flushed whenever the
// program is about to wait for input and when it ends, so interactive
// protocols work as expected.
func (p *Program) Run(in io.Reader, out io.Writer, opts Options) error {
	maxCells := opts.MaxCells
	if maxCells <= 0 {
		maxCells = DefaultMaxCells
	}
	var (
		r    = bufio.NewReaderSize(in, 16<<10)
		w    = bufio.NewWriterSize(out, 16<<10)
		tape = make([]byte, min(maxCells, 4096))
		ptr  = 0
		code = p.code
	)
	// grow makes tape[i] addressable.
	grow := func(i int) error {
		if i >= maxCells {
			return &RuntimeError{fmt.Sprintf("data pointer moved past the last cell (%d cells)", maxCells)}
		}
		n := len(tape)
		for n <= i {
			n *= 2
		}
		t := make([]byte, min(n, maxCells))
		copy(t, tape)
		tape = t
		return nil
	}
	for pc := 0; pc < len(code); pc++ {
		in := code[pc]
		switch in.op {
		case opAdd:
			tape[ptr] += byte(in.arg)
		case opMove:
			ptr += int(in.arg)
			if ptr < 0 {
				return errPointer
			}
			if ptr >= len(tape) {
				if err := grow(ptr); err != nil {
					return err
				}
			}
		case opJz:
			if tape[ptr] == 0 {
				pc = int(in.arg) - 1
			}
		case opJnz:
			if tape[ptr] != 0 {
				pc = int(in.arg) - 1
			}
		case opClear:
			tape[ptr] = 0
		case opScan:
			for tape[ptr] != 0 {
				ptr += int(in.arg)
				if ptr < 0 {
					return errPointer
				}
				if ptr >= len(tape) {
					if err := grow(ptr); err != nil {
						return err
					}
				}
			}
		case opMul:
			if v := tape[ptr]; v != 0 {
				t := ptr + int(in.off)
				if t < 0 {
					return errPointer
				}
				if t >= len(tape) {
					if err := grow(t); err != nil {
						return err
					}
				}
				tape[t] += v * byte(in.arg)
			}
		case opOut:
			if err := w.WriteByte(tape[ptr]); err != nil {
				return fmt.Errorf("brainfuck: write: %w", err)
			}
		case opIn:
			if r.Buffered() == 0 {
				if err := w.Flush(); err != nil {
					return fmt.Errorf("brainfuck: write: %w", err)
				}
			}
			b, err := r.ReadByte()
			switch {
			case err == nil:
				tape[ptr] = b
			case errors.Is(err, io.EOF):
				switch opts.EOF {
				case EOFZero:
					tape[ptr] = 0
				case EOFMinusOne:
					tape[ptr] = 255
				}
			default:
				return fmt.Errorf("brainfuck: read: %w", err)
			}
		}
	}
	if err := w.Flush(); err != nil {
		return fmt.Errorf("brainfuck: write: %w", err)
	}
	return nil
}
