package clientpipeline

import (
	"bufio"
	"io"
	"strings"
	"testing"
)

func TestResponseReadBodyDoesNotPreallocateContentLength(t *testing.T) {
	// Server claims an enormous Content-Length with an empty body.
	resp := &Response{
		Headers: []Header{{Key: "Content-Length", Value: "4611686018427387904"}},
	}
	br := bufio.NewReader(strings.NewReader(""))
	body, err := io.ReadAll(resp.ReadBody(br))
	if err != nil {
		t.Fatalf("unexpected read error: %v", err)
	}
	if len(body) != 0 {
		t.Fatalf("expected empty body, got %d bytes", len(body))
	}

	// Normal bounded body still reads accurately.
	respOK := &Response{
		Headers: []Header{{Key: "Content-Length", Value: "5"}},
	}
	bodyOK, err := io.ReadAll(respOK.ReadBody(bufio.NewReader(strings.NewReader("helloworld"))))
	if err != nil {
		t.Fatalf("unexpected read error: %v", err)
	}
	if string(bodyOK) != "hello" {
		t.Fatalf("expected %q, got %q", "hello", string(bodyOK))
	}
}
