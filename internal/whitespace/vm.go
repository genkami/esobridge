package whitespace

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// Program is a linked program ready to run.
type Program struct {
	code []vmInstr
}

// vmInstr is an instruction with its label resolved: for flow instructions
// arg is the index of the target instruction.
type vmInstr struct {
	op  Op
	arg int64
}

// Link resolves labels. It rejects duplicate and undefined labels.
func Link(prog []Instr) (*Program, error) {
	targets := map[string]int64{}
	n := int64(0)
	for _, in := range prog {
		if in.Op == OpLabel {
			if _, dup := targets[in.Label]; dup {
				return nil, fmt.Errorf("label %q defined twice", in.Label)
			}
			targets[in.Label] = n
			continue
		}
		n++
	}
	code := make([]vmInstr, 0, n)
	for _, in := range prog {
		switch in.Op {
		case OpLabel:
			continue
		case OpCall, OpJmp, OpJz, OpJn:
			t, ok := targets[in.Label]
			if !ok {
				return nil, fmt.Errorf("undefined label %q", in.Label)
			}
			code = append(code, vmInstr{in.Op, t})
		default:
			code = append(code, vmInstr{in.Op, in.Arg})
		}
	}
	return &Program{code: code}, nil
}

// Load parses and links Whitespace source.
func Load(src []byte) (*Program, error) {
	prog, err := Parse(src)
	if err != nil {
		return nil, err
	}
	return Link(prog)
}

// RuntimeError reports a failure while executing a program.
type RuntimeError struct {
	PC  int // index of the failing instruction, labels not counted
	Op  Op
	Msg string
}

func (e *RuntimeError) Error() string {
	return fmt.Sprintf("whitespace: instruction %d (%s): %s", e.PC, e.Op, e.Msg)
}

// denseHeap is the number of heap cells kept in a flat slice; addresses
// outside [0, denseHeap) live in a map.
const denseHeap = 1 << 20

type heap struct {
	dense  []int64
	sparse map[int64]int64
}

func (h *heap) load(addr int64) int64 {
	if addr >= 0 && addr < int64(len(h.dense)) {
		return h.dense[addr]
	}
	return h.sparse[addr] // zero if absent or nil
}

func (h *heap) store(addr, v int64) {
	if addr >= 0 && addr < denseHeap {
		if addr >= int64(len(h.dense)) {
			n := max(len(h.dense)*2, 256)
			for int64(n) <= addr {
				n *= 2
			}
			d := make([]int64, n)
			copy(d, h.dense)
			h.dense = d
		}
		h.dense[addr] = v
		return
	}
	if h.sparse == nil {
		h.sparse = map[int64]int64{}
	}
	h.sparse[addr] = v
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}

func floorMod(a, b int64) int64 {
	m := a % b
	if m != 0 && (m < 0) != (b < 0) {
		m += b
	}
	return m
}

