// Package brainfuck implements an optimising Brainfuck interpreter.
//
// Source is compiled once into a compact intermediate representation
// (run-length encoded arithmetic, clear / scan / multiply loops, pointer
// moves folded into cell offsets, resolved jumps) that is then executed by
// a small virtual machine.
package brainfuck

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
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

// Cells are addressed relative to the data pointer: "cell" below is
// tape[ptr+off]. Before the offsets are folded in (see fold), off is 0
// except for opMul.
const (
	opAdd    opcode = iota // cell += arg
	opMove                 // ptr += arg
	opOut                  // write cell
	opIn                   // read cell
	opJz                   // if tape[ptr] == 0 jump to arg
	opJnz                  // if tape[ptr] != 0 jump to arg
	opClear                // cell = 0
	opScan                 // while tape[ptr] != 0 { ptr += arg }
	opMul                  // cell += tape[ptr+src] * arg
	opIOLoop               // run ioLoops[src] tape[ptr] times, clear tape[ptr], jump to arg
)

type instr struct {
	op  opcode
	off int32
	src int32 // opMul only
	arg int32
}

// Program is a compiled Brainfuck program.
type Program struct {
	code    []instr
	ioLoops [][]instr // bodies of opIOLoop: opIn / opOut only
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
	p := &Program{code: fold(code)}
	p.findIOLoops()
	return p, nil
}

// findIOLoops gives counted I/O loops a closed form. A loop whose body
// (after fold) only decrements the cell it tests by one and otherwise reads
// or writes cells at other fixed offsets runs its reads and writes exactly
// tape[ptr] times and leaves tape[ptr] at zero; `[->,.<]`, which copies n
// bytes from input to output, is one. Such a loop becomes one opIOLoop that
// replays the reads and writes without dispatching every instruction. The
// loop's old instructions stay in place, unreachable, so no jump moves.
func (p *Program) findIOLoops() {
	for i, in := range p.code {
		if in.op != opJz {
			continue
		}
		end := int(in.arg) - 1 // the matching opJnz
		var body []instr
		decrements := 0
		for _, b := range p.code[i+1 : end] {
			switch {
			case b.op == opAdd && b.off == 0 && byte(b.arg) == 0xff:
				decrements++
			case (b.op == opIn || b.op == opOut) && b.off != 0:
				body = append(body, b)
			default:
				decrements = -1
			}
			if decrements < 0 {
				break
			}
		}
		if decrements != 1 || len(body) == 0 {
			continue
		}
		p.code[i] = instr{op: opIOLoop, src: int32(len(p.ioLoops)), arg: in.arg}
		p.ioLoops = append(p.ioLoops, body)
	}
}

