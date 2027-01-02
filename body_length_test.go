package rawhttp

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/projectdiscovery/rawhttp/client"
	"github.com/projectdiscovery/retryablehttp-go"
)

// newLengthServer answers each request with the lengths it announced and the
// body the server read.
func newLengthServer(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		_, _ = fmt.Fprintf(w, "%q %v %q %v", r.Header["Content-Length"], r.TransferEncoding, body, err)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func newLengthClient(options Options) *Client {
	options.Timeout = 2 * time.Second
	return NewClient(&options)
}

func readAnswer(t *testing.T, resp *http.Response, err error) string {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// The server must get the whole body, whatever reader it comes from.
func TestRequestBodyReachesTheServer(t *testing.T) {
	const want = `["7"] [] "a=1&b=2" <nil>`
	url := newLengthServer(t)
	bodies := map[string]func() io.Reader{
		"strings.Reader": func() io.Reader { return strings.NewReader("a=1&b=2") },
		"bytes.Buffer":   func() io.Reader { return bytes.NewBufferString("a=1&b=2") },
		"bytes.Reader":   func() io.Reader { return bytes.NewReader([]byte("a=1&b=2")) },
		"unknown length": func() io.Reader { return io.MultiReader(strings.NewReader("a=1&"), strings.NewReader("b=2")) },
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			c := newLengthClient(*DefaultOptions)

			req, err := http.NewRequest(http.MethodPost, url, body())
			if err != nil {
				t.Fatal(err)
			}
			resp, err := c.Do(req)
			if got := readAnswer(t, resp, err); got != want {
				t.Errorf("Do: server got %s, want %s", got, want)
			}

			retryable, err := retryablehttp.NewRequest(http.MethodPost, url, body())
			if err != nil {
				t.Fatal(err)
			}
			resp, err = c.Dor(retryable)
			if got := readAnswer(t, resp, err); got != want {
				t.Errorf("Dor: server got %s, want %s", got, want)
			}

			resp, err = c.Post(url, "text/plain", body())
			if got := readAnswer(t, resp, err); got != want {
				t.Errorf("Post: server got %s, want %s", got, want)
			}
		})
	}
}

// A caller that frames the body itself, or turned the automatic length off,
// gets no second length, and the body is sent as it is read.
func TestRequestBodyKeepsTheCallersFraming(t *testing.T) {
	custom := *DefaultOptions
	custom.CustomHeaders = client.Headers{{Key: "Host", Value: "example.com"}, {Key: "content-length", Value: "3"}}
	keyOnly := *DefaultOptions
	keyOnly.CustomHeaders = client.Headers{{Key: "Host", Value: "example.com"}, {Key: "Content-Length: 3"}}
	off := *DefaultOptions
	off.AutomaticContentLength = false

	for _, tt := range []struct {
		name    string
		options Options
		header  http.Header
		body    string
		want    string // the headers that frame the body
	}{
		{"Content-Length", *DefaultOptions, http.Header{"Content-Length": {"3"}}, "a=1", "Content-Length: 3"},
		{"lower case name", *DefaultOptions, http.Header{"content-length": {"3"}}, "a=1", "content-length: 3"},
		{"Transfer-Encoding", *DefaultOptions, http.Header{"Transfer-Encoding": {"chunked"}}, "3\r\na=1\r\n0\r\n\r\n", "Transfer-Encoding: chunked"},
		{"custom headers", custom, nil, "a=1", "content-length: 3"},
		{"custom header without a value", keyOnly, nil, "a=1", "Content-Length: 3"},
		{"automatic length off", off, nil, "a=1", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pr, pw := io.Pipe()
			url := serveHeaders(t, len(tt.body), func() {
				go func() {
					_, _ = io.WriteString(pw, tt.body)
					_ = pw.Close()
				}()
			})
			c := newLengthClient(tt.options)
			timer := time.AfterFunc(time.Second, func() {
				_ = pw.CloseWithError(errors.New("the body was read before the headers were sent"))
			})
			defer timer.Stop()

			req, err := http.NewRequest(http.MethodPost, url, pr)
			if err != nil {
				t.Fatal(err)
			}
			for key, values := range tt.header {
				req.Header[key] = values
			}
			resp, err := c.Do(req)
			if got, want := readAnswer(t, resp, err), fmt.Sprintf("%s|%s", tt.want, tt.body); got != want {
				t.Errorf("server got %q, want %q", got, want)
			}
		})
	}
}

// serveHeaders answers one request with the headers that frame its body and the
// next size bytes. It calls onHeaders before it reads the body.
func serveHeaders(t *testing.T, size int, onHeaders func()) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		br := bufio.NewReader(conn)
		var framing []string
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimSpace(line)
			if line == "" {
				break
			}
			name, _, _ := strings.Cut(strings.ToLower(line), ":")
			if name == "content-length" || name == "transfer-encoding" {
				framing = append(framing, line)
			}
		}
		onHeaders()
		body := make([]byte, size)
		if _, err := io.ReadFull(br, body); err != nil {
			return
		}
		answer := strings.Join(framing, ", ") + "|" + string(body)
		_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(answer), answer)
	}()
	return "http://" + ln.Addr().String()
}

// A request without a body announces none.
func TestRequestWithoutBody(t *testing.T) {
	const want = `[] [] "" <nil>`
	url := newLengthServer(t)
	for name, body := range map[string]io.Reader{"nil": nil, "http.NoBody": http.NoBody} {
		t.Run(name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, url, body)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := newLengthClient(*DefaultOptions).Do(req)
			if got := readAnswer(t, resp, err); got != want {
				t.Errorf("server got %s, want %s", got, want)
			}
		})
	}
}

// Raw bytes replace the whole request, so its body is not read.
func TestRequestBodyIsNotReadForRawBytes(t *testing.T) {
	options := *DefaultOptions
	options.CustomRawBytes = []byte("POST / HTTP/1.1\r\nHost: example.com\r\nContent-Length: 3\r\n\r\na=1")
	req, err := http.NewRequest(http.MethodPost, newLengthServer(t), iotest.ErrReader(errors.New("the body was read")))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := newLengthClient(options).Do(req)
	if got, want := readAnswer(t, resp, err), `["3"] [] "a=1" <nil>`; got != want {
		t.Errorf("server got %s, want %s", got, want)
	}
}

// A body that cannot be read fails the request instead of sending a part of it.
func TestRequestBodyReadError(t *testing.T) {
	broken := errors.New("broken body")
	req, err := http.NewRequest(http.MethodPost, newLengthServer(t), io.MultiReader(strings.NewReader("a=1"), iotest.ErrReader(broken)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newLengthClient(*DefaultOptions).Do(req); !errors.Is(err, broken) {
		t.Fatalf("Do = %v, want %v", err, broken)
	}
}
