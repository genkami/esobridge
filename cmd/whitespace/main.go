// Command whitespace runs, assembles and disassembles Whitespace programs.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/genkami/llm-lab/esobridge/internal/whitespace"
)

const usage = `usage: whitespace run <file.ws>
       whitespace asm [-o out.ws] <file.wsa>
       whitespace disasm <file.ws>
`

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	fs := flag.NewFlagSet("whitespace "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	var out string
	switch args[0] {
	case "run", "disasm":
	case "asm":
		fs.StringVar(&out, "o", "", "")
	default:
		fmt.Fprint(stderr, usage)
		return 2
	}
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	file := fs.Arg(0)
	fail := func(err error) int {
		if strings.HasPrefix(err.Error(), "whitespace:") {
			fmt.Fprintln(stderr, err)
		} else {
			fmt.Fprintf(stderr, "%s: %v\n", file, err)
		}
		return 1
	}
	src, err := os.ReadFile(file)
	if err != nil {
		fmt.Fprintln(stderr, "whitespace:", err)
		return 1
	}
	switch args[0] {
	case "run":
		prog, err := whitespace.Load(src)
		if err != nil {
			return fail(err)
		}
		if err := prog.Run(stdin, stdout); err != nil {
			return fail(err)
		}
	case "asm":
		prog, err := whitespace.Assemble(src)
		if err != nil {
			return fail(err)
		}
		code := whitespace.Encode(prog)
		if out == "" {
			out = strings.TrimSuffix(file, ".wsa") + ".ws"
		}
		if out == "-" {
			stdout.Write(code)
		} else if err := os.WriteFile(out, code, 0o644); err != nil {
			fmt.Fprintln(stderr, "whitespace:", err)
			return 1
		}
	case "disasm":
		prog, err := whitespace.Parse(src)
		if err != nil {
			return fail(err)
		}
		stdout.Write(whitespace.Disassemble(prog))
	}
	return 0
}
