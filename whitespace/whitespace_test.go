package whitespace

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// ws turns the letters S, T, L into Whitespace source.
func ws(s string) []byte {
	var out []byte
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case 'S':
			out = append(out, ' ')
		case 'T':
			out = append(out, '\t')
		case 'L':
			out = append(out, '\n')
		}
	}
	return out
}

func runAsm(t *testing.T, src, input string) (string, error) {
	t.Helper()
	prog, err := Assemble([]byte(src))
	if err != nil {
		t.Fatalf("assemble: %v", err)
	}
	// Go through the real encoding so that Encode and Parse are covered.
	p, err := Load(Encode(prog))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	var out bytes.Buffer
	err = p.Run(strings.NewReader(input), &out)
	return out.String(), err
}

func TestParseRawSource(t *testing.T) {
	// push 72; outc; push -3; outn; end — with comment characters mixed in.
	src := ws("SS S TSSTSSSL  TLSS  SS TTTL  TLST  LLL")
	src = append([]byte("comment"), bytes.ReplaceAll(src, []byte("\n"), []byte("x\ny"))...)
	p, err := Load(src)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := p.Run(strings.NewReader(""), &out); err != nil || out.String() != "H-3" {
		t.Fatalf("got %q, %v", out.String(), err)
	}
}

func TestParseLabelsAndFlow(t *testing.T) {
	// Count 1..3 using raw labels "S" and "T".
	src := ws(`SS STL        push 1
	           LSS SL        label s
	           SLS TLST      dup outn
	           SS STL TSSS   push 1 add
	           SLS SS STSSL TSST  dup push 4 sub
	           LTS TL        jz t
	           LSL SL        jmp s
	           LSS TL        label t
	           SLL LLL       drop end`)
	p, err := Load(src)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := p.Run(strings.NewReader(""), &out); err != nil || out.String() != "123" {
		t.Fatalf("got %q, %v", out.String(), err)
	}
}

