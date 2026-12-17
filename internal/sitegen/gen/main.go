// Command gen writes the official site into examples/site/www and removes
// every file there that it did not write. Its argument is the esobridge
// directory.
package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/genkami/llm-lab/esobridge/internal/sitegen"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: gen <esobridge directory>")
		os.Exit(2)
	}
	if err := run(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "sitegen:", err)
		os.Exit(1)
	}
}

func run(root string) error {
	files, err := sitegen.Generate(root)
	if err != nil {
		return err
	}
	www := filepath.Join(root, "examples/site/www")
	for name, data := range files {
		p := filepath.Join(www, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			return err
		}
	}
	var stale []string
	err = filepath.WalkDir(www, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		rel, err := filepath.Rel(www, p)
		if err != nil {
			return err
		}
		if _, ok := files[filepath.ToSlash(rel)]; !ok {
			stale = append(stale, p)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, p := range stale {
		if err := os.Remove(p); err != nil {
			return err
		}
	}
	return nil
}
