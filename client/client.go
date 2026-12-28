package client

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"strconv"
	"strings"
)

// Version represents a HTTP version.
type Version struct {
	Major int
	Minor int
}

func (v *Version) String() string {
	if v.Major < 2 {
		return fmt.Sprintf("HTTP/%d.%d", v.Major, v.Minor)
	}
	return fmt.Sprintf("HTTP/%d", v.Major)
}

var (
	HTTP_1_0 = Version{Major: 1, Minor: 0}
	HTTP_1_1 = Version{Major: 1, Minor: 1}
)

// Header represents a HTTP header.
type Header struct {
	Key   string
	Value string
}

// Request represents a complete HTTP request.
type Request struct {
	RawBytes               []byte
	AutomaticContentLength bool
	AutomaticHost          bool
	Method                 string
	Path                   string
	Query                  []string
	Version

	Headers []Header

	Body io.Reader
}

// ContentLength returns the length of the body. If the body length is not known
// ContentLength will return -1.
func (r *Request) ContentLength() int64 {
	// TODO(dfc) this should support anything with a Len() int64 method.
	if r.Body == nil {
		return -1
	}
	switch b := r.Body.(type) {
	case *bytes.Buffer:
		return int64(b.Len())
	case *strings.Reader:
		return int64(b.Len())
	default:
		return -1
	}
}

const readerBuffer = 4096

// Client represents a single connection to a http server. Client obeys KeepAlive conditions for
// HTTP but connection pooling is expected to be handled at a higher layer.
type Client interface {
	WriteRequest(*Request) error
	ReadResponse(forceReadAll bool) (*Response, error)
}

// NewClient returns a Client implementation which uses rw to communicate.
func NewClient(rw io.ReadWriter) Client {
	return NewClientWithMaxResponseHeaderBytes(rw, DefaultMaxResponseHeaderBytes)
}

// NewClientWithMaxResponseHeaderBytes returns a Client whose response reader
// refuses a header section longer than limit. A limit of zero or less uses
// DefaultMaxResponseHeaderBytes.
func NewClientWithMaxResponseHeaderBytes(rw io.ReadWriter, limit int) Client {
	if limit <= 0 {
		limit = DefaultMaxResponseHeaderBytes
	}
	return &client{
		reader: reader{Reader: bufio.NewReaderSize(rw, readerBuffer), maxHeaderBytes: limit},
		writer: writer{Writer: rw},
	}
}

type client struct {
	reader
	writer

	// method of the last written request, so the response reader knows
	// whether a body may follow (responses to HEAD never carry one)
	method string
}

// SendRequest marshalls a HTTP request to the wire.
func (c *client) WriteRequest(req *Request) error {
	if len(req.RawBytes) > 0 {
		c.method = rawMethod(req.RawBytes)
		_, err := c.Write(req.RawBytes)
		return err
	}
	c.method = req.Method
	if err := c.WriteRequestLine(req.Method, req.Path, req.Query, req.Version.String()); err != nil {
		return err
	}
	for _, h := range req.Headers {
		if err := c.WriteHeader(h.Key, h.Value); err != nil {
			return err
		}
	}

	l := req.ContentLength()
	if req.AutomaticContentLength {
		if l >= 0 {
			if err := c.WriteHeader("Content-Length", fmt.Sprintf("%d", l)); err != nil {
				return err
			}
		}
	}

	if req.Body == nil {
		// doesn't actually start the body, just sends the terminating \r\n
		return c.StartBody()
	}

	if err := c.StartBody(); err != nil {
		return err
	}
	return c.WriteBody(req.Body)
}

// rawMethod returns the method token of a raw request line.
func rawMethod(raw []byte) string {
	if i := bytes.IndexByte(raw, ' '); i > 0 {
		return string(raw[:i])
	}
	return ""
}

// IsBodyless reports whether a response with status code to a request with
// method cannot carry a body, whatever its headers say (RFC 9112 section 6.3).
// Reading a body for such a response hangs until the deadline and consumes
// bytes that belong to the next response on the connection.
func IsBodyless(method string, code int) bool {
	switch {
	case method == http.MethodHead:
		return true
	case code >= 100 && code < 200, code == http.StatusNoContent, code == http.StatusNotModified:
		return true
	case method == http.MethodConnect && code >= 200 && code < 300:
		// the connection becomes a tunnel right after the header section
		return true
	}
	return false
}

// maxDuplicateStatusLines bounds how many repeated status lines we are willing
// to discard, so a misbehaving (or malicious) server streaming "HTTP/..." lines
// indefinitely cannot keep us looping.
const maxDuplicateStatusLines = 8

// isStatusLine reports whether line looks like an HTTP status line
// (e.g. "HTTP/1.0 200 OK"). It is used to skip duplicate status lines
// emitted by some non-compliant servers.
func isStatusLine(line []byte) bool {
	return bytes.HasPrefix(line, []byte("HTTP/"))
}

