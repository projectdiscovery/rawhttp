package proxy

import (
	"errors"
	"net"
	"net/url"
	"strings"
)

type DialFunc func(addr string) (net.Conn, error)

// RedactProxyURL returns raw without any userinfo, so proxy credentials do not
// show up in error messages. It cuts at the last "@", with no guess about the
// host or the port, so a password with "/", "?" or digits cannot stay in it.
// The cost is that an "@" in a path or a query drops the host too.
func RedactProxyURL(raw string) string {
	at := strings.LastIndex(raw, "@")
	if at < 0 {
		return raw
	}
	prefix := ""
	if i := strings.Index(raw[:at], "://"); i >= 0 && !strings.ContainsAny(raw[:i], ":/") {
		prefix = raw[:i+3]
	} else if strings.HasPrefix(raw, "//") {
		prefix = "//"
	}
	return prefix + raw[at+1:]
}

// RedactParseError hides the credentials of raw in a url.Parse error: in the
// URL it prints and, because Go copies parts of the userinfo into the reason
// (an invalid escape, a bad port), in the reason too.
func RedactParseError(err error, raw string) error {
	urlErr, ok := err.(*url.Error)
	if !ok {
		// a schemeless proxy URL with credentials parses with the user name
		// as scheme, so the dialer's "unknown scheme" error would print it
		if scheme, _, found := strings.Cut(raw, ":"); found && RedactProxyURL(raw) != raw && strings.Contains(err.Error(), scheme) && !strings.Contains(raw, "://") {
			return errors.New("invalid proxy URL")
		}
		return err
	}
	redacted := RedactProxyURL(raw)
	urlErr.URL = redacted
	if redacted != raw {
		urlErr.Err = errors.New("invalid proxy URL")
	}
	return urlErr
}
