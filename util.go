package rawhttp

import (
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/projectdiscovery/rawhttp/client"
	urlutil "github.com/projectdiscovery/utils/url"
)

// StatusError is a HTTP status error object
type StatusError struct {
	client.Status
}

func (s *StatusError) Error() string {
	return s.Status.String()
}

type readCloser struct {
	io.Reader
	io.Closer
}

func toRequest(method string, path string, query []string, headers map[string][]string, body io.Reader, options *Options) *client.Request {
	if len(options.CustomRawBytes) > 0 {
		return &client.Request{RawBytes: options.CustomRawBytes}
	}
	reqHeaders := toHeaders(headers)
	if len(options.CustomHeaders) > 0 {
		reqHeaders = options.CustomHeaders
	}

	return &client.Request{
		Method:  method,
		Path:    path,
		Query:   query,
		Version: client.HTTP_1_1,
		Headers: reqHeaders,
		Body:    body,
	}
}

const MaxResponseReadSizeDecompress = 10 * 1024 * 1024

func toHTTPResponse(conn Conn, resp *client.Response) (*http.Response, error) {
	rheaders := fromHeaders(resp.Headers)
	r := http.Response{
		ProtoMinor:    resp.Version.Minor,
		ProtoMajor:    resp.Version.Major,
		Status:        resp.Status.String(),
		StatusCode:    resp.Status.Code,
		Header:        rheaders,
		ContentLength: resp.ContentLength(),
	}

	var err error
	rbody := resp.Body
	// an empty body is not a gzip stream, so do not wrap one
	if rbody != http.NoBody && headerValue(rheaders, "Content-Encoding") == "gzip" {
		rbody, err = gzip.NewReader(rbody)
		if err != nil {
			return nil, err
		}
		limitReader := io.LimitReader(rbody, MaxResponseReadSizeDecompress)
		rbody = limitReader
	}
	rc := &readCloser{rbody, conn}

	r.Body = rc

	return &r, nil
}

func toHeaders(h map[string][]string) []client.Header {
	var r []client.Header
	for k, v := range h {
		for _, v := range v {
			r = append(r, client.Header{Key: k, Value: v})
		}
	}
	return r
}

func fromHeaders(h []client.Header) map[string][]string {
	if h == nil {
		return nil
	}
	var r = make(map[string][]string)
	for _, hh := range h {
		r[hh.Key] = append(r[hh.Key], hh.Value)
	}
	return r
}

// headerValue joins the values of a header whose name matches key
// case-insensitively (RFC 9110 section 5.1). Response header names keep the
// case the server sent, so lookups must not depend on it.
func headerValue(headers map[string][]string, key string) string {
	var values []string
	for k, v := range headers {
		if strings.EqualFold(k, key) {
			values = append(values, v...)
		}
	}
	return strings.Join(values, " ")
}

func firstErr(err1, err2 error) error {
	if err1 != nil {
		return err1
	}
	if err2 != nil {
		return err2
	}
	return nil
}

// DumpRequestRaw to string
func DumpRequestRaw(method, url, uripath string, headers map[string][]string, body io.Reader, options *Options) ([]byte, error) {
	if len(options.CustomRawBytes) > 0 {
		return options.CustomRawBytes, nil
	}
	if headers == nil {
		headers = make(map[string][]string)
	}
	u, err := urlutil.ParseURL(url, true)
	if err != nil {
		return nil, err
	}

	// Handle only if host header is missing
	_, hasHostHeader := headers["Host"]
	if !hasHostHeader {
		host := u.Host
		headers["Host"] = []string{host}
	}

	// standard path
	path := u.Path
	if path == "" {
		path = "/"
	}
	if !u.Params.IsEmpty() {
		path += "?" + u.Params.Encode()
	}
	// override if custom one is specified
	if uripath != "" {
		path = uripath
	}

	req := toRequest(method, path, nil, headers, body, options)
	b := strings.Builder{}

	q := strings.Join(req.Query, "&")
	if len(q) > 0 {
		q = "?" + q
	}

	_, _ = fmt.Fprintf(&b, "%s %s%s %s"+client.NewLine, req.Method, req.Path, q, req.Version.String())

	for _, header := range req.Headers {
		if header.Value != "" {
			_, _ = fmt.Fprintf(&b, "%s: %s"+client.NewLine, header.Key, header.Value)
		} else {
			_, _ = fmt.Fprintf(&b, "%s"+client.NewLine, header.Key)
		}
	}

	// Read the body before the header section ends: its length is what frames
	// it, and a body nothing frames is read as the start of the next request on
	// the connection.
	var reqBody []byte
	if req.Body != nil {
		reqBody, err = io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
	}

	// A caller that sets Content-Length or Transfer-Encoding frames the body
	// itself, so only an otherwise unframed body gets a length here.
	if len(reqBody) > 0 && !hasHeader(headers, "Content-Length") && !hasHeader(headers, "Transfer-Encoding") {
		_, _ = fmt.Fprintf(&b, "Content-Length: %d"+client.NewLine, len(reqBody))
	}

	b.WriteString(client.NewLine)
	b.Write(reqBody)

	// Line endings were already written as CRLF above; a final
	// ReplaceAll("\n", "\r\n") used to double every CR and rewrite lone
	// newlines inside the body.
	return []byte(b.String()), nil
}
