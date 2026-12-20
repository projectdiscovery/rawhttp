package proxy

import (
	"net"
	"strings"
)

type DialFunc func(addr string) (net.Conn, error)

// RedactProxyURL returns raw without any userinfo, so proxy credentials do not
// show up in error messages.
func RedactProxyURL(raw string) string {
	start := strings.Index(raw, "://")
	if start >= 0 {
		start += 3
	} else if strings.HasPrefix(raw, "//") {
		start = 2
	} else {
		return raw
	}
	rest := raw[start:]
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		return raw[:start] + rest[at+1:]
	}
	return raw
}