// Run executes the program. Output is buffered and flushed whenever the
// program is about to wait for input and when it ends.
func (p *Program) Run(in io.Reader, out io.Writer) error {
	var (
		r     = bufio.NewReaderSize(in, 16<<10)
		w     = bufio.NewWriterSize(out, 16<<10)
		stack = make([]int64, 0, 256)
		calls []int
		mem   heap
		code  = p.code
		num   [24]byte
	)
	fail := func(pc int, format string, args ...any) error {
		return &RuntimeError{PC: pc, Op: code[pc].op, Msg: fmt.Sprintf(format, args...)}
	}
	flushForInput := func() error {
		if r.Buffered() == 0 {
			return w.Flush()
		}
		return nil
	}
	for pc := 0; pc < len(code); pc++ {
		in := code[pc]
		n := len(stack)
		switch in.op {
		case OpPush:
			stack = append(stack, in.arg)
		case OpDup:
			if n < 1 {
				return fail(pc, "stack underflow")
			}
			stack = append(stack, stack[n-1])
		case OpCopy:
			if in.arg < 0 || in.arg >= int64(n) {
				return fail(pc, "no stack item at depth %d", in.arg)
			}
			stack = append(stack, stack[n-1-int(in.arg)])
		case OpSwap:
			if n < 2 {
				return fail(pc, "stack underflow")
			}
			stack[n-1], stack[n-2] = stack[n-2], stack[n-1]
		case OpDrop:
			if n < 1 {
				return fail(pc, "stack underflow")
			}
			stack = stack[:n-1]
		case OpSlide:
			if n < 1 || in.arg < 0 {
				return fail(pc, "stack underflow")
			}
			k := int(min(in.arg, int64(n-1)))
			stack[n-1-k] = stack[n-1]
			stack = stack[:n-k]
		case OpAdd, OpSub, OpMul, OpDiv, OpMod:
			if n < 2 {
				return fail(pc, "stack underflow")
			}
			a, b := stack[n-2], stack[n-1]
			switch in.op {
			case OpAdd:
				a += b
			case OpSub:
				a -= b
			case OpMul:
				a *= b
			default:
				if b == 0 {
					return fail(pc, "division by zero")
				}
				if in.op == OpDiv {
					a = floorDiv(a, b)
				} else {
					a = floorMod(a, b)
				}
			}
			stack[n-2] = a
			stack = stack[:n-1]
		case OpStore:
			if n < 2 {
				return fail(pc, "stack underflow")
			}
			mem.store(stack[n-2], stack[n-1])
			stack = stack[:n-2]
		case OpLoad:
			if n < 1 {
				return fail(pc, "stack underflow")
			}
			stack[n-1] = mem.load(stack[n-1])
		case OpCall:
			calls = append(calls, pc)
			pc = int(in.arg) - 1
		case OpJmp:
			pc = int(in.arg) - 1
		case OpJz, OpJn:
			if n < 1 {
				return fail(pc, "stack underflow")
			}
			v := stack[n-1]
			stack = stack[:n-1]
			if (in.op == OpJz && v == 0) || (in.op == OpJn && v < 0) {
				pc = int(in.arg) - 1
			}
		case OpRet:
			if len(calls) == 0 {
				return fail(pc, "return outside of a subroutine")
			}
			pc = calls[len(calls)-1]
			calls = calls[:len(calls)-1]
		case OpEnd:
			return flush(w)
		case OpOutC, OpOutN:
			if n < 1 {
				return fail(pc, "stack underflow")
			}
			v := stack[n-1]
			stack = stack[:n-1]
			var err error
			if in.op == OpOutC {
				err = w.WriteByte(byte(v))
			} else {
				_, err = w.Write(strconv.AppendInt(num[:0], v, 10))
			}
			if err != nil {
				return fmt.Errorf("whitespace: write: %w", err)
			}
		case OpReadC, OpReadN:
			if n < 1 {
				return fail(pc, "stack underflow")
			}
			addr := stack[n-1]
			stack = stack[:n-1]
			if err := flushForInput(); err != nil {
				return fmt.Errorf("whitespace: write: %w", err)
			}
			if in.op == OpReadC {
				b, err := r.ReadByte()
				switch {
				case err == nil:
					mem.store(addr, int64(b))
				case errors.Is(err, io.EOF):
					mem.store(addr, -1)
				default:
					return fmt.Errorf("whitespace: read: %w", err)
				}
				continue
			}
			line, err := r.ReadSlice('\n')
			if err != nil && !(errors.Is(err, io.EOF) && len(line) > 0) {
				if errors.Is(err, io.EOF) {
					return fail(pc, "end of input while reading a number")
				}
				return fail(pc, "cannot read a number: %v", err)
			}
			v, perr := strconv.ParseInt(string(bytes.TrimSpace(line)), 10, 64)
			if perr != nil {
				return fail(pc, "input %q is not a number", bytes.TrimSpace(line))
			}
			mem.store(addr, v)
		}
	}
	return flush(w)
}

func flush(w *bufio.Writer) error {
	if err := w.Flush(); err != nil {
		return fmt.Errorf("whitespace: write: %w", err)
	}
	return nil
}
