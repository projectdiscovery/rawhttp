package rawhttp

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// serveRaw accepts connections and calls handle with each request's path. handle
// writes the raw response and returns false to close the connection.
func serveRaw(t *testing.T, handle func(conn net.Conn, connID int, path string) bool) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var connCount atomic.Int32
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			id := int(connCount.Add(1))
			go func() {
				defer func() { _ = conn.Close() }()
				br := bufio.NewReader(conn)
				for {
					req, err := http.ReadRequest(br)
					if err != nil {
						return
					}
					if !handle(conn, id, req.URL.Path) {
						closeAfterReply(conn)
						return
					}
				}
			}()
		}
	}()
	return ln.Addr().String()
}

// closeAfterReply ends the response, then reads until the client closes its side
// too. Closing with a request left unread resets the connection, and the client
// then reads an error where the response should end.
func closeAfterReply(conn net.Conn) {
	_ = conn.(*net.TCPConn).CloseWrite()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _ = io.Copy(io.Discard, conn)
}

func pipelineGet(client *PipelineClient, url string) string {
	resp, err := client.Get(url)
	if err != nil {
		return fmt.Sprintf("error: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Sprintf("%d, body error: %v", resp.StatusCode, err)
	}
	return fmt.Sprintf("%d %q", resp.StatusCode, body)
}

func newOneConnPipelineClient(addr string) *PipelineClient {
	opts := DefaultPipelineOptions
	opts.Host = addr
	opts.MaxConnections = 1
	opts.Timeout = 2 * time.Second
	return NewPipelineClient(opts)
}

// A chunked response must be read in full, trailers included, so that the next
// response on the connection starts where the reader expects it.
func TestPipelineClientChunkedResponses(t *testing.T) {
	for _, trailer := range []string{"", "X-Sum: 1\r\n"} {
		name := "no trailer"
		if trailer != "" {
			name = "trailer"
		}
		t.Run(name, func(t *testing.T) {
			addr := serveRaw(t, func(conn net.Conn, _ int, path string) bool {
				body := "body of " + path
				_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n%x;ext=1\r\n%s\r\n0\r\n%s\r\n", len(body), body, trailer)
				return true
			})
			base := "http://" + addr

			t.Run("in turn", func(t *testing.T) {
				client := newOneConnPipelineClient(addr)
				for _, path := range []string{"/a", "/b", "/c"} {
					want := fmt.Sprintf("200 %q", "body of "+path)
					if got := pipelineGet(client, base+path); got != want {
						t.Fatalf("GET %s = %s, want %s", path, got, want)
					}
				}
			})

			t.Run("at once", func(t *testing.T) {
				client := newOneConnPipelineClient(addr)
				paths := []string{"/c", "/d", "/e", "/f", "/g"}
				got := make([]string, len(paths))
				var wg sync.WaitGroup
				for i, path := range paths {
					wg.Add(1)
					go func() {
						defer wg.Done()
						got[i] = pipelineGet(client, base+path)
					}()
				}
				wg.Wait()
				for i, path := range paths {
					if want := fmt.Sprintf("200 %q", "body of "+path); got[i] != want {
						t.Errorf("GET %s = %s, want %s", path, got[i], want)
					}
				}
			})
		})
	}
}

// A request whose response cannot be read fails alone. The next request goes
// out on a new connection and gets its own response.
func TestPipelineClientFailedReadDoesNotFailNextRequest(t *testing.T) {
	addr := serveRaw(t, func(conn net.Conn, _ int, path string) bool {
		switch path {
		case "/drop":
			return false
		case "/garbage":
			_, _ = io.WriteString(conn, "nope\r\n\r\n")
			return false
		}
		body := "body of " + path
		_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
		return true
	})
	base := "http://" + addr

	for _, bad := range []string{"/drop", "/garbage"} {
		t.Run(bad, func(t *testing.T) {
			client := newOneConnPipelineClient(addr)
			if got := pipelineGet(client, base+"/a"); got != fmt.Sprintf("200 %q", "body of /a") {
				t.Fatalf("GET /a = %s", got)
			}
			if got := pipelineGet(client, base+bad); got == "" || got[:5] != "error" {
				t.Fatalf("GET %s = %s, want an error", bad, got)
			}
			for _, path := range []string{"/b", "/c"} {
				want := fmt.Sprintf("200 %q", "body of "+path)
				if got := pipelineGet(client, base+path); got != want {
					t.Fatalf("GET %s after %s = %s, want %s", path, bad, got, want)
				}
			}
		})
	}
}

// A body that ends when the server closes the connection is read in full, even
// with another request in flight behind it.
func TestPipelineClientCloseDelimitedBody(t *testing.T) {
	addr := serveRaw(t, func(conn net.Conn, _ int, path string) bool {
		time.Sleep(100 * time.Millisecond) // let the second request go out
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nConnection: close\r\n\r\nbody-"+path[1:])
		return false
	})
	client := newOneConnPipelineClient(addr)
	paths := []string{"/a", "/b"}
	got := make([]string, len(paths))
	var wg sync.WaitGroup
	for i, path := range paths {
		wg.Go(func() { got[i] = pipelineGet(client, "http://"+addr+path) })
	}
	wg.Wait()
	// the server answers whichever request it reads first, then closes
	if got[0] != `200 "body-a"` && got[1] != `200 "body-b"` {
		t.Fatalf("got %q, want one full close-delimited body", got)
	}
}

// A body longer than MaxBodySize is returned as far as the limit and the
// connection is closed after that response, so a large or endless body cannot
// grow the heap and its tail is never read as the next response.
func TestPipelineClientCapsResponseBody(t *testing.T) {
	const limit = 1 << 10
	addr := serveRaw(t, func(conn net.Conn, _ int, path string) bool {
		if path == "/big" {
			_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n")
			chunk := strings.Repeat("x", 512)
			for i := 0; i < 8; i++ {
				_, _ = fmt.Fprintf(conn, "%x\r\n%s\r\n", len(chunk), chunk)
			}
			_, _ = io.WriteString(conn, "0\r\n\r\n")
			return true
		}
		body := "body of " + path
		_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
		return true
	})
	opts := DefaultPipelineOptions
	opts.Host = addr
	opts.MaxConnections = 1
	opts.Timeout = 2 * time.Second
	opts.MaxBodySize = limit
	client := NewPipelineClient(opts)

	resp, err := client.Get("http://" + addr + "/big")
	if err != nil {
		t.Fatalf("GET /big: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if len(body) != limit {
		t.Fatalf("read %d body bytes, want %d", len(body), limit)
	}
	// the connection was closed after the capped response, so the next request
	// goes out on a new one and gets its own response
	if got, want := pipelineGet(client, "http://"+addr+"/a"), fmt.Sprintf("200 %q", "body of /a"); got != want {
		t.Fatalf("GET /a after a capped body = %s, want %s", got, want)
	}
}

// A body that fits the limit is read whole, Content-Length or chunked.
func TestPipelineClientReadsBodiesUnderTheLimit(t *testing.T) {
	addr := serveRaw(t, func(conn net.Conn, _ int, path string) bool {
		body := "body of " + path
		if path == "/chunked" {
			_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n%s\r\n0\r\n\r\n", len(body), body)
			return true
		}
		_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
		return true
	})
	opts := DefaultPipelineOptions
	opts.Host = addr
	opts.MaxConnections = 1
	opts.Timeout = 2 * time.Second
	opts.MaxBodySize = 1 << 10
	client := NewPipelineClient(opts)
	for _, path := range []string{"/a", "/chunked"} {
		if got, want := pipelineGet(client, "http://"+addr+path), fmt.Sprintf("200 %q", "body of "+path); got != want {
			t.Fatalf("GET %s = %s, want %s", path, got, want)
		}
	}
}
