package host

import (
	"crypto/rand"
	"io"
	"net"
	"time"

	"github.com/genkami/llm-lab/esobridge/protocol"
)

// An op handler reads its arguments, performs the call and writes the
// response. The returned error is reserved for protocol violations; ordinary
// failures are reported to the guest through reply.
//
// Handlers always consume all of their arguments before replying, even when
// an early argument already makes the call fail, so that the stream stays in
// sync.
type opInfo struct {
	name string
	fn   func(*Host) error
}

var ops = [256]opInfo{
	protocol.OpArgsCount:  {"args_count", (*Host).opArgsCount},
	protocol.OpArgsGet:    {"args_get", (*Host).opArgsGet},
	protocol.OpEnvGet:     {"env_get", (*Host).opEnvGet},
	protocol.OpClockGet:   {"clock_get", (*Host).opClockGet},
	protocol.OpRandom:     {"random", (*Host).opRandom},
	protocol.OpSleep:      {"sleep", (*Host).opSleep},
	protocol.OpRead:       {"read", (*Host).opRead},
	protocol.OpWrite:      {"write", (*Host).opWrite},
	protocol.OpClose:      {"close", (*Host).opClose},
	protocol.OpSetTimeout: {"set_timeout", (*Host).opSetTimeout},
	protocol.OpOpen:       {"open", (*Host).opOpen},
	protocol.OpSeek:       {"seek", (*Host).opSeek},
	protocol.OpStat:       {"stat", (*Host).opStat},
	protocol.OpReaddir:    {"readdir", (*Host).opReaddir},
	protocol.OpMkdir:      {"mkdir", (*Host).opMkdir},
	protocol.OpRemove:     {"remove", (*Host).opRemove},
	protocol.OpRename:     {"rename", (*Host).opRename},
	protocol.OpListen:     {"listen", (*Host).opListen},
	protocol.OpAccept:     {"accept", (*Host).opAccept},
	protocol.OpDial:       {"dial", (*Host).opDial},
	protocol.OpShutdown:   {"shutdown", (*Host).opShutdown},
	protocol.OpAddr:       {"addr", (*Host).opAddr},
}

// writeBatch is how much write data is gathered before it is passed on.
const writeBatch = 32 << 10

// dialTimeout bounds how long dial may take.
const dialTimeout = 30 * time.Second

// name reads a bytes argument that names something. Over-long names come
// back as nil, which every consumer rejects with EINVAL.
func (h *Host) name(label string) ([]byte, error) {
	b, ok, err := h.in.Bytes(protocol.MaxName)
	if err != nil {
		return nil, err
	}
	if !ok {
		h.note("%s=<too long>", label)
		return nil, nil
	}
	h.note("%s=%q", label, b)
	return b, nil
}

func (h *Host) handleArg() (uint8, handle, error) {
	id, err := h.in.U8()
	if err != nil {
		return 0, nil, err
	}
	h.note("h=%d", id)
	return id, h.get(id), nil
}

func (h *Host) opArgsCount() error {
	h.reply(protocol.OK)
	h.out.U8(uint8(len(h.args)))
	return nil
}

func (h *Host) opArgsGet() error {
	i, err := h.in.U8()
	if err != nil {
		return err
	}
	h.note("index=%d", i)
	if int(i) >= len(h.args) {
		return h.reply(protocol.EINVAL)
	}
	h.reply(protocol.OK)
	h.out.String(h.args[i])
	return nil
}

func (h *Host) opEnvGet() error {
	name, err := h.name("name")
	if err != nil {
		return err
	}
	if name == nil {
		return h.reply(protocol.EINVAL)
	}
	v, ok := h.env[string(name)]
	if !ok {
		return h.reply(protocol.ENOENT)
	}
	h.reply(protocol.OK)
	h.out.String(v)
	return nil
}

func (h *Host) opClockGet() error {
	id, err := h.in.U8()
	if err != nil {
		return err
	}
	h.note("clock=%d", id)
	var v int64
	switch id {
	case protocol.ClockRealtime:
		v = time.Now().UnixNano()
	case protocol.ClockMonotonic:
		v = int64(time.Since(h.start))
	default:
		return h.reply(protocol.EINVAL)
	}
	h.reply(protocol.OK)
	h.out.Int(v)
	return nil
}

func (h *Host) opRandom() error {
	n, err := h.in.U8()
	if err != nil {
		return err
	}
	h.note("n=%d", n)
	var buf [255]byte
	rand.Read(buf[:n])
	h.reply(protocol.OK)
	h.out.Bytes(buf[:n])
	return nil
}

