package rawhttp

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	hop0     = "/hop0"
	nextPath = "/next"
	getHop0  = "GET /hop0 HTTP/1.1"
	postHop0 = "POST /hop0 HTTP/1.1"

	// rawGetHop0 asks for /hop0 with a Host that is not the server's, so a
	// rewritten Host shows up in the server's record.
	rawGetHop0 = getHop0 + "\r\nHost: raw.test\r\nX-Probe: 1\r\n\r\n"
)

// rawHop is what a test server saw of one request.
type rawHop struct {
	line string // method, request-target and protocol as sent
	host string
	body string
}

// redirect is a test server's answer: a status code and a Location.
type redirect struct {
	code     int
	location string
}

// rawRedirectServer answers a path in redirects with its redirect and any
// other path with a 200, and records every request it receives. "{addr}" and
// "{port}" in a Location stand for the server's own address and port.
func rawRedirectServer(t *testing.T, redirects map[string]redirect) (*httptest.Server, func() []rawHop) {
	t.Helper()

	var (
		lock sync.Mutex
		hops []rawHop
	)

	var server *httptest.Server

	server = httptest.NewServer(http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)

		lock.Lock()

		hops = append(hops, rawHop{
			line: req.Method + " " + req.RequestURI + " " + req.Proto,
			host: req.Host,
			body: string(body),
		})
		lock.Unlock()

		answer, ok := redirects[req.URL.Path]
		if !ok {
			_, _ = io.WriteString(resp, "landed")

			return
		}

		addr := server.Listener.Addr().String()
		_, port, _ := net.SplitHostPort(addr)

		resp.Header().Set("Location", strings.NewReplacer("{addr}", addr, "{port}", port).Replace(answer.location))
		resp.Header().Set("Content-Length", "8")
		resp.WriteHeader(answer.code)
		_, _ = io.WriteString(resp, "redirect")
	}))
	t.Cleanup(server.Close)

	return server, func() []rawHop {
		lock.Lock()
		defer lock.Unlock()

		return slices.Clone(hops)
	}
}

// rawOptions returns the default options with the redirect settings of a test.
func rawOptions(follow, followHost bool, maxRedirects int) Options {
	options := *DefaultOptions
	options.Timeout = 5 * time.Second
	options.FollowRedirects = follow
	options.FollowHostRedirects = followHost
	options.MaxRedirects = maxRedirects

	return options
}

// doRaw sends raw as CustomRawBytes to server and returns the final status
// and body.
func doRaw(t *testing.T, server *httptest.Server, raw string, options Options) (int, string) {
	t.Helper()

	return doRawWithDialer(t, server.URL, raw, options, new(dialer))
}

func doRawWithDialer(t *testing.T, url, raw string, options Options, d Dialer) (int, string) {
	t.Helper()

	options.CustomRawBytes = []byte(raw)

	client := &Client{dialer: d, Options: &options}

	resp, err := client.DoRawWithOptions("GET", url, "", nil, nil, &options)
	if err != nil {
		t.Fatal(err)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	err = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}

	return resp.StatusCode, string(body)
}

// remapDialer sends a request for a protocol and address to another test
// server address, so a scheme change can be tested between two servers
// listening on different ports.
type remapDialer struct {
	inner *dialer
	remap map[string]string
}

func (d *remapDialer) target(protocol, addr string) string {
	if mapped, ok := d.remap[protocol+" "+addr]; ok {
		return mapped
	}

	return addr
}

func (d *remapDialer) Dial(protocol, addr string, options *Options) (Conn, error) {
	return d.inner.Dial(protocol, d.target(protocol, addr), options)
}

func (d *remapDialer) DialTimeout(protocol, addr string, timeout time.Duration, options *Options) (Conn, error) {
	return d.inner.DialTimeout(protocol, d.target(protocol, addr), timeout, options)
}

func (d *remapDialer) DialWithProxy(protocol, addr, proxyURL string, timeout time.Duration, options *Options) (Conn, error) {
	return d.inner.DialWithProxy(protocol, d.target(protocol, addr), proxyURL, timeout, options)
}

func hopLines(hops []rawHop) []string {
	out := make([]string, len(hops))
	for i, hop := range hops {
		out[i] = hop.line
	}

	return out
}

