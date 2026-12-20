package proxy

import (
	"strings"
	"testing"
	"time"
)

// TestSocks5DialerHidesCredentialsOnParseError checks that a malformed proxy URL
// does not print its credentials in the parse error.
func TestSocks5DialerHidesCredentialsOnParseError(t *testing.T) {
	for _, proxyURL := range []string{
		"http://user:p@ss@127.0.0.1:notaport",
		"http://user:pa%ss@127.0.0.1:8080",
	} {
		_, err := Socks5Dialer(proxyURL, time.Second)("example.com:80")
		if err == nil {
			t.Fatalf("%s: expected a parse error", proxyURL)
		}
		if strings.Contains(err.Error(), "user") || strings.Contains(err.Error(), "p@ss") || strings.Contains(err.Error(), "pa%ss") {
			t.Fatalf("%s: error leaks proxy credentials: %v", proxyURL, err)
		}
	}
}
