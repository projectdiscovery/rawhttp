package rawhttp

import (
	"strings"
	"testing"
)

// A request carries exactly one Host field (RFC 9112 section 3.2), so a caller
// that sets the header itself must not get a second one from the library. Raw
// header maps are not canonicalized, so the caller's spelling is whatever the
// template said.
func TestDumpRequestRawWritesOneHostHeader(t *testing.T) {
	for _, name := range []string{"Host", "host", "HOST"} {
		t.Run(name, func(t *testing.T) {
			headers := map[string][]string{name: {"caller.example"}}

			raw, err := DumpRequestRaw("GET", "http://target.example/a", "", headers, nil, DefaultOptions)
			if err != nil {
				t.Fatalf("dump request: %v", err)
			}

			var hosts []string
			for _, line := range strings.Split(string(raw), "\r\n") {
				if key, value, found := strings.Cut(line, ":"); found && strings.EqualFold(key, "Host") {
					hosts = append(hosts, strings.TrimSpace(value))
				}
			}

			if len(hosts) != 1 {
				t.Fatalf("request carries %d Host fields %q, want one:\n%s", len(hosts), hosts, raw)
			}
			if hosts[0] != "caller.example" {
				t.Errorf("Host = %q, want the caller's value caller.example", hosts[0])
			}
		})
	}
}

// A caller that sets no Host header still gets one, since a raw request without
// it names no host to the server.
func TestDumpRequestRawAddsHostWhenTheCallerSetsNone(t *testing.T) {
	raw, err := DumpRequestRaw("GET", "http://target.example/a", "", map[string][]string{"Accept": {"*/*"}}, nil, DefaultOptions)
	if err != nil {
		t.Fatalf("dump request: %v", err)
	}

	var hosts []string
	for _, line := range strings.Split(string(raw), "\r\n") {
		if key, value, found := strings.Cut(line, ":"); found && strings.EqualFold(key, "Host") {
			hosts = append(hosts, strings.TrimSpace(value))
		}
	}

	if len(hosts) != 1 || hosts[0] != "target.example" {
		t.Fatalf("Host fields = %q, want [target.example]:\n%s", hosts, raw)
	}
}