func TestInstructions(t *testing.T) {
	tests := []struct{ name, src, in, want string }{
		{"arith", "push 7\npush 3\nadd\noutn\npush 7\npush 3\nsub\noutn\npush 7\npush 3\nmul\noutn", "", "10421"},
		{"floor div", "push -7\npush 2\ndiv\noutn\npush ' '\noutc\npush -7\npush 2\nmod\noutn\npush ' '\noutc\npush 7\npush -2\ndiv\noutn\npush ' '\noutc\npush 7\npush -2\nmod\noutn", "", "-4 1 -4 -1"},
		{"stack", "push 1\npush 2\npush 3\ncopy 2\noutn\nswap\noutn\noutn\noutn", "", "1231"},
		{"slide", "push 1\npush 2\npush 3\npush 4\nslide 2\noutn\noutn", "", "41"},
		{"dup drop", "push 5\ndup\ndrop\noutn", "", "5"},
		{"heap", "push 10\npush 42\nstore\npush 10\nload\noutn\npush 11\nload\noutn", "", "420"},
		{"heap far", "push -5\npush 1\nstore\npush 99999999999\npush 2\nstore\npush -5\nload\noutn\npush 99999999999\nload\noutn", "", "12"},
		{"call", "call f\ncall f\nend\nf:\npush 'x'\noutc\nret", "", "xx"},
		{"jn", "push -1\njn neg\npush 'p'\noutc\nend\nneg:\npush 'n'\noutc\npush 0\njn neg\npush '!'\noutc", "", "n!"},
		{"readc", "push 0\nreadc\npush 0\nload\noutn\npush 0\nreadc\npush 0\nload\noutn", "\xff", "255-1"},
		{"readn", "push 0\nreadn\npush 1\nreadn\npush 0\nload\npush 1\nload\nadd\noutn", "40\n-2\r\n", "38"},
		{"readn then readc", "push 0\nreadn\npush 1\nreadc\npush 1\nload\noutc", "5\nZ", "Z"},
		{"outc byte", "push 0x141\noutc", "", "A"},
		{"strings", "outs \"a;b\\r\\n\\x00\\\"\"\noutlps \"hi\" ; comment", "", "a;b\r\n\x00\"\x02hi"},
		{"equ", ".equ X 0x10\n.equ Y 'A'\npush X\noutn\npush Y\noutc", "", "16A"},
		{"fallthrough end", "push 1\noutn", "", "1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := runAsm(t, tt.src, tt.in)
			if err != nil || got != tt.want {
				t.Fatalf("got %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestRuntimeErrors(t *testing.T) {
	for name, src := range map[string]string{
		"underflow":   "add",
		"div zero":    "push 1\npush 0\ndiv",
		"mod zero":    "push 1\npush 0\nmod",
		"bad copy":    "push 1\ncopy 1",
		"ret":         "ret",
		"readn eof":   "push 0\nreadn",
		"readn junk":  "push 0\nreadc\npush 0\nreadn",
		"pop nothing": "drop",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := runAsm(t, src, "x12abc\n")
			var re *RuntimeError
			if name == "readn eof" {
				_, err = runAsm(t, src, "")
			}
			if !errors.As(err, &re) {
				t.Fatalf("error = %v, want RuntimeError", err)
			}
		})
	}
}

func TestSyntaxErrors(t *testing.T) {
	for name, src := range map[string]string{
		"unknown instruction": "TTL",
		"truncated":           "SS",
		"truncated number":    "SSST",
		"overflow":            "SSS" + strings.Repeat("T", 64) + "L",
		"truncated label":     "LSLS",
	} {
		if _, err := Parse(ws(src)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := Load(ws("LSLSL")); err == nil {
		t.Error("undefined label accepted")
	}
	if _, err := Load(ws("LSSSL LSSSL")); err == nil {
		t.Error("duplicate label accepted")
	}
}

func TestAssemblerErrors(t *testing.T) {
	for _, src := range []string{
		"bogus", "push", "push x", "push 'ab'", "dup 1", "jmp", "jmp 1x", "jmp nowhere",
		"a:\na:", "1a:", "a: push 1", ".equ X", ".equ X 1\n.equ X 2", "outs hi", `outs "\q"`,
		`outlps ""`, `outlps "` + strings.Repeat("a", 256) + `"`, "push 99999999999999999999",
	} {
		if _, err := Assemble([]byte(src)); err == nil {
			t.Errorf("%q: no error", src)
		}
	}
	_, err := Assemble([]byte("push 1\n\nbogus"))
	var se *SyntaxError
	if !errors.As(err, &se) || se.Line != 3 {
		t.Errorf("error = %v, want syntax error on line 3", err)
	}
}

func TestEncodeParseRoundTrip(t *testing.T) {
	prog, err := Assemble([]byte(`
start:
	push 0
	push -1
	push 9223372036854775807
	push -9223372036854775807
	copy 3
	slide 2
	call sub
	jz start
	jn other
	jmp start
other:
sub:
	ret
	end
`))
	if err != nil {
		t.Fatal(err)
	}
	back, err := Parse(Encode(prog))
	if err != nil {
		t.Fatal(err)
	}
	// Label names differ, so compare through the disassembler, which
	// renames them canonically.
	if a, b := Disassemble(prog), Disassemble(back); !bytes.Equal(a, b) {
		t.Fatalf("round trip changed the program:\n%s\n---\n%s", a, b)
	}
	again, err := Assemble(Disassemble(back))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(Encode(again), Encode(prog)) {
		t.Fatal("disassembly does not assemble back to the same program")
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestOutputErrorStopsProgram(t *testing.T) {
	prog, _ := Assemble([]byte("l:\npush 'x'\noutc\npush 0\nreadc\njmp l"))
	p, _ := Link(prog)
	if err := p.Run(strings.NewReader(""), failWriter{}); err == nil {
		t.Fatal("no error")
	}
}
