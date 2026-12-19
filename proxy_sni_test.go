package rawhttp

import (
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
