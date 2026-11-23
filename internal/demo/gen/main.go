// Command gen writes the generated demo programs into the examples
// directory given as its argument.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/genkami/llm-lab/esobridge/internal/demo"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: gen <examples directory>")
		os.Exit(2)
	}
	dir := os.Args[1]
	files, err := demo.Files(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gen:", err)
		os.Exit(1)
	}
	for name, data := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.WriteFile(path, data, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "gen:", err)
			os.Exit(1)
		}
	}
}
