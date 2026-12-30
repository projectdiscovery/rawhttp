package rawhttp

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	urlutil "github.com/projectdiscovery/utils/url"
	"github.com/stretchr/testify/require"
)

// pathRecorder answers the first request with a redirect to location, unless
// that is empty, and records the request target of each request.
func pathRecorder(t *testing.T, location string) (*httptest.Server, *[]string) {
	t.Helper()

	var targets []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targets = append(targets, r.RequestURI)
		if len(targets) == 1 && location != "" {
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusFound)
		}
	}))
	t.Cleanup(server.Close)

	return server, &targets
}

func TestRequestKeepsPathEscapes(t *testing.T) {
	for _, target := range []string{
		"/a%20b",
		"/a%2Fb%2fc",
		"/a%3Fb%23c",
		"/a%0D%0AX-Injected:%201",
		"/r/http://example.com/a%20b",
		"/a%20b?q=c%20d",
	} {
		t.Run(target, func(t *testing.T) {
			server, targets := pathRecorder(t, "")

			resp, err := NewClient(DefaultOptions).Get(server.URL + target)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())

			options := DefaultPipelineOptions
			options.Host = server.Listener.Addr().String()
			options.AutomaticHostHeader = true
			resp, err = NewPipelineClient(options).DoRaw(http.MethodGet, server.URL+target, "", nil, nil)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())

			require.Equal(t, []string{target, target}, *targets)

			dump, err := DumpRequestRaw(http.MethodGet, server.URL+target, "", nil, nil, DefaultOptions)
			require.NoError(t, err)
			line, _, _ := bytes.Cut(dump, []byte("\r\n"))
			require.Equal(t, "GET "+target+" HTTP/1.1", string(line))
		})
	}
}

func TestWrittenPath(t *testing.T) {
	for original, tt := range map[string]struct {
		scheme, want string
	}{
		"http://example.com/a%2fb":         {scheme: "http", want: "/a%2fb"},
		"HTTP://example.com/a%2fb":         {scheme: "http", want: "/a%2fb"},
		"http://u:p@[::1]:80/a%2fb":        {scheme: "http", want: "/a%2fb"},
		"//example.com/a%2fb":              {want: "/a%2fb"},
		"example.com:80/a%2fb":             {want: "/a%2fb"},
		"example.com/r/http://x.test/a%20": {want: "/r/http://x.test/a%20"},
		"http://example.com":               {scheme: "http"},
	} {
		parsed := &urlutil.URL{
			URL:      &url.URL{Scheme: tt.scheme, Host: "example.com", Path: "/decoded"},
			Original: original,
		}
		require.Equal(t, tt.want, writtenPath(parsed), original)
	}
}

// A path that the caller writes is sent as is, valid or not.
func TestDumpRequestRawKeepsInvalidPath(t *testing.T) {
	for _, target := range []string{"/a b", "/a%", "/é", "/a/../b"} {
		dump, err := DumpRequestRaw(http.MethodGet, "http://example.com"+target, "", nil, nil, DefaultOptions)
		require.NoError(t, err)
		line, _, _ := bytes.Cut(dump, []byte("\r\n"))
		require.Equal(t, "GET "+target+" HTTP/1.1", string(line))
	}
}

func TestRedirectKeepsPathEscapes(t *testing.T) {
	for name, tt := range map[string]struct {
		location, want string
	}{
		"space":             {location: "/a%20b", want: "/a%20b"},
		"slash":             {location: "/a%2Fb%2fc", want: "/a%2Fb%2fc"},
		"line break":        {location: "/a%0d%0aX-Injected:%201", want: "/a%0d%0aX-Injected:%201"},
		"upper case":        {location: "/a%0D%0AX-Injected:%201", want: "/a%0D%0AX-Injected:%201"},
		"relative":          {location: "b%2Fc%0a", want: "/dir/b%2Fc%0a"},
		"raw space":         {location: "/a b?q=c d", want: "/a%20b?q=c%20d"},
		"raw control":       {location: "/a\tb?q=\tc", want: "/a%09b?q=%09c"},
		"raw non-ASCII":     {location: "/é", want: "/%C3%A9"},
		"query stays as is": {location: "/a?q=%0d%0a+%20&c", want: "/a?q=%0d%0a+%20&c"},
	} {
		t.Run(name, func(t *testing.T) {
			server, targets := pathRecorder(t, tt.location)

			resp, err := NewClient(DefaultOptions).Get(server.URL + "/dir/start")
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())

			require.Equal(t, http.StatusOK, resp.StatusCode)
			require.Equal(t, []string{"/dir/start", tt.want}, *targets)
		})
	}
}

func TestRedirectToAnotherHostKeepsPathEscapes(t *testing.T) {
	target, targets := pathRecorder(t, "")
	server := httptest.NewServer(http.RedirectHandler(target.URL+"/a%0d%0aX-Injected:%201", http.StatusFound))
	defer server.Close()

	resp, err := NewClient(DefaultOptions).Get(server.URL)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, []string{"/a%0d%0aX-Injected:%201"}, *targets)
}