// Each hop of a CustomRawBytes request must ask for the target the server
// named, not repeat the first request line.
func TestCustomRawBytesFollowsRedirects(t *testing.T) {
	t.Parallel()

	chain := map[string]redirect{
		hop0:    {http.StatusFound, "/hop1?x=1#frag"},
		"/hop1": {http.StatusFound, "/hop2"},
		"/hop2": {http.StatusFound, "/hop3"},
		"/hop3": {http.StatusFound, "/hop4"},
	}

	first2 := []string{getHop0, "GET /hop1?x=1 HTTP/1.1"}
	all := []string{getHop0, "GET /hop1?x=1 HTTP/1.1", "GET /hop2 HTTP/1.1", "GET /hop3 HTTP/1.1", "GET /hop4 HTTP/1.1"}

	tests := []struct {
		name       string
		options    Options
		wantStatus int
		wantLines  []string
	}{
		{"stops at the cap", rawOptions(true, false, 1), http.StatusFound, first2},
		{"follows to the end of the chain", rawOptions(true, false, 10), http.StatusOK, all},
		{"FollowHostRedirects alone", rawOptions(false, true, 1), http.StatusFound, first2},
		{"no redirects", rawOptions(true, false, 0), http.StatusFound, []string{getHop0}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			server, seen := rawRedirectServer(t, chain)

			status, _ := doRaw(t, server, rawGetHop0, test.options)

			got := hopLines(seen())
			if status != test.wantStatus || !slices.Equal(got, test.wantLines) {
				t.Errorf("status = %d, requests = %q; want %d, %q", status, got, test.wantStatus, test.wantLines)
			}

			// Only the request-target changes between hops.
			for _, hop := range seen() {
				if hop.host != "raw.test" {
					t.Errorf("Host = %q, want the caller's raw.test", hop.host)
				}
			}
		})
	}
}

// A relative Location is resolved against the request-target that was sent,
// not against the URL that was dialed, which has no path.
func TestCustomRawBytesResolvesAgainstSentTarget(t *testing.T) {
	t.Parallel()

	server, seen := rawRedirectServer(t, map[string]redirect{"/dir/hop0": {http.StatusFound, "next"}})

	status, _ := doRaw(t, server, "GET /dir/hop0 HTTP/1.1\r\nHost: raw.test\r\n\r\n", rawOptions(true, false, 5))

	want := []string{"GET /dir/hop0 HTTP/1.1", "GET /dir/next HTTP/1.1"}
	if got := hopLines(seen()); status != http.StatusOK || !slices.Equal(got, want) {
		t.Errorf("status = %d, requests = %q; want %d, %q", status, got, http.StatusOK, want)
	}
}

// Following a redirect must not change the caller's options.
func TestCustomRawBytesLeavesCallerOptionsAlone(t *testing.T) {
	t.Parallel()

	server, seen := rawRedirectServer(t, map[string]redirect{hop0: {http.StatusFound, nextPath}})

	raw := []byte(rawGetHop0)
	options := rawOptions(true, false, 5)
	options.CustomRawBytes = raw

	client := &Client{dialer: new(dialer), Options: &options}

	resp, err := client.DoRawWithOptions("GET", server.URL, "", nil, nil, &options)
	if err != nil {
		t.Fatal(err)
	}

	err = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}

	if got := hopLines(seen()); len(got) != 2 {
		t.Fatalf("requests = %q, want the redirect to be followed", got)
	}

	if string(options.CustomRawBytes) != rawGetHop0 || string(raw) != rawGetHop0 {
		t.Errorf("CustomRawBytes = %q, want the original bytes", options.CustomRawBytes)
	}
}

