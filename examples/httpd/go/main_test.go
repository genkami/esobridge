package main

import (
	"fmt"
	"io"
	"testing"

	"github.com/genkami/llm-lab/esobridge/guest"
	"github.com/genkami/llm-lab/esobridge/internal/e2e"
)

func TestHTTPServer(t *testing.T) {
	e2e.TestHTTPServer(t, func(stdin io.Reader, stdout io.Writer) error {
		serve(guest.New(stdin, stdout))
		return nil
	}, e2e.Features{
		Methods: true, ContentLength: true, ContentType: true, PercentDecode: true,
		LogLine: func(path string, code int) string { return fmt.Sprintf("GET %s %d\n", path, code) },
	})
}
