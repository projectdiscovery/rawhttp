package rawhttp

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	nurl "net/url"
	"slices"
	"strings"
	"time"

	"github.com/projectdiscovery/fastdialer/fastdialer"
	"github.com/projectdiscovery/gologger"
	"github.com/projectdiscovery/rawhttp/client"
	retryablehttp "github.com/projectdiscovery/retryablehttp-go"
	urlutil "github.com/projectdiscovery/utils/url"
	"golang.org/x/net/idna"
)

// Client is a client for making raw http requests with go
type Client struct {
	dialer  Dialer
	Options *Options
}

// AutomaticHostHeader sets Host header for requests automatically
func AutomaticHostHeader(enable bool) {
	DefaultClient.Options.AutomaticHostHeader = enable
}

// AutomaticContentLength performs automatic calculation of request content length.
func AutomaticContentLength(enable bool) {
	DefaultClient.Options.AutomaticContentLength = enable
}

// NewClient creates a new rawhttp client with provided options
func NewClient(options *Options) *Client {
	client := &Client{
		dialer:  new(dialer),
		Options: options,
	}
	if options.FastDialer == nil {
		var err error
		opts := fastdialer.DefaultOptions
		opts.DialerTimeout = options.Timeout
		options.FastDialer, err = fastdialer.NewDialer(opts)
		if err != nil {
			gologger.Error().Msgf("Could not create fast dialer: %s\n", err)
		}
	}
	return client
}

// Head makes a HEAD request to a given URL
func (c *Client) Head(url string) (*http.Response, error) {
	return c.DoRaw("HEAD", url, "", nil, nil)
}

// Get makes a GET request to a given URL
func (c *Client) Get(url string) (*http.Response, error) {
	return c.DoRaw("GET", url, "", nil, nil)
}

// Post makes a POST request to a given URL
func (c *Client) Post(url string, mimetype string, body io.Reader) (*http.Response, error) {
	headers := make(map[string][]string)
	headers["Content-Type"] = []string{mimetype}
	return c.doSized("POST", url, headers, body)
}

// Do sends a http request and returns a response
func (c *Client) Do(req *http.Request) (*http.Response, error) {
	method := req.Method
	headers := req.Header
	url := req.URL.String()
	body := req.Body

	return c.doSized(method, url, headers, body)
}

// Dor sends a retryablehttp request and returns the response
func (c *Client) Dor(req *retryablehttp.Request) (*http.Response, error) {
	method := req.Method
	headers := req.Header
	url := req.URL.String()
	body := req.Body

	return c.doSized(method, url, headers, body)
}

// doSized sends the request with a body whose length is known. Without a length
// the server takes the request for one without a body. The body is left alone
// when the caller frames it, turned the automatic length off, or sends raw bytes
// in place of the request.
func (c *Client) doSized(method, url string, headers map[string][]string, body io.Reader) (*http.Response, error) {
	raw := len(c.Options.CustomRawBytes) > 0
	if c.Options.AutomaticContentLength && !raw && !framesBody(headers, c.Options.CustomHeaders) {
		sized, err := sizedBody(body)
		if err != nil {
			return nil, err
		}
		body = sized
	}
	return c.DoRaw(method, url, "", headers, body)
}

// framesBody reports whether the headers that are sent, which are the custom
// ones if there are any, tell the server where the body ends.
func framesBody(headers map[string][]string, custom client.Headers) bool {
	if len(custom) > 0 {
		headers = fromHeaders(custom)
	}
	for key := range headers {
		// a header without a value is sent as its key, which can hold both
		name, _, _ := strings.Cut(key, ":")
		name = strings.TrimSpace(name)
		if strings.EqualFold(name, "Content-Length") || strings.EqualFold(name, "Transfer-Encoding") {
			return true
		}
	}
	return false
}

// sizedBody returns body as a reader whose length the client can tell.
func sizedBody(body io.Reader) (io.Reader, error) {
	switch body.(type) {
	case nil, *bytes.Buffer, *strings.Reader:
		return body, nil
	}
	if body == http.NoBody {
		return body, nil
	}
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(body); err != nil {
		return nil, fmt.Errorf("read request body: %w", err)
	}
	return &buf, nil
}

// DoRaw does a raw request with some configuration
func (c *Client) DoRaw(method, url, uripath string, headers map[string][]string, body io.Reader) (*http.Response, error) {
	redirectstatus := &RedirectStatus{
		FollowRedirects: true,
		MaxRedirects:    c.Options.MaxRedirects,
	}
	return c.do(method, url, uripath, headers, body, redirectstatus, c.Options)
}