// A body travels with the request, so only methods the status keeps may
// resend it.
func TestCustomRawBytesRedirectMethods(t *testing.T) {
	t.Parallel()

	post := postHop0 + "\r\nHost: raw.test\r\nContent-Length: 4\r\n\r\ndata"
	put := "PUT /hop0 HTTP/1.1\r\nHost: raw.test\r\nContent-Length: 4\r\n\r\ndata"
	del := "DELETE /hop0 HTTP/1.1\r\nHost: raw.test\r\n\r\n"
	patch := "PATCH /hop0 HTTP/1.1\r\nHost: raw.test\r\n\r\n"
	head := "HEAD /hop0 HTTP/1.1\r\nHost: raw.test\r\n\r\n"

	followed := func(line string) []string { return []string{line, strings.Replace(line, hop0, nextPath, 1)} }

	tests := []struct {
		name      string
		raw       string
		code      int
		wantLines []string
	}{
		{"POST 307", post, http.StatusTemporaryRedirect, followed(postHop0)},
		{"POST 308", post, http.StatusPermanentRedirect, followed(postHop0)},
		{"POST 302", post, http.StatusFound, []string{postHop0}},
		{"POST 303", post, http.StatusSeeOther, []string{postHop0}},
		{"PUT 301", put, http.StatusMovedPermanently, followed("PUT /hop0 HTTP/1.1")},
		{"PUT 302", put, http.StatusFound, followed("PUT /hop0 HTTP/1.1")},
		{"DELETE 301", del, http.StatusMovedPermanently, followed("DELETE /hop0 HTTP/1.1")},
		{"DELETE 302", del, http.StatusFound, followed("DELETE /hop0 HTTP/1.1")},
		{"PATCH 301", patch, http.StatusMovedPermanently, followed("PATCH /hop0 HTTP/1.1")},
		{"PATCH 302", patch, http.StatusFound, followed("PATCH /hop0 HTTP/1.1")},
		{"PUT 303", put, http.StatusSeeOther, []string{"PUT /hop0 HTTP/1.1"}},
		{"DELETE 303", del, http.StatusSeeOther, []string{"DELETE /hop0 HTTP/1.1"}},
		{"PATCH 303", patch, http.StatusSeeOther, []string{"PATCH /hop0 HTTP/1.1"}},
		{"HEAD 301", head, http.StatusMovedPermanently, followed("HEAD /hop0 HTTP/1.1")},
		{"GET 303", rawGetHop0, http.StatusSeeOther, followed(getHop0)},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			server, seen := rawRedirectServer(t, map[string]redirect{hop0: {test.code, nextPath}})

			doRaw(t, server, test.raw, rawOptions(true, false, 5))

			hops := seen()
			if got := hopLines(hops); !slices.Equal(got, test.wantLines) {
				t.Fatalf("requests = %q, want %q", got, test.wantLines)
			}

			if len(hops) > 1 && hops[1].body != hops[0].body {
				t.Errorf("resent body = %q, want %q", hops[1].body, hops[0].body)
			}
		})
	}
}

// A redirect that leaves the origin must not receive the caller's bytes: the
// 3xx comes back instead, with its body readable.
func TestCustomRawBytesRedirectLeavingOrigin(t *testing.T) {
	t.Parallel()

	other, otherSeen := rawRedirectServer(t, nil)

	for name, location := range map[string]string{
		"other host name":       "http://localhost:{port}/landing",
		"other host and scheme": "https://localhost:{port}/landing",
		"other port":            other.URL + "/landing",
		"other port and scheme": "https" + strings.TrimPrefix(other.URL, "http") + "/landing",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			server, seen := rawRedirectServer(t, map[string]redirect{hop0: {http.StatusFound, location}})

			status, body := doRaw(t, server, rawGetHop0, rawOptions(true, false, 5))

			if got := hopLines(seen()); status != http.StatusFound || !slices.Equal(got, []string{getHop0}) {
				t.Errorf("status = %d, requests = %q; want %d, [%s]", status, got, http.StatusFound, getHop0)
			}

			if body != "redirect" {
				t.Errorf("body = %q, want the unread redirect body", body)
			}

			if got := otherSeen(); len(got) != 0 {
				t.Errorf("other server received %q, want nothing", hopLines(got))
			}
		})
	}
}

// A redirect that changes only the scheme on the same host and port keeps the
// raw Host header valid, so it is followed over the new scheme.
func TestCustomRawBytesFollowsSameHostSchemeChange(t *testing.T) {
	t.Parallel()

	for name, options := range map[string]Options{
		"follow redirects":          rawOptions(true, false, 5),
		"FollowHostRedirects alone": rawOptions(false, true, 5),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var (
				lock       sync.Mutex
				line, host string
			)
			tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
				lock.Lock()
				line = req.Method + " " + req.RequestURI + " " + req.Proto
				host = req.Host
				lock.Unlock()
				_, _ = io.WriteString(resp, "landed")
			}))
			t.Cleanup(tlsServer.Close)

			server, seen := rawRedirectServer(t, map[string]redirect{
				hop0: {http.StatusFound, "https://{addr}" + nextPath},
			})
			addr := server.Listener.Addr().String()
			d := &remapDialer{
				inner: new(dialer),
				remap: map[string]string{"https " + addr: tlsServer.Listener.Addr().String()},
			}

			status, body := doRawWithDialer(t, server.URL, rawGetHop0, options, d)

			if got := hopLines(seen()); status != http.StatusOK || body != "landed" || !slices.Equal(got, []string{getHop0}) {
				t.Errorf("status = %d, body = %q, requests = %q; want %d, %q, [%s]", status, body, got, http.StatusOK, "landed", getHop0)
			}

			lock.Lock()
			defer lock.Unlock()
			if line != "GET "+nextPath+" HTTP/1.1" || host != "raw.test" {
				t.Errorf("tls request = %q host = %q; want %q host raw.test", line, host, "GET "+nextPath+" HTTP/1.1")
			}
		})
	}
}