func (h *Host) opSleep() error {
	ms, err := h.in.Int()
	if err != nil {
		return err
	}
	h.note("millis=%d", ms)
	if ms < 0 || ms > int64((1<<63-1)/time.Millisecond) {
		return h.reply(protocol.EINVAL)
	}
	t := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer t.Stop()
	select {
	case <-t.C:
	case <-h.ctx.Done():
	}
	return h.reply(protocol.OK)
}

func (h *Host) opRead() error {
	_, hd, err := h.handleArg()
	if err != nil {
		return err
	}
	max, err := h.in.Int()
	if err != nil {
		return err
	}
	h.note("max=%d", max)
	if hd == nil {
		return h.reply(protocol.EBADF)
	}
	r, ok := hd.(io.Reader)
	if !ok {
		return h.reply(protocol.ENOTSUP)
	}
	if max <= 0 {
		return h.reply(protocol.EINVAL)
	}
	max = min(max, protocol.MaxRead)
	// Like read(2): block until there is something, then return what there
	// is. io.Reader may return 0, nil; retry in that case.
	var n int
	for n == 0 && err == nil {
		n, err = r.Read(h.rbuf[:max])
	}
	if n == 0 && err != io.EOF {
		return h.reply(toErrno(err))
	}
	h.note("-> %d bytes", n)
	h.reply(protocol.OK)
	h.out.Bytes(h.rbuf[:n])
	return nil
}

func (h *Host) opWrite() error {
	_, hd, err := h.handleArg()
	if err != nil {
		return err
	}
	w, _ := hd.(io.Writer)
	var werr error
	total := 0
	buf := h.wbuf[:0]
	for {
		c, err := h.in.NextChunk()
		if err != nil {
			return err
		}
		if c == nil {
			break
		}
		total += len(c)
		if w == nil || werr != nil {
			continue
		}
		buf = append(buf, c...)
		if len(buf) >= writeBatch {
			_, werr = w.Write(buf)
			buf = buf[:0]
		}
	}
	if w != nil && werr == nil && len(buf) > 0 {
		_, werr = w.Write(buf)
	}
	h.wbuf = buf[:0]
	h.note("%d bytes", total)
	switch {
	case hd == nil:
		return h.reply(protocol.EBADF)
	case w == nil:
		return h.reply(protocol.ENOTSUP)
	}
	return h.reply(toErrno(werr))
}

func (h *Host) opClose() error {
	id, err := h.in.U8()
	if err != nil {
		return err
	}
	h.note("h=%d", id)
	hd := h.release(id)
	if hd == nil {
		return h.reply(protocol.EBADF)
	}
	return h.reply(toErrno(hd.Close()))
}

func (h *Host) opSetTimeout() error {
	_, hd, err := h.handleArg()
	if err != nil {
		return err
	}
	ms, err := h.in.Int()
	if err != nil {
		return err
	}
	h.note("millis=%d", ms)
	if hd == nil {
		return h.reply(protocol.EBADF)
	}
	t, ok := hd.(timeouter)
	if !ok {
		return h.reply(protocol.ENOTSUP)
	}
	if ms < 0 || ms > int64((1<<63-1)/time.Millisecond) {
		return h.reply(protocol.EINVAL)
	}
	t.setTimeout(time.Duration(ms) * time.Millisecond)
	return h.reply(protocol.OK)
}

// replyHandle allocates a handle number for hd and sends it to the guest.
func (h *Host) replyHandle(hd handle) error {
	id, e := h.alloc(hd)
	if e != protocol.OK {
		return h.reply(e)
	}
	h.note("-> h=%d", id)
	h.reply(protocol.OK)
	h.out.U8(id)
	return nil
}

func (h *Host) opOpen() error {
	p, err := h.name("path")
	if err != nil {
		return err
	}
	flags, err := h.in.U8()
	if err != nil {
		return err
	}
	h.note("flags=0x%02x", flags)
	hd, e := h.fs.open(p, flags)
	if e != protocol.OK {
		return h.reply(e)
	}
	return h.replyHandle(hd)
}

func (h *Host) opSeek() error {
	_, hd, err := h.handleArg()
	if err != nil {
		return err
	}
	whence, err := h.in.U8()
	if err != nil {
		return err
	}
	off, err := h.in.Int()
	if err != nil {
		return err
	}
	h.note("whence=%d offset=%d", whence, off)
	if hd == nil {
		return h.reply(protocol.EBADF)
	}
	s, ok := hd.(io.Seeker)
	if !ok {
		return h.reply(protocol.ENOTSUP)
	}
	if whence > protocol.SeekEnd {
		return h.reply(protocol.EINVAL)
	}
	// The protocol's whence values are those of package io.
	pos, err := s.Seek(off, int(whence))
	if err != nil {
		return h.reply(toErrno(err))
	}
	h.reply(protocol.OK)
	h.out.Int(pos)
	return nil
}

