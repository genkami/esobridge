package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Fixture is one file the servers are asked for.
type Fixture struct {
	Name   string `json:"name"`
	Path   string `json:"path"` // request path, also the path below the served directory
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
	// Dynamic fixtures are built by the server (the TODO list of the site
	// server): only servers with Site run them, and the body is taken from
	// the server after seeding. Size and SHA256 are then filled in.
	Dynamic bool `json:"dynamic,omitempty"`

	body []byte
}

// fixtures returns the benchmark files. The first three depend on nothing
// but the code below, so every run serves byte-identical files. sitepage
// is the top page of the official site (sitePage, read from the
// repository) and todo the TODO list of the site server.
func fixtures(sitePage []byte) []*Fixture {
	return []*Fixture{
		newFixture("small", "/hello.txt", []byte("Hello from esobridge!\n")),
		newFixture("page", "/docs/guide.html", docPage(20<<10)),
		newFixture("large", "/assets/large.bin", noise(1<<20)),
		newFixture("sitepage", "/site/index.html", sitePage),
		{Name: "todo", Path: "/todo/", Dynamic: true},
	}
}

func newFixture(name, path string, body []byte) *Fixture {
	f := &Fixture{Name: name, Path: path}
	f.setBody(body)
	return f
}

func (f *Fixture) setBody(body []byte) {
	sum := sha256.Sum256(body)
	f.Size, f.SHA256, f.body = len(body), hex.EncodeToString(sum[:]), body
}

// writeFixtures (re)creates dir so that it holds exactly the fixtures.
func writeFixtures(dir string, fs []*Fixture) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	for _, f := range fs {
		if f.Dynamic {
			continue
		}
		p := filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(f.Path, "/")))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, f.body, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// rng is a xorshift64* generator: tiny, fast and fixed forever, unlike the
// generators of math/rand whose output may change between Go releases.
type rng uint64

func (r *rng) next() uint64 {
	x := uint64(*r)
	x ^= x >> 12
	x ^= x << 25
	x ^= x >> 27
	*r = rng(x)
	return x * 2685821657736338717
}

// noise returns n pseudo-random bytes covering every byte value, so that a
// server that is not binary-safe fails the body check.
func noise(n int) []byte {
	r := rng(0x9e3779b97f4a7c15)
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.next() >> 56)
	}
	return b
}

// docPage returns an HTML document of exactly size bytes that looks like a
// documentation page: headings, paragraphs in English and Japanese, code
// blocks and a table.
func docPage(size int) []byte {
	words := strings.Fields("esobridge runtime guest host protocol handle request response " +
		"brainfuck whitespace pipe chunk stream file socket listen accept read write " +
		"close buffer byte cell tape loop interpreter")
	ja := []string{"ゲストは標準出力にリクエストを書きます。", "ホストはレスポンスを標準入力に返します。",
		"ハンドルは 0 から 255 の整数です。", "可変長データはチャンク形式で送ります。"}
	r := rng(0x2545f4914f6cdd1d)
	pick := func(n int) int { return int(r.next() % uint64(n)) }

	var b bytes.Buffer
	b.WriteString("<!DOCTYPE html>\n<html lang=\"ja\">\n<head>\n<meta charset=\"utf-8\">\n" +
		"<title>Esobridge Guide</title>\n<link rel=\"stylesheet\" href=\"/style.css\">\n</head>\n<body>\n<main>\n")
	const tail = "</main>\n</body>\n</html>\n"
	for section := 1; b.Len() < size; section++ {
		var s bytes.Buffer
		fmt.Fprintf(&s, "<h2 id=\"s%d\">%d. %s %s</h2>\n", section, section, words[pick(len(words))], words[pick(len(words))])
		for p := 0; p < 3; p++ {
			s.WriteString("<p>")
			for w := 0; w < 40; w++ {
				s.WriteString(words[pick(len(words))])
				s.WriteByte(' ')
			}
			s.WriteString(ja[pick(len(ja))])
			s.WriteString("</p>\n")
		}
		fmt.Fprintf(&s, "<pre><code>$ esobridge run --dir www:/:ro -- brainfuck run %s.bf\n</code></pre>\n", words[pick(len(words))])
		s.WriteString("<table>\n<tr><th>opcode</th><th>name</th></tr>\n")
		for row := 0; row < 4; row++ {
			fmt.Fprintf(&s, "<tr><td>0x%02x</td><td>%s</td></tr>\n", pick(256), words[pick(len(words))])
		}
		s.WriteString("</table>\n")
		b.Write(s.Bytes())
	}
	// Cut at a line boundary and close the document; pad with spaces
	// inside a comment to land exactly on size.
	out := b.Bytes()
	cut := bytes.LastIndexByte(out[:size-len(tail)-len("<!--  -->\n")], '\n') + 1
	page := append([]byte{}, out[:cut]...)
	page = append(page, "<!-- "...)
	page = append(page, bytes.Repeat([]byte{' '}, size-cut-len(tail)-len("<!--  -->\n"))...)
	page = append(page, " -->\n"...)
	page = append(page, tail...)
	return page
}