// An https-to-http redirect on the same host and port is also followed with
// the raw Host header.
func TestCustomRawBytesFollowsSameHostSchemeDowngrade(t *testing.T) {
	t.Parallel()

	for name, options := range map[string]Options{
		"follow redirects":          rawOptions(true, false, 5),
		"FollowHostRedirects alone": rawOptions(false, true, 5),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			landing, landingSeen := rawRedirectServer(t, nil)

			tlsServer := httptest.NewUnstartedServer(nil)
			location := "http://" + tlsServer.Listener.Addr().String() + nextPath
			tlsServer.Config.Handler = http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
				resp.Header().Set("Location", location)
				resp.Header().Set("Content-Length", "8")
				resp.WriteHeader(http.StatusFound)
				_, _ = io.WriteString(resp, "redirect")
			})
			tlsServer.StartTLS()
			t.Cleanup(tlsServer.Close)

			tlsAddr := tlsServer.Listener.Addr().String()
			d := &remapDialer{
				inner: new(dialer),
				remap: map[string]string{"http " + tlsAddr: landing.Listener.Addr().String()},
			}

			status, body := doRawWithDialer(t, tlsServer.URL, rawGetHop0, options, d)

			if status != http.StatusOK || body != "landed" {
				t.Errorf("status = %d, body = %q; want %d, %q", status, body, http.StatusOK, "landed")
			}

			hops := landingSeen()
			if len(hops) != 1 || hops[0].line != "GET "+nextPath+" HTTP/1.1" || hops[0].host != "raw.test" {
				t.Errorf("http requests = %+v; want one GET %s host raw.test", hops, nextPath)
			}
		})
	}
}

// A scheme change between URLs without a port is followed for single-label
// hosts and IPv6 literals too.
func TestCustomRawBytesFollowsSameHostSchemeWithoutPort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, requestURL, location, requestAddr, redirectAddr string
	}{
		{"single-label host", "http://backend/", "https://backend" + nextPath, "backend:80", "backend:443"},
		{"explicit port for next scheme", "http://backend:443/", "https://backend" + nextPath, "backend:443", "backend:443"},
		{"IPv6 literal", "http://[::1]/", "https://[::1]" + nextPath, "[::1]:80", "[::1]:443"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var (
				lock       sync.Mutex
				line, host string
			)
			tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
				lock.Lock()
				line = req.Method + " " + req.RequestURI + " " + req.Proto
				host = req.Host
				lock.Unlock()
				_, _ = io.WriteString(resp, "landed")
			}))
			t.Cleanup(tlsServer.Close)

			server, seen := rawRedirectServer(t, map[string]redirect{
				hop0: {http.StatusFound, test.location},
			})
			d := &remapDialer{
				inner: new(dialer),
				remap: map[string]string{
					"http " + test.requestAddr:   server.Listener.Addr().String(),
					"https " + test.redirectAddr: tlsServer.Listener.Addr().String(),
				},
			}

			status, body := doRawWithDialer(t, test.requestURL, rawGetHop0, rawOptions(true, false, 5), d)

			if got := hopLines(seen()); status != http.StatusOK || body != "landed" || !slices.Equal(got, []string{getHop0}) {
				t.Errorf("status = %d, body = %q, requests = %q; want %d, %q, [%s]", status, body, got, http.StatusOK, "landed", getHop0)
			}

			lock.Lock()
			defer lock.Unlock()
			if line != "GET "+nextPath+" HTTP/1.1" || host != "raw.test" {
				t.Errorf("tls request = %q host = %q; want %q host raw.test", line, host, "GET "+nextPath+" HTTP/1.1")
			}
		})
	}
}

