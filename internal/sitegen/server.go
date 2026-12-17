package sitegen

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/genkami/llm-lab/esobridge/host"
	"github.com/genkami/llm-lab/esobridge/internal/brainfuck"
)

// server is the site server (site.bf on the real host and interpreter, in
// this process) with the mounts of SPEC 5.3. Its trace is the --trace
// output of the CLI: the CLI only points host.Config.Trace at stderr.
type server struct {
	addr   string
	cancel context.CancelFunc
	done   chan struct{}
	trace  lockedBuffer
	err    error // of the guest or the host, valid after done
}

// startServer runs prog serving www, with the template directory and data
// as /template and /data, and returns once it is listening.
func startServer(prog *brainfuck.Program, www, template, data string) (*server, error) {
	addr, err := freeAddr()
	if err != nil {
		return nil, err
	}
	s := &server{addr: addr, done: make(chan struct{})}
	h, err := host.New(host.Config{
		Mounts: []host.Mount{
			{HostPath: www, GuestPath: "/www", ReadOnly: true},
			{HostPath: template, GuestPath: "/template", ReadOnly: true},
			{HostPath: data, GuestPath: "/data"},
		},
		AllowListen: []string{addr},
		Args:        []string{addr},
		Stdout:      io.Discard,
		Trace:       &s.trace,
	})
	if err != nil {
		return nil, err
	}
	reqR, reqW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	respR, respW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	var wg sync.WaitGroup
	var guestErr, hostErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		guestErr = prog.Run(respR, reqW, brainfuck.Options{})
		reqW.Close()
		respR.Close()
	}()
	go func() {
		defer wg.Done()
		_, hostErr = h.Serve(ctx, reqR, respW)
		respW.Close()
		reqR.Close()
		h.Close()
	}()
	go func() {
		wg.Wait()
		if hostErr != nil && ctx.Err() == nil {
			s.err = hostErr
		} else if guestErr != nil && ctx.Err() == nil {
			s.err = guestErr
		}
		close(s.done)
	}()
	// The listen call is traced once it has succeeded. Waiting for it
	// instead of probing with a connection keeps the trace free of a
	// request nobody made.
	if err := s.waitTrace(func(t string) bool { return strings.Contains(t, "listen(") }); err != nil {
		s.stop()
		return nil, err
	}
	return s, nil
}

// waitTrace polls the trace until ok accepts it.
func (s *server) waitTrace(ok func(string) bool) error {
	deadline := time.Now().Add(30 * time.Second)
	for !ok(s.trace.String()) {
		select {
		case <-s.done:
			return fmt.Errorf("site server stopped: %v\n%s", s.err, s.trace.String())
		default:
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("site server: timed out; trace so far:\n%s", s.trace.String())
		}
		time.Sleep(time.Millisecond)
	}
	return nil
}

// stop cancels the session, as a signal to the CLI would, and waits for it.
func (s *server) stop() error {
	s.cancel()
	<-s.done
	return s.err
}

// do sends one raw request and returns the whole response.
func (s *server) do(req string) ([]byte, error) {
	c, err := net.Dial("tcp", s.addr)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err := io.WriteString(c, req); err != nil {
		return nil, err
	}
	return io.ReadAll(c)
}

func freeAddr() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer l.Close()
	return l.Addr().String(), nil
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
