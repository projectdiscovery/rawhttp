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
		"Authorization":    {"Bearer secret"},
		"Www-Authenticate": {"Basic realm=test"},
		"Cookie":           {"session=secret"},
		"Cookie2":          {"session2=secret"},
		"X-Custom":         {"kept"},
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
	if v := cross.Get("Www-Authenticate"); v != "" {
		t.Errorf("another host got Www-Authenticate %q", v)
	}
	if v := cross.Get("Cookie"); v != "" {
		t.Errorf("another host got Cookie %q", v)
	}
	if v := cross.Get("Cookie2"); v != "" {
		t.Errorf("another host got Cookie2 %q", v)
	}
	if v := cross.Get("X-Custom"); v != "kept" {
		t.Errorf("another host got X-Custom %q, want kept", v)
	}
	if v := same.Get("Authorization"); v != "Bearer secret" {
		t.Errorf("same host got Authorization %q", v)
	}
	if v := same.Get("Www-Authenticate"); v != "Basic realm=test" {
		t.Errorf("same host got Www-Authenticate %q", v)
	}
	if v := same.Get("Cookie"); v != "session=secret" {
		t.Errorf("same host got Cookie %q", v)
	}
	if v := same.Get("Cookie2"); v != "session2=secret" {
		t.Errorf("same host got Cookie2 %q", v)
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
		{"Key.com", "key.com", false},
		{"key.com", "Key.com", false},
		{"xn--bcher-kva.example", "bücher.example", true},
		{"bücher.example", "xn--bcher-kva.example", true},
		{"api.xn--bcher-kva.example", "bücher.example", true},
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
	if v := same.Get("Cookie"); v != "session=secret" {
		t.Errorf("same host got Cookie %q", v)
	}
	if len(opts.CustomHeaders) != 4 {
		t.Errorf("the caller's CustomHeaders were changed: %v", opts.CustomHeaders)
	}
}

type scriptedRedirectConn struct {
	response *client.Response
	seen     *[][]client.Header
}

func (c *scriptedRedirectConn) WriteRequest(r *client.Request) error {
	*c.seen = append(*c.seen, r.Headers)
	return nil
}

func (c *scriptedRedirectConn) ReadResponse(bool) (*client.Response, error) {
	return c.response, nil
}

func (c *scriptedRedirectConn) Close() error                     { return nil }
func (c *scriptedRedirectConn) SetDeadline(time.Time) error      { return nil }
func (c *scriptedRedirectConn) SetReadDeadline(time.Time) error  { return nil }
func (c *scriptedRedirectConn) SetWriteDeadline(time.Time) error { return nil }
func (c *scriptedRedirectConn) Release()                         {}

type scriptedRedirectDialer struct {
	Dialer
	responses []*client.Response
	seen      [][]client.Header
	next      int
}

func (d *scriptedRedirectDialer) Dial(string, string, *Options) (Conn, error) {
	resp := d.responses[d.next]
	d.next++
	return &scriptedRedirectConn{response: resp, seen: &d.seen}, nil
}

func scriptedRedirectResponse(code int, location string) *client.Response {
	headers := []client.Header{{Key: "Content-Length", Value: "0"}}
	if location != "" {
		headers = append(headers, client.Header{Key: "Location", Value: location})
	}
	return &client.Response{
		Version: client.HTTP_1_1,
		Status:  client.Status{Code: code, Reason: "x"},
		Headers: headers,
		Body:    http.NoBody,
	}
}

func scriptedRedirectHeader(headers []client.Header, name string) string {
	for _, h := range headers {
		if strings.EqualFold(strings.TrimSpace(h.Key), name) {
			return h.Value
		}
	}
	return ""
}

