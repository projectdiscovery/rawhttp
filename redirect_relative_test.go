package rawhttp

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// redirectTestSrv answers /base/page with a redirect to location and any
// other path with a 200 carrying the request path as body, recording every
// request path.
func redirectTestSrv(t *testing.T, location string) (*[]string, string) {
	t.Helper()
	var mu sync.Mutex
	paths := &[]string{}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				br := bufio.NewReader(c)
				line, err := br.ReadString('\n')
				if err != nil {
					return
				}
				parts := strings.SplitN(strings.TrimSpace(line), " ", 3)
				if len(parts) < 2 {
					return
				}
				path := parts[1]
				mu.Lock()
				*paths = append(*paths, path)
				mu.Unlock()
				for {
					l, err := br.ReadString('\n')
					if err != nil || l == "\r\n" || l == "\n" {
						break
					}
				}
				var resp string
				if path == "/base/page" {
					resp = "HTTP/1.1 302 Found\r\nLocation: " + location + "\r\nContent-Length: 0\r\n\r\n"
				} else {
					body := "landed:" + path
					resp = "HTTP/1.1 200 OK\r\nContent-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n" + body
				}
				_, _ = c.Write([]byte(resp))
			}(c)
		}
	}()
	return paths, "http://" + ln.Addr().String()
}

// A Location without a scheme is a relative reference (RFC 7231): it must be
// resolved against the URL of the request that returned it, not dialed as a
// hostname.
func TestRelativeRedirectFollowed(t *testing.T) {
	t.Run("relative path", func(t *testing.T) {
		paths, url := redirectTestSrv(t, "next.html")
		c, _ := cli(t)
		r, err := c.DoRaw("GET", url+"/base/page", "", nil, nil)
		if err != nil {
			t.Fatalf("DoRaw: %v", err)
		}
		body, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		if r.StatusCode != 200 || string(body) != "landed:/base/next.html" {
			t.Errorf("expected to land on /base/next.html, got status=%d body=%q (requests: %v)", r.StatusCode, body, *paths)
		}
	})
	t.Run("scheme relative", func(t *testing.T) {
		// the location is filled in once the server address is known
		probe, probeURL := redirectTestSrv(t, "")
		_ = probe
		host := strings.TrimPrefix(probeURL, "http://")
		paths, url := redirectTestSrv(t, "//"+host+"/other")
		c, _ := cli(t)
		r, err := c.DoRaw("GET", url+"/base/page", "", nil, nil)
		if err != nil {
			t.Fatalf("DoRaw: %v", err)
		}
		body, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		if r.StatusCode != 200 || string(body) != "landed:/other" {
			t.Errorf("expected to land on /other, got status=%d body=%q (requests: %v)", r.StatusCode, body, *paths)
		}
	})
	t.Run("relative path with url in query", func(t *testing.T) {
		paths, url := redirectTestSrv(t, "next.html?u=http://x")
		c, _ := cli(t)
		r, err := c.DoRaw("GET", url+"/base/page", "", nil, nil)
		if err != nil {
			t.Fatalf("DoRaw: %v", err)
		}
		body, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		if r.StatusCode != 200 || string(body) != "landed:/base/next.html?u=http://x" {
			t.Errorf("expected to land on /base/next.html?u=http://x, got status=%d body=%q (requests: %v)", r.StatusCode, body, *paths)
		}
	})
	t.Run("scheme relative keeps https", func(t *testing.T) {
		var srv *httptest.Server
		srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/base/page" {
				w.Header().Set("Location", "//"+srv.Listener.Addr().String()+"/other")
				w.WriteHeader(http.StatusFound)
				return
			}
			if r.TLS == nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte("landed:" + r.URL.Path))
		}))
		defer srv.Close()
		c, _ := cli(t)
		r, err := c.DoRaw("GET", srv.URL+"/base/page", "", nil, nil)
		if err != nil {
			t.Fatalf("DoRaw: %v", err)
		}
		body, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		if r.StatusCode != 200 || string(body) != "landed:/other" {
			t.Errorf("expected to land on https /other, got status=%d body=%q", r.StatusCode, body)
		}
	})
}
