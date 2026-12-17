package demo

import (
	"bytes"
	"io"
	"testing"

	"github.com/genkami/llm-lab/esobridge/internal/brainfuck"
	"github.com/genkami/llm-lab/esobridge/protocol"
)

// browserRequest is the size of a desktop browser's navigation request.
const browserRequest = "GET /docs/guide.html HTTP/1.1\r\n" +
	"Host: 127.0.0.1\r\n" +
	"User-Agent: Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36\r\n" +
	"Accept: text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8\r\n" +
	"Accept-Language: en-US,en;q=0.9,ja;q=0.8\r\n" +
	"Accept-Encoding: gzip, deflate, br, zstd\r\n" +
	"Connection: keep-alive\r\n" +
	"Upgrade-Insecure-Requests: 1\r\n" +
	"Sec-Fetch-Dest: document\r\n" +
	"Sec-Fetch-Mode: navigate\r\n" +
	"Sec-Fetch-Site: none\r\n" +
	"\r\n"

// hostResponses returns what the host answers to the HTTP server for
// requests connections each sending req for a small file, followed by
// a failing accept that ends the server. The server never needs to see a
// response before it sends the next request in a way that matters here,
// so the whole stream can be given up front.
func hostResponses(requests int, req string) []byte {
	ok := []byte{byte(protocol.OK)}
	var b []byte
	b = append(b, 0)
	b = protocol.AppendBytes(b, []byte("127.0.0.1:8080")) // args_get
	b = append(b, 0, 3)                                   // listen
	for range requests {
		b = append(b, 0, 4)  // accept
		b = append(b, ok...) // set_timeout
		b = append(b, 0)     // read(conn)
		b = protocol.AppendBytes(b, []byte(req))
		b = append(b, ok...) // write(stdout): access log
		b = append(b, 0, 5)  // open
		b = append(b, ok...) // write(conn): header
		b = append(b, 0)     // read(file)
		b = protocol.AppendBytes(b, []byte("Hello from esobridge!\n"))
		b = append(b, ok...) // write(conn): body
		b = append(b, 0, 0)  // read(file): end of file
		b = append(b, ok...) // close(file)
		b = append(b, ok...) // close(conn)
	}
	return append(b, byte(protocol.EIO)) // accept fails: exit
}

// BenchmarkServeRequest measures the Brainfuck work of answering one
// browser request for a small file, without a host: the interpreter reads
// the host's responses from memory.
func BenchmarkServeRequest(b *testing.B) {
	prog, err := brainfuck.Compile(HTTPDBF())
	if err != nil {
		b.Fatal(err)
	}
	const perRun = 100
	in := hostResponses(perRun, browserRequest)
	var out bytes.Buffer
	if err := prog.Run(bytes.NewReader(in), &out, brainfuck.Options{}); err != nil {
		b.Fatal(err)
	}
	// The access log write carries the path one byte per chunk.
	var logged []byte
	for _, c := range []byte("/docs/guide.html\n") {
		logged = append(logged, 1, c)
	}
	if bytes.Count(out.Bytes(), logged) != perRun {
		b.Fatalf("the server did not log the request; output %q", out.Bytes()[:min(out.Len(), 200)])
	}
	b.ResetTimer()
	for i := 0; i < b.N; i += perRun {
		prog.Run(bytes.NewReader(in), io.Discard, brainfuck.Options{})
	}
}
