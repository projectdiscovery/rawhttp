package rawhttp

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/projectdiscovery/rawhttp/client"
)

// TestRedirectDropsCredentialsForAnotherHost checks that, like net/http, a
// redirect to another host does not receive Authorization or Cookie, while
// other headers and a redirect on the same host keep them.
func TestRedirectDropsCredentialsForAnotherHost(t *testing.T) {
	var mu sync.Mutex
	got := map[string]http.Header{}
	record := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			got[name] = r.Header.Clone()
			mu.Unlock()
		}
	}

	other := httptest.NewServer(record("other"))
	defer other.Close()
	// the same server under another host name, which the test dialer maps
	// back to 127.0.0.1
	otherURL := strings.Replace(other.URL, "127.0.0.1", otherTestHost, 1)

	mux := http.NewServeMux()
	mux.HandleFunc("/cross", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, otherURL+"/landing", http.StatusFound)
	})
	mux.HandleFunc("/same", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/landing", http.StatusFound)
	})
	mux.HandleFunc("/landing", record("same"))
	origin := httptest.NewServer(mux)
	defer origin.Close()

	headers := map[string][]string{
		"Authorization": {"Bearer secret"},
		"Cookie":        {"session=secret"},
		"X-Custom":      {"kept"},
	}
	c := NewClient(&Options{Timeout: 5e9, FollowRedirects: true, MaxRedirects: 5, AutomaticHostHeader: true, AutomaticContentLength: true})
	c.dialer = otherHostDialer{c.dialer}

	for _, path := range []string{"/cross", "/same"} {
		resp, err := c.DoRaw(http.MethodGet, origin.URL+path, "", headers, nil)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %d, want 200", path, resp.StatusCode)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	cross, same := got["other"], got["same"]
	if cross == nil || same == nil {
		t.Fatalf("redirects were not followed: %v", got)
	}
	if v := cross.Get("Authorization"); v != "" {
		t.Errorf("another host got Authorization %q", v)
	}
	if v := cross.Get("Cookie"); v != "" {
		t.Errorf("another host got Cookie %q", v)
	}
	if v := cross.Get("X-Custom"); v != "kept" {
		t.Errorf("another host got X-Custom %q, want kept", v)
	}
	if v := same.Get("Authorization"); v != "Bearer secret" {
		t.Errorf("same host got Authorization %q", v)
	}
	if v := same.Get("Cookie"); v != "session=secret" {
		t.Errorf("same host got Cookie %q", v)
	}
	if len(headers["Authorization"]) != 1 || len(headers["Cookie"]) != 1 {
		t.Errorf("the caller's headers were changed: %v", headers)
	}
}

// otherTestHost is a host name that only otherHostDialer resolves. Using it
// instead of "localhost" keeps the tests off the system resolver, which on
// some systems answers ::1 first while the test servers listen on 127.0.0.1.
const otherTestHost = "other-host.test"

type otherHostDialer struct{ Dialer }

func mapOtherHost(addr string) string {
	if host, port, err := net.SplitHostPort(addr); err == nil && host == otherTestHost {
		return net.JoinHostPort("127.0.0.1", port)
	}
	return addr
}

func (d otherHostDialer) Dial(protocol, addr string, options *Options) (Conn, error) {
	return d.Dialer.Dial(protocol, mapOtherHost(addr), options)
}

func (d otherHostDialer) DialTimeout(protocol, addr string, timeout time.Duration, options *Options) (Conn, error) {
	return d.Dialer.DialTimeout(protocol, mapOtherHost(addr), timeout, options)
}

func TestIsDomainOrSubdomain(t *testing.T) {
	for _, tc := range []struct {
		sub, parent string
		want        bool
	}{
		{"example.com", "example.com", true},
		{"API.Example.com", "example.com", true},
		{"example.com.", "example.com", true},
		{"badexample.com", "example.com", false},
		{"example.com", "api.example.com", false},
		{"evil.com", "example.com", false},
		{"127.0.0.1", "127.0.0.1", true},
		{"1.127.0.0.1", "127.0.0.1", false},
		{"localhost", "127.0.0.1", false},
	} {
		if got := isDomainOrSubdomain(tc.sub, tc.parent); got != tc.want {
			t.Errorf("isDomainOrSubdomain(%q, %q) = %v, want %v", tc.sub, tc.parent, got, tc.want)
		}
	}
}

// TestRedirectDropsCustomHeaderCredentialsForAnotherHost checks the same rule
// for Options.CustomHeaders, which replace the headers argument.
func TestRedirectDropsCustomHeaderCredentialsForAnotherHost(t *testing.T) {
	var mu sync.Mutex
	got := map[string]http.Header{}
	record := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			got[name] = r.Header.Clone()
			mu.Unlock()
		}
	}

	other := httptest.NewServer(record("other"))
	defer other.Close()
	otherURL := strings.Replace(other.URL, "127.0.0.1", otherTestHost, 1)

	mux := http.NewServeMux()
	mux.HandleFunc("/cross", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, otherURL+"/landing", http.StatusFound)
	})
	mux.HandleFunc("/same", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/landing", http.StatusFound)
	})
	mux.HandleFunc("/landing", record("same"))
	origin := httptest.NewServer(mux)
	defer origin.Close()

	opts := &Options{
		Timeout: 5e9, FollowRedirects: true, MaxRedirects: 5, AutomaticHostHeader: true, AutomaticContentLength: true,
		CustomHeaders: client.Headers{
			// CustomHeaders replace the headers argument, Host included
			{Key: "Host", Value: strings.TrimPrefix(origin.URL, "http://")},
			{Key: "Authorization", Value: "Bearer secret"},
			{Key: "Cookie", Value: "session=secret"},
			{Key: "X-Custom", Value: "kept"},
		},
	}
	c := NewClient(opts)
	c.dialer = otherHostDialer{c.dialer}
	for _, path := range []string{"/cross", "/same"} {
		resp, err := c.DoRawWithOptions(http.MethodGet, origin.URL+path, "", nil, nil, opts)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %d, want 200", path, resp.StatusCode)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	cross, same := got["other"], got["same"]
	if cross == nil || same == nil {
		t.Fatalf("redirects were not followed: %v", got)
	}
	if v := cross.Get("Authorization"); v != "" {
		t.Errorf("another host got Authorization %q", v)
	}
	if v := cross.Get("Cookie"); v != "" {
		t.Errorf("another host got Cookie %q", v)
	}
	if v := cross.Get("X-Custom"); v != "kept" {
		t.Errorf("another host got X-Custom %q, want kept", v)
	}
	if v := same.Get("Authorization"); v != "Bearer secret" {
		t.Errorf("same host got Authorization %q", v)
	}
	if len(opts.CustomHeaders) != 4 {
		t.Errorf("the caller's CustomHeaders were changed: %v", opts.CustomHeaders)
	}
}
