package whitespace

import (
	"fmt"
	"strconv"
	"strings"
)

// Assemble translates assembly text (see docs/SPEC.md) into instructions.
// The result is checked with Link, so label errors are reported here too.
func Assemble(src []byte) ([]Instr, error) {
	a := assembler{consts: map[string]int64{}}
	for i, line := range strings.Split(string(src), "\n") {
		if err := a.line(strings.TrimSuffix(line, "\r")); err != nil {
			return nil, &SyntaxError{i + 1, err.Error()}
		}
	}
	if _, err := Link(a.out); err != nil {
		return nil, err
	}
	return a.out, nil
}

type assembler struct {
	consts map[string]int64
	out    []Instr
}

func (a *assembler) line(s string) error {
	s = strings.TrimSpace(stripComment(s))
	if s == "" {
		return nil
	}
	word, rest := s, ""
	if i := strings.IndexAny(s, " \t"); i >= 0 {
		word, rest = s[:i], strings.TrimSpace(s[i:])
	}
	if name, ok := strings.CutSuffix(word, ":"); ok {
		if !isIdent(name) {
			return fmt.Errorf("invalid label name %q", name)
		}
		if rest != "" {
			return fmt.Errorf("unexpected text after label: %q", rest)
		}
		a.out = append(a.out, Instr{Op: OpLabel, Label: name})
		return nil
	}
	switch word {
	case ".equ":
		i := strings.IndexAny(rest, " \t")
		if i < 0 {
			return fmt.Errorf("usage: .equ NAME value")
		}
		name, val := rest[:i], rest[i:]
		if !isIdent(name) {
			return fmt.Errorf("usage: .equ NAME value")
		}
		if _, dup := a.consts[name]; dup {
			return fmt.Errorf("constant %q defined twice", name)
		}
		v, err := a.value(strings.TrimSpace(val))
		if err != nil {
			return err
		}
		a.consts[name] = v
		return nil
	case "outs", "outlps":
		str, err := parseString(rest)
		if err != nil {
			return err
		}
		if word == "outlps" {
			if len(str) == 0 || len(str) > 255 {
				return fmt.Errorf("outlps string must be 1 to 255 bytes long, got %d", len(str))
			}
			a.out = append(a.out, Instr{Op: OpPush, Arg: int64(len(str))}, Instr{Op: OpOutC})
		}
		for i := 0; i < len(str); i++ {
			a.out = append(a.out, Instr{Op: OpPush, Arg: int64(str[i])}, Instr{Op: OpOutC})
		}
		return nil
	}
	op, ok := opByName[word]
	if !ok {
		return fmt.Errorf("unknown instruction %q", word)
	}
	in := Instr{Op: op}
	switch opTable[op].arg {
	case argNone:
		if rest != "" {
			return fmt.Errorf("%s takes no operand", word)
		}
	case argNumber:
		v, err := a.value(rest)
		if err != nil {
			return err
		}
		in.Arg = v
	case argLabel:
		if !isIdent(rest) {
			return fmt.Errorf("%s needs a label, got %q", word, rest)
		}
		in.Label = rest
	}
	a.out = append(a.out, in)
	return nil
}

// value parses a number operand: a decimal or 0x literal, a character
// literal, or the name of a constant.
func (a *assembler) value(s string) (int64, error) {
	if s == "" {
		return 0, fmt.Errorf("missing operand")
	}
	if s[0] == '\'' {
		if len(s) < 3 || s[len(s)-1] != '\'' {
			return 0, fmt.Errorf("invalid character literal %s", s)
		}
		str, err := unescape(s[1 : len(s)-1])
		if err != nil {
			return 0, err
		}
		if len(str) != 1 {
			return 0, fmt.Errorf("character literal %s must be a single byte", s)
		}
		return int64(str[0]), nil
	}
	if v, ok := a.consts[s]; ok {
		return v, nil
	}
	v, err := strconv.ParseInt(s, 0, 64)
	if err != nil {
		if isIdent(s) {
			return 0, fmt.Errorf("undefined constant %q", s)
		}
		return 0, fmt.Errorf("invalid number %q", s)
	}
	return v, nil
}

// stripComment removes a ";" comment, ignoring semicolons inside string
// and character literals.
func stripComment(s string) string {
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == ';':
			return s[:i]
		}
	}
	return s
}

func parseString(s string) (string, error) {
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return "", fmt.Errorf("expected a string literal, got %q", s)
	}
	return unescape(s[1 : len(s)-1])
}

func unescape(s string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' {
			b.WriteByte(c)
			continue
		}
		i++
		if i == len(s) {
			return "", fmt.Errorf("trailing backslash")
		}
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case '0':
			b.WriteByte(0)
		case '\\', '"', '\'':
			b.WriteByte(s[i])
		case 'x':
			if i+2 >= len(s) {
				return "", fmt.Errorf(`\x needs two hex digits`)
			}
			v, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
			if err != nil {
				return "", fmt.Errorf(`invalid escape \x%s`, s[i+1:i+3])
			}
			b.WriteByte(byte(v))
			i += 2
		default:
			return "", fmt.Errorf(`unknown escape \%c`, s[i])
		}
	}
	return b.String(), nil
}

func isIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '_' || c == '.' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

// Disassemble renders instructions as assembly text. Labels are renamed
// l0, l1, ... in order of first appearance.
func Disassemble(prog []Instr) []byte {
	names := map[string]string{}
	name := func(l string) string {
		n, ok := names[l]
		if !ok {
			n = "l" + strconv.Itoa(len(names))
			names[l] = n
		}
		return n
	}
	var b strings.Builder
	for _, in := range prog {
		switch {
		case in.Op == OpLabel:
			fmt.Fprintf(&b, "%s:\n", name(in.Label))
		case opTable[in.Op].arg == argLabel:
			fmt.Fprintf(&b, "\t%s %s\n", in.Op, name(in.Label))
		default:
			fmt.Fprintf(&b, "\t%s\n", in)
		}
	}
	return []byte(b.String())
}
