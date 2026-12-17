package host_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/genkami/llm-lab/esobridge/guest"
	"github.com/genkami/llm-lab/esobridge/host"
	"github.com/genkami/llm-lab/esobridge/protocol"
)

// session is a host serving an in-process guest.
type session struct {
	*guest.Client
	toHost   *io.PipeWriter
	fromHost *io.PipeReader
	done     chan struct{}
	res      host.Result
	err      error
}

func start(t *testing.T, cfg host.Config) *session {
	t.Helper()
	return startCtx(t, context.Background(), cfg)
}

func startCtx(t *testing.T, ctx context.Context, cfg host.Config) *session {
	t.Helper()
	h, err := host.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	reqR, reqW := io.Pipe()
	respR, respW := io.Pipe()
	s := &session{Client: guest.New(respR, reqW), toHost: reqW, fromHost: respR, done: make(chan struct{})}
	go func() {
		s.res, s.err = h.Serve(ctx, reqR, respW)
		respW.Close()
		reqR.Close()
		h.Close()
		close(s.done)
	}()
	t.Cleanup(func() { s.finish(t) })
	return s
}

// finish closes the guest side and waits for Serve to return.
func (s *session) finish(t *testing.T) (host.Result, error) {
	t.Helper()
	s.toHost.Close()
	select {
	case <-s.done:
	case <-time.After(5 * time.Second):
		t.Fatal("host did not stop")
	}
	return s.res, s.err
}

