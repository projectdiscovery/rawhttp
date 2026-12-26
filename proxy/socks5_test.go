package proxy

import (
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// TestSocks5DialerHidesCredentialsOnParseError checks that a malformed proxy URL
// does not print its credentials in the parse error.
func TestSocks5DialerHidesCredentialsOnParseError(t *testing.T) {
	for _, proxyURL := range []string{
		proxyURLWith("http://", proxyTestUser+":p@ss", "127.0.0.1:notaport"),
		proxyURLWith("http://", proxyTestUser+":pa%ss", "127.0.0.1:8080"),
		proxyURLWith("", "1"+proxyTestUser+":secret", "127.0.0.1:8080"),
		proxyURLWith("http://", proxyTestUser+":pw#x", "127.0.0.1:8080"),
	} {
		_, err := Socks5Dialer(proxyURL, time.Second)("example.com:80")
		if err == nil {
			t.Fatalf("%s: expected a parse error", proxyURL)
		}
		for _, secret := range []string{"user", "p@ss", "pa%ss", "%ss", "secret", "pw"} {
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("%s: error leaks proxy credentials: %v", proxyURL, err)
			}
		}
	}
}

// TestSocks5DialerTimesOut checks that a socks5 proxy that accepts the
// connection and never answers does not hold the dial past the timeout.
func TestSocks5DialerTimesOut(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close() //nolint:errcheck
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close() //nolint:errcheck
		}
	}()

	dial := Socks5Dialer("socks5://"+ln.Addr().String(), 500*time.Millisecond)
	done := make(chan error, 1)
	go func() {
		conn, err := dial("example.com:80")
		if conn != nil {
			_ = conn.Close()
		}
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected an error from a proxy that never answers")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("dial through a silent socks5 proxy did not time out")
	}
}

// TestSocks5DialerWorksWithTimeout checks that a dial through a working
// socks5 proxy still succeeds and stays usable after the dial returns.
func TestSocks5DialerWorksWithTimeout(t *testing.T) {
	target, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close() //nolint:errcheck
	go func() {
		conn, err := target.Accept()
		if err != nil {
			return
		}
		defer conn.Close() //nolint:errcheck
		buf := make([]byte, 4)
		if _, err := io.ReadFull(conn, buf); err == nil {
			_, _ = conn.Write(buf)
		}
	}()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close() //nolint:errcheck
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close() //nolint:errcheck
		// greeting: VER NMETHODS METHODS, answer no auth
		hdr := make([]byte, 2)
		if _, err := io.ReadFull(conn, hdr); err != nil {
			return
		}
		if _, err := io.ReadFull(conn, make([]byte, hdr[1])); err != nil {
			return
		}
		_, _ = conn.Write([]byte{5, 0})
		// request: VER CMD RSV ATYP ADDR PORT, only IPv4 here
		req := make([]byte, 10)
		if _, err := io.ReadFull(conn, req); err != nil {
			return
		}
		upstream, err := net.Dial("tcp", target.Addr().String())
		if err != nil {
			return
		}
		defer upstream.Close() //nolint:errcheck
		_, _ = conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
		go func() { _, _ = io.Copy(upstream, conn) }()
		_, _ = io.Copy(conn, upstream)
	}()

	dial := Socks5Dialer("socks5://"+ln.Addr().String(), 2*time.Second)
	conn, err := dial(target.Addr().String())
	if err != nil {
		t.Fatalf("dial through the socks5 proxy failed: %v", err)
	}
	defer conn.Close()                //nolint:errcheck
	time.Sleep(50 * time.Millisecond) // the dial's context is gone by now
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatalf("write after dial: %v", err)
	}
	got := make([]byte, 4)
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(conn, got); err != nil || string(got) != "ping" {
		t.Fatalf("read after dial = %q, %v", got, err)
	}
}
