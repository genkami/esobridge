package demo

import (
	"strings"

	"github.com/genkami/llm-lab/esobridge/internal/bfgen"
	"github.com/genkami/llm-lab/esobridge/protocol"
)

// The list page. It is sent in pieces: the headers and the top of the page,
// one write per item, and the bottom. The body is delimited by the closing
// of the connection, so no length is needed in advance.

// listTop and listBottom are the page around the items.
var listTop, listBottom, _ = strings.Cut(Page("TODO", `<h1>TODO</h1>
<p class="lead">This list is a real SQLite database file, one per visitor. The Brainfuck server that built this page reads and rewrites that file itself, with no SQLite library.</p>
<form class="add" method="post" action="/todo/add"><input type="text" name="title" required placeholder="What needs doing?" aria-label="New item"> <button type="submit">Add</button></form>
<ul class="todos">
`+listItemsMarker+`</ul>
<p><a href="/todo/todo.db" download>Download your database</a> and read it with <code>sqlite3 todo.db "SELECT * FROM todos"</code></p>
<p class="note">Up to 20 items, titles up to 120 bytes. A list that is not updated for 7 days is deleted.</p>
`), listItemsMarker)

// listItemsMarker stands for the items while the page is cut in two.
const listItemsMarker = "\x00items\x00"

const listEmpty = `<li class="empty">No items yet.</li>
`

const (
	itemOpen  = "<li"
	itemDone  = ` class="done"`
	itemForm1 = `><form method="post" action="/todo/toggle"><input type="hidden" name="id" value="`
	itemForm2 = `"><button type="submit" class="check" title="Toggle done">&#10003;</button></form> <span class="title">`
	itemForm3 = `</span> <form method="post" action="/todo/delete"><input type="hidden" name="id" value="`
	itemForm4 = `"><button type="submit" class="delete">Delete</button></form></li>
`
)

// listStart sends the response headers of the list and, for a GET, the top
// of the page. A new visitor gets their cookie here.
func (s *site) listStart() {
	s.call(protocol.OpWrite, s.conn)
	s.str("HTTP/1.0 200 OK\r\nServer: " + serverName + "\r\nContent-Type: text/html; charset=utf-8\r\nCache-Control: no-store\r\n")
	s.IfNZ(s.newVisitor, func() {
		s.str("Set-Cookie: visitor=")
		for _, c := range s.vid {
			s.emit(1)
			s.Out(c)
		}
		s.str("; Path=/todo; Max-Age=604800; HttpOnly; SameSite=Lax\r\n")
	})
	s.str("Connection: close\r\n\r\n")
	s.IfEq(s.method, mGet, func() { s.str(listTop) })
	s.end()
	s.check()
	s.Set(s.resp, kSent)
}

// outID writes the id of the cell just parsed, whose digits are in dg,
// without leading zeros.
func (s *site) outID() {
	t := &s.td
	seen := s.cX
	s.Zero(seen)
	for i, d := range t.dg {
		if i < len(t.dg)-1 {
			s.IfNZ(d, func() { s.Set(seen, 1) })
			s.IfNZ(seen, func() { s.digitChunk(d) })
		} else {
			s.digitChunk(d)
		}
	}
	s.Zero(seen)
}

// digitChunk writes the digit in d as a one-byte chunk.
func (s *site) digitChunk(d int) {
	s.emit(1)
	s.Copy(d, s.cEmit, s.cT)
	s.Add(s.cEmit, '0')
	s.Out(s.cEmit)
	s.Zero(s.cEmit)
}

// escapedByte writes the byte in b for HTML.
func (s *site) escapedByte() {
	var cases []bfgen.Case
	for _, e := range []struct {
		c    byte
		text string
	}{{'&', "&amp;"}, {'<', "&lt;"}, {'>', "&gt;"}, {'"', "&quot;"}, {'\'', "&#39;"}} {
		cases = append(cases, bfgen.Case{Val: int(e.c), Body: func() { s.str(e.text) }})
	}
	s.Switch(s.b, cases, func() {
		s.emit(1)
		s.Out(s.b)
	})
}

// listItem writes one item. The title is read in pieces of at most 255
// bytes, each piece escaped on its way into one write.
func (s *site) listItem() {
	t := &s.td
	s.WCopy(t.rem, t.tl)
	s.Set(t.first, 1)
	s.seekWide(s.hDB, t.abs)
	s.seekDone()
	s.WToDigits(t.rid, t.dg)
	s.Set(t.more, 1)
	s.While(t.more, func() {
		s.Zero(t.take)
		s.scratch(1, func(c []int) {
			s.WLtConst(c[0], t.rem, 255)
			s.IfElseNZ(c[0], func() {
				s.Copy(t.rem.Lo, t.take, s.cT)
			}, func() { s.Set(t.take, 255) })
		})
		s.WSubByte(t.rem, t.take)
		s.WIsZero(t.last, t.rem)

		s.IfNZ(t.take, func() {
			s.bodyR.emitRead(&s.Gen)
			s.bodyR.receive(&s.Gen)
		})
		s.call(protocol.OpWrite, s.conn)
		s.IfNZ(t.first, func() {
			s.str(itemOpen)
			s.IfNZ(t.done, func() { s.str(itemDone) })
			s.str(itemForm1)
			s.outID()
			s.str(itemForm2)
		})
		s.While(t.take, func() {
			s.Add(t.take, -1)
			s.bodyR.next(&s.Gen)
			s.escapedByte()
		})
		s.IfNZ(t.last, func() {
			s.str(itemForm3)
			s.outID()
			s.str(itemForm4)
		})
		s.end()
		s.bodyR.drain(&s.Gen)
		s.check()
		s.Zero(t.first)
		s.Not(t.more, t.last)
	})
}

// listEnd writes the bottom of the page.
func (s *site) listEnd() {
	t := &s.td
	s.call(protocol.OpWrite, s.conn)
	s.scratch(1, func(c []int) {
		s.WIsZero(c[0], t.nn)
		s.IfNZ(c[0], func() { s.str(listEmpty) })
	})
	s.str(listBottom)
	s.end()
	s.check()
}
