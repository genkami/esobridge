//go:build unix

package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/genkami/llm-lab/esobridge/internal/e2e"
)

// End-to-end tests of the site server (examples/site/site.bf): the real
// runtime and interpreter as child processes, real HTTP, and the real
// sqlite3 command as the oracle for the database files the guest reads and
// writes.

const siteDir = examples + "/site"

// siteServer is a running site server with its data directory.
type siteServer struct {
	t      *testing.T
	addr   string
	data   string
	cmd    *exec.Cmd
	out    *e2e.LockedBuffer
	errOut *e2e.LockedBuffer
}

// startSite starts the server on a free port. data may be an existing
// directory; "" creates an empty one.
func startSite(t *testing.T, data string) *siteServer {
	t.Helper()
	return startSiteWWW(t, data, siteDir+"/www")
}

// startSiteWWW is startSite with another directory of static files.
func startSiteWWW(t *testing.T, data, www string) *siteServer {
	t.Helper()
	if data == "" {
		data = t.TempDir()
	}
	// The child processes read these files, which go test cannot see: read
	// them here too, so a changed program or page does not leave a cached
	// passing result.
	for _, f := range []string{siteDir + "/site.bf", siteDir + "/template/empty.db", siteDir + "/www/index.html", siteDir + "/www/style.css"} {
		if _, err := os.ReadFile(f); err != nil {
			t.Fatal(err)
		}
	}
	addr := freeAddr(t)
	s := &siteServer{t: t, addr: addr, data: data, out: &e2e.LockedBuffer{}, errOut: &e2e.LockedBuffer{}}
	s.cmd = exec.Command(bin.esobridge, "run",
		"--dir", www+":/www:ro",
		"--dir", siteDir+"/template:/template:ro",
		"--dir", data+":/data",
		"--allow-listen", addr, "--arg", addr, "--",
		bin.brainfuck, "run", siteDir+"/site.bf")
	s.cmd.Stdout = s.out
	s.cmd.Stderr = s.errOut
	if err := s.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.cmd.Process.Kill(); s.cmd.Wait() })
	for i := 0; ; i++ {
		c, err := net.Dial("tcp", addr)
		if err == nil {
			c.Close()
			// The probe connection is a request of its own: let the
			// server see the end of it before the test starts.
			time.Sleep(20 * time.Millisecond)
			return s
		}
		if i == 500 {
			t.Fatalf("server did not start: %v; stderr: %s", err, s.errOut.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// stop sends SIGTERM and waits for the runtime.
func (s *siteServer) stop() {
	s.t.Helper()
	s.cmd.Process.Signal(syscall.SIGTERM)
	done := make(chan error, 1)
	go func() { done <- s.cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		s.t.Fatal("server did not stop")
	}
}

type siteResponse struct {
	status int
	header http.Header
	body   string
}

// raw sends the bytes as they are and reads the response.
func (s *siteServer) raw(request string) siteResponse {
	s.t.Helper()
	conn, err := net.DialTimeout("tcp", s.addr, 5*time.Second)
	if err != nil {
		s.t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := io.WriteString(conn, request); err != nil {
		s.t.Fatal(err)
	}
	method, _, _ := strings.Cut(request, " ")
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: method})
	if err != nil {
		s.t.Fatalf("%q: %v", request, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		s.t.Fatalf("%q: reading the body: %v", request, err)
	}
	return siteResponse{resp.StatusCode, resp.Header, string(body)}
}

// do sends a request with the visitor cookie (if any) and a form body.
func (s *siteServer) do(method, path, visitor, body string) siteResponse {
	s.t.Helper()
	req := method + " " + path + " HTTP/1.1\r\nHost: test\r\n"
	if visitor != "" {
		req += "Cookie: visitor=" + visitor + "\r\n"
	}
	if method == "POST" {
		req += fmt.Sprintf("Content-Type: application/x-www-form-urlencoded\r\nContent-Length: %d\r\n", len(body))
	}
	return s.raw(req + "\r\n" + body)
}

var visitorCookie = regexp.MustCompile(`^visitor=([0-9a-f]{32}); Path=/todo; Max-Age=604800; HttpOnly; SameSite=Lax$`)

// newVisitor requests the list without a cookie and returns the id from
// Set-Cookie, checking the attributes.
func (s *siteServer) newVisitor() string {
	s.t.Helper()
	r := s.do("GET", "/todo/", "", "")
	if r.status != 200 {
		s.t.Fatalf("GET /todo/: status %d", r.status)
	}
	m := visitorCookie.FindStringSubmatch(r.header.Get("Set-Cookie"))
	if m == nil {
		s.t.Fatalf("Set-Cookie = %q", r.header.Get("Set-Cookie"))
	}
	return m[1]
}

func (s *siteServer) dbPath(visitor string) string { return filepath.Join(s.data, visitor+".db") }

// post sends a form to a mutating route and expects the redirect.
func (s *siteServer) post(visitor, route, body string) {
	s.t.Helper()
	r := s.do("POST", "/todo/"+route, visitor, body)
	if r.status != 303 || r.header.Get("Location") != "/todo/" {
		s.t.Fatalf("POST /todo/%s %q: status %d, Location %q", route, body, r.status, r.header.Get("Location"))
	}
}

// sqlite3 runs the real command on a copy of the database and returns its
// output, so that the oracle can never change the file under test.
func sqlite3(t *testing.T, db string, sql string) string {
	t.Helper()
	path, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Fatalf("the sqlite3 command is required: %v", err)
	}
	data, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	cp := filepath.Join(t.TempDir(), "copy.db")
	if err := os.WriteFile(cp, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return sqlite3Run(t, path, cp, sql)
}

// sqlite3Edit runs sqlite3 on the file itself (to build or change samples).
func sqlite3Edit(t *testing.T, db string, sql string) string {
	t.Helper()
	path, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Fatalf("the sqlite3 command is required: %v", err)
	}
	return sqlite3Run(t, path, db, sql)
}

func sqlite3Run(t *testing.T, path, db, sql string) string {
	t.Helper()
	cmd := exec.Command(path, db, sql)
	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		t.Fatalf("sqlite3 %q: %v: %s%s", sql, err, out.String(), errOut.String())
	}
	return out.String()
}

// checkDB compares the table with want (sqlite3's default output, one
// "id|title|completed" per line) and requires an integrity check of ok.
func checkDB(t *testing.T, db, want string) {
	t.Helper()
	got := sqlite3(t, db, "SELECT id, title, completed FROM todos ORDER BY id;")
	if got != want {
		t.Fatalf("table of %s:\ngot:\n%swant:\n%s", filepath.Base(db), got, want)
	}
	if got := sqlite3(t, db, "PRAGMA integrity_check;"); got != "ok\n" {
		t.Fatalf("integrity_check of %s: %s", filepath.Base(db), got)
	}
}

// newDB copies the template to /data/<id>.db with a made-up visitor id.
func newDB(t *testing.T, dir, id string) string {
	t.Helper()
	data, err := os.ReadFile(siteDir + "/template/empty.db")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, id+".db")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const (
	idA = "0123456789abcdef0123456789abcdef"
	idB = "fedcba9876543210fedcba9876543210"
)

// listed returns the titles shown on the page, in order, as HTML text, and
// whether each is marked done.
var itemRE = regexp.MustCompile(`<li( class="done")?><form [^>]*><input type="hidden" name="id" value="(\d+)">.*?<span class="title">(.*?)</span>`)

func listItems(t *testing.T, body string) (items []string) {
	t.Helper()
	for _, m := range itemRE.FindAllStringSubmatch(body, -1) {
		state := "todo"
		if m[1] != "" {
			state = "done"
		}
		items = append(items, m[2]+":"+state+":"+m[3])
	}
	return items
}

func TestSiteTemplate(t *testing.T) {
	db := siteDir + "/template/empty.db"
	if got := sqlite3(t, db, ".schema"); !strings.Contains(got, "CREATE TABLE todos (id INTEGER PRIMARY KEY, title TEXT NOT NULL, completed INTEGER NOT NULL);") {
		t.Fatalf("schema: %s", got)
	}
	checkDB(t, db, "")
	if st, err := os.Stat(db); err != nil || st.Size() != 8192 {
		t.Fatalf("size: %v %v", st, err)
	}
}

func TestSiteStatic(t *testing.T) {
	s := startSite(t, "")
	index, err := os.ReadFile(siteDir + "/www/index.html")
	if err != nil {
		t.Fatal(err)
	}
	style, err := os.ReadFile(siteDir + "/www/style.css")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name, req string
		status    int
		ctype     string
		body      []byte
	}{
		{"index", "GET / HTTP/1.1\r\nHost: t\r\n\r\n", 200, "text/html; charset=utf-8", index},
		{"index.html", "GET /index.html HTTP/1.0\r\n\r\n", 200, "text/html; charset=utf-8", index},
		{"css", "GET /style.css HTTP/1.1\r\nHost: t\r\n\r\n", 200, "text/css; charset=utf-8", style},
		{"query ignored", "GET /style.css?v=1&x=%00 HTTP/1.1\r\nHost: t\r\n\r\n", 200, "text/css; charset=utf-8", style},
		{"missing", "GET /nothing.html HTTP/1.1\r\n\r\n", 404, "text/html; charset=utf-8", nil},
		{"directory without slash", "GET /sub HTTP/1.1\r\n\r\n", 404, "text/html; charset=utf-8", nil},
		{"dotdot", "GET /../data/x HTTP/1.1\r\n\r\n", 404, "text/html; charset=utf-8", nil},
		{"dotdot inside", "GET /a/../style.css HTTP/1.1\r\n\r\n", 404, "text/html; charset=utf-8", nil},
		{"dotdot to data", "GET /x/../../data/" + idA + ".db HTTP/1.1\r\n\r\n", 404, "text/html; charset=utf-8", nil},
		{"data is not mounted", "GET /data/" + idA + ".db HTTP/1.1\r\n\r\n", 404, "text/html; charset=utf-8", nil},
		{"template is not served", "GET /template/empty.db HTTP/1.1\r\n\r\n", 404, "text/html; charset=utf-8", nil},
		{"no leading slash", "GET style.css HTTP/1.1\r\n\r\n", 404, "text/html; charset=utf-8", nil},
		{"todo", "GET /todo HTTP/1.1\r\n\r\n", 404, "text/html; charset=utf-8", nil},
		{"todo/add by GET", "GET /todo/add HTTP/1.1\r\n\r\n", 404, "text/html; charset=utf-8", nil},
		{"todo prefix", "GET /todox HTTP/1.1\r\n\r\n", 404, "text/html; charset=utf-8", nil},
		{"long path", "GET /" + strings.Repeat("a", 300) + " HTTP/1.1\r\n\r\n", 404, "text/html; charset=utf-8", nil},
		{"path of 255 bytes", "GET /" + strings.Repeat("a", 254) + " HTTP/1.1\r\n\r\n", 404, "text/html; charset=utf-8", nil},
		{"PUT", "PUT / HTTP/1.1\r\n\r\n", 405, "text/html; charset=utf-8", nil},
		{"DELETE", "DELETE /style.css HTTP/1.1\r\n\r\n", 405, "text/html; charset=utf-8", nil},
		{"POST elsewhere", "POST /style.css HTTP/1.1\r\nContent-Length: 0\r\n\r\n", 405, "text/html; charset=utf-8", nil},
		{"POST /todo/", "POST /todo/ HTTP/1.1\r\nContent-Length: 0\r\n\r\n", 405, "text/html; charset=utf-8", nil},
		// Paths a byte away from a route are no route.
		{"POST past a route", "POST /todo/addx HTTP/1.1\r\nContent-Length: 0\r\n\r\n", 405, "text/html; charset=utf-8", nil},
		{"POST short of a route", "POST /todo/delet HTTP/1.1\r\nContent-Length: 0\r\n\r\n", 405, "text/html; charset=utf-8", nil},
		{"POST one byte off a route", "POST /todo/toggla HTTP/1.1\r\nContent-Length: 0\r\n\r\n", 405, "text/html; charset=utf-8", nil},
		{"POST a route with a slash", "POST /todo/toggle/ HTTP/1.1\r\nContent-Length: 0\r\n\r\n", 405, "text/html; charset=utf-8", nil},
		{"POST without the slash", "POST /todoadd HTTP/1.1\r\nContent-Length: 0\r\n\r\n", 405, "text/html; charset=utf-8", nil},
		{"lowercase method", "get / HTTP/1.1\r\n\r\n", 405, "text/html; charset=utf-8", nil},
		{"GETX", "GETX / HTTP/1.1\r\n\r\n", 405, "text/html; charset=utf-8", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := s.raw(c.req)
			if r.status != c.status {
				t.Fatalf("status %d, want %d; body %q", r.status, c.status, r.body)
			}
			if got := r.header.Get("Content-Type"); got != c.ctype {
				t.Fatalf("Content-Type %q, want %q", got, c.ctype)
			}
			if c.body != nil && r.body != string(c.body) {
				t.Fatalf("body %q", r.body)
			}
			if c.body == nil && !strings.Contains(r.body, fmt.Sprint(c.status)) {
				t.Fatalf("body does not explain the status: %q", r.body)
			}
			if r.header.Get("Content-Length") != fmt.Sprint(len(r.body)) {
				t.Fatalf("Content-Length %q for a body of %d bytes", r.header.Get("Content-Length"), len(r.body))
			}
		})
	}

	t.Run("HEAD", func(t *testing.T) {
		r := s.raw("HEAD /style.css HTTP/1.1\r\n\r\n")
		if r.status != 200 || r.body != "" || r.header.Get("Content-Length") != fmt.Sprint(len(style)) ||
			r.header.Get("Content-Type") != "text/css; charset=utf-8" {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("405 names the allowed methods", func(t *testing.T) {
		if got := s.raw("PUT / HTTP/1.1\r\n\r\n").header.Get("Allow"); got != "GET, HEAD, POST" {
			t.Fatalf("Allow = %q", got)
		}
	})
	s.stop()
	// Every request leaves one line on standard output.
	for _, want := range []string{"GET / 200\n", "GET /style.css 200\n", "GET /nothing.html 404\n", "PUT / 405\n", "HEAD /style.css 200\n", "GET /todo 404\n"} {
		if !strings.Contains(s.out.String(), want) {
			t.Errorf("access log lacks %q:\n%s", want, s.out.String())
		}
	}
}

func TestSiteStaticFiles(t *testing.T) {
	www := t.TempDir()
	files := map[string][]byte{
		"empty.txt":        {},
		"big.bin":          bytes.Repeat([]byte("0123456789abcdef"), 20000), // 320000 bytes: several reads
		"exact.json":       bytes.Repeat([]byte{0, 255}, 32767+1),           // 65536 bytes
		"pic.png":          {0x89, 'P', 'N', 'G', 0, 1, 2},
		"a.b.svg":          []byte("<svg/>"),
		"noext":            []byte("x"),
		"UPPER.HTML":       []byte("<p>upper"),
		"dot.":             []byte("d"),
		"sub/index.html":   []byte("<h1>sub</h1>\n"),
		"sub/readme.md":    []byte("# md\n"),
		"sub/x.go":         []byte("package x\n"),
		"sub/y.bf":         []byte("+."),
		"sub/z.ws":         []byte("   "),
		"sub/w.wsa":        []byte("push 1"),
		"sub/v.js":         []byte("1"),
		"sub/u.txt":        []byte("u"),
		"sub/t.unknownext": []byte("t"),
		"sub/with.dots/f":  []byte("f"),
	}
	for name, data := range files {
		p := filepath.Join(www, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := startSiteWWW(t, "", www)
	types := map[string]string{
		"/empty.txt":        "text/plain; charset=utf-8",
		"/big.bin":          "application/octet-stream",
		"/exact.json":       "application/json; charset=utf-8",
		"/pic.png":          "image/png",
		"/a.b.svg":          "image/svg+xml; charset=utf-8",
		"/noext":            "application/octet-stream",
		"/UPPER.HTML":       "application/octet-stream",
		"/dot.":             "application/octet-stream",
		"/sub/":             "text/html; charset=utf-8",
		"/sub/readme.md":    "text/markdown; charset=utf-8",
		"/sub/x.go":         "text/plain; charset=utf-8",
		"/sub/y.bf":         "text/plain; charset=utf-8",
		"/sub/z.ws":         "text/plain; charset=utf-8",
		"/sub/w.wsa":        "text/plain; charset=utf-8",
		"/sub/v.js":         "text/javascript; charset=utf-8",
		"/sub/u.txt":        "text/plain; charset=utf-8",
		"/sub/t.unknownext": "application/octet-stream",
		"/sub/with.dots/f":  "application/octet-stream",
	}
	for path, ctype := range types {
		t.Run(path, func(t *testing.T) {
			name := strings.TrimPrefix(path, "/")
			if strings.HasSuffix(path, "/") {
				name += "index.html"
			}
			want := files[name]
			for _, method := range []string{"GET", "HEAD"} {
				r := s.raw(method + " " + path + " HTTP/1.1\r\n\r\n")
				if r.status != 200 || r.header.Get("Content-Type") != ctype || r.header.Get("Content-Length") != fmt.Sprint(len(want)) {
					t.Fatalf("%s: status %d, type %q, length %q", method, r.status, r.header.Get("Content-Type"), r.header.Get("Content-Length"))
				}
				if method == "GET" && r.body != string(want) {
					t.Fatalf("body differs (%d bytes, want %d)", len(r.body), len(want))
				}
				if method == "HEAD" && r.body != "" {
					t.Fatalf("HEAD body %q", r.body)
				}
			}
		})
	}
	// A new visitor needs no files of its own: the server keeps working
	// for the next request after each of the above.
	if r := s.raw("GET /empty.txt HTTP/1.1\r\n\r\n"); r.status != 200 || r.body != "" {
		t.Fatalf("%+v", r)
	}
}

func TestSiteNewVisitor(t *testing.T) {
	s := startSite(t, "")
	template, err := os.ReadFile(siteDir + "/template/empty.db")
	if err != nil {
		t.Fatal(err)
	}

	id := s.newVisitor()
	got, err := os.ReadFile(s.dbPath(id))
	if err != nil || !bytes.Equal(got, template) {
		t.Fatalf("the new database is not a copy of the template (%v)", err)
	}
	checkDB(t, s.dbPath(id), "")
	// With the cookie the same database comes back and no cookie is set.
	r := s.do("GET", "/todo/", id, "")
	if r.status != 200 || r.header.Get("Set-Cookie") != "" || len(listItems(t, r.body)) != 0 || !strings.Contains(r.body, "No items yet.") {
		t.Fatalf("%+v", r)
	}
	for _, h := range []string{"Content-Type", "Cache-Control"} {
		if r.header.Get(h) == "" {
			t.Errorf("no %s", h)
		}
	}
	if entries, _ := os.ReadDir(s.data); len(entries) != 1 {
		t.Fatalf("data directory: %v", entries)
	}

	// Cookies that do not name a database are not trusted: a new id is made.
	bad := map[string]string{
		"short":        strings.Repeat("a", 31),
		"long":         strings.Repeat("a", 33),
		"uppercase":    strings.ToUpper(idA),
		"not hex":      strings.Repeat("g", 32),
		"traversal":    "../" + strings.Repeat("a", 29),
		"slash":        strings.Repeat("a", 31) + "/",
		"unknown id":   idA,
		"trailing dot": id + ".",
		"empty":        "",
	}
	seen := map[string]bool{id: true}
	for name, v := range bad {
		t.Run(name, func(t *testing.T) {
			r := s.do("GET", "/todo/", v, "")
			m := visitorCookie.FindStringSubmatch(r.header.Get("Set-Cookie"))
			if r.status != 200 || m == nil || seen[m[1]] || m[1] == v {
				t.Fatalf("status %d, Set-Cookie %q", r.status, r.header.Get("Set-Cookie"))
			}
			seen[m[1]] = true
			checkDB(t, s.dbPath(m[1]), "")
		})
	}
	// Several cookies: the first valid visitor wins, other cookies are skipped.
	r = s.raw("GET /todo/ HTTP/1.1\r\nCookie: theme=dark; visitor=" + id + "; other=1\r\n\r\n")
	if r.status != 200 || r.header.Get("Set-Cookie") != "" {
		t.Fatalf("%+v", r)
	}
	r = s.raw("GET /todo/ HTTP/1.1\r\ncookie: a=b\r\ncoOkIe: visitor=" + id + "\r\n\r\n")
	if r.status != 200 || r.header.Get("Set-Cookie") != "" {
		t.Fatalf("lower-case header names: %+v", r)
	}
	// HEAD does the same checks and issues the cookie, without a body.
	r = s.do("HEAD", "/todo/", "", "")
	if r.status != 200 || r.body != "" || visitorCookie.FindStringSubmatch(r.header.Get("Set-Cookie")) == nil {
		t.Fatalf("HEAD: %+v", r)
	}
	// A POST without a database changes nothing and makes no visitor.
	before, _ := os.ReadDir(s.data)
	for _, c := range []string{"", idB, "nonsense"} {
		r := s.do("POST", "/todo/add", c, "title=x")
		if r.status != 303 || r.header.Get("Location") != "/todo/" || r.header.Get("Set-Cookie") != "" {
			t.Fatalf("cookie %q: %+v", c, r)
		}
	}
	if after, _ := os.ReadDir(s.data); len(after) != len(before) {
		t.Fatalf("a POST without a database created files: %v", after)
	}
}

func TestSiteTodoOperations(t *testing.T) {
	s := startSite(t, "")
	id := s.newVisitor()
	db := s.dbPath(id)

	s.post(id, "add", "title=buy+milk")
	checkDB(t, db, "1|buy milk|0\n")
	s.post(id, "add", "title=%E6%97%A5%E6%9C%AC%E8%AA%9E%E3%81%AE%E3%82%BF%E3%82%A4%E3%83%88%E3%83%AB") // 日本語のタイトル
	checkDB(t, db, "1|buy milk|0\n2|日本語のタイトル|0\n")
	s.post(id, "add", "title=%3Cb%3E%26%22%27+x%2By%25%3D&other=1")
	checkDB(t, db, "1|buy milk|0\n2|日本語のタイトル|0\n3|<b>&\"' x+y%=|0\n")
	// Raw UTF-8 and upper/lower-case hexadecimal.
	s.post(id, "add", "extra=1&title=ÿ%c3%A9&title=second")
	checkDB(t, db, "1|buy milk|0\n2|日本語のタイトル|0\n3|<b>&\"' x+y%=|0\n4|ÿé|0\n")

	s.post(id, "toggle", "id=2")
	checkDB(t, db, "1|buy milk|0\n2|日本語のタイトル|1\n3|<b>&\"' x+y%=|0\n4|ÿé|0\n")
	s.post(id, "toggle", "id=2")
	s.post(id, "toggle", "id=3&x=y")
	s.post(id, "toggle", "id=004")
	checkDB(t, db, "1|buy milk|0\n2|日本語のタイトル|0\n3|<b>&\"' x+y%=|1\n4|ÿé|1\n")

	// The list shows what the file holds, with the title escaped.
	r := s.do("GET", "/todo/", id, "")
	want := []string{
		"1:todo:buy milk",
		"2:todo:日本語のタイトル",
		`3:done:&lt;b&gt;&amp;&quot;&#39; x+y%=`,
		"4:done:ÿé",
	}
	if got := listItems(t, r.body); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("list:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if strings.Contains(r.body, "<b>") {
		t.Fatal("a title was not escaped")
	}
	// HEAD sends the same headers and no body.
	h := s.do("HEAD", "/todo/", id, "")
	if h.status != 200 || h.body != "" || h.header.Get("Content-Type") != r.header.Get("Content-Type") {
		t.Fatalf("%+v", h)
	}

	s.post(id, "delete", "id=2")
	checkDB(t, db, "1|buy milk|0\n3|<b>&\"' x+y%=|1\n4|ÿé|1\n")
	// A new item gets the largest id + 1, also after a delete at the end.
	s.post(id, "delete", "id=4")
	s.post(id, "add", "title=again")
	checkDB(t, db, "1|buy milk|0\n3|<b>&\"' x+y%=|1\n4|again|0\n")
	s.post(id, "delete", "id=1")
	s.post(id, "delete", "id=3")
	s.post(id, "delete", "id=4")
	checkDB(t, db, "")
	s.post(id, "add", "title=from+empty")
	checkDB(t, db, "1|from empty|0\n")

	// An id that is not there changes nothing: not even the change counter.
	before, _ := os.ReadFile(db)
	s.post(id, "toggle", "id=77")
	s.post(id, "delete", "id=16383")
	if after, _ := os.ReadFile(db); !bytes.Equal(before, after) {
		t.Fatal("the file changed although no item has that id")
	}
	if entries, _ := os.ReadDir(s.data); len(entries) != 1 {
		t.Fatalf("a temporary file is left behind: %v", entries)
	}

	// sqlite3 can write to the file the guest wrote, and the guest reads
	// what sqlite3 wrote.
	sqlite3Edit(t, db, "INSERT INTO todos(title, completed) VALUES ('by sqlite3', 1); UPDATE todos SET title = 'renamed' WHERE id = 1;")
	checkDB(t, db, "1|renamed|0\n2|by sqlite3|1\n")
	s.post(id, "add", "title=after+sqlite3")
	checkDB(t, db, "1|renamed|0\n2|by sqlite3|1\n3|after sqlite3|0\n")

	// The change counter grows by one for each change, in both places.
	data, _ := os.ReadFile(db)
	c := func(off int) uint32 {
		return uint32(data[off])<<24 | uint32(data[off+1])<<16 | uint32(data[off+2])<<8 | uint32(data[off+3])
	}
	if c(24) != c(92) || c(24) == 0 {
		t.Fatalf("change counter %d, version-valid-for %d", c(24), c(92))
	}
	s.post(id, "toggle", "id=1")
	data2, _ := os.ReadFile(db)
	if got := uint32(data2[27]) - uint32(data[27]); got != 1 || data2[95] != data2[27] {
		t.Fatalf("change counter did not grow by one: %v -> %v", data[24:28], data2[24:28])
	}
}

// TestSiteDownload fetches the visitor's own database from /todo/todo.db:
// the bytes of the file on disk, which the real sqlite3 reads. Without a
// valid cookie and database the request goes back to /todo/ and makes no
// visitor.
func TestSiteDownload(t *testing.T) {
	s := startSite(t, "")
	v := s.newVisitor()
	s.post(v, "add", "title=Buy+milk")
	s.post(v, "add", "title=Read+site.bf")
	s.post(v, "toggle", "id=1")
	onDisk, err := os.ReadFile(s.dbPath(v))
	if err != nil {
		t.Fatal(err)
	}

	for _, method := range []string{"GET", "HEAD"} {
		r := s.do(method, "/todo/todo.db", v, "")
		if r.status != 200 {
			t.Fatalf("%s: status %d; body %q", method, r.status, r.body)
		}
		for name, want := range map[string]string{
			"Content-Type":   "application/vnd.sqlite3",
			"Content-Length": fmt.Sprint(len(onDisk)),
			"Cache-Control":  "no-store",
			"Set-Cookie":     "",
		} {
			if got := r.header.Get(name); got != want {
				t.Errorf("%s: %s %q, want %q", method, name, got, want)
			}
		}
		want := string(onDisk)
		if method == "HEAD" {
			want = ""
		}
		if r.body != want {
			t.Fatalf("%s: body of %d bytes, want %d", method, len(r.body), len(want))
		}
	}
	got := filepath.Join(t.TempDir(), "todo.db")
	if err := os.WriteFile(got, []byte(s.do("GET", "/todo/todo.db", v, "").body), 0o644); err != nil {
		t.Fatal(err)
	}
	checkDB(t, got, "1|Buy milk|1\n2|Read site.bf|0\n")

	// No visitor, an invalid one, one without a database: back to the list,
	// and nothing is made.
	snap := takeSnapshot(t, s.data)
	for _, c := range []struct{ name, method, visitor string }{
		{"no cookie", "GET", ""},
		{"no cookie, HEAD", "HEAD", ""},
		{"invalid cookie", "GET", "not-a-visitor"},
		{"no database", "GET", idB},
	} {
		r := s.do(c.method, "/todo/todo.db", c.visitor, "")
		if r.status != 303 || r.header.Get("Location") != "/todo/" || r.header.Get("Set-Cookie") != "" || r.body != "" {
			t.Fatalf("%s: status %d, Location %q, Set-Cookie %q, body %q", c.name, r.status, r.header.Get("Location"), r.header.Get("Set-Cookie"), r.body)
		}
	}
	snap.same(t, s.data)
	if r := s.do("POST", "/todo/todo.db", v, ""); r.status != 405 {
		t.Fatalf("POST: status %d", r.status)
	}
	// Only a regular file is a database.
	if err := os.Mkdir(s.dbPath(idA), 0o755); err != nil {
		t.Fatal(err)
	}
	if r := s.do("GET", "/todo/todo.db", idA, ""); r.status != 303 {
		t.Fatalf("a directory: status %d", r.status)
	}

	s.stop()
	wantLog := "GET /todo/ 200\nPOST /todo/add 303\nPOST /todo/add 303\nPOST /todo/toggle 303\n" +
		"GET /todo/todo.db 200\nHEAD /todo/todo.db 200\nGET /todo/todo.db 200\n" +
		"GET /todo/todo.db 303\nHEAD /todo/todo.db 303\nGET /todo/todo.db 303\nGET /todo/todo.db 303\n" +
		"POST /todo/todo.db 405\nGET /todo/todo.db 303\n"
	if got := s.out.String(); got != wantLog {
		t.Fatalf("access log:\n%s\nwant:\n%s", got, wantLog)
	}
}

// sample is a database built with sqlite3 from the template.
type sample struct {
	name string
	sql  string
	// reserve0 patches the reserved-bytes field (byte 20) to zero: a file
	// as upstream SQLite writes it, whereas the sqlite3 of some platforms
	// reserves 12 bytes at the end of every page.
	reserve0 bool
	// list is the page the guest must show: "id:state:title" in HTML form.
	list []string
	// table is what sqlite3 reads after the guest rewrote the file with
	// its first item toggled: type-1 values come back as 0 or 1.
	toggled string
}

func (smp sample) build(t *testing.T, dir, id string) string {
	t.Helper()
	db := newDB(t, dir, id)
	sqlite3Edit(t, db, smp.sql)
	if smp.reserve0 {
		data, err := os.ReadFile(db)
		if err != nil {
			t.Fatal(err)
		}
		if data[20] == 0 {
			t.Skip("this sqlite3 does not reserve bytes")
		}
		// The 12 bytes become free space inside both pages: count them as
		// fragments there, as SQLite does for bytes that no cell and no
		// freeblock covers.
		reserved := data[20]
		data[20] = 0
		data[100+7] += reserved
		data[4096+7] += reserved
		if err := os.WriteFile(db, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if got := sqlite3(t, db, "PRAGMA integrity_check;"); got != "ok\n" {
			t.Fatalf("the patched sample is not a valid database: %s", got)
		}
	}
	return db
}

func titleOf(n int, c byte) string { return strings.Repeat(string(c), n) }

func TestSiteReadsSQLiteFiles(t *testing.T) {
	many := "INSERT INTO todos(title, completed) VALUES "
	var rows []string
	for i := 1; i <= 8; i++ {
		rows = append(rows, fmt.Sprintf("('item %d', %d)", i, i%2))
	}
	many += strings.Join(rows, ",") + ";"
	long := func(n int) string { return "'" + strings.Repeat("é", n/2) + strings.Repeat("x", n%2) + "'" }

	samples := []sample{
		{
			name: "plain",
			sql:  "INSERT INTO todos(title, completed) VALUES ('a', 0), ('b', 1), ('c', 0);",
			list: []string{"1:todo:a", "2:done:b", "3:todo:c"},
		},
		{
			name: "deleted and updated rows leave freeblocks",
			sql: many + "DELETE FROM todos WHERE id IN (2, 5); UPDATE todos SET title = 'a much longer title than before' WHERE id = 3;" +
				"UPDATE todos SET title = 'x' WHERE id = 4; UPDATE todos SET completed = 1 - completed WHERE id = 8;",
			list: []string{"1:done:item 1", "3:done:a much longer title than before", "4:todo:x", "6:todo:item 6", "7:done:item 7", "8:done:item 8"},
		},
		{
			name: "completed as a one-byte integer",
			sql:  "INSERT INTO todos(title, completed) VALUES ('two', 2), ('zero', 0), ('big', 127), ('one', 1);",
			list: []string{"1:done:two", "2:todo:zero", "3:done:big", "4:done:one"},
		},
		{
			name:     "without reserved bytes",
			sql:      many,
			reserve0: true,
			list:     []string{"1:done:item 1", "2:todo:item 2", "3:done:item 3", "4:todo:item 4", "5:done:item 5", "6:todo:item 6", "7:done:item 7", "8:todo:item 8"},
		},
		{
			name: "two-byte rowids and lengths",
			sql: "INSERT INTO todos(id, title, completed) VALUES (1, 'one', 0), (127, 'r127', 1), (128, 'r128', 0), (300, " + long(58) + ", 1), (16383, 'last', 0);" +
				"INSERT INTO todos(id, title, completed) VALUES (200, " + long(57) + ", 0);",
			list: []string{"1:todo:one", "127:done:r127", "128:todo:r128", "200:todo:" + strings.Repeat("é", 28) + "x", "300:done:" + strings.Repeat("é", 29), "16383:todo:last"},
		},
		{
			name: "long titles",
			sql: "INSERT INTO todos(title, completed) VALUES (" + long(120) + ", 0), (" + long(126) + ", 1), (" + long(127) + ", 0), (" + long(128) + ", 1)," +
				"('" + titleOf(500, 'k') + "', 0), ('" + titleOf(1000, 'm') + "', 1), ('" + titleOf(255, 'n') + "', 0), ('" + titleOf(256, 'o') + "', 1);",
			list: []string{
				"1:todo:" + strings.Repeat("é", 60), "2:done:" + strings.Repeat("é", 63), "3:todo:" + strings.Repeat("é", 63) + "x",
				"4:done:" + strings.Repeat("é", 64), "5:todo:" + titleOf(500, 'k'), "6:done:" + titleOf(1000, 'm'),
				"7:todo:" + titleOf(255, 'n'), "8:done:" + titleOf(256, 'o'),
			},
		},
		{
			name:     "long titles without reserved bytes",
			sql:      "INSERT INTO todos(title, completed) VALUES ('" + titleOf(1500, 'p') + "', 0), ('" + titleOf(1300, 'q') + "', 1), ('s', 0);",
			reserve0: true,
			list:     []string{"1:todo:" + titleOf(1500, 'p'), "2:done:" + titleOf(1300, 'q'), "3:todo:s"},
		},
		{
			name: "the characters of the escapes",
			sql:  `INSERT INTO todos(title, completed) VALUES ('<script>alert("x")</script>', 0), ('a&b', 1), ('''', 0), ('&amp;', 0);`,
			list: []string{"1:todo:&lt;script&gt;alert(&quot;x&quot;)&lt;/script&gt;", "2:done:a&amp;b", "3:todo:&#39;", "4:todo:&amp;amp;"},
		},
		{
			name: "empty after deleting everything",
			sql:  "INSERT INTO todos(title, completed) VALUES ('a', 0); DELETE FROM todos;",
			list: nil,
		},
	}
	for _, smp := range samples {
		t.Run(smp.name, func(t *testing.T) {
			dir := t.TempDir()
			db := smp.build(t, dir, idA)
			original := sqlite3(t, db, "SELECT id, title, completed FROM todos ORDER BY id;")
			s := startSite(t, dir)
			r := s.do("GET", "/todo/", idA, "")
			if r.status != 200 {
				t.Fatalf("status %d: %s", r.status, r.body)
			}
			if got := listItems(t, r.body); strings.Join(got, "\n") != strings.Join(smp.list, "\n") {
				t.Fatalf("list:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(smp.list, "\n"))
			}
			// Reading changes nothing.
			if after := sqlite3(t, db, "SELECT id, title, completed FROM todos ORDER BY id;"); after != original {
				t.Fatalf("table changed by a GET")
			}
			// Every operation rewrites the page and keeps what sqlite3 sees equal to the model.
			model := parseTable(t, original)
			for i := 0; i < len(model) && i < 3; i++ {
				m := model[i]
				s.post(idA, "toggle", fmt.Sprintf("id=%d", m.id))
				model[i].done = !m.done
				checkDB(t, db, formatTable(model))
			}
			if len(model) > 0 {
				mid := len(model) / 2
				s.post(idA, "delete", fmt.Sprintf("id=%d", model[mid].id))
				model = append(model[:mid:mid], model[mid+1:]...)
				checkDB(t, db, formatTable(model))
			}
			maxID := 0
			for _, m := range model {
				maxID = max(maxID, m.id)
			}
			if maxID < 16383 && len(model) < 20 {
				s.post(idA, "add", "title=added")
				model = append(model, row{maxID + 1, "added", false})
				checkDB(t, db, formatTable(model))
			}
			// The rewritten file is read back.
			r = s.do("GET", "/todo/", idA, "")
			var want []string
			for _, m := range model {
				state := "todo"
				if m.done {
					state = "done"
				}
				want = append(want, fmt.Sprintf("%d:%s:%s", m.id, state, htmlEscape(m.title)))
			}
			if got := listItems(t, r.body); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("list after the changes:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

type row struct {
	id    int
	title string
	done  bool
}

func parseTable(t *testing.T, out string) (rows []row) {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		var id, done int
		// Titles of the samples contain no "|" and no newline.
		first := strings.Index(line, "|")
		last := strings.LastIndex(line, "|")
		fmt.Sscan(line[:first], &id)
		fmt.Sscan(line[last+1:], &done)
		rows = append(rows, row{id, line[first+1 : last], done != 0})
	}
	return rows
}

func formatTable(rows []row) string {
	var b strings.Builder
	for _, r := range rows {
		done := 0
		if r.done {
			done = 1
		}
		fmt.Fprintf(&b, "%d|%s|%d\n", r.id, r.title, done)
	}
	return b.String()
}

func htmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;").Replace(s)
}

// snapshot is the content of every file of a directory.
type snapshot map[string][]byte

func takeSnapshot(t *testing.T, dir string) snapshot {
	t.Helper()
	snap := snapshot{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		snap[e.Name()] = data
	}
	return snap
}

// same fails the test if a file was changed, added or removed since the
// snapshot: the original must survive every error, and no temporary file
// may be left behind.
func (snap snapshot) same(t *testing.T, dir string) {
	t.Helper()
	now := takeSnapshot(t, dir)
	for name, data := range now {
		if old, ok := snap[name]; !ok {
			t.Fatalf("new file %s", name)
		} else if !bytes.Equal(old, data) {
			t.Fatalf("%s changed", name)
		}
	}
	for name := range snap {
		if _, ok := now[name]; !ok {
			t.Fatalf("%s disappeared", name)
		}
	}
}

func TestSiteLimits(t *testing.T) {
	values := func(n int) string {
		var rows []string
		for i := 1; i <= n; i++ {
			rows = append(rows, fmt.Sprintf("('item %d', 0)", i))
		}
		return "INSERT INTO todos(title, completed) VALUES " + strings.Join(rows, ",") + ";"
	}
	big := titleOf(1330, 'z')

	t.Run("twenty items are the most", func(t *testing.T) {
		dir := t.TempDir()
		db := newDB(t, dir, idA)
		sqlite3Edit(t, db, values(19))
		s := startSite(t, dir)
		s.post(idA, "add", "title=the+twentieth")
		if got := sqlite3(t, db, "SELECT count(*) FROM todos;"); got != "20\n" {
			t.Fatalf("count %s", got)
		}
		before := takeSnapshot(t, dir)
		r := s.do("POST", "/todo/add", idA, "title=one+too+many")
		if r.status != 507 || !strings.Contains(r.body, "507") {
			t.Fatalf("status %d", r.status)
		}
		before.same(t, dir)
		// Toggling and deleting still work, and then there is room again.
		s.post(idA, "delete", "id=3")
		s.post(idA, "add", "title=fits+again")
		if got := sqlite3(t, db, "SELECT count(*), max(id) FROM todos;"); got != "20|21\n" {
			t.Fatalf("count %s", got)
		}
		checkDB(t, db, sqlite3(t, db, "SELECT id, title, completed FROM todos ORDER BY id;"))
	})
	t.Run("a list longer than twenty from sqlite3 can be read and changed", func(t *testing.T) {
		dir := t.TempDir()
		db := newDB(t, dir, idA)
		sqlite3Edit(t, db, values(30))
		s := startSite(t, dir)
		r := s.do("GET", "/todo/", idA, "")
		if got := len(listItems(t, r.body)); got != 30 {
			t.Fatalf("%d items listed", got)
		}
		s.post(idA, "toggle", "id=30")
		s.post(idA, "delete", "id=1")
		if got := sqlite3(t, db, "SELECT count(*), sum(completed) FROM todos;"); got != "29|1\n" {
			t.Fatalf("%s", got)
		}
		before := takeSnapshot(t, dir)
		if r := s.do("POST", "/todo/add", idA, "title=x"); r.status != 507 {
			t.Fatalf("status %d", r.status)
		}
		before.same(t, dir)
	})
	t.Run("the last rowid", func(t *testing.T) {
		dir := t.TempDir()
		db := newDB(t, dir, idA)
		sqlite3Edit(t, db, "INSERT INTO todos(id, title, completed) VALUES (16383, 'last', 0);")
		s := startSite(t, dir)
		before := takeSnapshot(t, dir)
		if r := s.do("POST", "/todo/add", idA, "title=x"); r.status != 507 {
			t.Fatalf("status %d", r.status)
		}
		before.same(t, dir)
		s.post(idA, "toggle", "id=16383")
		checkDB(t, db, "16383|last|1\n")
	})
	t.Run("the page is full", func(t *testing.T) {
		for _, reserve0 := range []bool{false, true} {
			t.Run(fmt.Sprint("reserve0=", reserve0), func(t *testing.T) {
				dir := t.TempDir()
				smp := sample{sql: fmt.Sprintf("INSERT INTO todos(title, completed) VALUES ('%s', 0), ('%s', 1), ('%s', 0);", big, big, big), reserve0: reserve0}
				db := smp.build(t, dir, idA)
				s := startSite(t, dir)
				// 3 cells of 1338 bytes and their pointers leave 68 bytes (4096)
				// or 56 bytes (4084), and a new item of 52 bytes needs 60.
				before := takeSnapshot(t, dir)
				r := s.do("POST", "/todo/add", idA, "title="+titleOf(52, 'n'))
				if reserve0 {
					if r.status != 303 {
						t.Fatalf("status %d: with 4096 usable bytes the item fits", r.status)
					}
					checkDB(t, db, fmt.Sprintf("1|%s|0\n2|%s|1\n3|%s|0\n4|%s|0\n", big, big, big, titleOf(52, 'n')))
					return
				}
				if r.status != 507 {
					t.Fatalf("status %d: with 4084 usable bytes the item does not fit", r.status)
				}
				before.same(t, dir)
				// A shorter one fits, and so does toggling.
				s.post(idA, "add", "title=short")
				s.post(idA, "toggle", "id=1")
				checkDB(t, db, fmt.Sprintf("1|%s|1\n2|%s|1\n3|%s|0\n4|short|0\n", big, big, big))
			})
		}
	})
}

func TestSiteUnsupportedFiles(t *testing.T) {
	type fix func(t *testing.T, db string)
	sql := func(q string) fix { return func(t *testing.T, db string) { sqlite3Edit(t, db, q) } }
	patch := func(f func(d []byte) []byte) fix {
		return func(t *testing.T, db string) {
			d, err := os.ReadFile(db)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(db, f(d), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	seed := "INSERT INTO todos(title, completed) VALUES ('a', 0), ('b', 1), ('c', 0);"
	cases := map[string]fix{
		"write-ahead log": func(t *testing.T, db string) { sqlite3Edit(t, db, "PRAGMA journal_mode=WAL;"+seed) },
		"page size 1024": func(t *testing.T, db string) {
			os.Remove(db)
			sqlite3Edit(t, db, "PRAGMA page_size=1024; CREATE TABLE todos (id INTEGER PRIMARY KEY, title TEXT NOT NULL, completed INTEGER NOT NULL);"+seed)
		},
		"utf-16": func(t *testing.T, db string) {
			os.Remove(db)
			sqlite3Edit(t, db, "PRAGMA encoding='UTF-16le'; CREATE TABLE todos (id INTEGER PRIMARY KEY, title TEXT NOT NULL, completed INTEGER NOT NULL);"+seed)
		},
		"three pages":         sql(seed + "INSERT INTO todos(title, completed) VALUES ('" + titleOf(3000, 'x') + "', 0), ('" + titleOf(3000, 'y') + "', 0);"),
		"overflow page":       sql(seed + "INSERT INTO todos(title, completed) VALUES ('" + titleOf(6000, 'x') + "', 0);"),
		"an index":            sql(seed + "CREATE INDEX t ON todos(title);"),
		"two pages, interior": sql("INSERT INTO todos(title, completed) VALUES " + strings.TrimSuffix(strings.Repeat("('"+titleOf(100, 'q')+"', 0),", 60), ",") + ";"),
		"no primary key": func(t *testing.T, db string) {
			os.Remove(db)
			sqlite3Edit(t, db, "PRAGMA page_size=4096; CREATE TABLE todos (id INTEGER, title TEXT NOT NULL, completed INTEGER NOT NULL); INSERT INTO todos VALUES (1, 'a', 0), (2, 'b', 0);")
		},
		"title is a blob": sql(seed + "INSERT INTO todos(title, completed) VALUES (x'0102', 0);"),
		"completed is null": func(t *testing.T, db string) {
			os.Remove(db)
			sqlite3Edit(t, db, "PRAGMA page_size=4096; CREATE TABLE todos (id INTEGER PRIMARY KEY, title TEXT, completed INTEGER); INSERT INTO todos VALUES (1, 'a', NULL);")
		},
		"completed is real": func(t *testing.T, db string) {
			os.Remove(db)
			sqlite3Edit(t, db, "PRAGMA page_size=4096; CREATE TABLE todos (id INTEGER PRIMARY KEY, title TEXT, completed REAL); INSERT INTO todos VALUES (1, 'a', 1.5);")
		},
		"completed is large": sql(seed + "INSERT INTO todos(title, completed) VALUES ('big', 100000);"),
		"completed is text": func(t *testing.T, db string) {
			os.Remove(db)
			sqlite3Edit(t, db, "PRAGMA page_size=4096; CREATE TABLE todos (id INTEGER PRIMARY KEY, title TEXT, completed); INSERT INTO todos VALUES (1, 'a', 'yes');")
		},
		"extra column": func(t *testing.T, db string) {
			os.Remove(db)
			sqlite3Edit(t, db, "PRAGMA page_size=4096; CREATE TABLE todos (id INTEGER PRIMARY KEY, title TEXT, completed INTEGER, note TEXT); INSERT INTO todos VALUES (1, 'a', 0, 'n');")
		},
		"bad magic":            patch(func(d []byte) []byte { d[0] = 'X'; return d }),
		"bad last magic byte":  patch(func(d []byte) []byte { d[15] = 1; return d }),
		"page size 8192":       patch(func(d []byte) []byte { d[16], d[17] = 0x20, 0; return d }),
		"write version 2":      patch(func(d []byte) []byte { d[18] = 2; return d }),
		"read version 2":       patch(func(d []byte) []byte { d[19] = 2; return d }),
		"encoding 2":           patch(func(d []byte) []byte { d[59] = 2; return d }),
		"encoding high byte":   patch(func(d []byte) []byte { d[56] = 1; return d }),
		"too short":            patch(func(d []byte) []byte { return d[:8191] }),
		"too long":             patch(func(d []byte) []byte { return append(d, 0) }),
		"empty file":           patch(func(d []byte) []byte { return nil }),
		"page type":            patch(func(d []byte) []byte { d[4096] = 0x05; return d }),
		"too many cells":       patch(func(d []byte) []byte { d[4099], d[4100] = 0x08, 0x00; return d }),
		"pointer into page 1":  patch(func(d []byte) []byte { d[4096+8], d[4096+9] = 0, 0x10; return d }),
		"pointer past the end": patch(func(d []byte) []byte { d[4096+8], d[4096+9] = 0x0f, 0xff; return d }),
		"pointer out of range": patch(func(d []byte) []byte { d[4096+8], d[4096+9] = 0xff, 0xff; return d }),
		"rowids out of order": patch(func(d []byte) []byte {
			d[4096+8], d[4096+9], d[4096+10], d[4096+11] = d[4096+10], d[4096+11], d[4096+8], d[4096+9]
			return d
		}),
		"rowid repeated": patch(func(d []byte) []byte {
			d[4096+10], d[4096+11] = d[4096+8], d[4096+9]
			return d
		}),
		"cell count larger than the pointers": patch(func(d []byte) []byte { d[4100] = 20; return d }),
	}
	for name, f := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			db := newDB(t, dir, idA)
			sqlite3Edit(t, db, seed)
			f(t, db)
			s := startSite(t, dir)
			before := takeSnapshot(t, dir)
			for _, c := range []struct{ method, path, body string }{
				{"GET", "/todo/", ""}, {"HEAD", "/todo/", ""},
				{"POST", "/todo/add", "title=x"}, {"POST", "/todo/toggle", "id=1"}, {"POST", "/todo/delete", "id=1"},
			} {
				r := s.do(c.method, c.path, idA, c.body)
				if r.status != 500 {
					t.Fatalf("%s %s: status %d", c.method, c.path, r.status)
				}
				if c.method != "HEAD" && !strings.Contains(r.body, "500") {
					t.Fatalf("body %q", r.body)
				}
				before.same(t, dir)
			}
			// The server goes on.
			if r := s.raw("GET /style.css HTTP/1.1\r\n\r\n"); r.status != 200 {
				t.Fatalf("status %d after the errors", r.status)
			}
		})
	}
}

func TestSiteForms(t *testing.T) {
	dir := t.TempDir()
	db := newDB(t, dir, idA)
	sqlite3Edit(t, db, "INSERT INTO todos(title, completed) VALUES ('a', 0), ('b', 1);")
	s := startSite(t, dir)
	before := takeSnapshot(t, dir)

	post := func(route, headers, body string) siteResponse {
		return s.raw("POST /todo/" + route + " HTTP/1.1\r\nHost: t\r\nCookie: visitor=" + idA + "\r\n" + headers + "\r\n" + body)
	}
	cl := func(body string) string { return fmt.Sprintf("Content-Length: %d\r\n", len(body)) }

	// Each of these is refused with the status, and changes nothing.
	refused := []struct {
		name, route, headers, body string
		status                     int
	}{
		{"empty title", "add", cl("title="), "title=", 400},
		{"no title", "add", cl("x=1"), "x=1", 400},
		{"no body", "add", "", "", 400},
		{"no content-length", "add", "", "title=x", 400},
		{"blank body", "add", cl(""), "", 400},
		{"title of 121 bytes", "add", cl("title=" + titleOf(121, 'a')), "title=" + titleOf(121, 'a'), 400},
		{"title of 121 bytes by escapes", "add", cl("title=" + strings.Repeat("%61", 121)), "title=" + strings.Repeat("%61", 121), 400},
		{"control byte", "add", cl("title=a%0Ab"), "title=a%0Ab", 400},
		{"NUL", "add", cl("title=a%00b"), "title=a%00b", 400},
		{"raw control byte", "add", cl("title=a\tb"), "title=a\tb", 400},
		{"percent without digits", "add", cl("title=a%"), "title=a%", 400},
		{"percent with one digit", "add", cl("title=a%4"), "title=a%4", 400},
		{"percent with a non-digit", "add", cl("title=a%4g"), "title=a%4g", 400},
		{"percent in the middle", "add", cl("title=a%zzb"), "title=a%zzb", 400},
		{"not a number", "add", "Content-Length: abc\r\n", "title=x", 400},
		{"negative length", "add", "Content-Length: -1\r\n", "title=x", 400},
		{"empty length", "add", "Content-Length:\r\n", "title=x", 400},
		{"length with a unit", "add", "Content-Length: 7 bytes\r\n", "title=x", 400},
		{"too large by one", "add", "Content-Length: 1025\r\n", "", 413},
		{"far too large", "add", "Content-Length: 999999999999999999999\r\n", "", 413},
		{"too large for toggle", "toggle", "Content-Length: 5000\r\n", "", 413},
		{"id zero", "toggle", cl("id=0"), "id=0", 400},
		{"id too large", "toggle", cl("id=16384"), "id=16384", 400},
		{"id far too large", "delete", cl("id=99999999999999999999"), "id=99999999999999999999", 400},
		{"id with letters", "toggle", cl("id=1x"), "id=1x", 400},
		{"id with a sign", "delete", cl("id=-1"), "id=-1", 400},
		{"id empty", "delete", cl("id="), "id=", 400},
		{"no id", "delete", cl("title=1"), "title=1", 400},
		{"id by the wrong name", "toggle", cl("ID=1"), "ID=1", 400},
		{"id with an escape that is not a digit", "toggle", cl("id=%41"), "id=%41", 400},
		{"short body", "add", "Content-Length: 50\r\n", "title=x", 400},
		{"short body of an id", "delete", "Content-Length: 5\r\n", "id=1", 400},
	}
	for _, c := range refused {
		t.Run(c.name, func(t *testing.T) {
			var r siteResponse
			if c.name == "short body" || c.name == "short body of an id" {
				// The client ends the request early: the server must not wait
				// for the missing bytes.
				r = shortRequest(t, s, "POST /todo/"+c.route+" HTTP/1.1\r\nHost: t\r\nCookie: visitor="+idA+"\r\n"+c.headers+"\r\n"+c.body)
			} else {
				r = post(c.route, c.headers, c.body)
			}
			if r.status != c.status {
				t.Fatalf("status %d, want %d", r.status, c.status)
			}
			before.same(t, dir)
		})
	}

	// Accepted, in different spellings.
	ok := []struct{ route, body string }{
		{"add", "title=" + titleOf(120, 'a')},
		{"add", "title=" + strings.Repeat("%61", 120)},
		{"add", "title=%20%7e"},
		{"add", "title=a&title="},
		{"add", "x=%zz&title=a"}, // another field is not decoded
		{"toggle", "id=%31"},
		{"toggle", "id=1&id=zzz"},
		{"toggle", "id=0001"},
		{"toggle", "x=%&id=1"},
		{"delete", "id=16383"},
		{"toggle", "id=1&pad=" + strings.Repeat("p", 1000)},
	}
	for _, c := range ok {
		r := post(c.route, cl(c.body), c.body)
		if r.status != 303 || r.header.Get("Location") != "/todo/" {
			t.Fatalf("%s %q: status %d", c.route, c.body, r.status)
		}
	}
	// A body of exactly 1024 bytes is the largest accepted.
	exact := "title=x&pad=" + strings.Repeat("p", 1024-len("title=x&pad="))
	if r := post("add", cl(exact), exact); r.status != 303 {
		t.Fatalf("body of 1024 bytes: status %d", r.status)
	}
	checkDB(t, db, "1|a|1\n2|b|1\n"+
		"3|"+titleOf(120, 'a')+"|0\n4|"+titleOf(120, 'a')+"|0\n5| ~|0\n6|a|0\n7|a|0\n8|x|0\n")
}

// TestSiteCheckOrder: 413, then 400, then the missing visitor (303), then
// the state of the file (500), then the count (507).
func TestSiteCheckOrder(t *testing.T) {
	dir := t.TempDir()
	db := newDB(t, dir, idA)
	sqlite3Edit(t, db, "INSERT INTO todos(title, completed) VALUES ('a', 0);")
	broken := newDB(t, dir, idB)
	d, _ := os.ReadFile(broken)
	d[0] = 'X'
	os.WriteFile(broken, d, 0o644)
	s := startSite(t, dir)
	send := func(visitor, route, headers, body string) int {
		cookie := ""
		if visitor != "" {
			cookie = "Cookie: visitor=" + visitor + "\r\n"
		}
		return s.raw("POST /todo/" + route + " HTTP/1.1\r\n" + cookie + headers + "\r\n" + body).status
	}
	cl := func(b string) string { return fmt.Sprintf("Content-Length: %d\r\n", len(b)) }
	for name, c := range map[string]struct {
		got, want int
	}{
		"413 before the missing cookie":                    {send("", "add", "Content-Length: 2000\r\n", ""), 413},
		"413 before a broken file":                         {send(idB, "add", "Content-Length: 2000\r\n", ""), 413},
		"400 before the missing cookie":                    {send("", "add", cl("title="), "title="), 400},
		"400 before a broken file":                         {send(idB, "toggle", cl("id=0"), "id=0"), 400},
		"303 without a cookie":                             {send("", "add", cl("title=x"), "title=x"), 303},
		"500 for a broken file":                            {send(idB, "add", cl("title=x"), "title=x"), 500},
		"303 for an id that is not there before the count": {send(idA, "toggle", cl("id=9"), "id=9"), 303},
	} {
		if c.got != c.want {
			t.Errorf("%s: status %d, want %d", name, c.got, c.want)
		}
	}
}

// shortRequest sends the request, ends the sending side, and reads the answer.
func shortRequest(t *testing.T, s *siteServer, request string) siteResponse {
	t.Helper()
	conn, err := net.DialTimeout("tcp", s.addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(conn, request)
	conn.(*net.TCPConn).CloseWrite()
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: "POST"})
	if err != nil {
		t.Fatalf("%v: a request that ended early must be answered at once", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return siteResponse{resp.StatusCode, resp.Header, string(body)}
}

func TestSiteSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	s := startSite(t, dir)
	id := s.newVisitor()
	s.post(id, "add", "title=kept")
	s.post(id, "toggle", "id=1")
	s.stop()

	s = startSite(t, dir)
	r := s.do("GET", "/todo/", id, "")
	if got := listItems(t, r.body); len(got) != 1 || got[0] != "1:done:kept" || r.header.Get("Set-Cookie") != "" {
		t.Fatalf("%v, Set-Cookie %q", got, r.header.Get("Set-Cookie"))
	}
	s.post(id, "add", "title=second")
	checkDB(t, s.dbPath(id), "1|kept|1\n2|second|0\n")
}

func TestSiteVisitorsAreSeparate(t *testing.T) {
	s := startSite(t, "")
	a, b := s.newVisitor(), s.newVisitor()
	if a == b {
		t.Fatal("two visitors got the same id")
	}
	s.post(a, "add", "title=mine")
	s.post(b, "add", "title=yours")
	s.post(b, "add", "title=yours+too")
	checkDB(t, s.dbPath(a), "1|mine|0\n")
	checkDB(t, s.dbPath(b), "1|yours|0\n2|yours too|0\n")
	if items := listItems(t, s.do("GET", "/todo/", a, "").body); len(items) != 1 {
		t.Fatalf("%v", items)
	}
	// Deleting in one does not touch the other.
	s.post(a, "delete", "id=1")
	checkDB(t, s.dbPath(a), "")
	checkDB(t, s.dbPath(b), "1|yours|0\n2|yours too|0\n")
}

func TestSiteSweepsOldDatabases(t *testing.T) {
	dir := t.TempDir()
	day := 24 * time.Hour
	now := time.Now()
	mk := func(name string, age time.Duration) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	at := func(name string, when time.Time) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, when, when); err != nil {
			t.Fatal(err)
		}
	}
	old := []string{"old8d.db", "old30d.db", "old7d1h.db", "stale.tmp", "no-extension", strings.Repeat("n", 200) + ".db"}
	mk("old8d.db", 8*day)
	mk("old30d.db", 30*day)
	mk("old7d1h.db", 7*day+time.Hour)
	mk("stale.tmp", 9*day)
	mk("no-extension", 8*day)
	mk(old[5], 8*day)
	at("epoch.db", time.Unix(0, 0))
	at("year1999.db", time.Date(1999, 1, 1, 0, 0, 0, 0, time.UTC))
	at("year1960.db", time.Date(1960, 1, 1, 0, 0, 0, 0, time.UTC))
	old = append(old, "epoch.db", "year1999.db", "year1960.db")
	keep := []string{"new1m.db", "new1d.db", "new6d23h.db"}
	mk("new1m.db", time.Minute)
	mk("new1d.db", day)
	mk("new6d23h.db", 6*day+23*time.Hour)
	at("future.db", now.Add(400*day))
	at("year2100.db", time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC))
	keep = append(keep, "future.db", "year2100.db")
	// A directory is not a regular file: it stays, however old.
	if err := os.Mkdir(filepath.Join(dir, "olddir"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(filepath.Join(dir, "olddir"), now.Add(-30*day), now.Add(-30*day))
	keep = append(keep, "olddir")

	s := startSite(t, dir)
	// Requests that do not make a visitor sweep nothing.
	s.raw("GET /style.css HTTP/1.1\r\n\r\n")
	s.do("POST", "/todo/add", "", "title=x")
	for _, name := range old {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s was removed before a visitor was made", name)
		}
	}
	id := s.newVisitor()
	for _, name := range old {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			t.Errorf("%s is older than seven days and was not removed", name)
		}
	}
	for _, name := range append(keep, id+".db") {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s was removed: %v", name, err)
		}
	}
}

func TestSiteAccessLog(t *testing.T) {
	s := startSite(t, "")
	s.raw("GET /style.css?a=b HTTP/1.1\r\n\r\n")
	s.raw("HEAD / HTTP/1.1\r\n\r\n")
	s.raw("PATCH /x HTTP/1.1\r\n\r\n")
	s.raw("ABCDEFGHIJKL /x HTTP/1.1\r\n\r\n")
	s.raw("GET /" + strings.Repeat("a", 300) + " HTTP/1.1\r\n\r\n")
	s.raw("POST /todo/add HTTP/1.1\r\nContent-Length: 4\r\n\r\ntitl")
	// A connection that sends nothing is not a request: no answer, no line.
	c, err := net.Dial("tcp", s.addr)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	s.raw("GET / HTTP/1.1\r\n\r\n")
	s.stop()
	want := "GET /style.css 200\nHEAD / 200\nPATCH /x 405\nABCDEFGH /x 405\n" +
		"GET /" + strings.Repeat("a", 254) + " 404\nPOST /todo/add 400\nGET / 200\n"
	if got := s.out.String(); got != want {
		t.Fatalf("access log:\n%s\nwant:\n%s", got, want)
	}
}

func TestSiteSlowAndLargeRequests(t *testing.T) {
	s := startSite(t, "")
	id := s.newVisitor()

	t.Run("one byte at a time", func(t *testing.T) {
		req := "POST /todo/add HTTP/1.1\r\nHost: t\r\nCookie: visitor=" + id + "\r\nContent-Length: 10\r\n\r\ntitle=slow"
		conn, err := net.Dial("tcp", s.addr)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(20 * time.Second))
		for i := 0; i < len(req); i++ {
			io.WriteString(conn, req[i:i+1])
			time.Sleep(time.Millisecond)
		}
		resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: "POST"})
		if err != nil || resp.StatusCode != 303 {
			t.Fatalf("%v %v", resp, err)
		}
		checkDB(t, s.dbPath(id), "1|slow|0\n")
	})
	t.Run("many and long headers", func(t *testing.T) {
		var h strings.Builder
		for i := 0; i < 300; i++ {
			fmt.Fprintf(&h, "X-Header-%d: %s\r\n", i, strings.Repeat("v", 100))
		}
		h.WriteString("Cookie: visitor=" + id + "\r\n")
		for i := 0; i < 20; i++ {
			fmt.Fprintf(&h, "Content-Type-%d: %s\r\n", i, strings.Repeat("c", 500))
		}
		body := "title=late"
		r := s.raw("POST /todo/add HTTP/1.1\r\n" + h.String() + fmt.Sprintf("Content-Length: %d\r\n", len(body)) + "\r\n" + body)
		if r.status != 303 {
			t.Fatalf("status %d", r.status)
		}
		checkDB(t, s.dbPath(id), "1|slow|0\n2|late|0\n")
	})
	t.Run("headers that look like the ones that matter", func(t *testing.T) {
		for _, h := range []string{"Content-Length-X: 5\r\n", "X-Content-Length: 5\r\n", "Cookies: visitor=" + idB + "\r\n", "Content-Lengt: 5\r\n", "Cookie2: x\r\n"} {
			r := s.raw("POST /todo/add HTTP/1.1\r\nCookie: visitor=" + id + "\r\n" + h + "Content-Length: 7\r\n\r\ntitle=x")
			if r.status != 303 {
				t.Fatalf("%q: status %d", h, r.status)
			}
		}
	})
	t.Run("bare line feeds", func(t *testing.T) {
		r := s.raw("GET /todo/ HTTP/1.0\nCookie: visitor=" + id + "\n\n")
		if r.status != 200 || len(listItems(t, r.body)) == 0 {
			t.Fatalf("status %d", r.status)
		}
	})
	t.Run("a request line without a version", func(t *testing.T) {
		if r := s.raw("GET /style.css\r\n\r\n"); r.status != 200 {
			t.Fatalf("status %d", r.status)
		}
	})
	t.Run("a connection that sends nothing and closes", func(t *testing.T) {
		c, err := net.Dial("tcp", s.addr)
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
		if r := s.raw("GET /style.css HTTP/1.1\r\n\r\n"); r.status != 200 {
			t.Fatalf("status %d", r.status)
		}
	})
	t.Run("a connection that closes in the middle of a request", func(t *testing.T) {
		for _, partial := range []string{"GE", "GET /sty", "GET /style.css HTTP/1.1\r\nCook", "POST /todo/add HTTP/1.1\r\nContent-Length: 5\r\n"} {
			c, err := net.Dial("tcp", s.addr)
			if err != nil {
				t.Fatal(err)
			}
			io.WriteString(c, partial)
			c.Close()
		}
		if r := s.raw("GET /style.css HTTP/1.1\r\n\r\n"); r.status != 200 {
			t.Fatalf("status %d", r.status)
		}
	})
}

// A data directory that cannot be written: creating a visitor, a temporary
// file or the rename fails, and the answer is 500 with the original intact.
func TestSiteWriteFailures(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permissions do not apply to root")
	}
	dir := t.TempDir()
	db := newDB(t, dir, idA)
	sqlite3Edit(t, db, "INSERT INTO todos(title, completed) VALUES ('a', 0);")
	s := startSite(t, dir)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o755)
	before := takeSnapshot(t, dir)
	for _, c := range []struct{ route, body string }{{"add", "title=x"}, {"toggle", "id=1"}, {"delete", "id=1"}} {
		if r := s.do("POST", "/todo/"+c.route, idA, c.body); r.status != 500 {
			t.Fatalf("%s: status %d", c.route, r.status)
		}
		before.same(t, dir)
	}
	// Reading still works, and a new visitor cannot be made.
	if r := s.do("GET", "/todo/", idA, ""); r.status != 200 || len(listItems(t, r.body)) != 1 {
		t.Fatalf("status %d", r.status)
	}
	if r := s.do("GET", "/todo/", "", ""); r.status != 500 || r.header.Get("Set-Cookie") != "" {
		t.Fatalf("a new visitor: status %d, Set-Cookie %q", r.status, r.header.Get("Set-Cookie"))
	}
	before.same(t, dir)
	os.Chmod(dir, 0o755)
	s.post(idA, "add", "title=works+again")
	checkDB(t, db, "1|a|0\n2|works again|0\n")
}