// DoRawWithOptions performs a raw request with additional options
func (c *Client) DoRawWithOptions(method, url, uripath string, headers map[string][]string, body io.Reader, options *Options) (*http.Response, error) {
	redirectstatus := &RedirectStatus{
		FollowRedirects: options.FollowRedirects,
		MaxRedirects:    options.MaxRedirects,
	}
	return c.do(method, url, uripath, headers, body, redirectstatus, options)
}

// Close closes client and any resources it holds
func (c *Client) Close() {
	if c.Options.FastDialer != nil {
		c.Options.FastDialer.Close()
	}
}

func (c *Client) getConn(protocol, host string, options *Options) (Conn, error) {
	if options.Proxy != "" {
		proxyTimeout := options.ProxyDialTimeout
		if proxyTimeout == 0 {
			proxyTimeout = c.Options.ProxyDialTimeout
		}
		return c.dialer.DialWithProxy(protocol, host, options.Proxy, proxyTimeout, options)
	}
	var conn Conn
	var err error
	if options.Timeout > 0 {
		conn, err = c.dialer.DialTimeout(protocol, host, options.Timeout, options)
	} else {
		conn, err = c.dialer.Dial(protocol, host, options)
	}
	return conn, err
}

func (c *Client) do(method, url, uripath string, headers map[string][]string, body io.Reader, redirectstatus *RedirectStatus, options *Options) (*http.Response, error) {
	if headers == nil {
		headers = make(map[string][]string)
	}
	u, err := parseURL(url)
	if err != nil {
		return nil, err
	}

	if options.AutomaticHostHeader {
		// add automatic space
		headers["Host"] = []string{" " + u.Host}
	}

	protocol, host := dialTarget(url, u.Host)
	if redirectstatus != nil && redirectstatus.Current == 0 {
		redirectstatus.initialHost = u.Hostname()
		redirectstatus.initialHeaders = headers
		redirectstatus.initialCustomHeaders = options.CustomHeaders
	}

	path := requestPath(u, uripath)
	if redirectstatus.Current > 0 && uripath == "" {
		// a server chose this path
		path = escapeTarget(path)
	}

	conn, err := c.getConn(protocol, host, options)
	if err != nil {
		return nil, err
	}

	req := toRequest(method, path, nil, headers, body, options)
	req.AutomaticContentLength = options.AutomaticContentLength
	req.AutomaticHost = options.AutomaticHostHeader

	// set timeout if any
	if options.Timeout > 0 {
		_ = conn.SetDeadline(time.Now().Add(options.Timeout))
	}

	if err := conn.WriteRequest(req); err != nil {
		_ = conn.Close()
		return nil, err
	}
	resp, err := conn.ReadResponse(options.ForceReadAllBody)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}

	r, err := toHTTPResponse(conn, resp)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}

	follow := redirectstatus.FollowRedirects || options.FollowHostRedirects
	if resp.Status.IsRedirect() && follow && redirectstatus.Current < redirectstatus.MaxRedirects {
		locationHeader := headerValue(r.Header, "Location")

		loc := locationHeader
		switch {
		case strings.HasPrefix(loc, "//"):
			// scheme-relative reference: keep host and port, inherit the scheme
			loc = protocol + ":" + loc
		case strings.HasPrefix(loc, "/"):
			authority := u.Host
			if authority == "" {
				authority = host
			}
			loc = fmt.Sprintf("%s://%s%s", protocol, authority, loc)
		case loc != "":
			// relative reference: resolve it against the request URL
			if ref, err := nurl.Parse(loc); err == nil && !ref.IsAbs() {
				loc = u.ResolveReference(ref).String()
			}
		}

		// Raw bytes were written for this origin, so they never leave it,
		// except a scheme change on the same host and port keeps them valid.
		if (options.FollowHostRedirects || len(options.CustomRawBytes) > 0) && !dialsTo(loc, protocol, host) {
			if len(options.CustomRawBytes) == 0 || !sameHostScheme(loc, url, protocol) {
				return r, nil
			}
		}

		crossHost := !keepsCredentials(loc, redirectstatus.initialHost)
		next, followable := hopOptions(options, locationHeader, resp.Status.Code, crossHost, redirectstatus.initialCustomHeaders)
		if !followable {
			return r, nil
		}

		// consume the response body
		_, err := io.Copy(io.Discard, r.Body)
		if err := firstErr(err, r.Body.Close()); err != nil {
			return nil, err
		}
		redirectstatus.Current++

		nextHeaders := redirectstatus.initialHeaders
		if len(redirectstatus.initialCustomHeaders) > 0 {
			// CustomHeaders replace the headers argument on every hop, even
			// when filtering removed every custom header.
			nextHeaders = nil
		} else if crossHost {
			nextHeaders = withoutCredentials(redirectstatus.initialHeaders)
		}

		return c.do(method, loc, uripath, nextHeaders, body, redirectstatus, next)
	}

	return r, err
}

