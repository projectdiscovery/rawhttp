package rawhttp

import (
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

// TestDoRawWithOptionsFallsBackToClientProxyDialTimeout checks that request
// options without a ProxyDialTimeout keep the client's one.
func TestDoRawWithOptionsFallsBackToClientProxyDialTimeout(t *testing.T) {
	proxyURL, done := startRawProxy(t,
		"HTTP/1.1 200 Connection established\r\n\r\n",
		func(conn net.Conn) error {
			_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			_, err := io.Copy(io.Discard, conn)
			return err
		})

	clientOptions := *DefaultOptions
	clientOptions.ProxyDialTimeout = 150 * time.Millisecond
	client := NewClient(&clientOptions)
	defer client.Close()

	options := *DefaultOptions
	options.Proxy = proxyURL

	start := time.Now()
	if _, err := client.DoRawWithOptions(http.MethodGet, "https://127.0.0.1:443/", "/", nil, nil, &options); err == nil {
		t.Fatal("expected a TLS handshake error")
	}
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Fatalf("TLS handshake took %v, want the client ProxyDialTimeout of 150ms", elapsed)
	}
	if err := <-done; err != nil {
		t.Fatalf("proxy connection was not closed: %v", err)
	}
}
