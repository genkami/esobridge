package protocol

import (
	"bytes"
	"errors"
	"io"
	"math"
	"strings"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	long := bytes.Repeat([]byte("x"), 1000)
	w.U8(7)
	w.Int(0)
	w.Int(-42)
	w.Int(math.MaxInt64)
	w.Int(math.MinInt64)
	w.Bytes(nil)
	w.Bytes([]byte("hi"))
	w.Bytes(long)
	w.String(string(long[:255]))
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}

	r := NewReader(&buf)
	if b, err := r.U8(); err != nil || b != 7 {
		t.Fatalf("U8 = %d, %v", b, err)
	}
	for _, want := range []int64{0, -42, math.MaxInt64, math.MinInt64} {
		if v, err := r.Int(); err != nil || v != want {
			t.Fatalf("Int = %d, %v; want %d", v, err, want)
		}
	}
	for _, want := range [][]byte{{}, []byte("hi"), long, long[:255]} {
		got, ok, err := r.Bytes(-1)
		if err != nil || !ok || !bytes.Equal(got, want) {
			t.Fatalf("Bytes = %d bytes, %v, %v; want %d bytes", len(got), ok, err, len(want))
		}
	}
	if _, err := r.Op(); err != io.EOF {
		t.Fatalf("Op at end = %v, want io.EOF", err)
	}
}

func TestBytesEncoding(t *testing.T) {
	got := AppendBytes(nil, []byte("Hi"))
	if want := []byte{2, 'H', 'i', 0}; !bytes.Equal(got, want) {
		t.Errorf("AppendBytes = %v, want %v", got, want)
	}
	got = AppendBytes(nil, bytes.Repeat([]byte{1}, 256))
	if len(got) != 1+255+1+1+1 || got[0] != 255 || got[256] != 1 || got[258] != 0 {
		t.Errorf("unexpected chunking of 256 bytes: len %d", len(got))
	}
}

func TestBytesLimitKeepsSync(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	w.Bytes(bytes.Repeat([]byte("a"), 600))
	w.U8(99)
	w.Flush()
	r := NewReader(&buf)
	data, ok, err := r.Bytes(500)
	if err != nil || ok || data != nil {
		t.Fatalf("Bytes = %v, %v, %v; want nil, false, nil", data, ok, err)
	}
	if b, _ := r.U8(); b != 99 {
		t.Fatalf("stream out of sync: next byte %d", b)
	}
}

func TestMalformed(t *testing.T) {
	for _, in := range []string{"\n", "abc\n", "+1\n", "1 \n", "9223372036854775808\n", strings.Repeat("1", 30) + "\n"} {
		if _, err := NewReader(strings.NewReader(in)).Int(); !errors.Is(err, ErrMalformed) {
			t.Errorf("Int(%q) error = %v, want ErrMalformed", in, err)
		}
	}
	if _, err := NewReader(strings.NewReader("12")).Int(); err != io.ErrUnexpectedEOF {
		t.Errorf("truncated int: %v", err)
	}
	if _, _, err := NewReader(strings.NewReader("\x05ab")).Bytes(-1); err != io.ErrUnexpectedEOF {
		t.Errorf("truncated bytes: %v", err)
	}
	if _, err := NewReader(strings.NewReader("\x03abc\x00")).ReadInto(make([]byte, 2)); !errors.Is(err, ErrMalformed) {
		t.Errorf("ReadInto overflow: %v", err)
	}
}

func TestValidOpenFlags(t *testing.T) {
	valid := []uint8{OpenRead, OpenWrite, OpenRead | OpenWrite, OpenWrite | OpenCreate | OpenTrunc,
		OpenWrite | OpenCreate | OpenExcl, OpenWrite | OpenAppend, OpenDirectory, OpenDirectory | OpenRead}
	invalid := []uint8{0, OpenCreate, OpenRead | OpenCreate, OpenRead | OpenTrunc, OpenWrite | OpenExcl,
		OpenDirectory | OpenWrite, OpenDirectory | OpenCreate, 0x80, OpenRead | 0x80}
	for _, f := range valid {
		if !ValidOpenFlags(f) {
			t.Errorf("ValidOpenFlags(%#x) = false", f)
		}
	}
	for _, f := range invalid {
		if ValidOpenFlags(f) {
			t.Errorf("ValidOpenFlags(%#x) = true", f)
		}
	}
}
