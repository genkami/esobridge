// Package e2e contains test helpers that run a guest against a real host,
// in-process but connected through operating system pipes exactly like a
// child process would be, and a conformance suite for the demo HTTP
// servers.
package e2e

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"math/rand"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/genkami/llm-lab/esobridge/host"
)

// Guest is a guest program: it speaks the protocol on the given streams
// and returns when it is done.
type Guest func(stdin io.Reader, stdout io.Writer) error

// Session is a running guest and its host.
type Session struct {
	cancel context.CancelFunc
	done   chan struct{}

	// Valid after Wait.
	Result   host.Result
	ServeErr error
	GuestErr error
}

// Start runs guest under a host configured by cfg. The session is stopped
// when the test ends.
func Start(t testing.TB, cfg host.Config, guest Guest) *Session {
	t.Helper()
	h, err := host.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	reqR, reqW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	respR, respW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Session{cancel: cancel, done: make(chan struct{})}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		s.GuestErr = guest(respR, reqW)
		reqW.Close()
		respR.Close()
	}()
	go func() {
		defer wg.Done()
		s.Result, s.ServeErr = h.Serve(ctx, reqR, respW)
		respW.Close()
		reqR.Close()
		h.Close()
	}()
	go func() {
		wg.Wait()
		close(s.done)
	}()
	t.Cleanup(func() {
		cancel()
		s.Wait(t)
	})
	return s
}

// Stop cancels the session, as a signal to the runtime would.
func (s *Session) Stop() { s.cancel() }

// Wait blocks until both the guest and the host have finished.
func (s *Session) Wait(t testing.TB) {
	t.Helper()
	select {
	case <-s.done:
	case <-time.After(20 * time.Second):
		t.Fatal("session did not finish")
	}
}

// FreeAddr returns a loopback address that was free a moment ago.
func FreeAddr(t testing.TB) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// LockedBuffer is a bytes.Buffer that is safe for concurrent use.
type LockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *LockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *LockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Features describes what a demo HTTP server implements beyond the common
// behaviour.
type Features struct {
	Methods       bool // answers HEAD, rejects other methods with 405
	ContentLength bool // sends Content-Length for files
	ContentType   bool // sends Content-Type for files
	PercentDecode bool // decodes %XX in request paths

	// LogLine returns the access log line for a GET of path answered
	// with the given status code.
	LogLine func(path string, code int) string
}

// request sends a raw HTTP request and returns the parsed response with
// its body read in full.
func request(t testing.TB, addr, raw string) (*http.Response, []byte) {
	t.Helper()
	return requestInPieces(t, addr, raw, len(raw)+1)
}

// requestInPieces is request with the request sent piece bytes at a time,
// pausing between pieces so that the server sees them arrive separately.
func requestInPieces(t testing.TB, addr, raw string, piece int) (*http.Response, []byte) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	for rest := raw; rest != ""; {
		n := min(piece, len(rest))
		if _, err := io.WriteString(conn, rest[:n]); err != nil {
			t.Fatalf("write request: %v", err)
		}
		if rest = rest[n:]; rest != "" {
			time.Sleep(2 * time.Millisecond)
		}
	}
	method, _, _ := strings.Cut(raw, " ")
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: method})
	if err != nil {
		t.Fatalf("%q: read response: %v", raw, err)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%q: read body: %v", raw, err)
	}
	return resp, body
}

func get(path string) string {
	return "GET " + path + " HTTP/1.1\r\nHost: test\r\nUser-Agent: e2e\r\nAccept: */*\r\n\r\n"
}

