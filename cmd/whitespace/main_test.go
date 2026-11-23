package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommands(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "echo.wsa")
	os.WriteFile(src, []byte("; echo one byte\n\tpush 0\n\treadc\n\tpush 0\n\tload\n\toutc\n\tend\n"), 0o644)
	bad := filepath.Join(dir, "bad.wsa")
	os.WriteFile(bad, []byte("push 1\nfrob\n"), 0o644)
	crash := filepath.Join(dir, "crash.wsa")
	os.WriteFile(crash, []byte("add\n"), 0o644)

	exec := func(stdin string, args ...string) (string, string, int) {
		var out, errOut bytes.Buffer
		status := run(args, strings.NewReader(stdin), &out, &errOut)
		return out.String(), errOut.String(), status
	}

	// asm writes next to the source by default.
	if _, errOut, status := exec("", "asm", src); status != 0 {
		t.Fatalf("asm: status %d, stderr %q", status, errOut)
	}
	ws := filepath.Join(dir, "echo.ws")
	code, err := os.ReadFile(ws)
	if err != nil || strings.Trim(string(code), " \t\n") != "" {
		t.Fatalf("asm output: %q, %v", code, err)
	}
	if out, _, status := exec("", "asm", "-o", "-", src); status != 0 || out != string(code) {
		t.Fatalf("asm -o -: status %d, %d bytes", status, len(out))
	}

	if out, errOut, status := exec("Z", "run", ws); status != 0 || out != "Z" {
		t.Fatalf("run: status %d, stdout %q, stderr %q", status, out, errOut)
	}
	if out, _, status := exec("", "disasm", ws); status != 0 || out != "\tpush 0\n\treadc\n\tpush 0\n\tload\n\toutc\n\tend\n" {
		t.Fatalf("disasm: status %d, stdout %q", status, out)
	}

	if _, errOut, status := exec("", "asm", bad); status != 1 || !strings.Contains(errOut, "bad.wsa: line 2: unknown instruction") {
		t.Fatalf("asm error: status %d, stderr %q", status, errOut)
	}
	exec("", "asm", crash)
	if _, errOut, status := exec("", "run", filepath.Join(dir, "crash.ws")); status != 1 || !strings.Contains(errOut, "stack underflow") {
		t.Fatalf("runtime error: status %d, stderr %q", status, errOut)
	}
	if _, errOut, status := exec("", "run", src); status != 1 || !strings.Contains(errOut, "echo.wsa: line") {
		t.Fatalf("running assembly as whitespace: status %d, stderr %q", status, errOut)
	}
	for _, args := range [][]string{nil, {"run"}, {"frob", ws}, {"run", ws, ws}} {
		if _, errOut, status := exec("", args...); status != 2 || !strings.Contains(errOut, "usage:") {
			t.Errorf("%v: status %d, stderr %q", args, status, errOut)
		}
	}
	if _, _, status := exec("", "run", filepath.Join(dir, "missing.ws")); status != 1 {
		t.Errorf("missing file: status %d", status)
	}
}
