package client

import (
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// padLine returns a header line of exactly size bytes, CRLF included.
func padLine(name string, size int) string {
	prefix := name + ": "
	return prefix + strings.Repeat("A", size-len(prefix)-2) + "\r\n"
}

// readWithLimit answers one request with response over a pipe, through a client
// whose header budget is limit, and returns what ReadResponse reported.
func readWithLimit(t *testing.T, limit int, response func(w io.Writer)) error {
	t.Helper()
	server, conn := net.Pipe()
	t.Cleanup(func() { _ = server.Close() })
	t.Cleanup(func() { _ = conn.Close() })

	// A reader that stops refusing would wait for a newline that never comes;
	// the deadline turns that into a failure instead of a hang.
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))

	written := make(chan struct{})
	go func() {
		defer close(written)
		response(server)
	}()

	_, err := NewClientWithMaxResponseHeaderBytes(conn, limit).ReadResponse(false)
	// The fixture may still be writing the bytes the reader refused; closing the
	// connection releases it.
	_ = conn.Close()
	<-written
	return err
}

// Headers that spend the budget exactly leave nothing for the next line. That
// line is refused, not read unbounded: a server that sends the budget and then
// one newline-free line must not decide how much the reader holds.
func TestSpentHeaderBudgetRefusesTheNextLine(t *testing.T) {
	const limit = 4096
	err := readWithLimit(t, limit, func(w io.Writer) {
		_, _ = fmt.Fprint(w, "HTTP/1.1 200 OK\r\n")
		// The headers alone are exactly the limit, so a reader that charges only
		// the headers has a budget of zero when it reads what comes next.
		written := 0
		for written+1024 <= limit {
			_, _ = fmt.Fprint(w, padLine("X-Pad", 1024))
			written += 1024
		}
		if rest := limit - written; rest > 0 {
			_, _ = fmt.Fprint(w, padLine("X-Pad", rest))
		}
		_, _ = fmt.Fprint(w, strings.Repeat("A", 1<<20))
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "response headers exceeded", "a spent budget refuses the next line")
}

// One header line longer than what is left of the budget is refused as it is
// read, so a single line cannot allocate past the bound.
func TestHeaderLineLongerThanTheLimitIsRefused(t *testing.T) {
	const limit = 4096
	err := readWithLimit(t, limit, func(w io.Writer) {
		_, _ = fmt.Fprint(w, "HTTP/1.1 200 OK\r\n")
		_, _ = fmt.Fprint(w, padLine("X-Pad", 8192))
		_, _ = fmt.Fprint(w, "Content-Length: 2\r\n\r\nok")
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "response headers exceeded", "the long line was refused")
}

// The status line is part of the header section, so a reason phrase that eats
// the budget leaves the headers less of it: one response cannot hold twice the
// limit.
func TestStatusLineCountsAgainstTheHeaderBudget(t *testing.T) {
	const limit = 4096
	err := readWithLimit(t, limit, func(w io.Writer) {
		_, _ = fmt.Fprintf(w, "HTTP/1.1 200 %s\r\n", strings.Repeat("A", 4000))
		for i := 0; i < 20; i++ {
			_, _ = fmt.Fprint(w, padLine("X-H", 20))
		}
		_, _ = fmt.Fprint(w, "Content-Length: 2\r\n\r\nok")
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "response headers exceeded", "the status line is charged to the same budget")
}

// An overlong reason phrase is reported as the header section running past its
// bound, like any other part of it.
func TestOverlongReasonPhraseIsReportedAsHeadersExceeded(t *testing.T) {
	const limit = 1024
	err := readWithLimit(t, limit, func(w io.Writer) {
		_, _ = fmt.Fprintf(w, "HTTP/1.1 200 %s\r\n", strings.Repeat("A", 2000))
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "response headers exceeded")
}