func wantErrno(t *testing.T, err error, want protocol.Errno) {
	t.Helper()
	var e protocol.Errno
	if !errors.As(err, &e) || e != want {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func TestStdio(t *testing.T) {
	var out, errOut bytes.Buffer
	s := start(t, host.Config{Stdin: strings.NewReader("input"), Stdout: &out, Stderr: &errOut})
	b, err := io.ReadAll(s.Stdin())
	if err != nil || string(b) != "input" {
		t.Fatalf("stdin = %q, %v", b, err)
	}
	big := strings.Repeat("0123456789", 20000) // crosses the host's write batching
	if _, err := s.Stdout().WriteString(big); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Stderr().Write([]byte("oops")); err != nil {
		t.Fatal(err)
	}
	if out.String() != big || errOut.String() != "oops" {
		t.Fatalf("stdout %d bytes, stderr %q", out.Len(), errOut.String())
	}
	_, err = s.Stdin().Write([]byte("x"))
	wantErrno(t, err, protocol.ENOTSUP)
	_, err = s.Stdout().Read(make([]byte, 1))
	wantErrno(t, err, protocol.ENOTSUP)
	wantErrno(t, s.Stdout().SetTimeout(time.Second), protocol.ENOTSUP)
	if err := s.Stdout().Close(); err != nil {
		t.Fatal(err)
	}
	_, err = s.Stdout().Write([]byte("x"))
	wantErrno(t, err, protocol.EBADF)
}

func TestArgsEnvClockRandom(t *testing.T) {
	s := start(t, host.Config{Args: []string{"a", "", strings.Repeat("z", 300)}, Env: map[string]string{"K": "v"}})
	args, err := s.Args()
	if err != nil || len(args) != 3 || args[0] != "a" || args[1] != "" || len(args[2]) != 300 {
		t.Fatalf("Args = %q, %v", args, err)
	}
	if v, err := s.Getenv("K"); err != nil || v != "v" {
		t.Fatalf("Getenv = %q, %v", v, err)
	}
	_, err = s.Getenv("PATH")
	wantErrno(t, err, protocol.ENOENT)

	now, err := s.Now()
	if err != nil || time.Since(now).Abs() > time.Minute {
		t.Fatalf("Now = %v, %v", now, err)
	}
	m1, _ := s.Monotonic()
	if err := s.Sleep(20 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	m2, _ := s.Monotonic()
	if m2-m1 < 20*time.Millisecond {
		t.Fatalf("monotonic clock advanced by %v across a 20ms sleep", m2-m1)
	}
	a, b := make([]byte, 600), make([]byte, 600)
	if err := s.Random(a); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(a, b) {
		t.Fatal("Random returned zeros")
	}
}

func TestFiles(t *testing.T) {
	dir := t.TempDir()
	s := start(t, host.Config{Mounts: []host.Mount{{HostPath: dir, GuestPath: "/"}}})

	content := bytes.Repeat([]byte("esobridge!"), 10000)
	if err := s.WriteFile("/a.txt", content); err != nil {
		t.Fatal(err)
	}
	onDisk, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if !bytes.Equal(onDisk, content) {
		t.Fatal("file content mismatch on host")
	}
	got, err := s.ReadFile("a.txt") // relative paths start at /
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("ReadFile: %d bytes, %v", len(got), err)
	}

	fi, err := s.Stat("/a.txt")
	if err != nil || !fi.IsRegular() || fi.Size != int64(len(content)) || time.Since(fi.ModTime).Abs() > time.Minute {
		t.Fatalf("Stat = %+v, %v", fi, err)
	}
	if fi, err := s.Stat("/"); err != nil || !fi.IsDir() {
		t.Fatalf("Stat(/) = %+v, %v", fi, err)
	}

	f, err := s.Open("/a.txt", guest.O_READ|guest.O_WRITE)
	if err != nil {
		t.Fatal(err)
	}
	if pos, err := f.Seek(-5, io.SeekEnd); err != nil || pos != int64(len(content))-5 {
		t.Fatalf("Seek = %d, %v", pos, err)
	}
	buf := make([]byte, 10)
	if n, err := f.Read(buf); err != nil || string(buf[:n]) != "idge!" {
		t.Fatalf("Read after seek = %q, %v", buf[:n], err)
	}
	if n, err := f.Read(buf); n != 0 || err != io.EOF {
		t.Fatalf("Read at EOF = %d, %v", n, err)
	}
	f.Seek(0, io.SeekStart)
	f.Write([]byte("ESO"))
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	wantErrno(t, f.Close(), protocol.EBADF)
	got, _ = s.ReadFile("/a.txt")
	if string(got[:10]) != "ESObridge!" {
		t.Fatalf("after overwrite: %q", got[:10])
	}

	// Append and exclusive create.
	f, _ = s.Open("/a.txt", guest.O_WRITE|guest.O_APPEND)
	f.Write([]byte("END"))
	f.Close()
	got, _ = s.ReadFile("/a.txt")
	if !bytes.HasSuffix(got, []byte("!END")) {
		t.Fatal("append did not append")
	}
	_, err = s.Open("/a.txt", guest.O_WRITE|guest.O_CREATE|guest.O_EXCL)
	wantErrno(t, err, protocol.EEXIST)
	_, err = s.Open("/missing", guest.O_READ)
	wantErrno(t, err, protocol.ENOENT)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("ENOENT does not match fs.ErrNotExist")
	}
	_, err = s.Open("/a.txt", 0)
	wantErrno(t, err, protocol.EINVAL)
	_, err = s.Open("/a\x00b", guest.O_READ)
	wantErrno(t, err, protocol.EINVAL)
	_, err = s.Open(strings.Repeat("a/", 3000), guest.O_READ)
	wantErrno(t, err, protocol.EINVAL)

	// Directories.
	if err := s.Mkdir("/sub"); err != nil {
		t.Fatal(err)
	}
	wantErrno(t, s.Mkdir("/sub"), protocol.EEXIST)
	wantErrno(t, s.Mkdir("/"), protocol.EEXIST)
	if err := s.Rename("/a.txt", "/sub/b.txt"); err != nil {
		t.Fatal(err)
	}
	s.WriteFile("/sub/c.txt", nil)
	_, err = s.Open("/sub", guest.O_READ)
	wantErrno(t, err, protocol.EISDIR)
	_, err = s.Open("/sub/b.txt", guest.O_DIRECTORY)
	wantErrno(t, err, protocol.ENOTDIR)
	_, err = s.Open("/sub/b.txt/x", guest.O_READ)
	wantErrno(t, err, protocol.ENOTDIR)

	d, err := s.Open("/sub", guest.O_DIRECTORY)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for {
		e, err := d.ReadDir()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if e.Type != protocol.TypeRegular {
			t.Errorf("%s: type %d", e.Name, e.Type)
		}
		names = append(names, e.Name)
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "b.txt,c.txt" {
		t.Fatalf("ReadDir = %v", names)
	}
	_, err = d.Read(make([]byte, 1))
	wantErrno(t, err, protocol.ENOTSUP)
	_, err = d.Seek(0, 0)
	wantErrno(t, err, protocol.ENOTSUP)
	d.Close()
	_, err = (&guest.File{Handle: s.Stdin().Handle}).ReadDir()
	wantErrno(t, err, protocol.ENOTSUP)

	wantErrno(t, s.Remove("/sub"), protocol.ENOTEMPTY)
	wantErrno(t, s.Remove("/"), protocol.EINVAL)
	if err := s.Remove("/sub/b.txt"); err != nil {
		t.Fatal(err)
	}
	s.Remove("/sub/c.txt")
	if err := s.Remove("/sub"); err != nil {
		t.Fatal(err)
	}
	wantErrno(t, s.Remove("/sub"), protocol.ENOENT)
}

func TestSandbox(t *testing.T) {
	base := t.TempDir()
	pub, ro, secret := filepath.Join(base, "pub"), filepath.Join(base, "ro"), filepath.Join(base, "secret")
	for _, d := range []string{pub, ro, secret} {
		os.Mkdir(d, 0o755)
	}
	os.WriteFile(filepath.Join(secret, "key"), []byte("s3cret"), 0o644)
	os.WriteFile(filepath.Join(ro, "r.txt"), []byte("ro"), 0o644)
	os.WriteFile(filepath.Join(pub, "p.txt"), []byte("pub"), 0o644)
	if err := os.Symlink(filepath.Join(secret, "key"), filepath.Join(pub, "abs")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	os.Symlink("../secret/key", filepath.Join(pub, "rel"))
	os.Symlink("p.txt", filepath.Join(pub, "ok"))

	s := start(t, host.Config{Mounts: []host.Mount{
		{HostPath: pub, GuestPath: "/data"},
		{HostPath: ro, GuestPath: "/data/ro", ReadOnly: true},
	}})

	// ".." cannot climb above the guest root, so this is /data/p.txt.
	if b, err := s.ReadFile("/data/../../../data/p.txt"); err != nil || string(b) != "pub" {
		t.Fatalf("dot-dot path: %q, %v", b, err)
	}
	// It also cannot reach a sibling of the mounted directory.
	_, err := s.ReadFile("/data/../secret/key")
	wantErrno(t, err, protocol.ENOENT)
	// Nothing outside a mount exists.
	_, err = s.Stat("/")
	wantErrno(t, err, protocol.ENOENT)
	_, err = s.ReadFile("/etc/passwd")
	wantErrno(t, err, protocol.ENOENT)
	// Symbolic links may not leave the mount...
	for _, p := range []string{"/data/abs", "/data/rel"} {
		_, err = s.ReadFile(p)
		wantErrno(t, err, protocol.EACCES)
		_, err = s.Stat(p)
		wantErrno(t, err, protocol.EACCES)
	}
	// ...but links inside it work.
	if b, err := s.ReadFile("/data/ok"); err != nil || string(b) != "pub" {
		t.Fatalf("inner symlink: %q, %v", b, err)
	}

	// The longest mount wins and read-only mounts reject every mutation.
	if b, err := s.ReadFile("/data/ro/r.txt"); err != nil || string(b) != "ro" {
		t.Fatalf("read-only mount: %q, %v", b, err)
	}
	wantErrno(t, s.WriteFile("/data/ro/new", nil), protocol.EACCES)
	_, err = s.Open("/data/ro/r.txt", guest.O_READ|guest.O_WRITE)
	wantErrno(t, err, protocol.EACCES)
	wantErrno(t, s.Mkdir("/data/ro/d"), protocol.EACCES)
	wantErrno(t, s.Remove("/data/ro/r.txt"), protocol.EACCES)
	wantErrno(t, s.Rename("/data/ro/r.txt", "/data/ro/x"), protocol.EACCES)
	wantErrno(t, s.Rename("/data/p.txt", "/data/ro/x"), protocol.EACCES)
	if _, err := os.Stat(filepath.Join(ro, "r.txt")); err != nil {
		t.Fatal("read-only file was touched")
	}
}

func TestRenameAcrossMounts(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(a, "f"), nil, 0o644)
	s := start(t, host.Config{Mounts: []host.Mount{{HostPath: a, GuestPath: "/a"}, {HostPath: b, GuestPath: "/b"}}})
	wantErrno(t, s.Rename("/a/f", "/b/f"), protocol.EINVAL)
	wantErrno(t, s.Rename("/a", "/b/a"), protocol.EINVAL)
}

func TestNetwork(t *testing.T) {
	s := start(t, host.Config{
		AllowListen: []string{"127.0.0.1:0"},
		AllowDial:   []string{"127.0.0.1:*"},
	})

	_, err := s.Listen("0.0.0.0:0")
	wantErrno(t, err, protocol.EACCES)
	_, err = s.Listen("127.0.0.1:8080")
	wantErrno(t, err, protocol.EACCES)
	_, err = s.Listen("nonsense")
	wantErrno(t, err, protocol.EINVAL)
	_, err = s.Listen("127.0.0.1:http")
	wantErrno(t, err, protocol.EINVAL)
	_, err = s.Dial("localhost:80")
	wantErrno(t, err, protocol.EACCES)

	l, err := s.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr, err := l.Addr()
	if err != nil {
		t.Fatal(err)
	}
	_, err = l.Read(make([]byte, 1))
	wantErrno(t, err, protocol.ENOTSUP)

	// A second listener on the same port must fail with EADDRINUSE, which
	// needs a rule that names the concrete port; use a peer outside the
	// guest to exercise accept instead.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.Close()
		c.Write([]byte("ping"))
		c.(*net.TCPConn).CloseWrite()
		b, _ := io.ReadAll(c)
		if string(b) != "pong" {
			t.Errorf("peer read %q", b)
		}
	}()
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	if ra, err := c.RemoteAddr(); err != nil || !strings.HasPrefix(ra, "127.0.0.1:") {
		t.Fatalf("RemoteAddr = %q, %v", ra, err)
	}
	if la, err := c.LocalAddr(); err != nil || la != addr {
		t.Fatalf("LocalAddr = %q, %v; want %q", la, err, addr)
	}
	b, err := io.ReadAll(c)
	if err != nil || string(b) != "ping" {
		t.Fatalf("guest read %q, %v", b, err)
	}
	c.Write([]byte("pong"))
	if err := c.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	c.Close()

	// Timeouts.
	if err := l.SetTimeout(30 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	_, err = l.Accept()
	wantErrno(t, err, protocol.ETIMEDOUT)
	l.SetTimeout(0)

	// Dial from the guest to a server outside it.
	srv, _ := net.Listen("tcp", "127.0.0.1:0")
	defer srv.Close()
	go func() {
		c, err := srv.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		buf := make([]byte, 5)
		io.ReadFull(c, buf)
		c.Write(bytes.ToUpper(buf))
		time.Sleep(300 * time.Millisecond)
	}()
	dc, err := s.Dial(srv.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	dc.Write([]byte("hello"))
	buf := make([]byte, 5)
	if _, err := io.ReadFull(dc, buf); err != nil || string(buf) != "HELLO" {
		t.Fatalf("dial echo = %q, %v", buf, err)
	}
	dc.SetTimeout(20 * time.Millisecond)
	_, err = dc.Read(buf)
	wantErrno(t, err, protocol.ETIMEDOUT)
	dc.Close()
	l.Close()

	// Nothing is listening on the port we just closed.
	_, err = s.Dial(addr)
	wantErrno(t, err, protocol.ECONNREFUSED)
}

func TestHandleExhaustion(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "f"), nil, 0o644)
	s := start(t, host.Config{Mounts: []host.Mount{{HostPath: dir, GuestPath: "/"}}})
	var files []*guest.File
	for i := 3; i < protocol.MaxHandles; i++ {
		f, err := s.Open("/f", guest.O_READ)
		if err != nil {
			t.Fatalf("open #%d: %v", i, err)
		}
		if int(f.ID()) != i {
			t.Fatalf("open #%d got handle %d", i, f.ID())
		}
		files = append(files, f)
	}
	_, err := s.Open("/f", guest.O_READ)
	wantErrno(t, err, protocol.EMFILE)
	// The lowest free number is reused.
	files[10].Close()
	f, err := s.Open("/f", guest.O_READ)
	if err != nil || f.ID() != files[10].ID() {
		t.Fatalf("reopen: handle %v, %v", f, err)
	}
}

func TestExit(t *testing.T) {
	s := start(t, host.Config{})
	if err := s.Exit(42); err != nil {
		t.Fatal(err)
	}
	res, err := s.finish(t)
	if err != nil || !res.Exited || res.Code != 42 {
		t.Fatalf("result = %+v, %v", res, err)
	}
}

func TestCleanEOF(t *testing.T) {
	s := start(t, host.Config{})
	s.Stdout().Write([]byte("x"))
	res, err := s.finish(t)
	if err != nil || res.Exited {
		t.Fatalf("result = %+v, %v", res, err)
	}
}

func TestProtocolViolations(t *testing.T) {
	cases := map[string][]byte{
		"unknown opcode":      {0xff},
		"zero opcode":         {0x00},
		"truncated request":   {protocol.OpWrite, 1, 5, 'a'},
		"bad int":             {protocol.OpRead, 0, 'x', '\n'},
		"truncated exit":      {protocol.OpExit},
		"truncated open path": {protocol.OpOpen, 3, '/'},
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			s := start(t, host.Config{})
			go io.Copy(io.Discard, s.fromHost)
			s.toHost.Write(req)
			_, err := s.finish(t)
			var pe *host.ProtocolError
			if !errors.As(err, &pe) {
				t.Fatalf("error = %v, want ProtocolError", err)
			}
		})
	}
}

