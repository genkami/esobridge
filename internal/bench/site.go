package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// The todo fixture is the TODO list of a visitor with todoItems, the first
// three of them done. Only the site server answers it. Its body is built by
// the guest, so it is taken from the server after seeding and every later
// response must be byte-for-byte the same.

var todoItems = []string{
	"Brainfuck で HTTP サーバーを書く",
	"SQLite のファイル形式を読む",
	"varint の復号を確かめる",
	"Write the access log",
	"牛乳を買う",
	"<script> がエスケープされることを見る",
	"Read the PERF notes",
	"Whitespace 版の httpd を動かす",
	"Fix the bench & rerun",
	"週末にサイトを見直す",
}

var visitorRE = regexp.MustCompile(`visitor=([0-9a-f]{32})`)

// seedTodo creates the visitor on the site server at addr and returns the
// cookie header line and the list page.
func seedTodo(addr string) (cookie string, body []byte, err error) {
	resp, _, err := rawRequest(addr, "GET /todo/ HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n")
	if err != nil {
		return "", nil, err
	}
	m := visitorRE.FindStringSubmatch(resp.Header.Get("Set-Cookie"))
	if m == nil {
		return "", nil, fmt.Errorf("site: no visitor cookie (status %d)", resp.StatusCode)
	}
	cookie = "Cookie: visitor=" + m[1] + "\r\n"
	post := func(route, form string) error {
		resp, _, err := rawRequest(addr, fmt.Sprintf("POST /todo/%s HTTP/1.1\r\nHost: 127.0.0.1\r\n%sContent-Type: application/x-www-form-urlencoded\r\nContent-Length: %d\r\n\r\n%s",
			route, cookie, len(form), form))
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusSeeOther {
			return fmt.Errorf("site: POST /todo/%s: status %d", route, resp.StatusCode)
		}
		return nil
	}
	for _, t := range todoItems {
		if err := post("add", "title="+url.QueryEscape(t)); err != nil {
			return "", nil, err
		}
	}
	for id := 1; id <= 3; id++ {
		if err := post("toggle", fmt.Sprintf("id=%d", id)); err != nil {
			return "", nil, err
		}
	}
	resp, body, err = rawRequest(addr, string(requestFor("/todo/", cookie)))
	if err != nil {
		return "", nil, err
	}
	if resp.StatusCode != 200 || resp.Header.Get("Set-Cookie") != "" {
		return "", nil, fmt.Errorf("site: GET /todo/ with the cookie: status %d, Set-Cookie %q", resp.StatusCode, resp.Header.Get("Set-Cookie"))
	}
	if n := bytes.Count(body, []byte(`<span class="title">`)); n != len(todoItems) {
		return "", nil, fmt.Errorf("site: the list shows %d items, want %d", n, len(todoItems))
	}
	if n := bytes.Count(body, []byte(`<li class="done">`)); n != 3 {
		return "", nil, fmt.Errorf("site: the list shows %d done items, want 3", n)
	}
	if !bytes.Contains(body, []byte("&lt;script&gt;")) {
		return "", nil, fmt.Errorf("site: a title is not escaped")
	}
	return cookie, body, nil
}

// requestFor is the browser request for path with extra header lines.
func requestFor(path, extra string) []byte {
	req := browserRequest(path)
	return append(req[:len(req)-2:len(req)-2], []byte(extra+"\r\n")...)
}

func rawRequest(addr, req string) (*http.Response, []byte, error) {
	c, err := net.DialTimeout("tcp", addr, requestTimeout)
	if err != nil {
		return nil, nil, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(requestTimeout))
	if _, err := io.WriteString(c, req); err != nil {
		return nil, nil, err
	}
	method, _, _ := strings.Cut(req, " ")
	resp, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: method})
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return resp, body, err
}
