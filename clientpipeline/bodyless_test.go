package clientpipeline

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Responses to 1xx, 204 and 304 requests carry no body (RFC 9110 s6.3), so
// the reader must not wait for one, and the bytes after the headers belong
// to the next pipelined response.
func TestReadBodylessStatusesLeaveConnectionAligned(t *testing.T) {
	for _, statusLine := range []string{
		"HTTP/1.1 204 No Content",
		"HTTP/1.1 304 Not Modified",
	} {
		t.Run(statusLine, func(t *testing.T) {
			wire := statusLine + "\r\nServer: test\r\n\r\n" +
				"HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok"
			br := bufio.NewReader(strings.NewReader(wire))

			var first Response
			require.NoError(t, first.Read(br))
			body, err := io.ReadAll(first.Body)
			require.NoError(t, err)
			require.Empty(t, body, "a bodyless status must not consume the next response's bytes")

			var second Response
			require.NoError(t, second.Read(br))
			require.Equal(t, 200, second.Status.Code)
			secondBody, err := io.ReadAll(second.Body)
			require.NoError(t, err)
			require.Equal(t, "ok", string(secondBody))
		})
	}
}

// Interim 1xx responses (except 101) are not the final response; the reader
// must skip them and return the response that follows.
func TestReadSkipsInterimInformationalResponses(t *testing.T) {
	wire := "HTTP/1.1 100 Continue\r\n\r\n" +
		"HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok"
	br := bufio.NewReader(strings.NewReader(wire))

	var resp Response
	require.NoError(t, resp.Read(br))
	require.Equal(t, 200, resp.Status.Code, "interim 1xx responses must be skipped")
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, "ok", string(body))
}

// A HEAD response can carry a Content-Length for the body a GET would have
// returned, but no body is ever sent.
func TestReadHeadResponseHasNoBody(t *testing.T) {
	wire := "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\n"
	br := bufio.NewReader(strings.NewReader(wire))

	var resp Response
	require.NoError(t, resp.ReadMethod(br, http.MethodHead))
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Empty(t, body, "a HEAD response has no body even when Content-Length is set")
	require.Zero(t, br.Buffered(), "the reader must not wait for body bytes")
}

// Through the pipeline client: a 204 with no Content-Length must not stall
// until the read timeout, and the connection must stay usable.
func TestPipelineClientNoContentKeepsConnectionAlive(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/empty" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = fmt.Fprint(w, "ok")
	}))
	defer ts.Close()

	client := &PipelineClient{
		Addr:         strings.TrimPrefix(ts.URL, "http://"),
		MaxConns:     1,
		ReadTimeout:  500 * time.Millisecond,
		WriteTimeout: time.Second,
	}
	do := func(method, path string) (int, string, error) {
		req := ToRequest(method, path, nil, nil, nil)
		req.Headers = append(req.Headers, Header{Key: "Host", Value: client.Addr})
		var resp Response
		if err := client.Do(req, &resp); err != nil {
			return 0, "", err
		}
		body, err := io.ReadAll(resp.Body)
		return resp.Status.Code, string(body), err
	}

	code, body, err := do(http.MethodGet, "/empty")
	require.NoError(t, err)
	require.Equal(t, http.StatusNoContent, code)
	require.Empty(t, body)

	code, body, err = do(http.MethodGet, "/ok")
	require.NoError(t, err, "the connection must stay usable after a 204")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "ok", body)
}

// Through the pipeline client: a HEAD response advertises a Content-Length
// but sends no body; the client must not block waiting for it.
func TestPipelineClientHeadDoesNotHang(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "2")
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	client := &PipelineClient{
		Addr:         strings.TrimPrefix(ts.URL, "http://"),
		MaxConns:     1,
		ReadTimeout:  500 * time.Millisecond,
		WriteTimeout: time.Second,
	}

	req := ToRequest(http.MethodHead, "/", nil, nil, nil)
	req.Headers = append(req.Headers, Header{Key: "Host", Value: client.Addr})
	var resp Response
	require.NoError(t, client.Do(req, &resp))
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Empty(t, body)

	req = ToRequest(http.MethodGet, "/", nil, nil, nil)
	req.Headers = append(req.Headers, Header{Key: "Host", Value: client.Addr})
	var second Response
	require.NoError(t, client.Do(req, &second), "the connection must stay usable after a HEAD")
}