func TestCancelUnblocksAccept(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := startCtx(t, ctx, host.Config{AllowListen: []string{"127.0.0.1:0"}})
	l, err := s.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	if _, err := l.Accept(); err == nil {
		t.Fatal("Accept returned without error after cancellation")
	}
	select {
	case <-s.done:
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after cancellation")
	}
	if !errors.Is(s.err, context.Canceled) {
		t.Fatalf("Serve error = %v", s.err)
	}
}

func TestTrace(t *testing.T) {
	var trace bytes.Buffer
	s := start(t, host.Config{Trace: &trace})
	s.Stdout().Write([]byte("abc"))
	s.Open("/nope", guest.O_READ)
	s.finish(t)
	want := "esobridge: write(h=1 3 bytes) = OK\nesobridge: open(path=\"/nope\" flags=0x01) = ENOENT\n"
	if trace.String() != want {
		t.Fatalf("trace:\n%s\nwant:\n%s", trace.String(), want)
	}
}

func TestConfigErrors(t *testing.T) {
	bad := []host.Config{
		{Mounts: []host.Mount{{HostPath: t.TempDir(), GuestPath: "rel"}}},
		{Mounts: []host.Mount{{HostPath: filepath.Join(t.TempDir(), "missing"), GuestPath: "/"}}},
		{Mounts: []host.Mount{{HostPath: t.TempDir(), GuestPath: "/a"}, {HostPath: t.TempDir(), GuestPath: "/a/"}}},
		{AllowListen: []string{"no-port"}},
		{AllowDial: []string{"host:99999"}},
		{Args: make([]string, 256)},
	}
	for i, cfg := range bad {
		if h, err := host.New(cfg); err == nil {
			h.Close()
			t.Errorf("config #%d accepted", i)
		}
	}
}

