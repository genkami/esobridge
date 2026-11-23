package examples

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/genkami/llm-lab/esobridge/host"
	"github.com/genkami/llm-lab/esobridge/internal/brainfuck"
	"github.com/genkami/llm-lab/esobridge/internal/demo"
	"github.com/genkami/llm-lab/esobridge/internal/e2e"
	"github.com/genkami/llm-lab/esobridge/internal/whitespace"
)

func brainfuckGuest(t *testing.T, file string) e2e.Guest {
	t.Helper()
	src, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	prog, err := brainfuck.Compile(src)
	if err != nil {
		t.Fatal(err)
	}
	return func(stdin io.Reader, stdout io.Writer) error {
		return prog.Run(stdin, stdout, brainfuck.Options{})
	}
}

func whitespaceGuest(t *testing.T, file string) e2e.Guest {
	t.Helper()
	src, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	prog, err := whitespace.Load(src)
	if err != nil {
		t.Fatal(err)
	}
	return func(stdin io.Reader, stdout io.Writer) error {
		return prog.Run(stdin, stdout)
	}
}

// TestGeneratedFiles checks that the committed .bf and .ws files are what
// "go generate" would write.
func TestGeneratedFiles(t *testing.T) {
	files, err := demo.Files(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 4 {
		t.Fatalf("expected 4 generated files, got %d", len(files))
	}
	for name, want := range files {
		got, err := os.ReadFile(filepath.FromSlash(name))
		if err != nil {
			t.Errorf("%v (run \"go generate ./examples\")", err)
			continue
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s is stale (run \"go generate ./examples\")", name)
		}
	}
}

func TestHello(t *testing.T) {
	guests := map[string]e2e.Guest{
		"brainfuck":  brainfuckGuest(t, "hello/hello.bf"),
		"whitespace": whitespaceGuest(t, "hello/hello.ws"),
	}
	for name, guest := range guests {
		t.Run(name, func(t *testing.T) {
			var stdout e2e.LockedBuffer
			s := e2e.Start(t, host.Config{Stdout: &stdout}, guest)
			s.Wait(t)
			if s.GuestErr != nil || s.ServeErr != nil {
				t.Fatalf("guest error %v, host error %v", s.GuestErr, s.ServeErr)
			}
			if got := stdout.String(); got != "Hello, World!\n" {
				t.Fatalf("stdout = %q", got)
			}
		})
	}
}

func TestBrainfuckHTTPServer(t *testing.T) {
	e2e.TestHTTPServer(t, brainfuckGuest(t, "httpd/brainfuck/httpd.bf"),
		e2e.Features{LogLine: func(path string, _ int) string { return "GET " + path + "\n" }})
}

func TestWhitespaceHTTPServer(t *testing.T) {
	e2e.TestHTTPServer(t, whitespaceGuest(t, "httpd/whitespace/httpd.ws"),
		e2e.Features{
			Methods: true, ContentLength: true,
			LogLine: func(path string, code int) string { return fmt.Sprintf("%d %s\n", code, path) },
		})
}

// TestHTTPServersNeedAnAddress checks the exit code when no argument is
// passed.
func TestHTTPServersNeedAnAddress(t *testing.T) {
	guests := map[string]e2e.Guest{
		"brainfuck":  brainfuckGuest(t, "httpd/brainfuck/httpd.bf"),
		"whitespace": whitespaceGuest(t, "httpd/whitespace/httpd.ws"),
	}
	for name, guest := range guests {
		t.Run(name, func(t *testing.T) {
			s := e2e.Start(t, host.Config{}, guest)
			s.Wait(t)
			if !s.Result.Exited || s.Result.Code != 2 {
				t.Fatalf("result = %+v, serve error %v", s.Result, s.ServeErr)
			}
		})
	}
}

// TestHTTPServersListenDenied checks the exit code when the address is not
// allowed by the network policy.
func TestHTTPServersListenDenied(t *testing.T) {
	guests := map[string]e2e.Guest{
		"brainfuck":  brainfuckGuest(t, "httpd/brainfuck/httpd.bf"),
		"whitespace": whitespaceGuest(t, "httpd/whitespace/httpd.ws"),
	}
	for name, guest := range guests {
		t.Run(name, func(t *testing.T) {
			s := e2e.Start(t, host.Config{Args: []string{"127.0.0.1:0"}}, guest)
			s.Wait(t)
			if !s.Result.Exited || s.Result.Code != 1 {
				t.Fatalf("result = %+v, serve error %v", s.Result, s.ServeErr)
			}
		})
	}
}
