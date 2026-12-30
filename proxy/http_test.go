package proxy

import (
	"bufio"
	"encoding/base64"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestHTTPDialerSendsBasicAuth checks that the Proxy-Authorization header
// carries "user:password" from the proxy URL, also when the password holds
// an '@', and that the credentials stay out of the error message.
func TestHTTPDialerSendsBasicAuth(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close() //nolint:errcheck

	gotAuth := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close() //nolint:errcheck
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		buf := make([]byte, 4096)
		n, _ := conn.Read(buf)
		auth := ""
		for _, line := range strings.Split(string(buf[:n]), "\r\n") {
			if name, value, ok := strings.Cut(line, ":"); ok && strings.EqualFold(name, "Proxy-Authorization") {
				auth = strings.TrimSpace(value)
			}
		}
		gotAuth <- auth
		_, _ = conn.Write([]byte("HTTP/1.1 407 Proxy Authentication Required\r\nContent-Length: 0\r\n\r\n"))
	}()

	proxyURL := proxyURLWith("http://", proxyTestUser+":p@ss", ln.Addr().String())
	_, err = HTTPDialer(proxyURL, 5*time.Second)("example.com:80")
	if err == nil {
		t.Fatal("expected an error for a 407 answer")
	}
	if strings.Contains(err.Error(), "p@ss") {
		t.Fatalf("error leaks the proxy password: %v", err)
	}

	want := "Basic " + base64.StdEncoding.EncodeToString([]byte(proxyTestUser+":p@ss"))
	select {
	case got := <-gotAuth:
		if got != want {
			t.Fatalf("Proxy-Authorization = %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("proxy got no request")
	}
}

// TestHTTPDialerCanBeCalledAgain checks that one DialFunc works for several
// calls, also at the same time, with and without credentials in the URL.
func TestHTTPDialerCanBeCalledAgain(t *testing.T) {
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
			go func() {
				defer conn.Close() //nolint:errcheck
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				_, _ = conn.Read(make([]byte, 4096))
				_, _ = conn.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
			}()
		}
	}()

	for _, proxyURL := range []string{"http://" + ln.Addr().String(), proxyURLWith("http://", proxyTestUser+":"+proxyTestPass, ln.Addr().String())} {
		dial := HTTPDialer(proxyURL, 5*time.Second)
		var wg sync.WaitGroup
		errs := make(chan error, 4)
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				conn, err := dial("example.com:80")
				if err != nil {
					errs <- err
					return
				}
				_ = conn.Close()
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("%s: dial failed: %v", proxyURL, err)
		}
	}
}

// TestHTTPDialerHidesCredentialsOnParseError checks that a malformed proxy URL
// does not print its credentials in the parse error.
func TestHTTPDialerHidesCredentialsOnParseError(t *testing.T) {
	for _, proxyURL := range []string{
		proxyURLWith("http://", proxyTestUser+":p@ss", "127.0.0.1:notaport"),
		proxyURLWith("http://", proxyTestUser+":pa%ss", "127.0.0.1:8080"),
		proxyURLWith("//", proxyTestUser+":p@ss", "127.0.0.1:notaport"),
		proxyURLWith("", "1"+proxyTestUser+":secret", "127.0.0.1:8080"),
		proxyURLWith("http://", proxyTestUser+":pw#x", "127.0.0.1:8080"),
	} {
		_, err := HTTPDialer(proxyURL, 5*time.Second)("example.com:80")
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

// TestHTTPDialerClosesConnOnNon200 checks that the dialed proxy connection is
// closed when the proxy answers with a status other than 200.
func TestHTTPDialerClosesConnOnNon200(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close() //nolint:errcheck

	closed := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			closed <- err
			return
		}
		defer conn.Close() //nolint:errcheck
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, 4096)
		if _, err := conn.Read(buf); err != nil {
			closed <- err
			return
		}
		if _, err := conn.Write([]byte("HTTP/1.1 407 Proxy Authentication Required\r\nContent-Length: 0\r\n\r\n")); err != nil {
			closed <- err
			return
		}
		if _, err := conn.Read(buf); err != nil {
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				closed <- err
				return
			}
		}
		closed <- nil
	}()

	_, err = HTTPDialer("http://"+ln.Addr().String(), 5*time.Second)("example.com:80")
	if err == nil {
		t.Fatal("expected an error for a 407 answer")
	}
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("proxy connection still open after a non-200 answer: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for the proxy connection to close")
	}
}

// TestHTTPDialerBoundsConnectExchange checks that the timeout bounds writing
// the CONNECT request and reading the answer.
func TestHTTPDialerBoundsConnectExchange(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close() //nolint:errcheck

	release := make(chan struct{})
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close() //nolint:errcheck
		_, _ = conn.Read(make([]byte, 4096))
		<-release
	}()

	timeout := 100 * time.Millisecond
	result := make(chan error, 1)
	go func() {
		_, err := HTTPDialer("http://"+ln.Addr().String(), timeout)("example.com:80")
		result <- err
	}()

	select {
	case err := <-result:
		if err == nil {
			t.Fatal("expected a timeout error")
		}
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatalf("dial blocked longer than the %s timeout", timeout)
	}
	close(release)
}

// TestHTTPDialerClearsDeadlineAfterConnect checks that the connection returned
// after a successful CONNECT is usable past the connect timeout.
func TestHTTPDialerClearsDeadlineAfterConnect(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close() //nolint:errcheck

	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close() //nolint:errcheck
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = conn.Read(make([]byte, 4096))
		_, _ = conn.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
		_, _ = conn.Read(make([]byte, 4096))
	}()

	conn, err := HTTPDialer("http://"+ln.Addr().String(), 100*time.Millisecond)("example.com:80")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if _, err := conn.Write([]byte("ping")); err != nil {
		_ = conn.Close()
		t.Fatalf("connection kept the connect deadline: %v", err)
	}
	_ = conn.Close()
	<-done
}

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