// TestHTTPServer runs the conformance suite of docs/SPEC.md against a demo
// HTTP server.
func TestHTTPServer(t *testing.T, guest Guest, feat Features) {
	root := t.TempDir()
	secret := filepath.Join(t.TempDir(), "secret.txt")
	big := make([]byte, 300_000)
	rand.New(rand.NewSource(1)).Read(big)
	large := make([]byte, 8<<20)
	rand.New(rand.NewSource(2)).Read(large)
	files := map[string][]byte{
		"index.html":      []byte("<h1>index</h1>\n"),
		"hello.txt":       []byte("Hello from Esobridge!\n"),
		"empty.txt":       {},
		"exact.bin":       bytes.Repeat([]byte{0, 255}, 1000), // a multiple of the copy size
		"big.bin":         big,
		"large.bin":       large,
		"docs/index.html": []byte("<h1>docs</h1>\n"),
		"docs/a b.txt":    []byte("needs percent-decoding\n"),
	}
	for name, data := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(secret, []byte("secret"), 0o644)
	os.Symlink(secret, filepath.Join(root, "leak.txt"))

	addr := FreeAddr(t)
	var stdout, stderr LockedBuffer
	s := Start(t, host.Config{
		Mounts:      []host.Mount{{HostPath: root, GuestPath: "/", ReadOnly: true}},
		AllowListen: []string{addr},
		Args:        []string{addr},
		Stdout:      &stdout,
		Stderr:      &stderr,
	}, guest)

	// Wait for the server to come up.
	for deadline := time.Now().Add(10 * time.Second); ; {
		c, err := net.Dial("tcp", addr)
		if err == nil {
			c.Close()
			break
		}
		select {
		case <-s.done:
			t.Fatalf("server exited early: result %+v, serve error %v, guest error %v, stderr %q",
				s.Result, s.ServeErr, s.GuestErr, stderr.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("server did not start listening on %s", addr)
		}
		time.Sleep(5 * time.Millisecond)
	}

	okCases := map[string]string{
		"/hello.txt":         "hello.txt",
		"/":                  "index.html",
		"/index.html":        "index.html",
		"/docs/":             "docs/index.html",
		"/docs/index.html":   "docs/index.html",
		"/hello.txt?x=1&y=2": "hello.txt",
		"/empty.txt":         "empty.txt",
		"/exact.bin":         "exact.bin",
		"/big.bin":           "big.bin",
		"/docs/../hello.txt": "hello.txt",
		"//hello.txt":        "hello.txt",
	}
	for path, file := range okCases {
		resp, body := request(t, addr, get(path))
		if resp.StatusCode != 200 {
			t.Errorf("GET %s: status %d", path, resp.StatusCode)
			continue
		}
		if !bytes.Equal(body, files[file]) {
			t.Errorf("GET %s: body of %d bytes, want %d bytes", path, len(body), len(files[file]))
		}
		if feat.ContentLength && resp.ContentLength != int64(len(files[file])) {
			t.Errorf("GET %s: Content-Length %d, want %d", path, resp.ContentLength, len(files[file]))
		}
	}
	if feat.ContentType {
		resp, _ := request(t, addr, get("/index.html"))
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Errorf("Content-Type of index.html = %q", ct)
		}
	}

	notFound := []string{
		"/missing.txt",
		"/docs",                        // a directory without the trailing slash
		"/docs/missing/",               // no index.html
		"/../secret.txt",               // cannot climb out of the mount
		"/leak.txt",                    // symbolic link out of the mount
		"/hello.txt/",                  // index.html below a file
		"/" + strings.Repeat("x", 300), // longer than one chunk
	}
	for _, path := range notFound {
		resp, body := request(t, addr, get(path))
		if resp.StatusCode != 404 {
			t.Errorf("GET %s: status %d, want 404", path, resp.StatusCode)
		}
		if bytes.Contains(body, []byte("secret")) {
			t.Errorf("GET %s leaked a file outside the mount", path)
		}
	}

	if resp, body := request(t, addr, get("/docs/a%20b.txt")); feat.PercentDecode {
		if resp.StatusCode != 200 || !bytes.Equal(body, files["docs/a b.txt"]) {
			t.Errorf("percent-encoded path: status %d, body %q", resp.StatusCode, body)
		}
	} else if resp.StatusCode != 404 {
		t.Errorf("percent-encoded path: status %d, want 404", resp.StatusCode)
	}

	// HTTP/1.0 without headers, and bare line feeds.
	if resp, body := request(t, addr, "GET /hello.txt HTTP/1.0\r\n\r\n"); resp.StatusCode != 200 || !bytes.Equal(body, files["hello.txt"]) {
		t.Errorf("HTTP/1.0 request: status %d, body %q", resp.StatusCode, body)
	}
	if resp, body := request(t, addr, "GET /hello.txt HTTP/1.0\nHost: x\n\n"); resp.StatusCode != 200 || !bytes.Equal(body, files["hello.txt"]) {
		t.Errorf("bare LF request: status %d, body %q", resp.StatusCode, body)
	}

	if feat.Methods {
		resp, body := request(t, addr, "HEAD /hello.txt HTTP/1.1\r\nHost: test\r\n\r\n")
		if resp.StatusCode != 200 || len(body) != 0 {
			t.Errorf("HEAD: status %d, body %q", resp.StatusCode, body)
		}
		if feat.ContentLength && resp.ContentLength != int64(len(files["hello.txt"])) {
			t.Errorf("HEAD: Content-Length %d", resp.ContentLength)
		}
		for _, m := range []string{"POST", "DELETE", "GETX"} {
			resp, _ := request(t, addr, m+" /hello.txt HTTP/1.1\r\nHost: test\r\nContent-Length: 0\r\n\r\n")
			if resp.StatusCode != 405 {
				t.Errorf("%s: status %d, want 405", m, resp.StatusCode)
			}
		}
	}

	// A request that arrives in pieces, and one whose headers are larger
	// than any single read of the server.
	if resp, body := requestInPieces(t, addr, get("/hello.txt"), 7); resp.StatusCode != 200 || !bytes.Equal(body, files["hello.txt"]) {
		t.Errorf("request in pieces: status %d, body %q", resp.StatusCode, body)
	}
	long := "GET /hello.txt HTTP/1.1\r\nHost: test\r\nCookie: " + strings.Repeat("c", 10_000) + "\r\n\r\n"
	if resp, body := request(t, addr, long); resp.StatusCode != 200 || !bytes.Equal(body, files["hello.txt"]) {
		t.Errorf("long request: status %d, body %q", resp.StatusCode, body)
	}

	// A client that connects and leaves must not take the server down.
	if c, err := net.Dial("tcp", addr); err == nil {
		c.Close()
	}
	if c, err := net.Dial("tcp", addr); err == nil {
		io.WriteString(c, "GET /hel")
		c.Close()
	}
	if c, err := net.Dial("tcp", addr); err == nil {
		// Leave in the middle of a response too large for the socket
		// buffers, so that a write of the server fails.
		io.WriteString(c, get("/large.bin"))
		io.ReadFull(c, make([]byte, 1000))
		c.(*net.TCPConn).SetLinger(0)
		c.Close()
	}
	if resp, _ := request(t, addr, get("/hello.txt")); resp.StatusCode != 200 {
		t.Errorf("after aborted connections: status %d", resp.StatusCode)
	}

	// The access log goes to the host's standard output.
	for _, want := range []string{
		feat.LogLine("/hello.txt", 200),
		feat.LogLine("/missing.txt", 404),
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("access log does not contain %q", want)
		}
	}

	// Stopping the runtime ends the guest.
	s.Stop()
	s.Wait(t)
	if t.Failed() {
		t.Logf("guest stderr: %s", stderr.String())
	}
}