// A scheme change after a root-relative redirect between URLs without a port
// is still followed for single-label hosts.
func TestCustomRawBytesFollowsSameHostSchemeAfterRelativeRedirect(t *testing.T) {
	t.Parallel()

	var (
		lock       sync.Mutex
		line, host string
	)
	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		lock.Lock()
		line = req.Method + " " + req.RequestURI + " " + req.Proto
		host = req.Host
		lock.Unlock()
		_, _ = io.WriteString(resp, "landed")
	}))
	t.Cleanup(tlsServer.Close)

	server, seen := rawRedirectServer(t, map[string]redirect{
		hop0:    {http.StatusFound, "/hop1"},
		"/hop1": {http.StatusFound, "https://backend" + nextPath},
	})
	d := &remapDialer{
		inner: new(dialer),
		remap: map[string]string{
			"http backend:80":   server.Listener.Addr().String(),
			"https backend:443": tlsServer.Listener.Addr().String(),
		},
	}

	status, body := doRawWithDialer(t, "http://backend/", rawGetHop0, rawOptions(true, false, 5), d)

	want := []string{getHop0, "GET /hop1 HTTP/1.1"}
	if got := hopLines(seen()); status != http.StatusOK || body != "landed" || !slices.Equal(got, want) {
		t.Errorf("status = %d, body = %q, requests = %q; want %d, %q, %q", status, body, got, http.StatusOK, "landed", want)
	}

	lock.Lock()
	defer lock.Unlock()
	if line != "GET "+nextPath+" HTTP/1.1" || host != "raw.test" {
		t.Errorf("tls request = %q host = %q; want %q host raw.test", line, host, "GET "+nextPath+" HTTP/1.1")
	}
}

// A root-relative redirect keeps the effective default port, so a later
// scheme change that names that port explicitly is still followed.
func TestCustomRawBytesFollowsExplicitDefaultPortAfterRelativeRedirect(t *testing.T) {
	t.Parallel()

	var (
		lock       sync.Mutex
		line, host string
	)
	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		lock.Lock()
		line = req.Method + " " + req.RequestURI + " " + req.Proto
		host = req.Host
		lock.Unlock()
		_, _ = io.WriteString(resp, "landed")
	}))
	t.Cleanup(tlsServer.Close)

	server, seen := rawRedirectServer(t, map[string]redirect{
		hop0:    {http.StatusFound, "/hop1"},
		"/hop1": {http.StatusFound, "https://backend:80" + nextPath},
	})
	d := &remapDialer{
		inner: new(dialer),
		remap: map[string]string{
			"http backend:80":  server.Listener.Addr().String(),
			"https backend:80": tlsServer.Listener.Addr().String(),
		},
	}

	status, body := doRawWithDialer(t, "http://backend/", rawGetHop0, rawOptions(true, false, 5), d)

	want := []string{getHop0, "GET /hop1 HTTP/1.1"}
	if got := hopLines(seen()); status != http.StatusOK || body != "landed" || !slices.Equal(got, want) {
		t.Errorf("status = %d, body = %q, requests = %q; want %d, %q, %q", status, body, got, http.StatusOK, "landed", want)
	}

	lock.Lock()
	defer lock.Unlock()
	if line != "GET "+nextPath+" HTTP/1.1" || host != "raw.test" {
		t.Errorf("tls request = %q host = %q; want %q host raw.test", line, host, "GET "+nextPath+" HTTP/1.1")
	}
}

// A same-origin absolute Location is followed on a single-label host.
func TestCustomRawBytesFollowsSingleLabelAbsoluteRedirect(t *testing.T) {
	t.Parallel()

	server, seen := rawRedirectServer(t, map[string]redirect{
		hop0: {http.StatusFound, "http://backend" + nextPath},
	})
	d := &remapDialer{
		inner: new(dialer),
		remap: map[string]string{"http backend:80": server.Listener.Addr().String()},
	}

	status, body := doRawWithDialer(t, "http://backend/", rawGetHop0, rawOptions(true, false, 5), d)

	want := []string{getHop0, "GET " + nextPath + " HTTP/1.1"}
	if got := hopLines(seen()); status != http.StatusOK || body != "landed" || !slices.Equal(got, want) {
		t.Errorf("status = %d, body = %q, requests = %q; want %d, %q, %q", status, body, got, http.StatusOK, "landed", want)
	}
}

