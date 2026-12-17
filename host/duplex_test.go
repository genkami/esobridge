package host

import (
	"bytes"
	"io"
	"os"
	"testing"
	"time"
)

// A response larger than the pipe must not block the host: Write returns
// at once, and Read still delivers the guest's next request while the
// guest has not read the response yet.
func TestFileDuplexWritesWhileReading(t *testing.T) {
	if !canSelect {
		t.Skip("no select(2) on this platform")
	}
	reqR, reqW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	respR, respW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, f := range []*os.File{reqR, reqW, respR, respW} {
			f.Close()
		}
	}()
	d := newFileDuplex(reqR, respW)
	if d == nil {
		t.Fatal("pipes not usable")
	}
	resp := bytes.Repeat([]byte("response"), 1<<15) // 256 KiB, more than any pipe holds

	wrote := make(chan error, 1)
	go func() { _, err := d.Write(resp); wrote <- err }()
	select {
	case err := <-wrote:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Write blocked on a response nobody reads yet")
	}

	// The guest reads the response while it sends its next request.
	got := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(io.LimitReader(respR, int64(len(resp))))
		got <- b
	}()
	reqW.Write([]byte("next request"))
	buf := make([]byte, 64)
	n, err := d.Read(buf)
	if err != nil || string(buf[:n]) != "next request" {
		t.Fatalf("Read = %q, %v", buf[:n], err)
	}
	if err := d.flush(); err != nil {
		t.Fatal(err)
	}
	if b := <-got; !bytes.Equal(b, resp) {
		t.Fatalf("guest received %d bytes, want %d", len(b), len(resp))
	}
}
