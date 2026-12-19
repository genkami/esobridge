//go:build unix

package main

import (
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/genkami/esobridge/internal/demo"
)

// linkRE finds the targets of links, style sheets and form actions.
var linkRE = regexp.MustCompile(`(?:href|src|action)="([^"]*)"`)

// cssURLRE finds the images a style sheet loads.
var cssURLRE = regexp.MustCompile(`url\(\s*["']?([^"')]*)["']?\s*\)`)

// idRE finds the element ids a link fragment can point at.
var idRE = regexp.MustCompile(` id="([^"]*)"`)

// contentTypes is what examples/site/README.md promises for the extensions the site uses.
var contentTypes = map[string]string{
	".html": "text/html; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".svg":  "image/svg+xml; charset=utf-8",
	".db":   "application/vnd.sqlite3",
	".bf":   "text/plain; charset=utf-8",
	".ws":   "text/plain; charset=utf-8",
	".wsa":  "text/plain; charset=utf-8",
	"/":     "text/html; charset=utf-8",
}

// TestSiteCrawl follows every local link of the demo site from the
// top page, and every image the style sheet loads, as served by the real
// server, and checks the status and the Content-Type of each. Every file
// of examples/site/www must be reached, and the fragment of every link
// must name an id on the page it links to.
func TestSiteCrawl(t *testing.T) {
	www := siteDir + "/www"
	var files []string
	err := filepath.WalkDir(www, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		if _, err := os.ReadFile(p); err != nil { // for the test cache
			return err
		}
		rel, _ := filepath.Rel(www, p)
		files = append(files, "/"+filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s := startSite(t, "")
	visitor := s.newVisitor()

	seen := map[string]bool{"/": true}
	queue := []string{"/"}
	ids := map[string]map[string]bool{} // page -> ids on it
	type fragLink struct{ from, page, frag string }
	var frags []fragLink
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		r := s.do("GET", p, visitor, "")
		if r.status != 200 {
			t.Errorf("GET %s: status %d", p, r.status)
			continue
		}
		ext := path.Ext(p)
		if strings.HasSuffix(p, "/") {
			ext = "/"
		}
		want, ok := contentTypes[ext]
		if !ok {
			t.Errorf("GET %s: no expected Content-Type for %q", p, ext)
		} else if got := r.header.Get("Content-Type"); got != want {
			t.Errorf("GET %s: Content-Type %q, want %q", p, got, want)
		}
		var links *regexp.Regexp
		linksToRepo := false
		switch {
		case strings.HasPrefix(r.header.Get("Content-Type"), "text/html"):
			links = linkRE
			ids[p] = map[string]bool{}
			for _, m := range idRE.FindAllStringSubmatch(r.body, -1) {
				ids[p][m[1]] = true
			}
		case strings.HasPrefix(r.header.Get("Content-Type"), "text/css"):
			links = cssURLRE
		default:
			continue
		}
		for _, m := range links.FindAllStringSubmatch(r.body, -1) {
			u, err := url.Parse(m[1])
			if err != nil {
				t.Errorf("%s: bad link %q", p, m[1])
				continue
			}
			if u.Scheme == "data" {
				continue // an image inside the style sheet
			}
			if m[1] == demo.RepoURL && strings.HasPrefix(m[0], "href=") {
				linksToRepo = true
				continue // the one link that leaves the site
			}
			if u.Scheme != "" || u.Host != "" {
				t.Errorf("%s: external link %q (the site has no external assets)", p, m[1])
				continue
			}
			target := u.Path
			if target == "" { // a fragment of the same page
				target = p
			} else if !strings.HasPrefix(target, "/") {
				target = path.Join(path.Dir(p), target)
			}
			if u.Fragment != "" {
				frags = append(frags, fragLink{p, target, u.Fragment})
			}
			if strings.HasPrefix(m[0], "action=") {
				continue // a POST route of a form
			}
			if !seen[target] {
				seen[target] = true
				queue = append(queue, target)
			}
		}
		if links == linkRE && !linksToRepo {
			t.Errorf("%s: no link to %s", p, demo.RepoURL)
		}
	}
	for _, f := range files {
		page := f
		if strings.HasSuffix(f, "/index.html") {
			page = strings.TrimSuffix(f, "index.html")
		}
		if !seen[f] && !seen[page] {
			t.Errorf("%s is not linked from any page", f)
		}
	}
	for _, f := range frags {
		if !ids[f.page][f.frag] {
			t.Errorf("%s links to %s#%s, which has no such id", f.from, f.page, f.frag)
		}
	}
	if !seen["/todo/"] {
		t.Error("the site does not link the TODO demo")
	}
	t.Logf("%d URLs, %d files", len(seen), len(files))
}
