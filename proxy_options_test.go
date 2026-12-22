package rawhttp

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// startRawProxy starts a TCP listener that reads a CONNECT request, writes
// response, and hands the connection to after. done receives after's error.
func startRawProxy(t *testing.T, response string, after func(net.Conn) error) (string, <-chan error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	done := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			done <- err
			return
		}
		defer func() { _ = conn.Close() }()
		br := bufio.NewReader(conn)
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				done <- err
				return
			}
			if line == "\r\n" || line == "\n" {
				break
			}
		}
		if _, err := conn.Write([]byte(response)); err != nil {
			done <- err
			return
		}
		done <- after(conn)
	}()
	return "http://" + ln.Addr().String(), done
}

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

// TestDoRawWithOptionsRequestProxyOverridesClientProxy checks that a request
// proxy is dialed instead of the client proxy.
func TestDoRawWithOptionsRequestProxyOverridesClientProxy(t *testing.T) {
	var targetHits, requestConnects, clientConnects atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		_, _ = w.Write([]byte("ok"))
	}))
	defer target.Close()

	requestProxy := newConnectProxy(t, &requestConnects)
	defer requestProxy.Close()
	clientProxy := newConnectProxy(t, &clientConnects)
	defer clientProxy.Close()

	clientOptions := *DefaultOptions
	clientOptions.Proxy = clientProxy.URL
	clientOptions.ProxyDialTimeout = 5 * time.Second
	client := NewClient(&clientOptions)
	defer client.Close()

	options := *DefaultOptions
	options.Timeout = 5 * time.Second
	options.Proxy = requestProxy.URL
	options.ProxyDialTimeout = 5 * time.Second
	resp, err := client.DoRawWithOptions(http.MethodGet, target.URL, "/", nil, nil, &options)
	if err != nil {
		t.Fatalf("request through the request proxy failed: %v", err)
	}
	_ = resp.Body.Close()
	if got := requestConnects.Load(); got != 1 {
		t.Fatalf("request proxy saw %d CONNECT requests, want 1", got)
	}
	if got := clientConnects.Load(); got != 0 {
		t.Fatalf("client proxy saw %d CONNECT requests, want 0", got)
	}
	if got := targetHits.Load(); got != 1 {
		t.Fatalf("target saw %d requests, want 1", got)
	}
}

// TestDoRawWithOptionsUsesRequestProxyDialTimeout checks that the request
// ProxyDialTimeout bounds the TLS handshake through the proxy.
func TestDoRawWithOptionsUsesRequestProxyDialTimeout(t *testing.T) {
	proxyURL, done := startRawProxy(t,
		"HTTP/1.1 200 Connection established\r\n\r\n",
		func(conn net.Conn) error {
			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			_, err := io.Copy(io.Discard, conn)
			return err
		})

	clientOptions := *DefaultOptions
	clientOptions.Proxy = proxyURL
	clientOptions.ProxyDialTimeout = 2 * time.Second
	client := NewClient(&clientOptions)
	defer client.Close()

	options := *DefaultOptions
	options.Timeout = 5 * time.Second
	options.Proxy = proxyURL
	options.ProxyDialTimeout = 150 * time.Millisecond

	start := time.Now()
	if _, err := client.DoRawWithOptions(http.MethodGet, "https://127.0.0.1:443/", "/", nil, nil, &options); err == nil {
		t.Fatal("expected a TLS handshake error")
	}
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Fatalf("TLS handshake took %v, want the request ProxyDialTimeout of 150ms", elapsed)
	}
	if err := <-done; err != nil {
		t.Fatalf("proxy connection was not closed: %v", err)
	}
}
