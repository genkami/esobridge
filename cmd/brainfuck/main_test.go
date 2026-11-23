package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	dir := t.TempDir()
	write := func(name, src string) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(src), 0o644)
		return p
	}
	cat := write("cat.bf", ",[.,]")
	eof := write("eof.bf", ",.")
	bad := write("bad.bf", "+\n  ]")
	far := write("far.bf", ">>>>>>>>>>+.")

	tests := []struct {
		name       string
		args       []string
		stdin      string
		wantOut    string
		wantErr    string
		wantStatus int
	}{
		{"cat", []string{"run", cat}, "hello", "hello", "", 0},
		{"eof default", []string{"run", eof}, "", "\x00", "", 0},
		{"eof 255", []string{"run", "--eof", "255", eof}, "", "\xff", "", 0},
		{"eof unchanged", []string{"run", "--eof=unchanged", eof}, "", "\x00", "", 0},
		{"cells", []string{"run", "--cells", "5", far}, "", "", "past the last cell", 1},
		{"syntax error", []string{"run", bad}, "", "", "bad.bf:2:3: unmatched ]", 1},
		{"missing file", []string{"run", filepath.Join(dir, "nope.bf")}, "", "", "no such file", 1},
		{"no args", nil, "", "", "usage:", 2},
		{"no file", []string{"run"}, "", "", "usage:", 2},
		{"bad eof", []string{"run", "--eof", "x", eof}, "", "", "invalid --eof", 2},
		{"bad command", []string{"compile", cat}, "", "", "usage:", 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			status := run(tt.args, strings.NewReader(tt.stdin), &out, &errOut)
			if status != tt.wantStatus || out.String() != tt.wantOut || !strings.Contains(errOut.String(), tt.wantErr) {
				t.Fatalf("status %d, stdout %q, stderr %q", status, out.String(), errOut.String())
			}
		})
	}
}
