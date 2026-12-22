package rawhttp

import (
	"bufio"
	"io"
	"net"
	"testing"
	"time"
)

// TestDialWithProxyClosesConnOnTLSHandshakeFailure checks that the tunneled
// socket is closed when the TLS handshake through the proxy fails.
func TestDialWithProxyClosesConnOnTLSHandshakeFailure(t *testing.T) {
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
		if _, err := c.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n")); err != nil {
			closed <- err
			return
		}
		// Wait for the TLS ClientHello before sending a short non-TLS record
		// header, so the response read does not buffer them.
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		var hello [1]byte
		if _, err := c.Read(hello[:]); err != nil {
			closed <- err
			return
		}
		if _, err := c.Write([]byte("hello")); err != nil {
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

	d := new(dialer)
	if _, err := d.DialWithProxy("https", "example.com:443", "http://"+ln.Addr().String(), time.Second, &Options{}); err == nil {
		t.Fatal("expected TLS handshake error")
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
