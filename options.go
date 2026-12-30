package rawhttp

import (
	"time"

	"github.com/projectdiscovery/fastdialer/fastdialer"
	"github.com/projectdiscovery/rawhttp/client"
)

// Options contains configuration options for rawhttp client
type Options struct {
	Timeout         time.Duration
	FollowRedirects bool
	// FollowHostRedirects follows a redirect only when the next request
	// connects to the same host and port as the current one, over the same
	// protocol (HTTP or HTTPS). The host must match exactly, letter case
	// included. Otherwise the redirect response is returned. It follows such
	// redirects even when FollowRedirects is false.
	FollowHostRedirects    bool
	MaxRedirects           int
	AutomaticHostHeader    bool
	AutomaticContentLength bool
	CustomHeaders          client.Headers
	ForceReadAllBody       bool // ignores content length and reads all body
	// CustomRawBytes is sent as the request instead of one built from the
	// other fields. A redirect is followed by replacing only the
	// request-target of its first request line, so the Host header, other
	// headers and body are resent as written. The redirect is returned
	// instead when the host changes, when the port in the URL changes (a
	// URL without a port may redirect to another URL without a port, or one
	// naming its scheme's default port),
	// when the first line is not "method SP target SP version" with an
	// origin-form target (starting with "/"), when a method other than GET
	// or HEAD is not kept by the status (only 307, 308, and 301 or 302 for
	// PUT, DELETE and PATCH), or when the new target cannot be written as
	// visible ASCII.
	CustomRawBytes   []byte
	Proxy            string
	ProxyDialTimeout time.Duration
	SNI              string
	FastDialer       *fastdialer.Dialer
	// MaxResponseHeaderBytes bounds the header section of one response, so a
	// server that sends headers without end cannot decide how much memory the
	// reader holds. Zero uses client.DefaultMaxResponseHeaderBytes.
	MaxResponseHeaderBytes int
}

// DefaultOptions is the default configuration options for the client
var DefaultOptions = &Options{
	Timeout:                30 * time.Second,
	MaxResponseHeaderBytes: client.DefaultMaxResponseHeaderBytes,
	FollowRedirects:        true,
	MaxRedirects:           10,
	AutomaticHostHeader:    true,
	AutomaticContentLength: true,
}