// The runtime's host package builds on every operating system Go targets,
// including those without select(2), where sessions fall back to the plain
// response writer.
func TestSiteHostBuildsOnOtherSystems(t *testing.T) {
	for _, goos := range []string{"windows", "freebsd", "linux", "darwin"} {
		cmd := exec.Command("go", "build", "../../host/")
		cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH=amd64", "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("GOOS=%s: %v\n%s", goos, err, out)
		}
	}
}

// A request cut off by the 10-second timeout ends at the read that timed
// out: the connection is closed without an answer and without a log line,
// and the server does not wait for another 10 seconds. Each case has a
// server of its own so that the cases wait out their timeouts together.
func TestSiteCutOffRequests(t *testing.T) {
	for _, c := range []struct{ name, partial string }{
		{"request line", "GET /ind"},
		{"headers", "GET / HTTP/1.0\r\nX-A: b"},
		{"body", "POST /todo/add HTTP/1.0\r\nCookie: visitor=" + idA + "\r\nContent-Length: 100\r\n\r\ntitle=abc"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			db := newDB(t, dir, idA)
			s := startSite(t, dir)
			conn, err := net.Dial("tcp", s.addr)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(30 * time.Second))
			start := time.Now()
			io.WriteString(conn, c.partial)
			got, err := io.ReadAll(conn)
			took := time.Since(start)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 0 {
				t.Errorf("a request cut off by the timeout was answered: %.60q", got)
			}
			if took < 9*time.Second || took > 14*time.Second {
				t.Errorf("closed after %v, want the 10 s timeout", took)
			}
			checkDB(t, db, "")
			s.stop()
			if got := s.out.String(); got != "" {
				t.Fatalf("access log: %q, want nothing", got)
			}
		})
	}
}

