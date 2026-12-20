package rawhttp

import (
	"strings"
	"testing"
	"time"
)

// TestDialWithProxyHidesCredentialsInErrors checks that malformed or unsupported
// proxy URLs do not print their credentials in the error.
func TestDialWithProxyHidesCredentialsInErrors(t *testing.T) {
	d := &dialer{}
	for _, tc := range []struct {
		name     string
		proxyURL string
	}{
		{name: "malformed", proxyURL: "http://user:p@ss@127.0.0.1:notaport"},
		{name: "unsupported scheme", proxyURL: "ftp://user:p@ss@127.0.0.1:8080"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := d.DialWithProxy("http", "example.com:80", tc.proxyURL, time.Second, &Options{})
			if err == nil {
				t.Fatal("expected an error")
			}
			if strings.Contains(err.Error(), "user") || strings.Contains(err.Error(), "p@ss") {
				t.Fatalf("error leaks proxy credentials: %v", err)
			}
		})
	}
}
