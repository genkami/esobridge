package brainfuck

import (
	"bytes"
	"errors"
	"io"
	"math/rand"
	"strings"
	"testing"
)

func run(t *testing.T, src, input string, opts Options) (string, error) {
	t.Helper()
	p, err := Compile([]byte(src))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var out bytes.Buffer
	err = p.Run(strings.NewReader(input), &out, opts)
	return out.String(), err
}

const hello = `++++++++[>++++[>++>+++>+++>+<<<<-]>+>+>->>+[<]<-]>>.>---.+++++++..+++.>>.<-.<.+++.------.--------.>>+.>++.`

func TestPrograms(t *testing.T) {
	tests := []struct{ name, src, in, want string }{
		{"hello", hello, "", "Hello World!\n"},
		{"cat", ",[.,]", "abc\x01\xff", "abc\x01\xff"},
		{"comments", "a + b + c\n: print it. done\n", "", "\x02"},
		{"wrap", "-.++.", "", "\xff\x01"},
		{"clear", "+++++[-]+.>---[+]+.>++++[--]+.", "", "\x01\x01\x01"},
		{"mul", "+++++[->++>+++<<]>.>.", "", "\x0a\x0f"},
		{"mul negative offset", ">>++++[-<<+++>>]<<.", "", "\x0c"},
		{"mul cancelling", "+++[->+-<]>.", "", "\x00"},
		{"scan", "+>+>+>>+<<<<[>]>.", "", "\x01"},
		{"scan left", ">+>+>+[<]>.", "", "\x01"},
		{"nested", "++[>++[>++<-]<-]>>.", "", "\x08"},
		{"reverse", ">,[>,]<[.<]", "abc", "cba"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := run(t, tt.src, tt.in, Options{})
			if err != nil || got != tt.want {
				t.Fatalf("got %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestEvenStepLoopIsNotClear(t *testing.T) {
	// [--] does not terminate on odd values, so it must stay a real loop.
	p, err := Compile([]byte("[--]"))
	if err != nil || len(p.code) != 3 {
		t.Fatalf("code = %v, %v", p.code, err)
	}
}

func TestEOFModes(t *testing.T) {
	for mode, want := range map[EOFMode]string{EOFZero: "\x00", EOFMinusOne: "\xff", EOFUnchanged: "\x07"} {
		got, err := run(t, "+++++++,.", "", Options{EOF: mode})
		if err != nil || got != want {
			t.Errorf("mode %d: %q, %v", mode, got, err)
		}
	}
}

func TestSyntaxErrors(t *testing.T) {
	for src, want := range map[string]string{
		"+]":      "1:2: unmatched ]",
		"\n [[-]": "2:2: unmatched [",
	} {
		_, err := Compile([]byte(src))
		var se *SyntaxError
		if !errors.As(err, &se) || err.Error() != want {
			t.Errorf("Compile(%q) = %v, want %s", src, err, want)
		}
	}
}

func TestPointerBounds(t *testing.T) {
	for _, src := range []string{"<", "+[<]", "+[-<+>]"} {
		if _, err := run(t, src, "", Options{}); err == nil {
			t.Errorf("%q: no error", src)
		}
	}
	for _, src := range []string{"+[>+]", ">>>>>>>>>>", "+>>>>>>>>><<<<<<<<<[->>>>>>>>>>+<<<<<<<<<<]"} {
		if _, err := run(t, src, "", Options{MaxCells: 10}); err == nil {
			t.Errorf("%q: no error with 10 cells", src)
		}
	}
	// A bounds error happens where the pointer gets out of range, not
	// earlier: here "," (which flushes the output) comes first, and its
	// output must be visible.
	for src, want := range map[string]string{
		"+.,<+":          "\x01",
		"+.>>+.,<<<+":    "\x01\x01",
		"+[.,<+>-]":      "\x01",
		">+[-<+>]<.,<<.": "\x01",
		"+.,>>>>>>>>>>+": "\x01",
		"+.,>>>>>>>>>>":  "\x01",
		"+>>>>>>>>>.,<<<<<<<<<[->>>>>>>>>>+<<<<<<<<<<]": "\x00",
	} {
		got, err := run(t, src, "", Options{MaxCells: 10})
		if err == nil || got != want {
			t.Errorf("%q: got %q, %v; want %q and an error", src, got, err, want)
		}
	}
	// The tape grows on demand well past its initial size.
	got, err := run(t, "+[>+]", "", Options{MaxCells: 100000})
	var re *RuntimeError
	if !errors.As(err, &re) || got != "" {
		t.Fatalf("got %q, %v", got, err)
	}
	if out, err := run(t, strings.Repeat(">", 50000)+"+.", "", Options{}); err != nil || out != "\x01" {
		t.Fatalf("far cell: %q, %v", out, err)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestOutputErrorStopsProgram(t *testing.T) {
	p, _ := Compile([]byte("+[.,+]")) // would loop forever on EOF
	if err := p.Run(strings.NewReader(""), failWriter{}, Options{}); err == nil {
		t.Fatal("no error")
	}
}

type flushProbe struct {
	out     *bytes.Buffer
	sawData bool
}

func (f *flushProbe) Read(p []byte) (int, error) {
	f.sawData = f.out.Len() > 0
	p[0] = 'x'
	return 1, nil
}

func TestFlushBeforeInput(t *testing.T) {
	var out bytes.Buffer
	probe := &flushProbe{out: &out}
	p, _ := Compile([]byte("+.,"))
	if err := p.Run(probe, &out, Options{}); err != nil {
		t.Fatal(err)
	}
	if !probe.sawData {
		t.Fatal("output was not flushed before blocking on input")
	}
}

// oneByteReader hands out its input one byte per Read, so that the
// interpreter's input buffer runs dry in the middle of a loop.
type oneByteReader struct{ s string }

func (r *oneByteReader) Read(p []byte) (int, error) {
	if r.s == "" {
		return 0, io.EOF
	}
	p[0], r.s = r.s[0], r.s[1:]
	return 1, nil
}

// Counted I/O loops have a closed form; it must behave like the loop,
// including at end of input and when input arrives a byte at a time.
func TestIOLoops(t *testing.T) {
	programs := []string{
		"++++++[->,.<]",              // copy six bytes
		"+++[->,.,.<]",               // two per iteration
		"++++[->,.>,.<<]>.>.",        // two cells
		"+++++++++[->>.,<<]>>.",      // write before read
		"++[->,<]>.",                 // read only
		"+++[->.<]",                  // write only
		"+++++++++++[->,.<],.",       // runs past the end of input
		",[->,.<]",                   // count from input
		"++[->,.<]>[-<+>]<[->,.<]>.", // two loops in a row
	}
	inputs := []string{"", "a", "abcdef", "\x00\x01\xffxyz", strings.Repeat("0123456789", 30)}
	for _, prog := range programs {
		for _, input := range inputs {
			want, ok := naive(prog, input, 1<<20)
			if !ok {
				t.Fatalf("%q does not terminate in the reference", prog)
			}
			p, err := Compile([]byte(strings.Repeat(">", 32) + prog))
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range []io.Reader{strings.NewReader(input), &oneByteReader{input}} {
				var out bytes.Buffer
				if err := p.Run(r, &out, Options{}); err != nil || out.String() != want {
					t.Errorf("%q on %q (%T): got %q, %v; want %q", prog, input, r, out.String(), err, want)
				}
			}
		}
	}
	// The other end-of-input modes.
	for mode, want := range map[EOFMode]string{EOFMinusOne: "ab\xff\xff", EOFUnchanged: "abbb"} {
		if got, err := run(t, "++++[->,.<]", "ab", Options{EOF: mode}); err != nil || got != want {
			t.Errorf("EOF mode %d: got %q, %v; want %q", mode, got, err, want)
		}
	}
	// Output is flushed before the loop waits for input.
	var out bytes.Buffer
	probe := &flushProbe{out: &out}
	p, _ := Compile([]byte("+.>++[->,.<]"))
	if err := p.Run(probe, &out, Options{}); err != nil || !probe.sawData {
		t.Fatalf("not flushed before blocking: %v", err)
	}
}

// naive is a reference interpreter without any optimisation.
func naive(src, input string, maxSteps int) (string, bool) {
	tape := make([]byte, 64)
	var out []byte
	ptr, in := 32, 0
	for pc, steps := 0, 0; pc < len(src); pc, steps = pc+1, steps+1 {
		if steps > maxSteps || ptr < 0 || ptr >= len(tape) {
			return "", false
		}
		switch src[pc] {
		case '+':
			tape[ptr]++
		case '-':
			tape[ptr]--
		case '>':
			ptr++
		case '<':
			ptr--
		case '.':
			out = append(out, tape[ptr])
		case ',':
			if in < len(input) {
				tape[ptr] = input[in]
				in++
			} else {
				tape[ptr] = 0
			}
		case '[':
			if tape[ptr] == 0 {
				for depth := 1; depth > 0; {
					pc++
					switch src[pc] {
					case '[':
						depth++
					case ']':
						depth--
					}
				}
			}
		case ']':
			if tape[ptr] != 0 {
				for depth := 1; depth > 0; {
					pc--
					switch src[pc] {
					case '[':
						depth--
					case ']':
						depth++
					}
				}
			}
		}
	}
	return string(out), true
}

func randomProgram(rng *rand.Rand, depth int) string {
	var b strings.Builder
	for i, n := 0, 2+rng.Intn(8); i < n; i++ {
		switch k := rng.Intn(12); {
		case k < 4:
			b.WriteString(strings.Repeat("+", 1+rng.Intn(4)))
		case k < 6:
			b.WriteString(strings.Repeat("-", 1+rng.Intn(4)))
		case k < 7:
			b.WriteString(">")
		case k < 8:
			b.WriteString("<")
		case k < 9:
			b.WriteString(".")
		case k < 10:
			b.WriteString(",")
		default:
			if depth < 3 {
				b.WriteString("[" + randomProgram(rng, depth+1) + "]")
			}
		}
	}
	return b.String()
}

// TestMatchesReference checks the optimiser against the naive interpreter
// on random programs.
func TestMatchesReference(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	checked := 0
	for i := 0; i < 20000; i++ {
		// Start in the middle of the tape so that both directions are legal.
		body := randomProgram(rng, 0)
		want, ok := naive(body, "input!", 20000)
		if !ok {
			continue
		}
		checked++
		src := strings.Repeat(">", 32) + body
		got, err := run(t, src, "input!", Options{MaxCells: 64})
		if err != nil || got != want {
			t.Fatalf("program %q: got %q, %v; want %q", body, got, err, want)
		}
	}
	if checked < 5000 {
		t.Fatalf("only %d programs terminated", checked)
	}
}

// BenchmarkCopyLoop copies 1 MiB, as 16 protocol bytes values of 64 KiB,
// with the loop the HTTP server uses to forward a read into a write.
func BenchmarkCopyLoop(b *testing.B) {
	var in bytes.Buffer
	for i := 0; i < 16; i++ {
		rest := 65536
		for rest > 0 {
			n := min(rest, 255)
			in.WriteByte(byte(n))
			in.Write(bytes.Repeat([]byte{'x'}, n))
			rest -= n
		}
	}
	in.WriteByte(0)
	src := in.Bytes()
	p, _ := Compile([]byte(",[.[->,.<],]"))
	b.SetBytes(int64(len(src)))
	for i := 0; i < b.N; i++ {
		p.Run(bytes.NewReader(src), io.Discard, Options{})
	}
}

// TestString checks the listing of each kind of instruction, and with it
// that each optimisation the interpreter page of the official site promises
// fires on its pattern.
func TestString(t *testing.T) {
	tests := []struct{ src, want string }{
		{"+++>>--.", "0 add [0] +3\n1 add [+2] -2\n2 out [+2]\n3 move +2\n"},
		{"[-]", "0 clear [0]\n"},
		{"[<<]", "0 scan -2\n"},
		{">[->+>++<<]", "0 mul [+2] += [+1] * 1\n1 mul [+3] += [+1] * 2\n2 clear [+1]\n3 move +1\n"},
		{"[->+>,<<]", "0 jz 5\n1 add [0] -1\n2 add [+1] +1\n3 in [+2]\n4 jnz 1\n"},
		{"[->,.<]+", "0 ioloop [0] times { in [+1]; out [+1] }, jump 5\n5 add [0] +1\n"},
	}
	for _, tt := range tests {
		p, err := Compile([]byte(tt.src))
		if err != nil {
			t.Fatal(err)
		}
		if got := p.String(); got != tt.want {
			t.Errorf("%s:\ngot\n%swant\n%s", tt.src, got, tt.want)
		}
	}
}
