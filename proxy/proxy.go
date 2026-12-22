package proxy

import (
	"errors"
	"net"
	"net/url"
	"strings"
)

type DialFunc func(addr string) (net.Conn, error)

// RedactProxyURL returns raw without any userinfo, so proxy credentials do not
// show up in error messages. The userinfo ends at the last "@" of the
// authority, which stops at the first "/" or "?" unless the password has one.
func RedactProxyURL(raw string) string {
	start := 0
	if i := strings.Index(raw, "://"); i >= 0 {
		start = i + 3
	} else if strings.HasPrefix(raw, "//") {
		start = 2
	}
	rest := raw[start:]
	authority := rest
	end := strings.IndexAny(rest, "/?")
	if end >= 0 {
		authority = rest[:end]
	}
	at := strings.LastIndex(authority, "@")
	if at < 0 && end >= 0 {
		if colon := strings.IndexByte(authority, ':'); colon >= 0 {
			user, pass := authority[:colon], authority[colon+1:]
			isHost := net.ParseIP(user) != nil || user == "localhost" || strings.ContainsAny(user, ".[")
			isPort := pass != "" && strings.Trim(pass, "0123456789") == ""
			if !isHost && !isPort {
				at = strings.LastIndex(rest, "@")
			}
		}
	}
	if at >= 0 {
		return raw[:start] + rest[at+1:]
	}
	return raw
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
	if redacted == raw && strings.Contains(urlErr.Err.Error(), "invalid port") {
		// RedactProxyURL kept the URL because the user name looks like a host
		// (a dot) but the parse failed on the port: cut at the last "@"
		start := 0
		if i := strings.Index(raw, "://"); i >= 0 {
			start = i + 3
		}
		if at := strings.LastIndex(raw[start:], "@"); at >= 0 {
			redacted = raw[:start] + raw[start+at+1:]
		}
	}
	urlErr.URL = redacted
	if redacted != raw {
		urlErr.Err = errors.New("invalid proxy URL")
	}
	return urlErr
}
