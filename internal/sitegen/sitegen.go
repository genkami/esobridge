// Package sitegen writes the official site that examples/site/site.bf
// serves (examples/site/www). The prose is hand-written in
// examples/site/pages; the facts on it come from the repository:
//
//   - on the top page: the size of site.bf, its commands and lines, and an
//     excerpt of it;
//   - on the interpreter page: the bench report in docs/perf;
//   - the rotating wireframe behind every page, /wire.svg (wire.go);
//   - the sources under /src, copied (or, for Go, shown as HTML) from the
//     repository.
//
// The output depends only on the repository.
package sitegen

import (
	"bytes"
	"fmt"
	"html/template"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/genkami/esobridge/internal/demo"
)

// pages are the templates in examples/site/pages, by output name.
var pages = []string{"index.html", "interpreter.html"}

// Source is a file of the repository that the site serves.
type Source struct {
	Repo  string // path in the repository, relative to the repository root
	URL   string // where the site serves it
	Size  Count
	Lines Count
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
	"brainfuck/*.go",
}

// Data is what the page templates see.
type Data struct {
	Perf    *Perf
	Sources []Source
	Server  Server
}

// Server is what the top page shows of site.bf, the program that serves
// it. Its size and lines are those of its Source.
type Server struct {
	Commands Count // the bytes of site.bf that are Brainfuck commands
	Excerpt  Excerpt
}

// Excerpt is a few lines of site.bf and a command that prints the same.
// Text is escaped for HTML already: html/template would write every "+" as
// "&#43;", four times the bytes of the command.
type Excerpt struct {
	Command string
	Text    template.HTML
}

// The excerpt starts at the comment before the call that accepts each
// connection, the first thing site.bf does for every visitor.
const (
	excerptAt    = "accept(listener)"
	excerptAfter = 6 // lines after that one
)

func describeServer(src []byte) (Server, error) {
	var s Server
	for _, b := range src {
		if strings.IndexByte("+-<>[].,", b) >= 0 {
			s.Commands++
		}
	}
	lines := strings.SplitAfter(string(src), "\n")
	i := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, excerptAt) })
	if i < 0 {
		return s, fmt.Errorf("site.bf has no line with %q", excerptAt)
	}
	s.Excerpt = Excerpt{
		Command: fmt.Sprintf("grep -m1 -A%d '%s' site.bf", excerptAfter, excerptAt),
		Text:    template.HTML(template.HTMLEscapeString(strings.TrimSuffix(strings.Join(lines[i:min(i+1+excerptAfter, len(lines))], ""), "\n"))),
	}
	return s, nil
}

// RepoURL is the repository of esobridge, for the templates.
func (d *Data) RepoURL() string { return demo.RepoURL }

// Name is the file name of the source.
func (s Source) Name() string { return path.Base(s.Repo) }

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

// Generate returns every file of examples/site/www, keyed by its path
// below that directory. root is the repository root.
func Generate(root string) (map[string][]byte, error) {
	files := map[string][]byte{}
	d := &Data{}
	var err error
	if d.Sources, err = sources(root, files); err != nil {
		return nil, err
	}
	if d.Perf, err = loadPerf(filepath.Join(root, "docs/perf")); err != nil {
		return nil, err
	}
	bf, err := os.ReadFile(filepath.Join(root, "examples/site/site.bf"))
	if err != nil {
		return nil, err
	}
	if d.Server, err = describeServer(bf); err != nil {
		return nil, err
	}
	style, err := os.ReadFile(filepath.Join(root, "examples/site/pages/style.css"))
	if err != nil {
		return nil, err
	}
	files["style.css"] = style
	files["wire.svg"] = wireSVG()

	for _, name := range pages {
		t, err := template.ParseFiles(filepath.Join(root, "examples/site/pages", name))
		if err != nil {
			return nil, err
		}
		if files[name], err = render(t, d); err != nil {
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
			s := Source{Repo: rel, URL: "/src/" + rel, Size: Count(len(b)), Lines: Count(bytes.Count(b, []byte("\n")))}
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

// goPage shows a Go file as a page of the site, with a link back to the
// section that lists it.
func goPage(rel string, src []byte, lines Count) []byte {
	back := `<a href="/#sources">Back to the sources</a>`
	if path.Dir(rel) == "brainfuck" {
		back = `<a href="/interpreter.html#source">Back to the interpreter</a>`
	}
	main := fmt.Sprintf("<h1 class=\"path\">%s</h1>\n<p>%s lines. %s</p>\n<pre class=\"source\"><code>%s</code></pre>\n",
		template.HTMLEscapeString(rel), lines, back, template.HTMLEscapeString(string(src)))
	return []byte(demo.Page(template.HTMLEscapeString(path.Base(rel)), main))
}
