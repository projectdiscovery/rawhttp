package clientpipeline

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPipelineClientReconnectsAfterIdle(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "ok")
	}))
	defer ts.Close()

	client := &PipelineClient{
		Addr:                strings.TrimPrefix(ts.URL, "http://"),
		MaxConns:            1,
		MaxIdleConnDuration: 50 * time.Millisecond,
		ReadTimeout:         time.Second,
		WriteTimeout:        time.Second,
	}
	do := func() error {
		done := make(chan error, 1)
		go func() {
			req := ToRequest("GET", "/", nil, nil, nil)
			req.Headers = append(req.Headers, Header{Key: "Host", Value: client.Addr})
			var resp Response
			done <- client.Do(req, &resp)
		}()
		select {
		case err := <-done:
			return err
		case <-time.After(3 * time.Second):
			return fmt.Errorf("request hung")
		}
	}

	require.NoError(t, do())
	time.Sleep(200 * time.Millisecond)
	require.NoError(t, do(), "a request after the idle connection closed must reconnect")
}

// heldCloseConn holds Close until release is closed, so a test can see what
// the client does while it tears the connection down.
type heldCloseConn struct {
	net.Conn

	closing chan<- struct{} // closed when Close is called
	release <-chan struct{}
}

func (c *heldCloseConn) Close() error {
	close(c.closing)
	<-c.release

	err := c.Conn.Close()
	if err != nil {
		return fmt.Errorf("close: %w", err)
	}

	return nil
}

// A response capped by MaxBodySize is answered only after its connection is
// closed, so the caller's next request cannot reach that connection.
func TestPipelineClientAnswersCappedBodyAfterClose(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), 4<<10))
	}))
	defer server.Close()

	closing, release := make(chan struct{}), make(chan struct{})
	releaseConn := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseConn)

	client := &PipelineClient{ //nolint:exhaustruct,exhaustruct_v5 // only the fields under test
		Addr:        strings.TrimPrefix(server.URL, "http://"),
		MaxConns:    1,
		MaxBodySize: 1 << 10,
		Dial: func(addr string) (net.Conn, error) {
			var dialer net.Dialer

			conn, err := dialer.DialContext(t.Context(), "tcp", addr)
			if err != nil {
				return nil, fmt.Errorf("dial %s: %w", addr, err)
			}

			return &heldCloseConn{Conn: conn, closing: closing, release: release}, nil
		},
	}

	var resp Response

	done := make(chan error, 1)

	go func() {
		req := ToRequest("GET", "/", nil, nil, nil)
		req.Headers = append(req.Headers, Header{Key: "Host", Value: client.Addr})

		done <- client.Do(req, &resp)
	}()

	select {
	case <-closing:
	case <-time.After(5 * time.Second):
		t.Fatal("the connection was not closed after a capped body")
	}

	select {
	case err := <-done:
		t.Fatalf("the capped response was answered (err: %v) before its connection was closed", err)
	case <-time.After(200 * time.Millisecond):
	}

	releaseConn()
	require.NoError(t, <-done)
	require.True(t, resp.BodyTruncated)
}
