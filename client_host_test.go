package rawhttp

import (
	"errors"
	"strings"
	"testing"

	"github.com/projectdiscovery/rawhttp/client"
)

type hostRecordConn struct {
	*cleanupConn
	headers []client.Header
}

func (c *hostRecordConn) WriteRequest(req *client.Request) error {
	c.headers = append(c.headers, req.Headers...)
	return c.cleanupConn.WriteRequest(req)
}

func hostValues(headers []client.Header) []string {
	var values []string
	for _, h := range headers {
		if strings.EqualFold(h.Key, "Host") {
			values = append(values, strings.TrimSpace(h.Value))
		}
	}
	return values
}

func TestClientDoRawWritesOneHostHeader(t *testing.T) {
	for _, name := range []string{"Host", "host", "HOST"} {
		t.Run(name, func(t *testing.T) {
			conn := &hostRecordConn{cleanupConn: &cleanupConn{writeErr: errors.New("stop")}}
			c := &Client{dialer: &cleanupDialer{conn: conn}, Options: &Options{AutomaticHostHeader: true}}

			_, _ = c.DoRaw("GET", "http://target.example/a", "", map[string][]string{name: {"caller.example"}}, nil)

			hosts := hostValues(conn.headers)
			if len(hosts) != 1 || hosts[0] != "caller.example" {
				t.Fatalf("Host fields = %q, want [caller.example]", hosts)
			}
		})
	}
}

func TestClientDoRawAddsHostWhenTheCallerSetsNone(t *testing.T) {
	headers := map[string][]string{"Accept": {"*/*"}}
	for _, target := range []string{"first.example", "second.example"} {
		conn := &hostRecordConn{cleanupConn: &cleanupConn{writeErr: errors.New("stop")}}
		c := &Client{dialer: &cleanupDialer{conn: conn}, Options: &Options{AutomaticHostHeader: true}}

		_, _ = c.DoRaw("GET", "http://"+target+"/a", "", headers, nil)

		hosts := hostValues(conn.headers)
		if len(hosts) != 1 || hosts[0] != target {
			t.Fatalf("Host fields for %s = %q, want [%s]", target, hosts, target)
		}
	}
}

func TestClientRedirectCallerHost(t *testing.T) {
	for _, name := range []string{"Host", "host"} {
		t.Run(name, func(t *testing.T) {
			options := &Options{FollowRedirects: true, MaxRedirects: 5, AutomaticHostHeader: true}
			headers := map[string][]string{name: {"caller.example"}}

			hops := runScriptedRedirect(t, "http://first.example/start", options, headers,
				scriptedRedirectResponse(302, "http://second.example/landing"),
				scriptedRedirectResponse(200, ""))
			for i, want := range []string{"caller.example", "second.example"} {
				hosts := hostValues(hops[i])
				if len(hosts) != 1 || hosts[0] != want {
					t.Fatalf("cross host hop %d Host fields = %q, want [%s]", i, hosts, want)
				}
			}

			hops = runScriptedRedirect(t, "http://first.example/start", options, headers,
				scriptedRedirectResponse(302, "http://first.example/landing"),
				scriptedRedirectResponse(200, ""))
			for i := range hops {
				hosts := hostValues(hops[i])
				if len(hosts) != 1 || hosts[0] != "caller.example" {
					t.Fatalf("same host hop %d Host fields = %q, want [caller.example]", i, hosts)
				}
			}
		})
	}
}

func TestClientRedirectUpdatesAutomaticHost(t *testing.T) {
	options := &Options{FollowRedirects: true, MaxRedirects: 5, AutomaticHostHeader: true}
	hops := runScriptedRedirect(t, "http://first.example/start", options, nil,
		scriptedRedirectResponse(302, "http://second.example/landing"),
		scriptedRedirectResponse(200, ""))

	for i, want := range []string{"first.example", "second.example"} {
		hosts := hostValues(hops[i])
		if len(hosts) != 1 || hosts[0] != want {
			t.Fatalf("hop %d Host fields = %q, want [%s]", i, hosts, want)
		}
	}
}