// A zero byte is part of the request, not its end: in the request line or
// a header it makes the request a 400, and in a body field that no route
// reads it is ignored like any other byte.
func TestSiteZeroBytes(t *testing.T) {
	s := startSite(t, "")
	id := s.newVisitor()
	for _, req := range []string{
		"GET /todo/\x00x HTTP/1.1\r\nCookie: visitor=" + id + "\r\n\r\n",
		"GET /style.css\x00.html HTTP/1.1\r\n\r\n",
		"GET /\x00 HTTP/1.1\r\n\r\n",
		"GE\x00T / HTTP/1.1\r\n\r\n",
		"GET / HTTP/1.1\x00\r\n\r\n",
		"GET / HTTP/1.1\r\nX-A: a\x00b\r\n\r\n",
		"GET / HTTP/1.1\r\nCookie: visitor=" + id + "\x00\r\n\r\n",
		"POST /todo/add HTTP/1.1\r\nCookie: visitor=" + id + "\r\nContent-Length: 7\x00\r\n\r\ntitle=x",
	} {
		if r := s.raw(req); r.status != 400 {
			t.Errorf("%q: status %d, want 400", req, r.status)
		}
	}
	checkDB(t, s.dbPath(id), "")
	if r := s.do("POST", "/todo/add", id, "title=kept&x=\x00"); r.status != 303 {
		t.Fatalf("a zero byte in an ignored field: status %d", r.status)
	}
	if r := s.do("POST", "/todo/add", id, "title=a\x00b"); r.status != 400 {
		t.Fatalf("a zero byte in the title: status %d", r.status)
	}
	checkDB(t, s.dbPath(id), "1|kept|0\n")
}