// MaxInterimResponses bounds the 1xx responses read before a final response,
// as net/http does, so a server cannot keep the reader looping.
const MaxInterimResponses = 5

// IsInterim reports whether code is an interim 1xx response that belongs to
// the same request as the final response that follows. 101 Switching
// Protocols is final: the connection changes protocol after it.
func IsInterim(code int) bool {
	return code >= 100 && code < 200 && code != http.StatusSwitchingProtocols
}

// ReadResponse unmarshalls a HTTP response. Interim 1xx responses other than
// 101 are skipped and the final response is returned (RFC 9110 section 15.2).
func (c *client) ReadResponse(forceReadAll bool) (*Response, error) {
	for interim := 0; ; interim++ {
		resp, err := c.readResponse(forceReadAll)
		if err != nil || !IsInterim(resp.Status.Code) {
			return resp, err
		}
		if interim == MaxInterimResponses {
			return nil, errors.New("too many 1xx informational responses")
		}
	}
}

func (c *client) readResponse(forceReadAll bool) (*Response, error) {
	version, code, msg, err := c.ReadStatusLine()
	var headers []Header
	if err != nil {
		if errors.Is(err, errHeaderBound) {
			return nil, fmt.Errorf("response headers exceeded %d bytes", c.maxHeaderBytes)
		}
		return nil, fmt.Errorf("ReadStatusLine: %v", err)
	}
	// Some non-compliant servers (e.g. certain embedded devices) repeat the
	// status line one or more times before the actual headers. Read the
	// header section line by line and skip any such duplicate status lines.
	// Peeking ahead is avoided: a response without headers has no more bytes
	// after the status line, and Peek would block waiting for them.
	skippedStatusLines := 0
	// The status line is part of the header section: what the limit leaves
	// after it is what the headers may use.
	headerBytes := c.statusLineBytes
	for {
		line, readErr := c.readLineBounded(c.maxHeaderBytes - headerBytes)
		if readErr != nil {
			if errors.Is(readErr, errHeaderBound) {
				return nil, fmt.Errorf("response headers exceeded %d bytes", c.maxHeaderBytes)
			}
			err = readErr
			break
		}
		headerBytes += len(line)
		if len(headers) == 0 && isStatusLine(line) && skippedStatusLines < maxDuplicateStatusLines {
			skippedStatusLines++
			continue
		}
		var key, value string
		var done bool
		key, value, done, err = parseHeaderLine(line)
		if err != nil || done {
			break
		}
		if key == "" {
			// empty header values are valid, rfc 2616 s4.2.
			err = errors.New("invalid header")
			break
		}
		headers = append(headers, Header{key, value})
	}
	var resp = Response{
		Version: version,
		Status:  Status{code, msg},
		Headers: headers,
		Body:    c.ReadBody(),
	}
	if !forceReadAll && IsBodyless(c.method, code) {
		// keep the reported Content-Length header, but read no body
		resp.Body = http.NoBody
	} else if resp.TransferEncoding() == "chunked" {
		resp.Body = httputil.NewChunkedReader(resp.Body)
	} else if l := resp.ContentLength(); l >= 0 && !forceReadAll {
		resp.Body = io.LimitReader(resp.Body, l)
	}
	return &resp, err
}

// Response represents an RFC2616 response.
type Response struct {
	Version
	Status
	Headers []Header
	Body    io.Reader
}

// ContentLength returns the length of the body. If the body length is not known
// ContentLength will return -1.
func (r *Response) ContentLength() int64 {
	for _, h := range r.Headers {
		if strings.EqualFold(h.Key, "Content-Length") {
			length, err := strconv.ParseInt(h.Value, 10, 64)
			if err != nil {
				continue
			}
			return int64(length)
		}
	}
	return -1
}

// CloseRequested returns whether any Connection header contains the "close" token.
func (r *Response) CloseRequested() bool {
	for _, h := range r.Headers {
		if !strings.EqualFold(h.Key, "Connection") {
			continue
		}
		for _, tok := range strings.Split(h.Value, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), "close") {
				return true
			}
		}
	}
	return false
}

// TransferEncoding returns the transfer encoding this message was transmitted with.
// It is "chunked" when chunked is the last non-empty coding listed across all
// Transfer-Encoding header fields (RFC 9112 section 6.1), and "identity" otherwise.
func (r *Response) TransferEncoding() string {
	last := ""
	for _, h := range r.Headers {
		if !strings.EqualFold(h.Key, "Transfer-Encoding") {
			continue
		}
		for _, tok := range strings.Split(h.Value, ",") {
			tok = strings.TrimSpace(tok)
			if tok != "" {
				last = tok
			}
		}
	}
	if strings.EqualFold(last, "chunked") {
		return "chunked"
	}
	return "identity"
}

// Message represents common traits of both Requests and Responses.
type Message interface {
	ContentLength() int64
	CloseRequested() bool
}
