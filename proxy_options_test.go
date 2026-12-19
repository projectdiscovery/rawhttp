package rawhttp

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// newConnectProxy returns a proxy that tunnels CONNECT requests and counts
// them.
func newConnectProxy(t *testing.T, connects *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "CONNECT only", http.StatusMethodNotAllowed)
			return
		}
		connects.Add(1)
		upstream, err := net.DialTimeout("tcp", r.Host, 2*time.Second)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			_ = upstream.Close()
			http.Error(w, "no hijack", http.StatusInternalServerError)
			return
		}
		client, buf, err := hijacker.Hijack()
		if err != nil {
			_ = upstream.Close()
			return
		}
		_, _ = client.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
		go func() {
			_, _ = io.Copy(upstream, buf)
			_ = upstream.Close()
		}()
		_, _ = io.Copy(client, upstream)
		_ = client.Close()
	}))
}

// TestDoRawWithOptionsUsesRequestProxy checks that the Proxy of the options
// passed to DoRawWithOptions is used, also when the client was created
// without one.
func TestDoRawWithOptionsUsesRequestProxy(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		_, _ = w.Write([]byte("ok"))
	}))
	defer target.Close()

	var connects atomic.Int32
	proxy := newConnectProxy(t, &connects)
	defer proxy.Close()

	clientOptions := *DefaultOptions
	client := NewClient(&clientOptions)
	defer client.Close()

	options := *DefaultOptions
	options.Timeout = 5 * time.Second
	options.Proxy = proxy.URL
	options.ProxyDialTimeout = 5 * time.Second
	resp, err := client.DoRawWithOptions(http.MethodGet, target.URL, "/", nil, nil, &options)
	if err != nil {
		t.Fatalf("request through the proxy failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if got := connects.Load(); got != 1 {
		t.Fatalf("proxy saw %d CONNECT requests, want 1", got)
	}
	if got := targetHits.Load(); got != 1 {
		t.Fatalf("target saw %d requests, want 1", got)
	}
}