// dialTarget returns the protocol and the host:port address that a request
// to rawURL connects to, given host, the host parsed from rawURL.
func dialTarget(rawURL, host string) (string, string) {
	protocol, port := "http", ":80"
	if strings.HasPrefix(strings.ToLower(rawURL), "https://") {
		protocol, port = "https", ":443"
	}

	if strings.Contains(host, ":") && (!strings.HasPrefix(host, "[") || !strings.HasSuffix(host, "]")) {
		return protocol, host
	}

	return protocol, host + port
}

// parseURL parses rawURL, retrying as an absolute URL when an http(s) URL
// has a single-label host that urlutil treats as relative.
func parseURL(rawURL string) (*urlutil.URL, error) {
	u, err := urlutil.ParseURL(rawURL, true)
	if err != nil {
		return nil, err
	}
	if u.Host == "" && (strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https")) {
		if absolute, absErr := urlutil.ParseAbsoluteURL(rawURL, true); absErr == nil {
			u = absolute
		}
	}
	return u, nil
}

// dialsTo reports whether a request to rawURL connects to addr over protocol.
// The address must match exactly: case folding would also equate distinct
// hostnames, such as "ſecret.com" and "secret.com".
func dialsTo(rawURL, protocol, addr string) bool {
	u, err := parseURL(rawURL)
	if err != nil {
		return false
	}

	p, a := dialTarget(rawURL, u.Host)

	return p == protocol && a == addr
}

// sameHostScheme reports whether rawURL keeps the host and port of requestURL
// and changes only the scheme. A URL without a port matches another URL
// without a port, or one that names the portless URL's scheme default, so a
// root-relative hop does not reject a scheme change that names the dialed port.
func sameHostScheme(rawURL, requestURL, protocol string) bool {
	next, err := parseURL(rawURL)
	if err != nil || next.Host == "" {
		return false
	}
	current, err := parseURL(requestURL)
	if err != nil || current.Host == "" {
		return false
	}
	scheme := strings.ToLower(next.Scheme)
	if scheme == protocol || (scheme != "http" && scheme != "https") {
		return false
	}
	if current.Hostname() != next.Hostname() {
		return false
	}
	if current.Port() == next.Port() {
		return true
	}
	if current.Port() == "" {
		defaultPort := "80"
		if protocol == "https" {
			defaultPort = "443"
		}
		return next.Port() == defaultPort
	}
	if next.Port() != "" {
		return false
	}
	defaultPort := "80"
	if scheme == "https" {
		defaultPort = "443"
	}
	return current.Port() == defaultPort
}

// hopOptions returns the options for the request that follows a redirect.
// With CustomRawBytes, the hop changes only the request-target: Host, headers
// and body are the caller's to write. It reports false when the redirect
// cannot be followed that way. locationHeader is the Location as the server
// sent it; it is resolved against the request-target that was sent, not
// against the dialed URL.
func hopOptions(options *Options, locationHeader string, code int, crossHost bool, initialCustomHeaders client.Headers) (*Options, bool) {
	if len(options.CustomRawBytes) == 0 {
		if len(initialCustomHeaders) > 0 {
			// CustomHeaders replace the headers argument, so each hop uses
			// the original list filtered for the target host
			hop := *options
			if crossHost {
				hop.CustomHeaders = withoutCustomCredentials(initialCustomHeaders)
			} else {
				hop.CustomHeaders = initialCustomHeaders
			}
			return &hop, true
		}
		return options, true
	}

	raw, followable := redirectRawBytes(options.CustomRawBytes, locationHeader, code)
	if !followable {
		return nil, false
	}

	hop := *options
	hop.CustomRawBytes = raw

	return &hop, true
}

// redirectRawBytes returns raw with the request-target of its first request
// line replaced by location, resolved against the target that was sent. It
// reports false when changing the request-target alone cannot build the next
// request, so the caller returns the redirect instead of following it. raw is
// not modified.
func redirectRawBytes(raw []byte, location string, code int) ([]byte, bool) {
	method, target, followable := rawRequestTarget(raw, code)
	if !followable {
		return nil, false
	}

	next, resolved := resolveRawTarget(string(target), location)
	if !resolved {
		return nil, false
	}

	start := len(method) + 1

	return slices.Concat(raw[:start], []byte(next), raw[start+len(target):]), true
}

