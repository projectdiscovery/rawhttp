package rawhttp

import (
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// startHeaderServer answers one request with a response whose header section is
// headerBytes long, in lines of about a kilobyte.
func startHeaderServer(t *testing.T, headerBytes int) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				buf := make([]byte, 4096)
				_, _ = conn.Read(buf)
				var b strings.Builder
				b.WriteString("HTTP/1.1 200 OK\r\n")
				line := "X-Pad: " + strings.Repeat("A", 1000) + "\r\n"
				for written := 0; written < headerBytes; written += len(line) {
					b.WriteString(line)
				}
				b.WriteString("Content-Length: 2\r\n\r\nok")
				_, _ = conn.Write([]byte(b.String()))
			}(conn)
		}
	}()
	return ln.Addr().String()
}

// A server that sends headers without end must not decide how much the reader
// holds: the header section is refused once it passes the limit.
func TestResponseHeaderSectionIsBounded(t *testing.T) {
	addr := startHeaderServer(t, 5<<20)

	// the default options, which is what a caller gets without setting a bound
	options := *DefaultOptions
	options.Timeout = 5 * time.Second
	options.FollowRedirects = false

	_, err := DoRawWithOptions("GET", "http://"+addr+"/", "", nil, nil, &options)
	require.Error(t, err)
	require.Contains(t, err.Error(), "response headers exceeded", "the header section was refused at the default bound")
}

// The bound is a limit, not a refusal of ordinary headers.
func TestResponseHeaderSectionUnderTheBoundIsRead(t *testing.T) {
	addr := startHeaderServer(t, 8<<10)

	options := *DefaultOptions
	options.Timeout = 5 * time.Second
	options.FollowRedirects = false

	resp, err := DoRawWithOptions("GET", "http://"+addr+"/", "", nil, nil, &options)
	require.NoError(t, err)
	require.Equal(t, 200, resp.StatusCode)
}
