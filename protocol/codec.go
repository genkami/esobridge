package protocol

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
)

func itoa(v int64) string { return strconv.FormatInt(v, 10) }

// maxIntLen is the longest valid int encoding: "-9223372036854775808".
const maxIntLen = 20

// Reader decodes protocol values from a byte stream.
type Reader struct {
	r     *bufio.Reader
	chunk [MaxChunk]byte
}

// NewReader returns a Reader that reads from r.
func NewReader(r io.Reader) *Reader {
	return &Reader{r: bufio.NewReaderSize(r, 64<<10)}
}

// Buffered reports how many bytes can be read without blocking.
func (r *Reader) Buffered() int { return r.r.Buffered() }

// Op reads the first byte of a message. Unlike U8 it returns a bare io.EOF
// when the stream ends cleanly on a message boundary.
func (r *Reader) Op() (byte, error) { return r.r.ReadByte() }

// U8 reads a u8.
func (r *Reader) U8() (byte, error) {
	b, err := r.r.ReadByte()
	if err != nil {
		return 0, unexpected(err)
	}
	return b, nil
}

// Int reads an int.
func (r *Reader) Int() (int64, error) {
	var buf [maxIntLen]byte
	n := 0
	for {
		b, err := r.r.ReadByte()
		if err != nil {
			return 0, unexpected(err)
		}
		if b == '\n' {
			break
		}
		if n == len(buf) {
			return 0, fmt.Errorf("%w: int too long", ErrMalformed)
		}
		buf[n] = b
		n++
	}
	if n > 0 && buf[0] == '+' {
		return 0, fmt.Errorf("%w: invalid int %q", ErrMalformed, buf[:n])
	}
	v, err := strconv.ParseInt(string(buf[:n]), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: invalid int %q", ErrMalformed, buf[:n])
	}
	return v, nil
}

// NextChunk reads the next chunk of a bytes value. It returns a nil slice at
// the terminator. The slice is only valid until the next call on r.
func (r *Reader) NextChunk() ([]byte, error) {
	n, err := r.r.ReadByte()
	if err != nil {
		return nil, unexpected(err)
	}
	if n == 0 {
		return nil, nil
	}
	if _, err := io.ReadFull(r.r, r.chunk[:n]); err != nil {
		return nil, unexpected(err)
	}
	return r.chunk[:n], nil
}

// Bytes reads a whole bytes value. If it is longer than limit (and limit is
// not negative) the value is still consumed in full, but ok is false and data
// is nil.
func (r *Reader) Bytes(limit int) (data []byte, ok bool, err error) {
	ok = true
	for {
		c, err := r.NextChunk()
		if err != nil {
			return nil, false, err
		}
		if c == nil {
			if !ok {
				return nil, false, nil
			}
			if data == nil {
				data = []byte{}
			}
			return data, true, nil
		}
		if !ok {
			continue
		}
		if limit >= 0 && len(data)+len(c) > limit {
			ok, data = false, nil
			continue
		}
		data = append(data, c...)
	}
}

// ReadInto reads a whole bytes value into p and returns its length. A value
// longer than p is a protocol violation.
func (r *Reader) ReadInto(p []byte) (int, error) {
	n := 0
	for {
		c, err := r.NextChunk()
		if err != nil {
			return n, err
		}
		if c == nil {
			return n, nil
		}
		if len(c) > len(p)-n {
			return n, fmt.Errorf("%w: bytes value longer than requested", ErrMalformed)
		}
		n += copy(p[n:], c)
	}
}

func unexpected(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// Writer encodes protocol values. Write errors are sticky and reported by
// Flush.
type Writer struct {
	w   *bufio.Writer
	num [maxIntLen + 1]byte
}

// NewWriter returns a Writer that writes to w.
func NewWriter(w io.Writer) *Writer { return NewWriterSize(w, 64<<10) }

// NewWriterSize returns a Writer that buffers up to size bytes before it
// writes to w.
func NewWriterSize(w io.Writer, size int) *Writer {
	return &Writer{w: bufio.NewWriterSize(w, size)}
}

// U8 writes a u8.
func (w *Writer) U8(b byte) { w.w.WriteByte(b) }

// Int writes an int.
func (w *Writer) Int(v int64) {
	b := strconv.AppendInt(w.num[:0], v, 10)
	b = append(b, '\n')
	w.w.Write(b)
}

// Chunks writes p as zero or more chunks without the terminator, so that a
// bytes value can be produced incrementally. Finish it with End.
func (w *Writer) Chunks(p []byte) {
	for len(p) > 0 {
		n := min(len(p), MaxChunk)
		w.w.WriteByte(byte(n))
		w.w.Write(p[:n])
		p = p[n:]
	}
}

// End writes the terminator of a bytes value.
func (w *Writer) End() { w.w.WriteByte(0) }

// Bytes writes a complete bytes value.
func (w *Writer) Bytes(p []byte) {
	w.Chunks(p)
	w.End()
}

// String writes a complete bytes value.
func (w *Writer) String(s string) {
	for len(s) > 0 {
		n := min(len(s), MaxChunk)
		w.w.WriteByte(byte(n))
		w.w.WriteString(s[:n])
		s = s[n:]
	}
	w.End()
}

// Flush writes buffered data to the underlying writer.
func (w *Writer) Flush() error { return w.w.Flush() }

// AppendBytes appends the encoding of a bytes value to dst. It is meant for
// code generators that embed constants in guest programs.
func AppendBytes(dst, p []byte) []byte {
	for len(p) > 0 {
		n := min(len(p), MaxChunk)
		dst = append(dst, byte(n))
		dst = append(dst, p[:n]...)
		p = p[n:]
	}
	return append(dst, 0)
}