func TestSameHostScheme(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, rawURL, requestURL, protocol string
		want                               bool
	}{
		{"http to https", "https://example.com/a", "http://example.com/", "http", true},
		{"https to http", "http://example.com/a", "https://example.com/", "https", true},
		{"same explicit port", "https://example.com:8443/a", "http://example.com:8443/", "http", true},
		{"different explicit port", "https://example.com:8443/a", "http://example.com:80/", "http", false},
		{"port moves to default", "https://example.com/a", "http://example.com:8080/", "http", false},
		{"port leaves default", "https://example.com:8443/a", "http://example.com/", "http", false},
		{"explicit default port moves to default", "https://example.com/a", "http://example.com:80/", "http", false},
		{"default port named explicitly after relative hop", "https://example.com:80/next", "http://example.com/hop1", "http", true},
		{"https default port named explicitly after relative hop", "http://example.com:443/next", "https://example.com/hop1", "https", true},
		{"default port moves to explicit default", "https://example.com:443/next", "http://example.com/hop1", "http", false},
		{"current port matches next scheme default", "https://example.com/next", "http://example.com:443/hop1", "http", true},
		{"current port matches next scheme default for https", "http://example.com/next", "https://example.com:80/hop1", "https", true},
		{"same scheme", "http://example.com/a", "http://example.com/", "http", false},
		{"other host", "https://other.com/a", "http://example.com/", "http", false},
		{"subdomain", "https://www.example.com/a", "http://example.com/", "http", false},
		{"other scheme", "ftp://example.com/a", "http://example.com/", "http", false},
		{"invalid URL", "%zz", "http://example.com/", "http", false},
		{"single-label host", "https://backend/a", "http://backend/", "http", true},
		{"unsafe escape in next URL", "https://example.com/100%", "http://example.com/", "http", true},
		{"unsafe escape in request URL", "https://example.com/a", "http://example.com/100%", "http", true},
		{"scheme-relative request URL", "https://example.com/a", "//example.com/", "http", true},
		{"host without scheme", "https://example.com/a", "example.com/", "http", true},
		{"portless IPv6", "https://[::1]/a", "http://[::1]/", "http", true},
		{"IPv6 same explicit port", "https://[::1]:8443/a", "http://[::1]:8443/", "http", true},
		{"IPv6 different explicit port", "https://[::1]:8443/a", "http://[::1]:80/", "http", false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			if got := sameHostScheme(test.rawURL, test.requestURL, test.protocol); got != test.want {
				t.Errorf("sameHostScheme(%q, %q, %q) = %v, want %v", test.rawURL, test.requestURL, test.protocol, got, test.want)
			}
		})
	}
}

func TestDialsToRedirectTargets(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, rawURL, protocol, addr string
		want                         bool
	}{
		{"same origin", "http://example.com/next", "http", "example.com:80", true},
		{"scheme change", "https://example.com/next", "http", "example.com:80", false},
		{"single-label absolute", "http://backend/next", "http", "backend:80", true},
		{"single-label with port", "http://backend:80/next", "http", "backend:80", true},
		{"single-label scheme change", "https://backend/next", "https", "backend:443", true},
		{"scheme-relative", "//example.com/next", "http", "example.com:80", true},
		{"other host", "http://other.com/next", "http", "example.com:80", false},
		{"invalid URL", "%zz", "http", "example.com:80", false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			if got := dialsTo(test.rawURL, test.protocol, test.addr); got != test.want {
				t.Errorf("dialsTo(%q, %q, %q) = %v, want %v", test.rawURL, test.protocol, test.addr, got, test.want)
			}
		})
	}
}

func TestDialTargetPortlessIPv6(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, rawURL, host, wantProtocol, wantAddr string
	}{
		{"https", "https://[::1]/a", "[::1]", "https", "[::1]:443"},
		{"http", "http://[::1]/a", "[::1]", "http", "[::1]:80"},
		{"explicit port", "http://[::1]:8080/a", "[::1]:8080", "http", "[::1]:8080"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			protocol, addr := dialTarget(test.rawURL, test.host)
			if protocol != test.wantProtocol || addr != test.wantAddr {
				t.Errorf("dialTarget(%q, %q) = %q, %q; want %q, %q", test.rawURL, test.host, protocol, addr, test.wantProtocol, test.wantAddr)
			}
		})
	}
}

