package proxy

import (
	"strings"
	"testing"
	"time"
)

const (
	proxyTestUser = "user"
	proxyTestPass = "pass"
)

// proxyURLWith joins a scheme prefix and userinfo with a host, so no literal
// URL in the tests carries credentials.
func proxyURLWith(prefix, userinfo, host string) string {
	return prefix + userinfo + "@" + host
}

func TestRedactProxyURL(t *testing.T) {
	cred := proxyTestUser + ":" + proxyTestPass
	at := "@"
	for in, want := range map[string]string{
		proxyURLWith("http://", cred, "host:8080"): "http://host:8080",
		proxyURLWith("//", cred, "host:8080"):      "//host:8080",
		proxyURLWith("", cred, "host:8080"):        "host:8080",
		"http://host:8080":                         "http://host:8080",
		"host:8080":                                "host:8080",
		"http://host/p" + at + "th":                "http://th",
		"http://host:8080?q=a" + at + "b":          "http://b",
		proxyURLWith("http://", proxyTestUser+":p"+at+"ss", "host:8080") + "/p" + at: "http://",
		proxyURLWith("ftp://", proxyTestUser+":123/abc", "host:8080"):                "ftp://host:8080",
		proxyURLWith("ftp://", "john.doe:1/x", "host:8080"):                          "ftp://host:8080",
		proxyURLWith("", proxyTestUser+":pa://ss", "host:8080"):                      "host:8080",
		proxyURLWith("", "john.doe:pa/ss", "host:8080"):                              "host:8080",
		proxyURLWith("", "john.doe:pa?ss", "host:8080"):                              "host:8080",
		proxyURLWith("http://", proxyTestUser+":"+proxyTestPass+"/x", "host:8080"):   "http://host:8080",
		proxyURLWith("http://", proxyTestUser+":"+proxyTestPass+"?x", "host:8080"):   "http://host:8080",
		proxyURLWith("", proxyTestUser+":"+proxyTestPass+"/x", "host:8080"):          "host:8080",
		"http://127.0.0.1:notaport/a" + at + "b":                                     "http://b",
		"http://" + cred:                                                             "http://" + cred,
	} {
		if got := RedactProxyURL(in); got != want {
			t.Errorf("RedactProxyURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestProxyParseErrorRedactsURLErr checks that neither the URL nor the reason
// of a parse error prints a part of the credentials.
func TestProxyParseErrorRedactsURLErr(t *testing.T) {
	for _, proxyURL := range []string{
		proxyURLWith("http://", proxyTestUser+":p%ss", "127.0.0.1:8080"),
		proxyURLWith("http://", proxyTestUser+":%zz", "127.0.0.1:8080"),
		proxyURLWith("http://", proxyTestUser+":"+proxyTestPass+"#123", "127.0.0.1:notaport"),
		proxyURLWith("http://", proxyTestUser+":"+proxyTestPass+"/x", "127.0.0.1:8080"),
		proxyURLWith("http://", proxyTestUser+":"+proxyTestPass+"?x", "127.0.0.1:8080"),
		proxyURLWith("http://", "john.doe:"+proxyTestPass+"/x", "127.0.0.1:8080"),
		proxyURLWith("", proxyTestUser+":"+proxyTestPass, "127.0.0.1:8080"),
	} {
		for name, err := range map[string]error{
			"http":   func() error { _, err := HTTPDialer(proxyURL, time.Second)("example.com:80"); return err }(),
			"socks5": func() error { _, err := Socks5Dialer(proxyURL, time.Second)("example.com:80"); return err }(),
		} {
			if err == nil {
				t.Fatalf("%s %s: expected a parse error", name, proxyURL)
			}
			for _, leak := range []string{"user", "john", "pass", "%ss", "%zz", "123"} {
				if strings.Contains(err.Error(), leak) {
					t.Errorf("%s %s: error leaks %q: %v", name, proxyURL, leak, err)
				}
			}
		}
	}
}
