//go:build unix

package main

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/genkami/esobridge/internal/e2e"
)

// bin holds the paths of the binaries built by TestMain.
var bin struct{ esobridge, brainfuck, whitespace, httpdGo string }

const examples = "../../examples"

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "esobridge-e2e")
	if err != nil {
		panic(err)
	}
	build := func(name, pkg string) string {
		out := filepath.Join(dir, name)
		cmd := exec.Command("go", "build", "-o", out, pkg)
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintln(os.Stderr, "building", pkg, "failed:", err)
			os.Exit(1)
		}
		return out
	}
	bin.esobridge = build("esobridge", ".")
	bin.brainfuck = build("brainfuck", "../brainfuck")
	bin.whitespace = build("whitespace", "../whitespace")
	bin.httpdGo = build("httpd-go", examples+"/httpd/go")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// esobridge runs the runtime to completion.
func esobridge(t *testing.T, stdin string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(bin.esobridge, args...)
	var out, errOut bytes.Buffer
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		cmd.Process.Kill()
		t.Fatalf("esobridge %v did not finish; stderr: %s", args, errOut.String())
	}
	return out.String(), errOut.String(), cmd.ProcessState.ExitCode()
}

func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestHello(t *testing.T) {
	for name, guest := range map[string][]string{
		"brainfuck":  {bin.brainfuck, "run", examples + "/hello/hello.bf"},
		"whitespace": {bin.whitespace, "run", examples + "/hello/hello.ws"},
	} {
		t.Run(name, func(t *testing.T) {
			out, errOut, code := esobridge(t, "", append([]string{"run", "--"}, guest...)...)
			if out != "Hello, World!\n" || code != 0 {
				t.Fatalf("stdout %q, stderr %q, exit code %d", out, errOut, code)
			}
		})
	}
}

func TestTrace(t *testing.T) {
	_, errOut, code := esobridge(t, "", "run", "--trace", bin.brainfuck, "run", examples+"/hello/hello.bf")
	if code != 0 || errOut != "esobridge: write(h=1 14 bytes) = OK\n" {
		t.Fatalf("stderr %q, exit code %d", errOut, code)
	}
}

func TestExitCodes(t *testing.T) {
	// exit(7), then keep running until the runtime hangs up.
	exit7 := writeFile(t, "exit.bf", "+.++++++.")
	// cat: copies the runtime's stdin (handle 0) to its stdout (handle 1)
	// one byte at a time, then falls off the end without calling exit.
	tests := []struct {
		name string
		args []string
		want int
	}{
		{"exit call", []string{"run", bin.brainfuck, "run", exit7}, 7},
		{"guest exit status", []string{"run", "sh", "-c", "exit 3"}, 3},
		{"guest killed by signal", []string{"run", "sh", "-c", "kill -KILL $$"}, 128 + 9},
		{"protocol violation", []string{"run", "sh", "-c", `printf '\377'; sleep 30`}, 125},
		{"truncated request", []string{"run", "sh", "-c", `printf '\021\001\005ab'`}, 125},
		{"command not found", []string{"run", "esobridge-no-such-command"}, 127},
		{"command not executable", []string{"run", exit7}, 126},
		{"no command", []string{"run"}, 125},
		{"bad flag", []string{"run", "--nope", "true"}, 125},
		{"bad mount", []string{"run", "--dir", "/no/such/dir", "true"}, 125},
		{"bad pattern", []string{"run", "--allow-listen", "nonsense", "true"}, 125},
		{"bad env", []string{"run", "--env", "NOVALUE", "true"}, 125},
		{"unknown command", []string{"frobnicate"}, 125},
		{"version", []string{"version"}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start := time.Now()
			_, errOut, code := esobridge(t, "", tt.args...)
			if code != tt.want {
				t.Fatalf("exit code %d, want %d; stderr: %s", code, tt.want, errOut)
			}
			if time.Since(start) > 10*time.Second {
				t.Fatalf("took %v", time.Since(start))
			}
		})
	}
}

// TestFileIO drives file calls from a shell script that speaks the
// protocol with printf: it creates a file through the runtime.
func TestFileIO(t *testing.T) {
	dir := t.TempDir()
	// open("/out.txt", WRITE|CREATE|TRUNC) -> handle 3; write(3, "data\n"); close(3)
	script := `printf '\040\010/out.txt\000\016'; printf '\021\003\005data\n\000'; printf '\022\003'; sleep 0.3`
	_, errOut, code := esobridge(t, "", "run", "--dir", dir+":/", "sh", "-c", script)
	got, err := os.ReadFile(filepath.Join(dir, "out.txt"))
	if code != 0 || err != nil || string(got) != "data\n" {
		t.Fatalf("file %q, %v; exit code %d; stderr %s", got, err, code, errOut)
	}
	// The same against a read-only mount must not create anything.
	os.Remove(filepath.Join(dir, "out.txt"))
	esobridge(t, "", "run", "--dir", dir+":/:ro", "sh", "-c", script)
	if _, err := os.Stat(filepath.Join(dir, "out.txt")); err == nil {
		t.Fatal("file created in a read-only mount")
	}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// TestHTTPServers runs each demo server as a real child process, fetches
// a page, and checks that SIGTERM stops both the runtime and the guest.
func TestHTTPServers(t *testing.T) {
	guests := map[string][]string{
		"brainfuck":  {bin.brainfuck, "run", examples + "/httpd/brainfuck/httpd.bf"},
		"whitespace": {bin.whitespace, "run", examples + "/httpd/whitespace/httpd.ws"},
		"go":         {bin.httpdGo},
	}
	want, err := os.ReadFile(examples + "/httpd/www/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for name, guest := range guests {
		t.Run(name, func(t *testing.T) {
			addr := freeAddr(t)
			args := append([]string{"run", "--dir", examples + "/httpd/www:/:ro", "--allow-listen", addr, "--arg", addr, "--"}, guest...)
			cmd := exec.Command(bin.esobridge, args...)
			var out, errOut e2e.LockedBuffer
			cmd.Stdout = &out
			cmd.Stderr = &errOut
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer cmd.Process.Kill()

			var resp *http.Response
			client := &http.Client{Timeout: 10 * time.Second}
			for i := 0; ; i++ {
				resp, err = client.Get("http://" + addr + "/")
				if err == nil {
					break
				}
				if i == 200 {
					t.Fatalf("server did not answer: %v; stderr: %s", err, errOut.String())
				}
				time.Sleep(10 * time.Millisecond)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 || !bytes.Equal(body, want) {
				t.Fatalf("status %d, body %q", resp.StatusCode, body)
			}

			// The access log line is written once the response is out.
			for i := 0; !strings.Contains(out.String(), "/"); i++ {
				if i == 500 {
					t.Fatalf("no access log on stdout: %q", out.String())
				}
				time.Sleep(10 * time.Millisecond)
			}

			cmd.Process.Signal(syscall.SIGTERM)
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("runtime did not stop on SIGTERM")
			}
			if code := cmd.ProcessState.ExitCode(); code != 128+15 {
				t.Fatalf("exit code %d, want 143; stderr: %s", code, errOut.String())
			}
			// The port is free again, so the guest is gone too.
			l, err := net.Listen("tcp", addr)
			if err != nil {
				t.Fatalf("address still in use after shutdown: %v", err)
			}
			l.Close()
		})
	}
}