// rawRequestTarget returns the method and the origin-form request-target of
// the first request line of raw. It reports false for any other form, for a
// line that is not "method SP target SP ...", and for a method that must not
// be resent after a redirect with the given status code. GET and HEAD follow
// on every code. PUT, DELETE and PATCH keep their method and body on 301 and
// 302, as do every method on 307 and 308. POST on 301 and 302 may need to
// become GET, and 303 changes any method to GET and drops the body, so those
// are refused.
func rawRequestTarget(raw []byte, code int) ([]byte, []byte, bool) {
	line, _, _ := bytes.Cut(raw, []byte("\n"))

	method, rest, found := bytes.Cut(line, []byte(" "))
	if !found {
		return nil, nil, false
	}

	target, _, found := bytes.Cut(rest, []byte(" "))
	if !found || !bytes.HasPrefix(target, []byte("/")) {
		return nil, nil, false
	}

	m := string(method)
	if m != http.MethodGet && m != http.MethodHead {
		keepsMethod := code == http.StatusTemporaryRedirect || code == http.StatusPermanentRedirect
		keepsNonPost := code == http.StatusMovedPermanently || code == http.StatusFound
		standard := m == http.MethodPut || m == http.MethodDelete || m == http.MethodPatch
		if !keepsMethod && (!keepsNonPost || !standard) {
			return nil, nil, false
		}
	}

	return method, target, true
}

// resolveRawTarget resolves location against target and returns the result
// as an origin-form request-target. The result is written into a request
// line, so it must hold only visible ASCII. Anything net/url cannot
// represent that way is refused.
func resolveRawTarget(target, location string) (string, bool) {
	base, err := nurl.ParseRequestURI(target)
	if err != nil {
		return "", false
	}

	ref, err := nurl.Parse(location)
	if err != nil {
		return "", false
	}

	next := base.ResolveReference(ref).RequestURI()
	if !strings.HasPrefix(next, "/") || strings.ContainsFunc(next, func(r rune) bool { return r <= ' ' || r >= 0x7f }) {
		return "", false
	}

	return next, true
}

// RedirectStatus is the current redirect status for the request
type RedirectStatus struct {
	FollowRedirects bool
	MaxRedirects    int
	Current         int

	// initialHost is the host name of the first request of the chain.
	initialHost string

	// initialHeaders and initialCustomHeaders are the caller's headers of the
	// first request, kept so each hop filters from them.
	initialHeaders       map[string][]string
	initialCustomHeaders client.Headers
}

// sensitiveRedirectHeaders are the headers net/http drops on a redirect to a
// host that is neither the initial host nor one of its subdomains.
var sensitiveRedirectHeaders = []string{"Authorization", "Www-Authenticate", "Cookie", "Cookie2"}

// keepsCredentials reports whether a redirect to loc may carry credentials:
// like net/http, only when loc's host is the initial host or one of its
// subdomains.
func keepsCredentials(loc, initialHost string) bool {
	next, err := parseURL(loc)
	return err != nil || isDomainOrSubdomain(next.Hostname(), initialHost)
}

func isSensitiveRedirectHeader(name string) bool {
	name = strings.TrimSpace(name)
	return slices.ContainsFunc(sensitiveRedirectHeaders, func(s string) bool { return strings.EqualFold(s, name) })
}

// withoutCredentials returns a copy of headers without the credential
// headers; the caller's map is never changed.
func withoutCredentials(headers map[string][]string) map[string][]string {
	out := make(map[string][]string, len(headers))
	for name, values := range headers {
		if !isSensitiveRedirectHeader(name) {
			out[name] = values
		}
	}
	return out
}

// withoutCustomCredentials is withoutCredentials for Options.CustomHeaders.
func withoutCustomCredentials(headers client.Headers) client.Headers {
	out := make(client.Headers, 0, len(headers))
	for _, h := range headers {
		if !isSensitiveRedirectHeader(h.Key) {
			out = append(out, h)
		}
	}
	return out
}

// canonicalHost returns host in its ASCII lowercase form, punycoding a
// Unicode name so equivalent spellings compare equal.
func canonicalHost(host string) string {
	host = strings.TrimSuffix(host, ".")
	if ascii, err := idna.ToASCII(host); err == nil {
		host = ascii
	}
	return strings.ToLower(host)
}

// isDomainOrSubdomain reports whether sub is parent or a subdomain of it,
// ignoring case and a trailing dot.
func isDomainOrSubdomain(sub, parent string) bool {
	sub = canonicalHost(sub)
	parent = canonicalHost(parent)
	if sub == parent {
		return true
	}
	// an IP address has no subdomains
	if strings.ContainsAny(parent, ":") || net.ParseIP(parent) != nil {
		return false
	}
	return strings.HasSuffix(sub, "."+parent)
}
