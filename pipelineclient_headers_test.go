package rawhttp

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	urlutil "github.com/projectdiscovery/utils/url"
)

// A response may carry the same header more than once, and Set-Cookie is the
// case that matters: each cookie is its own field, so a client that keeps only
// the last one hands the caller a session missing every cookie but one.
func TestPipelineClientKeepsRepeatedResponseHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Set-Cookie", "first=1; Path=/")
		w.Header().Add("Set-Cookie", "second=2; Path=/")
		w.Header().Add("X-Multi", "one")
		w.Header().Add("X-Multi", "two")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	parsed, err := urlutil.ParseURL(srv.URL, true)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}

	client := NewPipelineClient(PipelineOptions{
		Host:                parsed.Host,
		Timeout:             5 * time.Second,
		AutomaticHostHeader: true,
	})

	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	cookies := resp.Header.Values("Set-Cookie")
	if len(cookies) != 2 {
		t.Fatalf("Set-Cookie values = %q, want both cookies", cookies)
	}
	if cookies[0] != "first=1; Path=/" || cookies[1] != "second=2; Path=/" {
		t.Errorf("Set-Cookie values = %q, want [first=1; Path=/ second=2; Path=/] in the order the server sent them", cookies)
	}

	multi := resp.Header.Values("X-Multi")
	if len(multi) != 2 || multi[0] != "one" || multi[1] != "two" {
		t.Errorf("X-Multi values = %q, want [one two]", multi)
	}
}