// TestForwardLargeRead streams a 64 KiB read into a write while the read's
// response is still arriving, one byte at a time, over transports with no
// buffering at all. The protocol allows one request ahead of a large
// response; a host that finished writing the response before reading on
// would deadlock here.
func TestForwardLargeRead(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789abcdef"), protocol.MaxRead/16+1)[:protocol.MaxRead]
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "f"), data, 0o644)
	var out bytes.Buffer
	s := start(t, host.Config{Mounts: []host.Mount{{HostPath: dir, GuestPath: "/"}}, Stdout: &out})
	f, err := s.Open("/f", guest.O_READ)
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		one := make([]byte, 1)
		next := func() byte {
			if _, err := io.ReadFull(s.fromHost, one); err != nil {
				panic(err)
			}
			return one[0]
		}
		put := func(b ...byte) {
			if _, err := s.toHost.Write(b); err != nil {
				panic(err)
			}
		}
		put(protocol.OpRead, f.ID())
		put([]byte("65535\n")...)
		if st := next(); st != 0 {
			done <- protocol.Errno(st)
			return
		}
		// Forward the response as the argument of write(stdout) byte by
		// byte before the response has been read to the end.
		put(protocol.OpWrite, protocol.Stdout)
		for {
			n := next()
			put(n)
			if n == 0 {
				break
			}
			for range n {
				put(next())
			}
		}
		if st := next(); st != 0 {
			done <- protocol.Errno(st)
			return
		}
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("deadlock: the host does not read the next request while a large response is unread")
	}
	if !bytes.Equal(out.Bytes(), data) {
		t.Fatalf("forwarded %d bytes, want %d", out.Len(), len(data))
	}
}
