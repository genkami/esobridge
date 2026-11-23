// Command httpd is the Go version of the Esobridge demo HTTP server: a
// static file server whose only access to files and the network is the
// Esobridge protocol on its standard input and output.
//
//	go build -o httpd-go ./examples/httpd/go
//	esobridge run --dir examples/www:/:ro --allow-listen 127.0.0.1:8080 \
//	    --arg 127.0.0.1:8080 -- ./httpd-go
package main

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/genkami/llm-lab/esobridge/guest"
)

const ioTimeout = 10 * time.Second

func main() {
	c := guest.Default()
	code := serve(c)
	c.Exit(code)
	os.Exit(int(code))
}

// serve runs the server and returns the exit code once it cannot go on.
func serve(c *guest.Client) uint8 {
	args, err := c.Args()
	if err != nil || len(args) != 1 {
		fmt.Fprintln(c.Stderr(), "httpd: usage: --arg HOST:PORT")
		return 2
	}
	l, err := c.Listen(args[0])
	if err != nil {
		fmt.Fprintf(c.Stderr(), "httpd: listen %s: %v\n", args[0], err)
		return 1
	}
	for {
		conn, err := l.Accept()
		if err != nil {
			fmt.Fprintf(c.Stderr(), "httpd: accept: %v\n", err)
			return 1
		}
		handle(c, conn)
		conn.Close()
	}
}

// handle answers the single request of a connection.
func handle(c *guest.Client, conn *guest.Conn) {
	conn.SetTimeout(ioTimeout)
	w := bufio.NewWriterSize(conn, 32<<10)
	defer w.Flush()

	req, err := http.ReadRequest(bufio.NewReader(conn))
	if err != nil {
		if err != io.EOF {
			respond(w, http.StatusBadRequest, nil, "Bad Request\n")
			logRequest(c, "-", "-", http.StatusBadRequest)
		}
		return
	}
	status := serveFile(c, w, req)
	logRequest(c, req.Method, req.URL.Path, status)
}

func serveFile(c *guest.Client, w *bufio.Writer, req *http.Request) int {
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		return respond(w, http.StatusMethodNotAllowed, []string{"Allow: GET, HEAD"}, "Method Not Allowed\n")
	}
	name := path.Clean("/" + req.URL.Path)
	if strings.HasSuffix(req.URL.Path, "/") {
		name = path.Join(name, "index.html")
	}
	fi, err := c.Stat(name)
	if err != nil || !fi.IsRegular() {
		return respond(w, http.StatusNotFound, nil, "Not Found\n")
	}
	f, err := c.Open(name, guest.O_READ)
	if err != nil {
		return respond(w, http.StatusNotFound, nil, "Not Found\n")
	}
	defer f.Close()

	fmt.Fprintf(w, "HTTP/1.0 200 OK\r\n"+
		"Server: esobridge-go\r\n"+
		"Content-Type: %s\r\n"+
		"Content-Length: %d\r\n"+
		"Last-Modified: %s\r\n"+
		"Connection: close\r\n\r\n",
		contentType(name), fi.Size, fi.ModTime.UTC().Format(http.TimeFormat))
	if req.Method == http.MethodGet {
		// Send exactly what the header promised, even if the file
		// changes underneath us.
		io.CopyN(w, f, fi.Size)
	}
	return http.StatusOK
}

func respond(w *bufio.Writer, status int, headers []string, body string) int {
	fmt.Fprintf(w, "HTTP/1.0 %d %s\r\nServer: esobridge-go\r\n", status, http.StatusText(status))
	for _, h := range headers {
		fmt.Fprintf(w, "%s\r\n", h)
	}
	fmt.Fprintf(w, "Content-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
	return status
}

func logRequest(c *guest.Client, method, path string, status int) {
	fmt.Fprintf(c.Stdout(), "%s %s %d\n", method, path, status)
}

var contentTypes = map[string]string{
	".css":  "text/css; charset=utf-8",
	".gif":  "image/gif",
	".htm":  "text/html; charset=utf-8",
	".html": "text/html; charset=utf-8",
	".ico":  "image/x-icon",
	".jpeg": "image/jpeg",
	".jpg":  "image/jpeg",
	".js":   "text/javascript; charset=utf-8",
	".json": "application/json",
	".md":   "text/markdown; charset=utf-8",
	".png":  "image/png",
	".svg":  "image/svg+xml",
	".txt":  "text/plain; charset=utf-8",
	".wasm": "application/wasm",
	".xml":  "text/xml; charset=utf-8",
}

func contentType(name string) string {
	if t, ok := contentTypes[strings.ToLower(path.Ext(name))]; ok {
		return t
	}
	return "application/octet-stream"
}