// A method must be a token. Anything else, a line feed in particular, is a
// 400 and is logged as <invalid>, so that it cannot forge log lines.
func TestSiteInvalidMethods(t *testing.T) {
	s := startSite(t, "")
	for _, req := range []string{
		"GET\nFAKE /x 200\nA /y HTTP/1.0\r\n\r\n",
		"G\rET /x HTTP/1.0\r\n\r\n",
		"ABCDEFGHI\nJ /x HTTP/1.0\r\n\r\n",
		"GE(T /x HTTP/1.0\r\n\r\n",
		"G\x7fT /x HTTP/1.0\r\n\r\n",
		"G\xc3\xa9T /x HTTP/1.0\r\n\r\n",
		" /x HTTP/1.0\r\n\r\n",
	} {
		if r := s.raw(req); r.status != 400 {
			t.Errorf("%q: status %d, want 400", req, r.status)
		}
	}
	// Unknown methods that are tokens are still a 405.
	if r := s.raw("M-SEARCH!~ /x HTTP/1.0\r\n\r\n"); r.status != 405 {
		t.Errorf("a token method: status %d, want 405", r.status)
	}
	s.stop()
	want := strings.Repeat("<invalid> /x 400\n", 7) + "M-SEARCH /x 405\n"
	if got := s.out.String(); got != want {
		t.Fatalf("access log:\n%q\nwant:\n%q", got, want)
	}
}

