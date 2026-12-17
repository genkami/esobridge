// Package sitegen writes the official site that examples/site/site.bf
// serves (examples/site/www). The prose is hand-written in
// examples/site/pages; the parts that come from real runs are generated:
//
//   - the trace page: the --trace output of the site server delivering
//     that page, rendered until the capture includes its own size;
//   - the SQLite page: a database before and after one addition, both
//     written by the Brainfuck guest over HTTP;
//   - the performance page: the bench reports in docs/perf;
//   - the sources under /src, copied (or, for Go, shown as HTML) from the
//     repository.
//
// The output depends only on the repository: the port of the capture is
// replaced by a fixed address, every run starts from a fresh server and an
// empty data directory, and the database holds no time stamps.
package sitegen

import (
	"bytes"
	"fmt"
	"html/template"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/genkami/llm-lab/esobridge/internal/brainfuck"
	"github.com/genkami/llm-lab/esobridge/internal/demo"
)

// pages are the templates in examples/site/pages, by output name.
var pages = []string{"index.html", "trace.html", "samples.html", "perf.html", "sqlite.html"}

// Source is a file of the repository that the site serves.
type Source struct {
	Repo  string // path in the repository, relative to the esobridge directory
	URL   string // where the site serves it
	Size  int
	Lines int
}

// sourceGlobs list the served sources. Go files are shown as HTML pages
// (copies of .go files below www would be built and tested by "go test
// ./..."); the other files are served as they are.
var sourceGlobs = []string{
	"examples/hello/hello.bf",
	"examples/hello/hello.wsa",
	"examples/hello/hello.ws",
	"examples/httpd/brainfuck/httpd.bf",
	"examples/httpd/whitespace/httpd.wsa",
	"examples/httpd/whitespace/httpd.ws",
	"examples/httpd/go/main.go",
	"examples/site/site.bf",
	"internal/demo/*.go",
	"internal/bfgen/*.go",
	"internal/sitegen/*.go",
}

// Data is what the page templates see.
type Data struct {
	Trace   *Trace
	DB      *DBDiff
	Perf    *Perf
	Sources []Source
}

// Src returns the source at repo path p for the templates.
func (d *Data) Src(p string) (Source, error) {
	for _, s := range d.Sources {
		if s.Repo == p {
			return s, nil
		}
	}
	return Source{}, fmt.Errorf("no served source %q", p)
}

// SrcDir returns the served sources below the directory dir.
func (d *Data) SrcDir(dir string) []Source {
	var out []Source
	for _, s := range d.Sources {
		if path.Dir(s.Repo) == dir {
			out = append(out, s)
		}
	}
	return out
}

// runner starts site servers for the captures.
type runner struct {
	prog     *brainfuck.Program
	template string
	data     string
}

func (r *runner) start(www string) (*server, error) {
	return startServer(r.prog, www, r.template, r.data)
}

// Generate returns every file of examples/site/www, keyed by its path
// below that directory. root is the esobridge directory.
func Generate(root string) (map[string][]byte, error) {
	src, err := os.ReadFile(filepath.Join(root, "examples/site/site.bf"))
	if err != nil {
		return nil, err
	}
	prog, err := brainfuck.Compile(src)
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "sitegen")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	www, data := filepath.Join(tmp, "www"), filepath.Join(tmp, "data")
	for _, d := range []string{www, data} {
		if err := os.Mkdir(d, 0o755); err != nil {
			return nil, err
		}
	}
	r := &runner{prog: prog, template: filepath.Join(root, "examples/site/template"), data: data}

	files := map[string][]byte{}
	d := &Data{Trace: &Trace{}}
	if d.Sources, err = sources(root, files); err != nil {
		return nil, err
	}
	if d.Perf, err = loadPerf(filepath.Join(root, "docs/perf")); err != nil {
		return nil, err
	}
	if d.DB, err = captureDB(r, www); err != nil {
		return nil, err
	}
	files["sqlite/before.db"] = d.DB.Before
	files["sqlite/after.db"] = d.DB.After
	style, err := os.ReadFile(filepath.Join(root, "examples/site/pages/style.css"))
	if err != nil {
		return nil, err
	}
	files["style.css"] = style

	tmpl := map[string]*template.Template{}
	for _, name := range pages {
		t, err := template.ParseFiles(filepath.Join(root, "examples/site/pages", name))
		if err != nil {
			return nil, err
		}
		tmpl[name] = t
	}
	// The trace page holds its own size, so render and capture it until
	// the capture no longer changes. The size settles within a few rounds.
	for round := 0; ; round++ {
		page, err := render(tmpl["trace.html"], d)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(www, "trace.html"), page, 0o644); err != nil {
			return nil, err
		}
		t, err := captureTrace(r, www)
		if err != nil {
			return nil, err
		}
		if reflect.DeepEqual(t, d.Trace) {
			files["trace.html"] = page
			break
		}
		if round == 8 {
			return nil, fmt.Errorf("the trace page does not settle on a size")
		}
		d.Trace = t
	}
	for _, name := range pages {
		if name == "trace.html" {
			continue
		}
		if files[name], err = render(tmpl[name], d); err != nil {
			return nil, err
		}
	}
	return files, nil
}

// render executes the "title" and "content" templates of a page and puts
// them in the frame shared with the pages site.bf builds.
func render(t *template.Template, d *Data) ([]byte, error) {
	var title, content bytes.Buffer
	if err := t.ExecuteTemplate(&title, "title", d); err != nil {
		return nil, err
	}
	if err := t.ExecuteTemplate(&content, "content", d); err != nil {
		return nil, err
	}
	return []byte(demo.Page(title.String(), content.String())), nil
}

// sources adds the served sources to files and lists them in the order of
// sourceGlobs.
func sources(root string, files map[string][]byte) ([]Source, error) {
	var out []Source
	for _, g := range sourceGlobs {
		matches, err := filepath.Glob(filepath.Join(root, g))
		if err != nil {
			return nil, err
		}
		if len(matches) == 0 {
			return nil, fmt.Errorf("no source matches %s", g)
		}
		slices.Sort(matches)
		for _, m := range matches {
			if strings.HasSuffix(m, "_test.go") {
				continue
			}
			b, err := os.ReadFile(m)
			if err != nil {
				return nil, err
			}
			rel, err := filepath.Rel(root, m)
			if err != nil {
				return nil, err
			}
			rel = filepath.ToSlash(rel)
			s := Source{Repo: rel, URL: "/src/" + rel, Size: len(b), Lines: bytes.Count(b, []byte("\n"))}
			if strings.HasSuffix(rel, ".go") {
				s.URL += ".html"
				files["src/"+rel+".html"] = goPage(rel, b, s.Lines)
			} else {
				files["src/"+rel] = b
			}
			out = append(out, s)
		}
	}
	return out, nil
}

// goPage shows a Go file as a page of the site.
func goPage(rel string, src []byte, lines int) []byte {
	main := fmt.Sprintf("<h1 class=\"path\">%s</h1>\n<p>%d lines. <a href=\"/samples.html#generator\">Back to the samples</a></p>\n<pre class=\"source\"><code>%s</code></pre>\n",
		template.HTMLEscapeString(rel), lines, template.HTMLEscapeString(string(src)))
	return []byte(demo.Page(template.HTMLEscapeString(path.Base(rel)), main))
}
