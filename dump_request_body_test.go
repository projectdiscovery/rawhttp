package rawhttp

import (
	"strings"
	"testing"
)

// headerLines returns the header fields of a dumped request, in order.
func headerLines(raw string) []string {
	head, _, found := strings.Cut(raw, "\r\n\r\n")
	if !found {
		return nil
	}
	return strings.Split(head, "\r\n")[1:]
}

func countHeader(lines []string, name string) (int, string) {
	count := 0
	value := ""
	for _, line := range lines {
		if key, v, found := strings.Cut(line, ":"); found && strings.EqualFold(strings.TrimSpace(key), name) {
			count++
			value = strings.TrimSpace(v)
		}
	}
	return count, value
}

// A body the server cannot frame is read as the start of the next request on
// the connection, so a dumped request that carries one says how long it is.
func TestDumpRequestRawFramesABody(t *testing.T) {
	raw, err := DumpRequestRaw("POST", "http://target.example/a", "",
		map[string][]string{"Content-Type": {"text/plain"}}, strings.NewReader("hello"), DefaultOptions)
	if err != nil {
		t.Fatalf("dump request: %v", err)
	}

	lines := headerLines(string(raw))
	if count, value := countHeader(lines, "Content-Length"); count != 1 || value != "5" {
		t.Fatalf("Content-Length fields = %d (%q), want one with value 5:\n%s", count, value, raw)
	}
	if _, body, _ := strings.Cut(string(raw), "\r\n\r\n"); body != "hello" {
		t.Errorf("body = %q, want hello", body)
	}
}

// A caller that frames the body itself keeps its framing, and gets no second
// Content-Length.
func TestDumpRequestRawKeepsTheCallersFraming(t *testing.T) {
	raw, err := DumpRequestRaw("POST", "http://target.example/a", "",
		map[string][]string{"Content-Length": {"3"}, "Transfer-Encoding": {"chunked"}}, strings.NewReader("3\r\nabc\r\n0\r\n\r\n"), DefaultOptions)
	if err != nil {
		t.Fatalf("dump request: %v", err)
	}

	lines := headerLines(string(raw))
	if count, value := countHeader(lines, "Content-Length"); count != 1 || value != "3" {
		t.Errorf("Content-Length fields = %d (%q), want the caller's single 3:\n%s", count, value, raw)
	}
	if count, value := countHeader(lines, "Transfer-Encoding"); count != 1 || value != "chunked" {
		t.Errorf("Transfer-Encoding fields = %d (%q), want the caller's single chunked:\n%s", count, value, raw)
	}
}

// A request with no body says nothing about a length it does not have.
func TestDumpRequestRawWritesNoLengthWithoutABody(t *testing.T) {
	raw, err := DumpRequestRaw("GET", "http://target.example/a", "", nil, nil, DefaultOptions)
	if err != nil {
		t.Fatalf("dump request: %v", err)
	}

	if count, value := countHeader(headerLines(string(raw)), "Content-Length"); count != 0 {
		t.Errorf("Content-Length fields = %d (%q), want none:\n%s", count, value, raw)
	}
}
