package main

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"sort"
	"sync"
	"time"
)

// requestTimeout bounds one request from dial to the end of the response.
const requestTimeout = 60 * time.Second

// browserRequest returns the request a desktop browser sends when it
// navigates to path. Its size matters: a server that reads the request one
// byte at a time pays for every header.
func browserRequest(path string) []byte {
	return []byte("GET " + path + " HTTP/1.1\r\n" +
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
		"\r\n")
}

// fetch sends one request and checks the response: status 200 and a body
// that is byte-for-byte the fixture. It returns the time from dial to the
// end of the response.
func fetch(addr string, req, want []byte) (time.Duration, error) {
	start := time.Now()
	c, err := net.DialTimeout("tcp", addr, requestTimeout)
	if err != nil {
		return 0, err
	}
	defer c.Close()
	c.SetDeadline(start.Add(requestTimeout))
	if _, err := c.Write(req); err != nil {
		return 0, err
	}
	resp, err := io.ReadAll(c)
	elapsed := time.Since(start)
	if err != nil {
		return 0, err
	}
	head, body, ok := bytes.Cut(resp, []byte("\r\n\r\n"))
	if !ok {
		return 0, fmt.Errorf("no end of header in %d byte response", len(resp))
	}
	if !bytes.HasPrefix(head, []byte("HTTP/1.0 200 ")) && !bytes.HasPrefix(head, []byte("HTTP/1.1 200 ")) {
		line, _, _ := bytes.Cut(head, []byte("\r\n"))
		return 0, fmt.Errorf("status line %q", line)
	}
	if !bytes.Equal(body, want) {
		return 0, fmt.Errorf("body differs: got %d bytes, want %d", len(body), len(want))
	}
	return elapsed, nil
}

// Trial is the outcome of one fixed-duration load run.
type Trial struct {
	Requests   int     `json:"requests"` // verified responses
	Errors     int     `json:"errors"`
	ElapsedSec float64 `json:"elapsed_sec"`
	RPS        float64 `json:"rps"`
	P50Ms      float64 `json:"p50_ms"`
	P95Ms      float64 `json:"p95_ms"`
	FirstError string  `json:"first_error,omitempty"`

	latencies []time.Duration
}

// runTrial keeps `clients` connections busy for d: each client sends a
// request, waits for the whole response, and sends the next one until d
// has passed. Requests in flight at the deadline are completed and counted,
// and the elapsed time runs until the last one ends.
func runTrial(addr string, f *Fixture, clients int, d time.Duration) Trial {
	req := browserRequest(f.Path)
	var (
		mu  sync.Mutex
		t   Trial
		wg  sync.WaitGroup
		err error
	)
	start := time.Now()
	for range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var lats []time.Duration
			var errs int
			var first error
			for time.Since(start) < d {
				lat, e := fetch(addr, req, f.body)
				if e != nil {
					errs++
					if first == nil {
						first = e
					}
					continue
				}
				lats = append(lats, lat)
			}
			mu.Lock()
			defer mu.Unlock()
			t.latencies = append(t.latencies, lats...)
			t.Errors += errs
			if err == nil {
				err = first
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	t.Requests = len(t.latencies)
	t.ElapsedSec = elapsed.Seconds()
	t.RPS = float64(t.Requests) / elapsed.Seconds()
	t.P50Ms, t.P95Ms = percentileMs(t.latencies, 50), percentileMs(t.latencies, 95)
	if err != nil {
		t.FirstError = err.Error()
	}
	return t
}

// percentileMs returns the nearest-rank percentile in milliseconds, or 0
// for no samples. It sorts lats.
func percentileMs(lats []time.Duration, p int) float64 {
	if len(lats) == 0 {
		return 0
	}
	sort.Slice(lats, func(i, j int) bool { return lats[i] < lats[j] })
	rank := (p*len(lats) + 99) / 100 // ceil(p/100 * n)
	return float64(lats[max(rank, 1)-1]) / float64(time.Millisecond)
}

// waitReady polls addr until a request for f succeeds and returns how long
// that took from start.
func waitReady(addr string, f *Fixture, start time.Time, limit time.Duration) (time.Duration, error) {
	req := browserRequest(f.Path)
	for {
		_, err := fetch(addr, req, f.body)
		if err == nil {
			return time.Since(start), nil
		}
		if time.Since(start) > limit {
			return 0, fmt.Errorf("server at %s not ready after %v: %w", addr, limit, err)
		}
		time.Sleep(time.Millisecond)
	}
}