// Refused cases return the 3xx without a further request.
func TestCustomRawBytesRedirectRefused(t *testing.T) {
	t.Parallel()

	absolute := "GET http://raw.test/hop0 HTTP/1.1\r\nHost: raw.test\r\n\r\n"

	tests := []struct{ name, raw, location string }{
		{"absolute-form target", absolute, nextPath},
		{"invalid Location", rawGetHop0, "%zz"},
		{"space in the new target", rawGetHop0, "/next?q=a b"},
		{"empty Location", rawGetHop0, ""},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			server, seen := rawRedirectServer(t, map[string]redirect{hop0: {http.StatusFound, test.location}})

			status, body := doRaw(t, server, test.raw, rawOptions(true, false, 5))

			if got := seen(); status != http.StatusFound || len(got) != 1 {
				t.Errorf("status = %d, requests = %q; want %d and only the first request", status, hopLines(got), http.StatusFound)
			}

			if body != "redirect" {
				t.Errorf("body = %q, want the unread redirect body", body)
			}
		})
	}
}

const rawTail = "\r\nHost: h\r\nX-A: 1\r\n\r\n"

type rawCase struct {
	name     string
	raw      string
	location string
	code     int
	want     string // empty: not followed
}

func checkRedirectRawBytes(t *testing.T, tests []rawCase) {
	t.Helper()

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			raw := []byte(test.raw)

			got, ok := redirectRawBytes(raw, test.location, test.code)
			if ok != (test.want != "") || string(got) != test.want {
				t.Errorf("redirectRawBytes() = %q, %v; want %q", got, ok, test.want)
			}

			if string(raw) != test.raw {
				t.Errorf("caller's bytes changed to %q", raw)
			}
		})
	}
}

// The new request differs from the old one in the request-target only.
func TestRedirectRawBytesFollowed(t *testing.T) {
	t.Parallel()

	const (
		reqA  = "GET /a HTTP/1.1" + rawTail
		hdrs  = "\r\nhOsT: h\r\nx-b: 2\r\nX-A: 1\r\n\r\n"
		post  = "POST /a HTTP/1.1\r\nContent-Length: 6\r\n\r\n/a /a "
		found = http.StatusFound
	)

	checkRedirectRawBytes(t, []rawCase{
		{"absolute path", reqA, "/b", found, "GET /b HTTP/1.1" + rawTail},
		{"relative path", "GET /dir/a HTTP/1.1" + rawTail, "b.html", found, "GET /dir/b.html HTTP/1.1" + rawTail},
		{"dot segments", "GET /dir/sub/a HTTP/1.1" + rawTail, "../b?z", found, "GET /dir/b?z HTTP/1.1" + rawTail},
		{"query only", "GET /dir/a?y=1 HTTP/1.1" + rawTail, "?z=2", found, "GET /dir/a?z=2 HTTP/1.1" + rawTail},
		{"fragment dropped", reqA, "/b?x=1#frag", found, "GET /b?x=1 HTTP/1.1" + rawTail},
		{"absolute URL", reqA, "http://h/b?x", found, "GET /b?x HTTP/1.1" + rawTail},
		{"scheme-relative URL", reqA, "//h/b", found, "GET /b HTTP/1.1" + rawTail},
		{"query as written", reqA, "/b?q=%41&r=a+b", found, "GET /b?q=%41&r=a+b HTTP/1.1" + rawTail},
		{"escapes stay encoded", reqA, "/x%0d%0ay", found, "GET /x%0d%0ay HTTP/1.1" + rawTail},
		{"space is escaped", reqA, "/b c", found, "GET /b%20c HTTP/1.1" + rawTail},
		{"bare LF", "GET /a HTTP/1.1\nHost: h\n\n", "/b", found, "GET /b HTTP/1.1\nHost: h\n\n"},
		{"HTTP/1.0", "GET /a HTTP/1.0" + rawTail, "/b", found, "GET /b HTTP/1.0" + rawTail},
		{"spacing after target", "GET /a  HTTP/1.1" + rawTail, "/b", found, "GET /b  HTTP/1.1" + rawTail},
		{"header case and order", "GET /a HTTP/1.1" + hdrs, "/b", found, "GET /b HTTP/1.1" + hdrs},
		{"first request only", reqA + reqA, "/b", found, "GET /b HTTP/1.1" + rawTail + reqA},
		{"body untouched", post, "/b", http.StatusTemporaryRedirect, "POST /b" + post[len("POST /a"):]},
		{"HEAD 301", "HEAD /a HTTP/1.1" + rawTail, "/b", http.StatusMovedPermanently, "HEAD /b HTTP/1.1" + rawTail},
		{"GET 303", reqA, "/b", http.StatusSeeOther, "GET /b HTTP/1.1" + rawTail},
		{"GET 308", reqA, "/b", http.StatusPermanentRedirect, "GET /b HTTP/1.1" + rawTail},
		{"POST 307", "POST /a HTTP/1.1" + rawTail, "/b", http.StatusTemporaryRedirect, "POST /b HTTP/1.1" + rawTail},
		{"PUT 301", "PUT /a HTTP/1.1" + rawTail, "/b", http.StatusMovedPermanently, "PUT /b HTTP/1.1" + rawTail},
		{"PUT 302", "PUT /a HTTP/1.1" + rawTail, "/b", found, "PUT /b HTTP/1.1" + rawTail},
		{"DELETE 301", "DELETE /a HTTP/1.1" + rawTail, "/b", http.StatusMovedPermanently, "DELETE /b HTTP/1.1" + rawTail},
		{"DELETE 302", "DELETE /a HTTP/1.1" + rawTail, "/b", found, "DELETE /b HTTP/1.1" + rawTail},
		{"PATCH 301", "PATCH /a HTTP/1.1" + rawTail, "/b", http.StatusMovedPermanently, "PATCH /b HTTP/1.1" + rawTail},
		{"PATCH 302", "PATCH /a HTTP/1.1" + rawTail, "/b", found, "PATCH /b HTTP/1.1" + rawTail},
		{"PUT 308", "PUT /a HTTP/1.1" + rawTail, "/b", http.StatusPermanentRedirect, "PUT /b HTTP/1.1" + rawTail},
	})
}

