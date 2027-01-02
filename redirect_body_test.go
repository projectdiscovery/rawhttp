package rawhttp

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// redirectedRequests sends a request to a server that redirects twice and
// returns what each hop received.
func redirectedRequests(t *testing.T, code int, method string, headers map[string][]string, body io.Reader) []string {
	t.Helper()
	var received []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// a body that is announced but missing must not block the test
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(time.Second))
		content, err := io.ReadAll(r.Body)
		if err != nil {
			content = []byte("error: " + err.Error())
		}
		received = append(received, fmt.Sprintf("%s %s length=%q body=%q", r.Method, r.URL.Path, r.Header.Get("Content-Length"), content))
		if next, ok := map[string]string{"/a": "/b", "/b": "/c"}[r.URL.Path]; ok {
			w.Header().Set("Location", next)
			w.WriteHeader(code)
		}
	}))
	defer server.Close()

	options := *DefaultOptions
	options.Timeout = 5 * time.Second
	options.AutomaticContentLength = headers == nil
	client := NewClient(&options)
	defer client.Close()
	resp, err := client.DoRaw(method, server.URL+"/a", "", headers, body)
	if err != nil {
		t.Fatalf("request failed: %v, received %q", err, received)
	}
	_ = resp.Body.Close()
	return received
}

func TestRedirectResendsBody(t *testing.T) {
	const form = "user=me"
	file := func(t *testing.T) io.Reader {
		t.Helper()
		path := filepath.Join(t.TempDir(), "body")
		if err := os.WriteFile(path, []byte("skip "+form), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		// the body starts where the caller left the file
		if _, err := f.Seek(int64(len("skip ")), io.SeekStart); err != nil {
			t.Fatal(err)
		}
		return f
	}
	length := map[string][]string{"Content-Length": {"7"}}
	tests := []struct {
		name    string
		code    int
		method  string
		headers map[string][]string
		body    func(*testing.T) io.Reader
	}{
		{"POST 307", http.StatusTemporaryRedirect, http.MethodPost, nil, func(*testing.T) io.Reader { return strings.NewReader(form) }},
		{"POST 308", http.StatusPermanentRedirect, http.MethodPost, nil, func(*testing.T) io.Reader { return strings.NewReader(form) }},
		{"PUT 302", http.StatusFound, http.MethodPut, nil, func(*testing.T) io.Reader { return strings.NewReader(form) }},
		{"buffer", http.StatusTemporaryRedirect, http.MethodPost, nil, func(*testing.T) io.Reader { return bytes.NewBufferString(form) }},
		{"own length", http.StatusTemporaryRedirect, http.MethodPost, length, func(*testing.T) io.Reader { return strings.NewReader(form) }},
		{"reader without seek", http.StatusTemporaryRedirect, http.MethodPost, length, func(*testing.T) io.Reader { return io.NopCloser(io.MultiReader(strings.NewReader(form))) }},
		{"file", http.StatusTemporaryRedirect, http.MethodPost, length, file},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := redirectedRequests(t, tt.code, tt.method, tt.headers, tt.body(t))
			var want []string
			for _, path := range []string{"/a", "/b", "/c"} {
				want = append(want, fmt.Sprintf("%s %s length=%q body=%q", tt.method, path, "7", form))
			}
			if !slices.Equal(got, want) {
				t.Fatalf("received\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

// A 303 asks for another page, and a POST is not repeated on a 301 or 302.
func TestRedirectDropsBody(t *testing.T) {
	for _, code := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			got := redirectedRequests(t, code, http.MethodPost, nil, strings.NewReader("user=me"))
			want := []string{`POST /a length="7" body="user=me"`, `POST /b length="0" body=""`, `POST /c length="0" body=""`}
			if !slices.Equal(got, want) {
				t.Fatalf("received\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}
