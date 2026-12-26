package client

import (
	"bufio"
	"io"
	"strings"
	"testing"
)

func TestCloseRequestedAndTransferEncoding(t *testing.T) {
	r := Response{Headers: []Header{{"Connection", "keep-alive"}, {"Connection", "keep-alive, Close"}}}
	if !r.CloseRequested() {
		t.Fatal("expected CloseRequested() true for multi-header case-insensitive close token")
	}

	r2 := Response{Headers: []Header{{"Transfer-Encoding", "gzip"}, {"Transfer-Encoding", "Chunked, "}}}
	if got := r2.TransferEncoding(); got != "chunked" {
		t.Fatalf("expected chunked, got %q", got)
	}

	r3 := Response{Headers: []Header{{"Transfer-Encoding", "chunked"}, {"Transfer-Encoding", "gzip"}}}
	if got := r3.TransferEncoding(); got != "identity" {
		t.Fatalf("expected identity when final Transfer-Encoding header is gzip, got %q", got)
	}
}

func TestReadResponseTransferEncodingPrecedesContentLength(t *testing.T) {
	raw := "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nTransfer-Encoding: gzip, chunked\r\n\r\n5\r\nhello\r\n0\r\n\r\n"
	rw := struct {
		io.Reader
		io.Writer
	}{bufio.NewReader(strings.NewReader(raw)), io.Discard}
	c := NewClient(rw)
	resp, err := c.ReadResponse(false)
	if err != nil {
		t.Fatalf("ReadResponse: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(body) != "hello" {
		t.Fatalf("expected chunked body 'hello' (TE over CL), got %q", string(body))
	}
}
