package sitegen

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// The top page ends with the --trace output of the site server delivering
// that very page. The page contains its own size (in the trace and in the
// Content-Length), so Generate renders and captures it until the capture
// stops changing.

// tracePage is the page that shows the capture, and tracePath the request
// path that serves it: the server appends index.html to a path that ends
// in a slash.
const (
	tracePage = "index.html"
	tracePath = "/"
)

// shownAddr replaces the free port the capture listens on, so that the
// output does not change from run to run. It is the address README uses.
const shownAddr = "127.0.0.1:8080"

// traceRequest is the request of the capture: what curl sends for
// http://127.0.0.1:8080/, with a fixed User-Agent.
const traceRequest = "GET " + tracePath + " HTTP/1.1\r\nHost: " + shownAddr + "\r\nUser-Agent: curl/8.7.1\r\nAccept: */*\r\n\r\n"

// Trace is one captured delivery of the top page.
type Trace struct {
	Request  string // the request as sent
	Head     string // the response head, up to and including the blank line
	BodySize int
	Steps    []Step
}

// PerConnection is the number of calls for the request, without the two
// calls that start the server.
func (t *Trace) PerConnection() int { return max(len(t.Steps)-2, 0) }

// Step is one traced call and what it does.
type Step struct {
	Phase string // set on the first call of a phase
	Line  string
	Note  string
}

// captureTrace starts a fresh server on www, requests the top page once
// and returns the calls from the start of the server to the close of that
// connection.
func captureTrace(r *runner, www string) (*Trace, error) {
	s, err := r.start(www)
	if err != nil {
		return nil, err
	}
	resp, err := s.do(traceRequest)
	if err != nil {
		s.stop()
		return nil, err
	}
	head, body, ok := bytes.Cut(resp, []byte("\r\n\r\n"))
	if !ok || !bytes.HasPrefix(head, []byte("HTTP/1.0 200 ")) {
		s.stop()
		return nil, fmt.Errorf("trace capture: unexpected response %.200q", resp)
	}
	// The close of the connection is traced after the call returns, which
	// may be just after the client saw the end of the response.
	closed := func(t string) bool { return strings.Contains(t, "esobridge: close(h=4) = OK\n") }
	if err := s.waitTrace(closed); err != nil {
		s.stop()
		return nil, err
	}
	raw := s.trace.String()
	if err := s.stop(); err != nil {
		return nil, err
	}
	raw = raw[:strings.Index(raw, "esobridge: close(h=4) = OK\n")+len("esobridge: close(h=4) = OK\n")]
	raw = strings.ReplaceAll(raw, s.addr, shownAddr)
	t := &Trace{Request: traceRequest, Head: string(head) + "\r\n\r\n", BodySize: len(body)}
	t.Steps, err = annotate(raw, t)
	return t, err
}

var traceLine = regexp.MustCompile(`^esobridge: (\w+)\((.*)\) = (\w+)$`)

