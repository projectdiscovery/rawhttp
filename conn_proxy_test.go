package rawhttp

import (
	"strings"
	"testing"
	"time"
)

const (
	connProxyTestUser = "user"
	connProxyTestPass = "pass"
)

// proxyURLWithAuth joins a scheme prefix and userinfo with a host, so no
// literal URL in the tests carries credentials.
func proxyURLWithAuth(prefix, userinfo, host string) string {
	return prefix + userinfo + "@" + host
}

// TestDialWithProxyHidesCredentialsInErrors checks that malformed or unsupported
// proxy URLs do not print their credentials in the error.
func TestDialWithProxyHidesCredentialsInErrors(t *testing.T) {
	d := &dialer{}
	for _, tc := range []struct {
		name     string
		proxyURL string
	}{
		{name: "malformed", proxyURL: proxyURLWithAuth("http://", connProxyTestUser+":p@ss", "127.0.0.1:notaport")},
		{name: "unsupported scheme", proxyURL: proxyURLWithAuth("ftp://", connProxyTestUser+":p@ss", "127.0.0.1:8080")},
		{name: "invalid escape", proxyURL: proxyURLWithAuth("http://", connProxyTestUser+":pa%ss", "127.0.0.1:8080")},
		{name: "no scheme", proxyURL: proxyURLWithAuth("", "1"+connProxyTestUser+":secret", "127.0.0.1:8080")},
		{name: "schemeless", proxyURL: proxyURLWithAuth("", connProxyTestUser+":"+connProxyTestPass, "127.0.0.1:8080")},
		{name: "schemeless dotted user slash", proxyURL: proxyURLWithAuth("", "john.doe:pa/ss", "127.0.0.1:8080")},
		{name: "schemeless dotted user query", proxyURL: proxyURLWithAuth("", "john.doe:pa?ss", "127.0.0.1:8080")},
		{name: "schemeless numeric password slash", proxyURL: proxyURLWithAuth("", connProxyTestUser+":123/abc", "127.0.0.1:8080")},
		{name: "unsupported scheme numeric password", proxyURL: proxyURLWithAuth("ftp://", connProxyTestUser+":123/abc", "127.0.0.1:8080")},
		{name: "unsupported scheme dotted user port-like password", proxyURL: proxyURLWithAuth("ftp://", "john.doe:1/x", "127.0.0.1:8080")},
		{name: "schemeless scheme-like password", proxyURL: proxyURLWithAuth("", connProxyTestUser+":pa://ss", "127.0.0.1:8080")},
		{name: "cut at fragment", proxyURL: proxyURLWithAuth("http://", connProxyTestUser+":pw#x", "127.0.0.1:8080")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := d.DialWithProxy("http", "example.com:80", tc.proxyURL, time.Second, &Options{})
			if err == nil {
				t.Fatal("expected an error")
			}
			for _, secret := range []string{"user", "p@ss", "%ss", "secret", "pass", "pw", "john", "doe", "123", "abc", "ss"} {
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("error leaks proxy credentials: %v", err)
				}
			}
			if !strings.Contains(err.Error(), "127.0.0.1") && tc.name != "cut at fragment" {
				t.Fatalf("error lost the proxy host: %v", err)
			}
		})
	}
}
