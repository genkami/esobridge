// Command brainfuck runs Brainfuck programs.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/genkami/llm-lab/esobridge/internal/brainfuck"
)

const usage = `usage: brainfuck run [flags] <file.bf>

flags:
  --cells N                 maximum tape length (default 16777216)
  --eof 0|255|unchanged     what "," stores at end of input (default 0)
`

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "run" {
		fmt.Fprint(stderr, usage)
		return 2
	}
	fs := flag.NewFlagSet("brainfuck run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	cells := fs.Int("cells", brainfuck.DefaultMaxCells, "")
	eof := fs.String("eof", "0", "")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	opts := brainfuck.Options{MaxCells: *cells}
	switch *eof {
	case "0":
		opts.EOF = brainfuck.EOFZero
	case "255", "-1":
		opts.EOF = brainfuck.EOFMinusOne
	case "unchanged":
		opts.EOF = brainfuck.EOFUnchanged
	default:
		fmt.Fprintf(stderr, "brainfuck: invalid --eof value %q\n", *eof)
		return 2
	}
	if fs.NArg() != 1 || *cells <= 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	file := fs.Arg(0)
	src, err := os.ReadFile(file)
	if err != nil {
		fmt.Fprintln(stderr, "brainfuck:", err)
		return 1
	}
	prog, err := brainfuck.Compile(src)
	if err != nil {
		var se *brainfuck.SyntaxError
		if errors.As(err, &se) {
			fmt.Fprintf(stderr, "%s:%v\n", file, err)
		} else {
			fmt.Fprintln(stderr, "brainfuck:", err)
		}
		return 1
	}
	if err := prog.Run(stdin, stdout, opts); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
