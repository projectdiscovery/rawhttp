package clientpipeline

import "testing"

func TestCloseRequested(t *testing.T) {
	cases := []struct {
		name    string
		headers []Header
		want    bool
	}{
		{"lowercase", []Header{{"Connection", "close"}}, true},
		{"titlecase", []Header{{"Connection", "Close"}}, true},
		{"multi-token", []Header{{"Connection", "keep-alive, close"}}, true},
		{"second-header", []Header{{"Connection", "keep-alive"}, {"Connection", "Close"}}, true},
		{"keep-alive-only", []Header{{"Connection", "keep-alive"}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := Response{Headers: tc.headers}
			if got := r.CloseRequested(); got != tc.want {
				t.Fatalf("CloseRequested() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTransferEncoding(t *testing.T) {
	cases := []struct {
		name    string
		headers []Header
		want    string
	}{
		{"single-chunked", []Header{{"Transfer-Encoding", "chunked"}}, "chunked"},
		{"gzip-then-chunked", []Header{{"Transfer-Encoding", "gzip, chunked"}}, "chunked"},
		{"trailing-comma", []Header{{"Transfer-Encoding", "chunked, "}}, "chunked"},
		{"chunked-then-gzip-multi-header", []Header{{"Transfer-Encoding", "chunked"}, {"Transfer-Encoding", "gzip"}}, "identity"},
		{"gzip-then-chunked-multi-header", []Header{{"Transfer-Encoding", "gzip"}, {"Transfer-Encoding", "Chunked"}}, "chunked"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := Response{Headers: tc.headers}
			if got := r.TransferEncoding(); got != tc.want {
				t.Fatalf("TransferEncoding() = %q, want %q", got, tc.want)
			}
		})
	}
}