func (h *Host) opStat() error {
	p, err := h.name("path")
	if err != nil {
		return err
	}
	fi, e := h.fs.stat(p)
	if e != protocol.OK {
		return h.reply(e)
	}
	h.reply(protocol.OK)
	h.out.U8(fileType(fi.Mode()))
	h.out.Int(fi.Size())
	h.out.Int(fi.ModTime().UnixNano())
	return nil
}

func (h *Host) opReaddir() error {
	_, hd, err := h.handleArg()
	if err != nil {
		return err
	}
	if hd == nil {
		return h.reply(protocol.EBADF)
	}
	d, ok := hd.(*dirHandle)
	if !ok {
		return h.reply(protocol.ENOTSUP)
	}
	ent, err := d.next()
	if err != nil {
		return h.reply(toErrno(err))
	}
	h.reply(protocol.OK)
	if ent == nil {
		h.out.U8(protocol.TypeNone)
		h.out.End()
		return nil
	}
	h.note("-> %q", ent.Name())
	h.out.U8(fileType(ent.Type()))
	h.out.String(ent.Name())
	return nil
}

func (h *Host) opMkdir() error {
	p, err := h.name("path")
	if err != nil {
		return err
	}
	return h.reply(h.fs.mkdir(p))
}

func (h *Host) opRemove() error {
	p, err := h.name("path")
	if err != nil {
		return err
	}
	return h.reply(h.fs.remove(p))
}

func (h *Host) opRename() error {
	from, err := h.name("from")
	if err != nil {
		return err
	}
	to, err := h.name("to")
	if err != nil {
		return err
	}
	return h.reply(h.fs.rename(from, to))
}

func (h *Host) opListen() error {
	a, err := h.name("addr")
	if err != nil {
		return err
	}
	if a == nil {
		return h.reply(protocol.EINVAL)
	}
	addr, e := checkAddr(h.listen, a)
	if e != protocol.OK {
		return h.reply(e)
	}
	var lc net.ListenConfig
	l, err := lc.Listen(h.ctx, "tcp", addr)
	if err != nil {
		return h.reply(toErrno(err))
	}
	return h.replyHandle(&listenerHandle{l: l.(*net.TCPListener)})
}

func (h *Host) opAccept() error {
	_, hd, err := h.handleArg()
	if err != nil {
		return err
	}
	if hd == nil {
		return h.reply(protocol.EBADF)
	}
	l, ok := hd.(*listenerHandle)
	if !ok {
		return h.reply(protocol.ENOTSUP)
	}
	c, err := l.accept()
	if err != nil {
		return h.reply(toErrno(err))
	}
	return h.replyHandle(newConnHandle(c))
}

func (h *Host) opDial() error {
	a, err := h.name("addr")
	if err != nil {
		return err
	}
	if a == nil {
		return h.reply(protocol.EINVAL)
	}
	addr, e := checkAddr(h.dial, a)
	if e != protocol.OK {
		return h.reply(e)
	}
	d := net.Dialer{Timeout: dialTimeout}
	c, err := d.DialContext(h.ctx, "tcp", addr)
	if err != nil {
		return h.reply(toErrno(err))
	}
	return h.replyHandle(newConnHandle(c.(*net.TCPConn)))
}

func (h *Host) opShutdown() error {
	_, hd, err := h.handleArg()
	if err != nil {
		return err
	}
	how, err := h.in.U8()
	if err != nil {
		return err
	}
	h.note("how=%d", how)
	if hd == nil {
		return h.reply(protocol.EBADF)
	}
	c, ok := hd.(*connHandle)
	if !ok {
		return h.reply(protocol.ENOTSUP)
	}
	switch how {
	case protocol.ShutdownRead:
		err = c.c.CloseRead()
	case protocol.ShutdownWrite:
		err = c.c.CloseWrite()
	case protocol.ShutdownBoth:
		err = c.c.CloseRead()
		if werr := c.c.CloseWrite(); err == nil {
			err = werr
		}
	default:
		return h.reply(protocol.EINVAL)
	}
	return h.reply(toErrno(err))
}

func (h *Host) opAddr() error {
	_, hd, err := h.handleArg()
	if err != nil {
		return err
	}
	which, err := h.in.U8()
	if err != nil {
		return err
	}
	h.note("which=%d", which)
	if hd == nil {
		return h.reply(protocol.EBADF)
	}
	a, ok := hd.(addresser)
	if !ok {
		return h.reply(protocol.ENOTSUP)
	}
	var addr net.Addr
	switch which {
	case protocol.AddrLocal:
		addr = a.localAddr()
	case protocol.AddrRemote:
		if addr = a.remoteAddr(); addr == nil {
			return h.reply(protocol.ENOTSUP)
		}
	default:
		return h.reply(protocol.EINVAL)
	}
	h.reply(protocol.OK)
	h.out.String(addr.String())
	return nil
}
