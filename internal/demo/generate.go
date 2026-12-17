package demo

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/genkami/llm-lab/esobridge/internal/whitespace"
)

// Files returns every generated file of the examples directory, keyed by
// its path relative to that directory. Brainfuck programs come from the
// generators in this package; Whitespace programs are assembled from the
// .wsa files found under dir.
func Files(dir string) (map[string][]byte, error) {
	files := map[string][]byte{
		"hello/hello.bf":           HelloBF(),
		"httpd/brainfuck/httpd.bf": HTTPDBF(),
		"site/site.bf":             SiteBF(),
	}
	sources, err := filepath.Glob(filepath.Join(dir, "*", "*.wsa"))
	if err != nil {
		return nil, err
	}
	nested, err := filepath.Glob(filepath.Join(dir, "*", "*", "*.wsa"))
	if err != nil {
		return nil, err
	}
	for _, src := range append(sources, nested...) {
		text, err := os.ReadFile(src)
		if err != nil {
			return nil, err
		}
		prog, err := whitespace.Assemble(text)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", src, err)
		}
		rel, err := filepath.Rel(dir, src)
		if err != nil {
			return nil, err
		}
		out := strings.TrimSuffix(filepath.ToSlash(rel), ".wsa") + ".ws"
		files[out] = whitespace.Encode(prog)
	}
	return files, nil
}
