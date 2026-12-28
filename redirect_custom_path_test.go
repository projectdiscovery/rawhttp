package rawhttp

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRedirectAfterCustomPath(t *testing.T) {
	for name, tt := range map[string]struct {
		uripath, location, want string
	}{
		"absolute path":     {uripath: "/dir/start", location: "/final?x=1", want: "/final?x=1"},
		"relative path":     {uripath: "/dir/start", location: "final", want: "/dir/final"},
		"parent path":       {uripath: "/dir/sub/start?y=2", location: "../final", want: "/dir/final"},
		"query only":        {uripath: "/dir/start", location: "?final=1", want: "/dir/start?final=1"},
		"not a path":        {uripath: "*", location: "final", want: "/final"},
		"without a uripath": {location: "/final", want: "/final"},
	} {
		t.Run(name, func(t *testing.T) {
			var requested []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requested = append(requested, r.RequestURI)
				if len(requested) == 1 {
					w.Header().Set("Location", tt.location)
					w.WriteHeader(http.StatusFound)
					return
				}
				_, _ = w.Write([]byte("final page"))
			}))
			defer server.Close()

			first := tt.uripath
			if first == "" {
				first = "/"
			}
			resp, err := NewClient(DefaultOptions).DoRaw(http.MethodGet, server.URL, tt.uripath, nil, nil)
			require.NoError(t, err)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())

			require.Equal(t, []string{first, tt.want}, requested)
			require.Equal(t, http.StatusOK, resp.StatusCode)
			require.Equal(t, "final page", string(body))
		})
	}
}

func TestRedirectToAnotherHostAfterCustomPath(t *testing.T) {
	var requested string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested = r.RequestURI
	}))
	defer target.Close()
	server := httptest.NewServer(http.RedirectHandler(target.URL+"/final", http.StatusFound))
	defer server.Close()

	resp, err := NewClient(DefaultOptions).DoRaw(http.MethodGet, server.URL, "/start", nil, nil)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, "/final", requested)
}
