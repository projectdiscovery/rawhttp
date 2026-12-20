package proxy

import (
	"bufio"
	"io"
	"net"
	"testing"
	"time"
)

// TestHTTPDialerClosesConnOnNon200Connect checks that the connection to the
// proxy is closed when CONNECT returns a status other than 200.
func TestHTTPDialerClosesConnOnNon200Connect(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	closed := make(chan error, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			closed <- err
			return
		}
		defer func() { _ = c.Close() }()
		br := bufio.NewReader(c)
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				closed <- err
				return
			}
			if line == "\r\n" {
				break
			}
		}
		if _, err := c.Write([]byte("HTTP/1.1 407 Proxy Authentication Required\r\nContent-Length: 0\r\n\r\n")); err != nil {
			closed <- err
			return
		}
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		var b [1]byte
		for {
			if _, err := c.Read(b[:]); err != nil {
				closed <- err
				return
			}
		}
	}()

	dial := HTTPDialer("http://"+ln.Addr().String(), time.Second)
	if _, err := dial("example.com:443"); err == nil {
		t.Fatal("expected CONNECT error")
	}
	select {
	case err := <-closed:
		if err != io.EOF {
			t.Fatalf("connection was not closed by client: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for proxy connection close")
	}
}
