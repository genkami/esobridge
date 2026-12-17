package sitegen

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// The trace page shows the --trace output of the site server delivering
// that very page. The page contains its own size (in the trace and in the
// Content-Length), so Generate renders and captures it until the capture
// stops changing.

// tracePath is the page whose delivery the trace page follows.
const tracePath = "/trace.html"

// shownAddr replaces the free port the capture listens on, so that the
// output does not change from run to run. It is the address README uses.
const shownAddr = "127.0.0.1:8080"

// traceRequest is the request of the capture: what curl sends for
// http://127.0.0.1:8080/trace.html, with a fixed User-Agent.
const traceRequest = "GET " + tracePath + " HTTP/1.1\r\nHost: " + shownAddr + "\r\nUser-Agent: curl/8.7.1\r\nAccept: */*\r\n\r\n"

// Trace is one captured delivery of the trace page.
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

// captureTrace starts a fresh server on www, requests the trace page once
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
			st.Phase = "起動"
			st.Note = "引数 0 (起動時の --arg " + shownAddr + ") を受け取る。応答のバイト列はテープに溜めず、そのまま次の listen の引数として送る。"
		case call == "listen" && strings.HasSuffix(args, "-> h=3"):
			st.Note = "TCP で待ち受ける。ホストはアドレスが --allow-listen に一致することを確かめてから listen し、ハンドル 3 を返す。"
		case call == "accept" && args == "h=3 -> h=4":
			st.Phase = "接続の受け付け"
			st.Note = "接続が来るまで待つ。受け付けた接続はハンドル 4 になる。"
		case call == "set_timeout" && args == "h=4 millis=10000":
			st.Note = "接続の読み書きに 10 秒の制限時間を付ける。この応答を待たずに、次の read も続けて送ってある。"
		case call == "read" && strings.HasPrefix(args, "h=4 max=4096 -> "):
			st.Phase = "リクエストの解釈"
			n := byteCount(args)
			if n != len(t.Request) {
				return nil, fmt.Errorf("trace: request read %d bytes, sent %d", n, len(t.Request))
			}
			st.Note = fmt.Sprintf("リクエストを最大 4096 バイトまとめて読む。届いた %d バイトが上のリクエストの全部。Brainfuck 側はこの応答を 1 バイトずつ取り出し、メソッド、パス、ヘッダーを解釈する。", n)
		case call == "open" && args == `path="/www`+tracePath+`" flags=0x01 -> h=5`:
			st.Phase = "ファイルを開く"
			st.Note = "パスの前に /www を付けて読み取り用に開く。/www は examples/site/www を読み取り専用でマウントした場所で、ここから外へは出られない。"
		case call == "stat" && args == `path="/www`+tracePath+`"`:
			st.Note = "同じパスの種類とサイズを聞く。open と続けて送り、2 つの応答を 1 回の往復で受け取る。サイズの 10 進の行は、そのまま Content-Length に書き写す。"
		case call == "write" && strings.HasPrefix(args, "h=4 ") && !headSent:
			st.Phase = "応答の送信"
			headSent = true
			if n := byteCount(args); n != len(t.Head) {
				return nil, fmt.Errorf("trace: head write of %d bytes, response head has %d", n, len(t.Head))
			}
			st.Note = fmt.Sprintf("ステータス行とヘッダー (%d バイト、下に全文)。Content-Type は拡張子 .html から決める。この応答を待たずに、最初の read も送ってある。", len(t.Head))
		case call == "read" && strings.HasPrefix(args, "h=5 max=65535 -> ") && byteCount(args) > 0:
			n := byteCount(args)
			if !bodyRead && n != t.BodySize {
				return nil, fmt.Errorf("trace: body read %d bytes, the page has %d", n, t.BodySize)
			}
			bodyRead = true
			st.Note = fmt.Sprintf("ファイルの本体を最大 65535 バイト読む。このページは %d バイトなので 1 回で全部届く。", n)
		case call == "write" && strings.HasPrefix(args, "h=4 "):
			st.Note = "read の応答を読みながら、その中身をそのまま write のリクエストとして接続に流す。本体はテープに溜めない。write を送り終えたら、その応答を待たずに次の read を送る。"
		case call == "read" && args == "h=5 max=65535 -> 0 bytes":
			st.Note = "空の応答はファイルの終わり。"
		case call == "close" && args == "h=5":
			st.Phase = "後始末"
			st.Note = "ファイルを閉じる。この呼び出しと続く 2 つは応答を待たずに送り、ステータスは最後にまとめて読む。"
		case call == "write" && strings.HasPrefix(args, "h=1 "):
			log := "GET " + tracePath + " 200\n"
			if n := byteCount(args); n != len(log) {
				return nil, fmt.Errorf("trace: log write of %d bytes, want %d", n, len(log))
			}
			st.Note = "アクセスログ「GET " + tracePath + " 200」を標準出力 (ハンドル 1) に書く。"
		case call == "close" && args == "h=4":
			st.Note = "接続を閉じる。HTTP/1.0 形式なので 1 つの接続で 1 リクエストだけを扱う。このあと accept に戻り、次の接続を待つ。"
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
