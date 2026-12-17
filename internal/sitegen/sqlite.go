package sitegen

import (
	"encoding/binary"
	"fmt"
	"html"
	"html/template"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The SQLite page explains which bytes of a TODO database change when one
// item is added. Both files are written by the Brainfuck guest through
// HTTP, on a fresh data directory, so they are the same on every run.

const pageSize = 4096

// The items before the addition, and the added one. The added title is
// long enough (68 bytes) that its serial type needs a two-byte varint;
// the prose of the SQLite page reads that varint (81 15 = 149).
var (
	itemsBefore = []string{"Write an HTTP server in Brainfuck", "Read the SQLite file format"}
	addedTitle  = "Buy milk, then return the Brainfuck books to the library on the way."
)

// DBDiff is the before and after of one addition.
type DBDiff struct {
	Before, After []byte
	AddedTitle    string
	Fields        []Field
	CellsBefore   int
	Reserved      int
	Dump          template.HTML
}

// Field is a run of bytes with one meaning. Start and End are offsets in
// the file, End excluded.
type Field struct {
	Class, Name string
	Start, End  int
	Meaning     string
	Changed     bool
}

// hex shows the bytes of f in b for the table: a run of zeros by its
// length, and a long field by its first bytes (the dump shows the rest).
func (f Field) hex(b []byte) string {
	v := b[f.Start:f.End]
	if len(v) > 2 && strings.Count(string(v), "\x00") == len(v) {
		return fmt.Sprintf("%d bytes of 00", len(v))
	}
	if len(v) > 8 {
		return hexBytes(v[:8]) + " …"
	}
	return hexBytes(v)
}

// HexBefore and HexAfter are for the templates.
func (d *DBDiff) HexBefore(f Field) string { return f.hex(d.Before) }
func (d *DBDiff) HexAfter(f Field) string  { return f.hex(d.After) }

var cookieRE = regexp.MustCompile(`visitor=([0-9a-f]{32})`)

// captureDB adds itemsBefore, marks the first done, and adds addedTitle,
// keeping a copy of the database before the last addition.
func captureDB(r *runner, www string) (*DBDiff, error) {
	s, err := r.start(www)
	if err != nil {
		return nil, err
	}
	defer s.stop()
	resp, err := s.do("GET /todo/ HTTP/1.1\r\nHost: " + shownAddr + "\r\n\r\n")
	if err != nil {
		return nil, err
	}
	m := cookieRE.FindSubmatch(resp)
	if m == nil {
		return nil, fmt.Errorf("sqlite capture: no visitor cookie in %.200q", resp)
	}
	visitor := string(m[1])
	post := func(route, body string) error {
		resp, err := s.do(fmt.Sprintf("POST /todo/%s HTTP/1.1\r\nHost: %s\r\nCookie: visitor=%s\r\nContent-Type: application/x-www-form-urlencoded\r\nContent-Length: %d\r\n\r\n%s",
			route, shownAddr, visitor, len(body), body))
		if err != nil {
			return err
		}
		if !strings.HasPrefix(string(resp), "HTTP/1.0 303 ") {
			return fmt.Errorf("sqlite capture: POST /todo/%s: %.200q", route, resp)
		}
		return nil
	}
	for _, title := range itemsBefore {
		if err := post("add", "title="+url.QueryEscape(title)); err != nil {
			return nil, err
		}
	}
	if err := post("toggle", "id=1"); err != nil {
		return nil, err
	}
	db := filepath.Join(r.data, visitor+".db")
	before, err := os.ReadFile(db)
	if err != nil {
		return nil, err
	}
	if err := post("add", "title="+url.QueryEscape(addedTitle)); err != nil {
		return nil, err
	}
	after, err := os.ReadFile(db)
	if err != nil {
		return nil, err
	}
	return explainDiff(before, after)
}

// explainDiff names the bytes that changed. Every changed byte must belong
// to a field, so the page cannot leave a change unexplained.
func explainDiff(before, after []byte) (*DBDiff, error) {
	if len(before) != 2*pageSize || len(after) != 2*pageSize {
		return nil, fmt.Errorf("sqlite: files of %d and %d bytes", len(before), len(after))
	}
	d := &DBDiff{Before: before, After: after, AddedTitle: addedTitle, Reserved: int(after[20])}
	u16 := func(b []byte, off int) int { return int(binary.BigEndian.Uint16(b[off:])) }
	u32 := func(b []byte, off int) uint32 { return binary.BigEndian.Uint32(b[off:]) }
	p2 := pageSize
	nBefore, nAfter := u16(before, p2+3), u16(after, p2+3)
	d.CellsBefore = nBefore
	if nAfter != nBefore+1 {
		return nil, fmt.Errorf("sqlite: cell count %d -> %d", nBefore, nAfter)
	}
	ptrOff := p2 + 8 + 2*(nAfter-1)
	cell := p2 + u16(after, ptrOff)
	add := func(class, name string, start, end int, meaning string) {
		d.Fields = append(d.Fields, Field{Class: class, Name: name, Start: start, End: end, Meaning: meaning})
	}
	add("counter", "file change counter", 24, 28, fmt.Sprintf("Goes up by 1 on every write: %d to %d", u32(before, 24), u32(after, 24)))
	add("counter", "version-valid-for", 92, 96, fmt.Sprintf("Gets the same value as the change counter, %d. sqlite3 trusts the database size in pages in the header (bytes 28 to 31) only when this value equals the change counter", u32(after, 92)))
	add("count", "cell count", p2+3, p2+5, fmt.Sprintf("The number of cells on page 2: %d to %d", nBefore, nAfter))
	add("start", "start of the cell content area", p2+5, p2+7, fmt.Sprintf("Where the first cell starts within the page: %d to %d (it moves forward by the %d bytes of the new cell)", u16(before, p2+5), u16(after, p2+5), u16(before, p2+5)-u16(after, p2+5)))
	add("ptr", "new cell pointer", ptrOff, ptrOff+2, fmt.Sprintf("Where the new cell starts within the page, %d. The pointer array is in rowid order", u16(after, ptrOff)))

	// The new cell: [payload length][rowid][header length][types...][title].
	pos := cell
	varint := func(class, name, what string) (uint64, error) {
		v, n := readVarint(after[pos:])
		if n == 0 {
			return 0, fmt.Errorf("sqlite: bad varint at %d", pos)
		}
		add(class, name, pos, pos+n, fmt.Sprintf("%s. Value %d (a %d-byte varint)", what, v, n))
		pos += n
		return v, nil
	}
	payload, err := varint("cell-len", "payload length", "The bytes of the record header and the title together")
	if err != nil {
		return nil, err
	}
	rowid, err := varint("cell-rowid", "rowid", "The value of the id column: the largest rowid + 1")
	if err != nil {
		return nil, err
	}
	recStart := pos
	hlen, err := varint("cell-hlen", "record header length", "The bytes of the header, this value included")
	if err != nil {
		return nil, err
	}
	idType, err := varint("cell-type", "type of id", "0 is NULL. An INTEGER PRIMARY KEY column is an alias of the rowid, so its value is not stored in the record")
	if err != nil {
		return nil, err
	}
	titleType, err := varint("cell-type", "type of title", "An odd type of 13 or more is TEXT of (type - 13) / 2 bytes")
	if err != nil {
		return nil, err
	}
	doneType, err := varint("cell-type", "type of completed", "8 is the integer 0 (9 is 1). The type is the value, so the record body holds 0 bytes for it")
	if err != nil {
		return nil, err
	}
	titleLen := int(titleType-13) / 2
	if idType != 0 || titleType < 13 || titleType%2 == 0 || doneType != 8 || int(hlen) != pos-recStart ||
		int(payload) != int(hlen)+titleLen || string(after[pos:pos+titleLen]) != addedTitle || rowid != uint64(nBefore+1) {
		return nil, fmt.Errorf("sqlite: the new cell is not the canonical form of %q", addedTitle)
	}
	add("cell-title", "value of title", pos, pos+titleLen, fmt.Sprintf("\"%s\" in UTF-8 (%d bytes)", addedTitle, titleLen))

	for i := range d.Fields {
		f := &d.Fields[i]
		f.Changed = string(before[f.Start:f.End]) != string(after[f.Start:f.End])
	}
	for off := range after {
		if before[off] != after[off] && d.field(off) == nil {
			return nil, fmt.Errorf("sqlite: byte %d changed (%02x -> %02x) and no field explains it", off, before[off], after[off])
		}
	}
	d.Dump = d.dump()
	return d, nil
}

func (d *DBDiff) field(off int) *Field {
	for i := range d.Fields {
		if f := &d.Fields[i]; off >= f.Start && off < f.End {
			return f
		}
	}
	return nil
}

// dump renders the 16-byte rows that hold a field, before and after.
// Rows that did not change are shown once.
func (d *DBDiff) dump() template.HTML {
	rows := map[int]bool{}
	for _, f := range d.Fields {
		for off := f.Start; off < f.End; off++ {
			rows[off/16*16] = true
		}
	}
	var b strings.Builder
	b.WriteString(`<pre class="hexdump">`)
	prev := -1
	for row := 0; row < len(d.After); row += 16 {
		if !rows[row] {
			continue
		}
		if prev >= 0 && row != prev+16 {
			b.WriteString("<span class=\"gap\">  …</span>\n")
		}
		if row == pageSize || (prev < pageSize && row > pageSize) {
			b.WriteString("<span class=\"gap\">  ── page 2 (from byte 4096 of the file) ──</span>\n")
		}
		prev = row
		changed := string(d.Before[row:row+16]) != string(d.After[row:row+16])
		if changed {
			d.dumpRow(&b, "-", d.Before, row)
			d.dumpRow(&b, "+", d.After, row)
		} else {
			d.dumpRow(&b, " ", d.After, row)
		}
	}
	b.WriteString("</pre>")
	return template.HTML(b.String())
}

func (d *DBDiff) dumpRow(b *strings.Builder, mark string, data []byte, row int) {
	cls := map[string]string{"-": "before", "+": "after", " ": "same"}[mark]
	fmt.Fprintf(b, `<span class="%s">%s %04x `, cls, mark, row)
	for i := 0; i < 16; i++ {
		off := row + i
		if i == 8 {
			b.WriteString(" ")
		}
		hex := fmt.Sprintf("%02x", data[off])
		if f := d.field(off); f != nil && mark != "-" {
			chg := ""
			if d.Before[off] != d.After[off] {
				chg = " chg"
			}
			fmt.Fprintf(b, ` <span class="f-%s%s">%s</span>`, f.Class, chg, hex)
		} else if f != nil && d.Before[off] != d.After[off] {
			fmt.Fprintf(b, ` <span class="old">%s</span>`, hex)
		} else {
			b.WriteString(" " + hex)
		}
	}
	b.WriteString("  ")
	for i := 0; i < 16; i++ {
		c := data[row+i]
		if c >= 0x20 && c < 0x7f {
			b.WriteString(html.EscapeString(string(rune(c))))
		} else {
			b.WriteString(".")
		}
	}
	b.WriteString("</span>\n")
}

// readVarint decodes an SQLite varint (big-endian groups of 7 bits, high
// bit set on every byte but the last; the ninth byte has 8 bits). It
// returns 0 bytes for a truncated varint.
func readVarint(b []byte) (uint64, int) {
	var v uint64
	for i := 0; i < 9 && i < len(b); i++ {
		if i == 8 {
			return v<<8 | uint64(b[i]), 9
		}
		v = v<<7 | uint64(b[i]&0x7f)
		if b[i] < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}

func hexBytes(b []byte) string {
	parts := make([]string, len(b))
	for i, c := range b {
		parts[i] = fmt.Sprintf("%02x", c)
	}
	return strings.Join(parts, " ")
}
