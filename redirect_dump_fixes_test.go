package rawhttp

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
)

// minimal HTTP/1.1 server: /a 302-redirects to /b, /b returns 200
func fakeServer(t *testing.T) string {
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
				r := bufio.NewReader(c)
				line, _ := r.ReadString('\n')
				for {
					h, _ := r.ReadString('\n')
					if h == "\r\n" || h == "\n" || h == "" {
						break
					}
				}
				if strings.HasPrefix(line, "GET /a ") || strings.HasPrefix(line, "HEAD /a ") {
					_, _ = fmt.Fprintf(c, "HTTP/1.1 302 Found\r\nLocation: /b\r\nContent-Length: 0\r\n\r\n")
				} else {
					_, _ = fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
				}
			}(c)
		}
	}()
	return "http://" + ln.Addr().String()
}

func TestDumpRequestRawLineEndings(t *testing.T) {
	opts := &Options{AutomaticContentLength: true, AutomaticHostHeader: true}
	dump, err := DumpRequestRaw("GET", "http://example.com/path", "", nil, nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(dump), "\r\r\n") {
		t.Fatalf("dump has doubled CR: %q", dump)
	}
	if !strings.HasPrefix(string(dump), "GET /path HTTP/1.1\r\n") {
		t.Fatalf("bad request line: %q", dump)
	}
}

func TestMaxRedirectsZeroDoesNotFollow(t *testing.T) {
	base := fakeServer(t)
	opts := &Options{Timeout: 5e9, FollowRedirects: true, MaxRedirects: 0, AutomaticHostHeader: true, AutomaticContentLength: true}
	c := NewClient(opts)
	resp, err := c.Get(base + "/a")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("MaxRedirects=0 should return the 302, got %d", resp.StatusCode)
	}
}

func TestDoRawWithOptionsUsesPerRequestMaxRedirects(t *testing.T) {
	base := fakeServer(t)
	c := NewClient(&Options{Timeout: 5e9, FollowRedirects: true, MaxRedirects: 10, AutomaticHostHeader: true, AutomaticContentLength: true})
	perReq := &Options{Timeout: 5e9, FollowRedirects: true, MaxRedirects: 0, AutomaticHostHeader: true, AutomaticContentLength: true}
	resp, err := c.DoRawWithOptions("GET", base+"/a", "", nil, nil, perReq)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("per-request MaxRedirects=0 should return the 302, got %d", resp.StatusCode)
	}
}