// /data holds at most 1024 entries for new visitors: when that many stay
// after the sweep, a new visitor gets a 503 and nothing is created. Old
// files that the sweep removes do not count, and visitors who have a
// database are served as before.
func TestSiteVisitorLimit(t *testing.T) {
	dir := t.TempDir()
	db := newDB(t, dir, idA)
	sqlite3Edit(t, db, "INSERT INTO todos(title, completed) VALUES ('a', 0);")
	old := time.Now().Add(-8 * 24 * time.Hour)
	for i := 0; i < 1022; i++ {
		p := filepath.Join(dir, fmt.Sprintf("%032x.db", i+1))
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Old enough to be swept: these never count.
	for i := 0; i < 300; i++ {
		p := filepath.Join(dir, fmt.Sprintf("old%d.db", i))
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(p, old, old)
	}
	count := func() int {
		t.Helper()
		ents, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		return len(ents)
	}
	s := startSite(t, dir)
	// 1023 entries stay after the sweep: one more visitor fits.
	id := s.newVisitor()
	if n := count(); n != 1024 {
		t.Fatalf("%d entries after the first new visitor, want 1024", n)
	}
	for _, method := range []string{"GET", "HEAD"} {
		r := s.do(method, "/todo/", "", "")
		if r.status != 503 || r.header.Get("Set-Cookie") != "" {
			t.Fatalf("%s at the limit: status %d, Set-Cookie %q", method, r.status, r.header.Get("Set-Cookie"))
		}
		if method == "GET" && !strings.Contains(r.body, "1024") {
			t.Fatalf("the 503 page does not explain the limit: %s", r.body)
		}
		if n := count(); n != 1024 {
			t.Fatalf("%s at the limit: %d entries, want 1024", method, n)
		}
	}
	// Existing visitors are not affected.
	if r := s.do("GET", "/todo/", idA, ""); r.status != 200 || len(listItems(t, r.body)) != 1 {
		t.Fatalf("an existing visitor at the limit: status %d", r.status)
	}
	s.post(id, "add", "title=b")
	checkDB(t, s.dbPath(id), "1|b|0\n")
	// A visitor that goes away makes room again.
	if err := os.Remove(filepath.Join(dir, fmt.Sprintf("%032x.db", 1))); err != nil {
		t.Fatal(err)
	}
	s.newVisitor()
	s.stop()
	if got := s.out.String(); !strings.Contains(got, "GET /todo/ 503\nHEAD /todo/ 503\n") {
		t.Fatalf("access log:\n%s", got)
	}
}