// annotate explains every call of the capture. A call it does not expect
// is an error: when the server changes, the explanations must change too.
func annotate(raw string, t *Trace) ([]Step, error) {
	var steps []Step
	headSent, bodyRead := false, false
	for _, line := range strings.Split(strings.TrimSuffix(raw, "\n"), "\n") {
		m := traceLine.FindStringSubmatch(line)
		if m == nil || m[3] != "OK" {
			return nil, fmt.Errorf("trace: unexpected line %q", line)
		}
		call, args := m[1], m[2]
		st := Step{Line: strings.TrimPrefix(line, "esobridge: ")}
		switch {
		case call == "args_get" && args == "index=0":
			st.Phase = "Startup"
			st.Note = "Gets argument 0 (the --arg " + shownAddr + " given at startup). The bytes of the response do not stay on the tape: they go straight out as the argument of the next listen."
		case call == "listen" && strings.HasSuffix(args, "-> h=3"):
			st.Note = "Listens on TCP. The host checks that the address matches --allow-listen, listens, and returns handle 3."
		case call == "accept" && args == "h=3 -> h=4":
			st.Phase = "Accepting the connection"
			st.Note = "Waits for a connection. The accepted connection becomes handle 4."
		case call == "set_timeout" && args == "h=4 millis=10000":
			st.Note = "Puts a 10-second time limit on reads and writes of the connection. The next read was sent right after this call, without waiting for its response."
		case call == "read" && strings.HasPrefix(args, "h=4 max=4096 -> "):
			st.Phase = "Parsing the request"
			n := byteCount(args)
			if n != len(t.Request) {
				return nil, fmt.Errorf("trace: request read %d bytes, sent %d", n, len(t.Request))
			}
			st.Note = fmt.Sprintf("Reads up to 4096 bytes of the request at once. The %d bytes that arrive are the whole request above. The Brainfuck side takes the response one byte at a time and parses the method, the path and the headers.", n)
		case call == "open" && args == `path="/www`+tracePath+tracePage+`" flags=0x01 -> h=5`:
			st.Phase = "Opening the file"
			st.Note = "Puts /www in front of the path and, because the path ends in a slash, " + tracePage + " after it, then opens the file for reading. /www is where examples/site/www is mounted read-only, and nothing outside it can be reached."
		case call == "stat" && args == `path="/www`+tracePath+tracePage+`"`:
			st.Note = "Asks for the type and size of the same path. It is sent right after the open, so both responses come back in one round trip. The decimal line of the size is copied as it is into Content-Length."
		case call == "write" && strings.HasPrefix(args, "h=4 ") && !headSent:
			st.Phase = "Sending the response"
			headSent = true
			if n := byteCount(args); n != len(t.Head) {
				return nil, fmt.Errorf("trace: head write of %d bytes, response head has %d", n, len(t.Head))
			}
			st.Note = fmt.Sprintf("The status line and the headers (%d bytes, shown in full below). A path that ends in a slash always gets text/html as its Content-Type, without a look at the extension register. The first read was sent without waiting for this response.", len(t.Head))
		case call == "read" && strings.HasPrefix(args, "h=5 max=65535 -> ") && byteCount(args) > 0:
			n := byteCount(args)
			if !bodyRead && n != t.BodySize {
				return nil, fmt.Errorf("trace: body read %d bytes, the page has %d", n, t.BodySize)
			}
			bodyRead = true
			st.Note = fmt.Sprintf("Reads up to 65535 bytes of the file. This page is %d bytes, so it all arrives at once.", n)
		case call == "write" && strings.HasPrefix(args, "h=4 "):
			st.Note = "While it reads the response of the read, it streams the data straight into a write request on the connection. The body does not stay on the tape. Once the write is sent, the next read goes out without waiting for its response."
		case call == "read" && args == "h=5 max=65535 -> 0 bytes":
			st.Note = "An empty response is the end of the file."
		case call == "close" && args == "h=5":
			st.Phase = "Cleaning up"
			st.Note = "Closes the file. This call and the next two are sent without waiting, and their statuses are read together at the end."
		case call == "write" && strings.HasPrefix(args, "h=1 "):
			log := "GET " + tracePath + " 200\n"
			if n := byteCount(args); n != len(log) {
				return nil, fmt.Errorf("trace: log write of %d bytes, want %d", n, len(log))
			}
			st.Note = "Writes the access log line \"GET " + tracePath + " 200\" to standard output (handle 1)."
		case call == "close" && args == "h=4":
			st.Note = "Closes the connection. Responses are HTTP/1.0, so each connection carries one request. The server then goes back to accept and waits for the next connection."
		default:
			return nil, fmt.Errorf("trace: no explanation for %q", line)
		}
		steps = append(steps, st)
	}
	if !headSent || !bodyRead {
		return nil, fmt.Errorf("trace: incomplete capture:\n%s", raw)
	}
	return steps, nil
}

// byteCount returns N of a trace argument list ending in "N bytes".
func byteCount(args string) int {
	f := strings.Fields(args)
	if len(f) < 2 || f[len(f)-1] != "bytes" {
		return -1
	}
	n, err := strconv.Atoi(f[len(f)-2])
	if err != nil {
		return -1
	}
	return n
}