// Each of these cannot be followed by editing the request-target alone.
func TestRedirectRawBytesRefused(t *testing.T) {
	t.Parallel()

	const (
		reqA  = "GET /a HTTP/1.1" + rawTail
		found = http.StatusFound
	)

	checkRedirectRawBytes(t, []rawCase{
		{"POST 301", "POST /a HTTP/1.1" + rawTail, "/b", http.StatusMovedPermanently, ""},
		{"POST 302", "POST /a HTTP/1.1" + rawTail, "/b", found, ""},
		{"POST 303", "POST /a HTTP/1.1" + rawTail, "/b", http.StatusSeeOther, ""},
		{"PUT 303", "PUT /a HTTP/1.1" + rawTail, "/b", http.StatusSeeOther, ""},
		{"DELETE 303", "DELETE /a HTTP/1.1" + rawTail, "/b", http.StatusSeeOther, ""},
		{"PATCH 303", "PATCH /a HTTP/1.1" + rawTail, "/b", http.StatusSeeOther, ""},
		{"lowercase get", "get /a HTTP/1.1" + rawTail, "/b", found, ""},
		{"absolute-form target", "GET http://h/a HTTP/1.1" + rawTail, "/b", found, ""},
		{"asterisk target", "OPTIONS * HTTP/1.1" + rawTail, "/b", http.StatusTemporaryRedirect, ""},
		{"authority-form target", "CONNECT h:443 HTTP/1.1" + rawTail, "/b", http.StatusTemporaryRedirect, ""},
		{"target without slash", "GET a HTTP/1.1" + rawTail, "/b", found, ""},
		{"no space", "GET", "/b", found, ""},
		{"empty", "", "/b", found, ""},
		{"two spaces before target", "GET  /a HTTP/1.1" + rawTail, "/b", found, ""},
		{"tab before target", "GET\t/a HTTP/1.1" + rawTail, "/b", found, ""},
		{"missing version", "GET /a" + rawTail, "/b", found, ""},
		{"missing version, bare LF", "GET /a\nHost: h\n\n", "/b", found, ""},
		{"invalid escape in target", "GET /a%zz HTTP/1.1" + rawTail, "/b", found, ""},
		{"Location rejected by net/url", reqA, "%zz", found, ""},
		{"opaque Location", reqA, "http:x", found, ""},
		{"mailto Location", reqA, "mailto:a@b", found, ""},
		{"control character in Location", reqA, "/b\r\nX: 1", found, ""},
		{"space in the query", reqA, "/b?q=a b", found, ""},
		{"non-ASCII in the query", reqA, "/b?q=é", found, ""},
		{"DEL in the query", reqA, "/b?q=\x7f", found, ""},
	})
}
