package rawhttp

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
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
						return
					}
				}
			}()
		}
	}()
	return ln.Addr().String()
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
	var seen sync.Map
	addr := serveRaw(t, func(conn net.Conn, id int, path string) bool {
		seen.Store(path, id)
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
				if _, ok := seen.Load(path); !ok {
					t.Fatalf("server never received %s", path)
				}
			}
		})
	}
}

// A body that ends when the server closes the connection is read in full.
func TestPipelineClientCloseDelimitedBody(t *testing.T) {
	addr := serveRaw(t, func(conn net.Conn, _ int, path string) bool {
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nConnection: close\r\n\r\nbody-"+path[1:])
		return false
	})
	client := newOneConnPipelineClient(addr)
	if got, want := pipelineGet(client, "http://"+addr+"/a"), fmt.Sprintf("200 %q", "body-a"); got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