func runScriptedRedirect(t *testing.T, start string, options *Options, headers map[string][]string, responses ...*client.Response) [][]client.Header {
	t.Helper()
	d := &scriptedRedirectDialer{responses: responses}
	c := &Client{dialer: d, Options: options}
	resp, err := c.DoRawWithOptions(http.MethodGet, start, "", headers, nil, options)
	if err != nil {
		t.Fatalf("%s: %v", start, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s: status %d, want 200", start, resp.StatusCode)
	}
	if len(d.seen) != len(responses) {
		t.Fatalf("%s: %d hops, want %d", start, len(d.seen), len(responses))
	}
	return d.seen
}

// TestRedirectCustomHeadersOnlyDoesNotFallBackToHeaders checks that when
// CustomHeaders hold only credential headers, filtering them out on a
// cross-host hop does not revive the headers argument they replaced.
func TestRedirectCustomHeadersOnlyDoesNotFallBackToHeaders(t *testing.T) {
	headers := map[string][]string{
		"X-Api-Key":     {"key"},
		"authorization": {"Bearer lower"},
	}
	newOptions := func() *Options {
		return &Options{
			FollowRedirects: true,
			MaxRedirects:    5,
			CustomHeaders:   client.Headers{{Key: "Authorization", Value: "Bearer custom"}},
		}
	}

	t.Run("cross host", func(t *testing.T) {
		hops := runScriptedRedirect(t, "http://127.0.0.1:8080/start", newOptions(), headers,
			scriptedRedirectResponse(http.StatusFound, "http://other.test/landing"),
			scriptedRedirectResponse(http.StatusOK, ""))
		if got := scriptedRedirectHeader(hops[0], "Authorization"); got != "Bearer custom" {
			t.Errorf("origin got Authorization %q, want Bearer custom", got)
		}
		if got := scriptedRedirectHeader(hops[0], "X-Api-Key"); got != "" {
			t.Errorf("origin got X-Api-Key %q", got)
		}
		if got := scriptedRedirectHeader(hops[1], "Authorization"); got != "" {
			t.Errorf("another host got Authorization %q", got)
		}
		if got := scriptedRedirectHeader(hops[1], "X-Api-Key"); got != "" {
			t.Errorf("another host got X-Api-Key %q", got)
		}
	})

	t.Run("same host", func(t *testing.T) {
		hops := runScriptedRedirect(t, "http://127.0.0.1:8080/start", newOptions(), headers,
			scriptedRedirectResponse(http.StatusFound, "/landing"),
			scriptedRedirectResponse(http.StatusOK, ""))
		if got := scriptedRedirectHeader(hops[1], "Authorization"); got != "Bearer custom" {
			t.Errorf("same host got Authorization %q, want Bearer custom", got)
		}
		if got := scriptedRedirectHeader(hops[1], "X-Api-Key"); got != "" {
			t.Errorf("same host got X-Api-Key %q", got)
		}
	})
}

// TestRedirectHostMatching checks credential keeping for look-alike and IDN
// spellings of a host, including a subdomain.
func TestRedirectHostMatching(t *testing.T) {
	tests := []struct {
		name, start, location string
		keep                  bool
	}{
		{"same host", "http://example.com/start", "http://example.com/landing", true},
		{"subdomain", "http://example.com/start", "http://api.example.com/landing", true},
		{"another host", "http://example.com/start", "http://evil.com/landing", false},
		{"lookalike from ASCII", "http://key.com/start", "http://Key.com/landing", false},
		{"lookalike to ASCII", "http://Key.com/start", "http://key.com/landing", false},
		{"IDN to punycode", "http://bücher.example/start", "http://xn--bcher-kva.example/landing", true},
		{"punycode to IDN", "http://xn--bcher-kva.example/start", "http://bücher.example/landing", true},
		{"IDN subdomain", "http://bücher.example/start", "http://api.xn--bcher-kva.example/landing", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			headers := map[string][]string{
				"Authorization": {"Bearer secret"},
				"Cookie":        {"session=secret"},
				"X-Custom":      {"kept"},
			}
			options := &Options{FollowRedirects: true, MaxRedirects: 5}
			hops := runScriptedRedirect(t, tc.start, options, headers,
				scriptedRedirectResponse(http.StatusFound, tc.location),
				scriptedRedirectResponse(http.StatusOK, ""))
			want := ""
			if tc.keep {
				want = "Bearer secret"
			}
			if got := scriptedRedirectHeader(hops[1], "Authorization"); got != want {
				t.Errorf("Authorization = %q, want %q", got, want)
			}
			wantCookie := ""
			if tc.keep {
				wantCookie = "session=secret"
			}
			if got := scriptedRedirectHeader(hops[1], "Cookie"); got != wantCookie {
				t.Errorf("Cookie = %q, want %q", got, wantCookie)
			}
			if got := scriptedRedirectHeader(hops[1], "X-Custom"); got != "kept" {
				t.Errorf("X-Custom = %q, want kept", got)
			}
		})
	}
}

// TestRedirectCredentialsReturnToInitialHost checks that a chain leaving the
// initial host and coming back carries credentials again on the return hop.
func TestRedirectCredentialsReturnToInitialHost(t *testing.T) {
	for _, custom := range []bool{false, true} {
		name := "headers"
		if custom {
			name = "CustomHeaders"
		}
		t.Run(name, func(t *testing.T) {
			headers := map[string][]string{
				"Authorization": {"Bearer secret"},
				"Cookie":        {"session=secret"},
				"X-Custom":      {"kept"},
			}
			options := &Options{FollowRedirects: true, MaxRedirects: 5}
			if custom {
				options.CustomHeaders = client.Headers{
					{Key: "Authorization", Value: "Bearer secret"},
					{Key: "Cookie", Value: "session=secret"},
					{Key: "X-Custom", Value: "kept"},
				}
				headers = nil
			}
			hops := runScriptedRedirect(t, "http://127.0.0.1:8080/start", options, headers,
				scriptedRedirectResponse(http.StatusFound, "http://other.test/landing"),
				scriptedRedirectResponse(http.StatusFound, "http://127.0.0.1:8080/back"),
				scriptedRedirectResponse(http.StatusOK, ""))
			if got := scriptedRedirectHeader(hops[0], "Authorization"); got != "Bearer secret" {
				t.Errorf("origin got Authorization %q", got)
			}
			if got := scriptedRedirectHeader(hops[1], "Authorization"); got != "" {
				t.Errorf("another host got Authorization %q", got)
			}
			if got := scriptedRedirectHeader(hops[2], "Authorization"); got != "Bearer secret" {
				t.Errorf("return to initial host got Authorization %q, want Bearer secret", got)
			}
			if got := scriptedRedirectHeader(hops[2], "Cookie"); got != "session=secret" {
				t.Errorf("return to initial host got Cookie %q, want session=secret", got)
			}
		})
	}
}

// TestRedirectEmptyInitialHostDropsCredentials checks that a URL with no
// hostname drops credentials when it redirects to a host.
func TestRedirectEmptyInitialHostDropsCredentials(t *testing.T) {
	headers := map[string][]string{"Authorization": {"Bearer secret"}}
	options := &Options{FollowRedirects: true, MaxRedirects: 5}
	hops := runScriptedRedirect(t, "https:example.com/x", options, headers,
		scriptedRedirectResponse(http.StatusFound, "http://other.test/landing"),
		scriptedRedirectResponse(http.StatusOK, ""))
	if got := scriptedRedirectHeader(hops[0], "Authorization"); got != "Bearer secret" {
		t.Errorf("origin got Authorization %q", got)
	}
	if got := scriptedRedirectHeader(hops[1], "Authorization"); got != "" {
		t.Errorf("another host got Authorization %q", got)
	}
}
