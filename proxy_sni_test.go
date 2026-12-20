package rawhttp

import (
	"bufio"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestProxyHTTPSUsesSNIOption checks that an HTTPS request sent through a
// proxy uses the SNI option for the TLS handshake, as a direct one does.
func TestProxyHTTPSUsesSNIOption(t *testing.T) {
	gotSNI := make(chan string, 1)
	target := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	target.TLS = &tls.Config{
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			select {
			case gotSNI <- hello.ServerName:
			default:
			}
			return nil, nil
		},
	}
	target.StartTLS()
	defer target.Close()

	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "CONNECT only", http.StatusMethodNotAllowed)
			return
		}
		upstream, err := net.DialTimeout("tcp", r.Host, 2*time.Second)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		client, buf, err := w.(http.Hijacker).Hijack()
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
	defer proxy.Close()

	options := *DefaultOptions
	options.Timeout = 5 * time.Second
	options.Proxy = proxy.URL
	options.ProxyDialTimeout = 5 * time.Second
	options.SNI = "sni.example.com"
	client := NewClient(&options)
	defer client.Close()

	resp, err := client.DoRawWithOptions(http.MethodGet, target.URL, "/", nil, nil, &options)
	if err != nil {
		t.Fatalf("request through the proxy failed: %v", err)
	}
	_ = resp.Body.Close()

	select {
	case sni := <-gotSNI:
		if sni != "sni.example.com" {
			t.Fatalf("server name = %q, want %q", sni, "sni.example.com")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no TLS handshake seen")
	}
}

// TestDirectHTTPSUsesSNIOption checks that an HTTPS request made without a
// proxy uses the SNI option for the TLS handshake.
func TestDirectHTTPSUsesSNIOption(t *testing.T) {
	gotSNI := make(chan string, 1)
	target := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	target.TLS = &tls.Config{
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			select {
			case gotSNI <- hello.ServerName:
			default:
			}
			return nil, nil
		},
	}
	target.StartTLS()
	defer target.Close()

	options := *DefaultOptions
	options.Timeout = 5 * time.Second
	options.SNI = "sni.example.com"
	client := NewClient(&options)
	defer client.Close()

	resp, err := client.DoRawWithOptions(http.MethodGet, target.URL, "/", nil, nil, &options)
	if err != nil {
		t.Fatalf("direct request failed: %v", err)
	}
	_ = resp.Body.Close()

	select {
	case sni := <-gotSNI:
		if sni != "sni.example.com" {
			t.Fatalf("server name = %q, want %q", sni, "sni.example.com")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no TLS handshake seen")
	}
}

// TestProxyClosesConnectionOnTLSFailure checks that a proxy connection is
// closed when the TLS handshake over it fails.
func TestProxyClosesConnectionOnTLSFailure(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = listener.Close() }()

	closed := make(chan struct{})
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		reader := bufio.NewReader(conn)
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			if line == "\r\n" {
				break
			}
		}
		_, _ = conn.Write([]byte("HTTP/1.1 200 connection established\r\n\r\n"))
		buf := make([]byte, 1)
		if _, err := conn.Read(buf); err != nil {
			return
		}
		// A TLS fatal handshake_failure alert makes the handshake fail promptly.
		_, _ = conn.Write([]byte{0x15, 0x03, 0x03, 0x00, 0x02, 0x02, 0x28})
		for {
			if _, err := conn.Read(buf); err != nil {
				close(closed)
				return
			}
		}
	}()

	options := *DefaultOptions
	options.Timeout = 5 * time.Second
	options.Proxy = "http://" + listener.Addr().String()
	options.ProxyDialTimeout = 5 * time.Second
	client := NewClient(&options)
	defer client.Close()

	if _, err := client.DoRawWithOptions(http.MethodGet, "https://example.invalid", "/", nil, nil, &options); err == nil {
		t.Fatal("expected a TLS handshake error")
	}

	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("proxy connection was not closed after the TLS handshake failed")
	}
}