// fold removes the pointer moves inside straight-line code: each operation
// addresses its cell at an offset from the pointer, and the accumulated
// move is applied once, before the next jump or scan (which need the real
// pointer) and at the end. `[->,.<]` becomes four instructions per
// iteration instead of seven.
//
// Bounds errors stay exact. Adjacent moves are already merged, so every
// position the pointer visits inside a block is either the cell of some
// operation or the block's final position; the VM checks each operation's
// cell and the final move, in program order.
func fold(code []instr) []instr {
	out := make([]instr, 0, len(code))
	at := make([]int, len(code)+1) // old pc -> new pc
	var d int32                    // pointer offset accumulated in this block
	settle := func() {
		if d != 0 {
			out = append(out, instr{op: opMove, arg: d})
			d = 0
		}
	}
	for pc, in := range code {
		switch in.op {
		case opMove:
			at[pc] = len(out)
			d += in.arg
			continue
		case opJz, opJnz, opScan:
			settle()
		case opMul:
			in.src = d
			in.off += d
		default:
			in.off = d
		}
		at[pc] = len(out)
		out = append(out, in)
	}
	settle()
	at[len(code)] = len(out)
	// Jump targets follow a jump, where no move is pending, so they map to
	// the first new instruction of their old position.
	for i, in := range out {
		if in.op == opJz || in.op == opJnz {
			out[i].arg = int32(at[in.arg])
		}
	}
	return out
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
	// cell returns the index of the cell at offset off, growing the tape
	// as needed.
	cell := func(off int32) (int, error) {
		i := ptr + int(off)
		if i < 0 {
			return 0, errPointer
		}
		if i >= len(tape) {
			if err := grow(i); err != nil {
				return 0, err
			}
		}
		return i, nil
	}
	output := func(i int) error {
		if err := w.WriteByte(tape[i]); err != nil {
			return fmt.Errorf("brainfuck: write: %w", err)
		}
		return nil
	}
	input := func(i int) error {
		if r.Buffered() == 0 {
			if err := w.Flush(); err != nil {
				return fmt.Errorf("brainfuck: write: %w", err)
			}
		}
		b, err := r.ReadByte()
		switch {
		case err == nil:
			tape[i] = b
		case errors.Is(err, io.EOF):
			switch opts.EOF {
			case EOFZero:
				tape[i] = 0
			case EOFMinusOne:
				tape[i] = 255
			}
		default:
			return fmt.Errorf("brainfuck: read: %w", err)
		}
		return nil
	}
	// ioLoop runs the reads and writes of a counted I/O loop n times.
	ioLoop := func(body []instr, n int) error {
		if len(body) == 2 && body[0].op == opIn && body[1].op == opOut && body[0].off == body[1].off {
			// Read a byte into a cell and write it: copy whatever input
			// is buffered in one go. Only an empty buffer needs the
			// byte-wise path, which flushes before it blocks.
			i, err := cell(body[0].off)
			if err != nil {
				return err
			}
			for n > 0 {
				if k := min(n, r.Buffered()); k > 0 {
					buf, _ := r.Peek(k)
					if _, err := w.Write(buf); err != nil {
						return fmt.Errorf("brainfuck: write: %w", err)
					}
					tape[i] = buf[k-1]
					r.Discard(k)
					n -= k
					continue
				}
				if err := input(i); err != nil {
					return err
				}
				if err := output(i); err != nil {
					return err
				}
				n--
			}
			return nil
		}
		// The first iteration checks the cells in program order, as the
		// loop would; later ones reuse them.
		var idx [8]int
		cells := idx[:0]
		for iter := 0; iter < n; iter++ {
			for j, b := range body {
				if iter == 0 {
					i, err := cell(b.off)
					if err != nil {
						return err
					}
					cells = append(cells, i)
				}
				var err error
				if b.op == opIn {
					err = input(cells[j])
				} else {
					err = output(cells[j])
				}
				if err != nil {
					return err
				}
			}
		}
		return nil
	}
	for pc := 0; pc < len(code); pc++ {
		in := &code[pc]
		switch in.op {
		case opAdd:
			i, err := cell(in.off)
			if err != nil {
				return err
			}
			tape[i] += byte(in.arg)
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
			i, err := cell(in.off)
			if err != nil {
				return err
			}
			tape[i] = 0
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
			s, err := cell(in.src)
			if err != nil {
				return err
			}
			if v := tape[s]; v != 0 {
				t, err := cell(in.off)
				if err != nil {
					return err
				}
				tape[t] += v * byte(in.arg)
			}
		case opOut:
			i, err := cell(in.off)
			if err != nil {
				return err
			}
			if err := output(i); err != nil {
				return err
			}
		case opIn:
			i, err := cell(in.off)
			if err != nil {
				return err
			}
			if err := input(i); err != nil {
				return err
			}
		case opIOLoop:
			if n := int(tape[ptr]); n != 0 {
				if err := ioLoop(p.ioLoops[in.src], n); err != nil {
					return err
				}
				tape[ptr] = 0
			}
			pc = int(in.arg) - 1
		}
	}
	if err := w.Flush(); err != nil {
		return fmt.Errorf("brainfuck: write: %w", err)
	}
	return nil
}

// String lists the compiled program, one instruction per line, as "pc op
// operands". A cell is written [k], the cell k places right of the data
// pointer. Amounts are shown as signed bytes, the arithmetic the tape
// does. The instructions of a loop that became an opIOLoop are left out:
// they are never reached.
func (p *Program) String() string {
	var b strings.Builder
	at := func(off int32) string {
		if off == 0 {
			return "[0]"
		}
		return fmt.Sprintf("[%+d]", off)
	}
	for pc := 0; pc < len(p.code); pc++ {
		in := p.code[pc]
		fmt.Fprintf(&b, "%d ", pc)
		switch in.op {
		case opAdd:
			fmt.Fprintf(&b, "add %s %+d", at(in.off), int8(in.arg))
		case opMove:
			fmt.Fprintf(&b, "move %+d", in.arg)
		case opOut:
			fmt.Fprintf(&b, "out %s", at(in.off))
		case opIn:
			fmt.Fprintf(&b, "in %s", at(in.off))
		case opJz:
			fmt.Fprintf(&b, "jz %d", in.arg)
		case opJnz:
			fmt.Fprintf(&b, "jnz %d", in.arg)
		case opClear:
			fmt.Fprintf(&b, "clear %s", at(in.off))
		case opScan:
			fmt.Fprintf(&b, "scan %+d", in.arg)
		case opMul:
			fmt.Fprintf(&b, "mul %s += %s * %d", at(in.off), at(in.src), int8(in.arg))
		case opIOLoop:
			b.WriteString("ioloop [0] times {")
			for i, io := range p.ioLoops[in.src] {
				if i > 0 {
					b.WriteByte(';')
				}
				if io.op == opIn {
					fmt.Fprintf(&b, " in %s", at(io.off))
				} else {
					fmt.Fprintf(&b, " out %s", at(io.off))
				}
			}
			fmt.Fprintf(&b, " }, jump %d", in.arg)
			pc = int(in.arg) - 1
		}
		b.WriteByte('\n')
	}
	return b.String()
}
