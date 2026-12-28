package clientpipeline

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/projectdiscovery/rawhttp/client"
)

// Response represents an RFC2616 response.
type Response struct {
	Version
	Status
	Headers []Header
	// BodyTruncated is set when the body was longer than the client's
	// MaxBodySize and only its first MaxBodySize bytes were read. The
	// connection is closed after such a response.
	BodyTruncated bool
	body          []byte
	Body          io.Reader
}

// errInvalidHeaderLine marks a header line that does not parse, as opposed to a
// read error on the connection.
var errInvalidHeaderLine = errors.New("invalid header line")

// DefaultMaxBodySize is the most of a response body a client reads into memory
// unless it is given another limit.
const DefaultMaxBodySize int64 = 10 << 20

// errBodyTooLarge reports that a body went past the client's MaxBodySize. The
// reader treats it as the end of this response and stops the connection, since
// the rest of the body would otherwise be read as the next response.
var errBodyTooLarge = errors.New("response body is longer than MaxBodySize")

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

// Status represents an HTTP status code.
type Status struct {
	Code   int
	Reason string
}

// Read reads a response from r. It cannot tell a response to HEAD from
// others, so prefer ReadWithMethod when the request method is known.
func (resp *Response) Read(r *bufio.Reader) error {
	return resp.ReadWithMethod(r, "")
}

// ReadMethod is an alias for ReadWithMethod.
func (resp *Response) ReadMethod(r *bufio.Reader, method string) error {
	return resp.ReadWithMethod(r, method)
}

// maxInterimResponses bounds the 1xx responses read before a final response,
// as net/http does, so a server cannot keep the reader looping.
const maxInterimResponses = client.MaxInterimResponses

// ReadWithMethod reads the response to a request with method from r. A
// response that cannot carry a body (RFC 9112 section 6.3) gets an empty
// Body and leaves r at the start of the next response. Interim 1xx responses
// other than 101 Switching Protocols belong to the same request, so they are
// skipped and the final response is returned (RFC 9110 section 15.2).
func (resp *Response) ReadWithMethod(r *bufio.Reader, method string) error {
	return resp.readWithMethodLimit(r, method, DefaultMaxBodySize)
}

func (resp *Response) readWithMethodLimit(r *bufio.Reader, method string, maxBodySize int64) error {
	for interim := 0; ; interim++ {
		if err := resp.readWithMethod(r, method, maxBodySize); err != nil {
			return err
		}
		if !client.IsInterim(resp.Status.Code) {
			return nil
		}
		if interim == maxInterimResponses {
			return fmt.Errorf("too many 1xx informational responses")
		}
	}
}

func (resp *Response) readWithMethod(r *bufio.Reader, method string, maxBodySize int64) error {
	version, code, msg, err := resp.ReadStatusLine(r)
	var headers []Header
	if err != nil {
		return fmt.Errorf("ReadStatusLine: %v", err)
	}
	for {
		var key, value string
		var done bool
		key, value, done, err = resp.ReadHeader(r)
		if err != nil {
			// A line that is not a header, such as a repeated status line,
			// keeps its framing: skip it and read on to the blank line. A read
			// error still fails the response.
			if errors.Is(err, errInvalidHeaderLine) {
				continue
			}
			return fmt.Errorf("ReadHeader: %v", err)
		}
		if done {
			break
		}
		if key == "" {
			// empty header values are valid, rfc 2616 s4.2.
			return errors.New("invalid header") //nolint
		}
		headers = append(headers, Header{key, value})
	}

	resp.Version = version
	resp.Status = Status{Code: code, Reason: msg}
	resp.Headers = headers
	if client.IsBodyless(method, code) {
		// keep the reported Content-Length header, but read no body
		resp.body = nil
		resp.Body = http.NoBody
		return nil
	}

	// The body is read here, in full, and not left in r for the caller: the
	// next response on the connection starts right after it, and is read by
	// the same goroutine that reads this one.
	body, err := resp.readFullBody(r, maxBodySize)
	resp.body = body
	resp.Body = bytes.NewReader(body)
	if errors.Is(err, errBodyTooLarge) {
		resp.BodyTruncated = true
	}
	return err
}

// readFullBody reads the body that follows the headers of resp: chunked, with
// its trailers, up to Content-Length, or else up to the end of the connection.
// Transfer-Encoding wins over Content-Length (RFC 9112 section 6.3).
func (resp *Response) readFullBody(r *bufio.Reader, maxBodySize int64) ([]byte, error) {
	if maxBodySize <= 0 {
		maxBodySize = DefaultMaxBodySize
	}
	if resp.TransferEncoding() == "chunked" {
		return readChunkedBody(r, maxBodySize)
	}
	if l := resp.ContentLength(); l >= 0 {
		// no preallocation: the length is the server's claim. A body cut short
		// by the end of the connection is returned as far as it came.
		if l > maxBodySize {
			body, err := io.ReadAll(io.LimitReader(r, maxBodySize))
			if err != nil {
				return body, err
			}
			return body, errBodyTooLarge
		}
		return io.ReadAll(io.LimitReader(r, l))
	}
	// the length is unknown, so read one byte past the limit to tell a body
	// that ends there from one that goes on
	body, err := io.ReadAll(io.LimitReader(r, maxBodySize+1))
	if err != nil {
		return body, err
	}
	if int64(len(body)) > maxBodySize {
		return body[:maxBodySize], errBodyTooLarge
	}
	return body, nil
}

// readChunkedBody decodes a chunked body and reads past its trailers, so r is
// left at the start of the next message.
func readChunkedBody(r *bufio.Reader, maxBodySize int64) ([]byte, error) {
	var body bytes.Buffer
	for {
		line, err := readChunkLine(r)
		if err != nil {
			return body.Bytes(), err
		}
		size := strings.TrimSpace(line)
		if i := strings.IndexByte(size, ';'); i >= 0 {
			size = strings.TrimSpace(size[:i])
		}
		n, err := strconv.ParseUint(size, 16, 63)
		if err != nil {
			return body.Bytes(), fmt.Errorf("invalid chunk size %q", size)
		}
		if n == 0 {
			// trailer fields, then an empty line
			for {
				line, err := readChunkLine(r)
				if err != nil {
					return body.Bytes(), err
				}
				if line == "\r\n" || line == "\n" {
					return body.Bytes(), nil
				}
			}
		}
		if remaining := maxBodySize - int64(body.Len()); int64(n) > remaining {
			// read what still fits and stop: the rest of the body is not read,
			// and the connection is closed after this response
			if _, err := io.CopyN(&body, r, remaining); err != nil {
				return body.Bytes(), unexpectedEOF(err)
			}
			return body.Bytes(), errBodyTooLarge
		}
		if _, err := io.CopyN(&body, r, int64(n)); err != nil {
			return body.Bytes(), unexpectedEOF(err)
		}
		line, err = readChunkLine(r)
		if err != nil {
			return body.Bytes(), err
		}
		if line != "\r\n" && line != "\n" {
			return body.Bytes(), errors.New("chunk is not followed by a line break")
		}
	}
}

// readChunkLine reads one chunk-size or trailer line. ReadSlice bounds the line
// to the read buffer instead of growing a string until a newline arrives, the
// same limit httputil.NewChunkedReader applies.
func readChunkLine(r *bufio.Reader) (string, error) {
	line, err := r.ReadSlice('\n')
	if err != nil {
		if errors.Is(err, bufio.ErrBufferFull) {
			return "", fmt.Errorf("chunk line too long")
		}
		return "", unexpectedEOF(err)
	}
	return string(line), nil
}

func unexpectedEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

func (resp *Response) ReadVersion(r *bufio.Reader) (Version, error) {
	var major, minor int
	for pos := 0; pos < len("HTTP/x.x "); pos++ {
		c, err := r.ReadByte()
		if err != nil {
			return invalidVersion, err
		}
		switch pos {
		case 0:
			if c != 'H' {
				return readVersionErr(pos, 'H', c)
			}
		case 1, 2:
			if c != 'T' {
				return readVersionErr(pos, 'T', c)
			}
		case 3:
			if c != 'P' {
				return readVersionErr(pos, 'P', c)
			}
		case 4:
			if c != '/' {
				return readVersionErr(pos, '/', c)
			}
		case 5:
			switch c {
			case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
				major = int(int(c) - 0x30)
			}
		case 6:
			if c != '.' {
				return readVersionErr(pos, '.', c)
			}
		case 7:
			switch c {
			case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
				minor = int(int(c) - 0x30)
			}
		case 8:
			if c != ' ' {
				return readVersionErr(pos, ' ', c)
			}
		}
	}
	return Version{Major: major, Minor: minor}, nil
}

var invalidVersion Version

func readVersionErr(pos int, expected, got byte) (Version, error) {
	return invalidVersion, fmt.Errorf("ReadVersion: expected %q, got %q at position %v", expected, got, pos)
}

// ReadStatusCode reads the HTTP status code from the wire.
func (resp *Response) ReadStatusCode(r *bufio.Reader) (int, error) {
	var code int
	for pos := 0; pos < len("200 "); pos++ {
		c, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		switch pos {
		case 0, 1, 2:
			switch c {
			case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
				switch pos {
				case 0:
					code = int(int(c)-0x30) * 100
				case 1:
					code += int(int(c)-0x30) * 10
				case 2:
					code += int(int(c) - 0x30)
				}
			}
		case 3:
			switch c {
			case '\r':
				// special case "HTTP/1.1 301\r\n" has a blank reason.
			case ' ':
				// nothing
			default:
				return 0, fmt.Errorf("ReadStatusCode: expected %q, got %q at position %v", ' ', c, pos)
			}
		}
	}
	return code, nil
}

// ReadStatusLine reads the status line.
func (resp *Response) ReadStatusLine(r *bufio.Reader) (Version, int, string, error) {
	version, err := resp.ReadVersion(r)
	if err != nil {
		return Version{}, 0, "", err
	}
	code, err := resp.ReadStatusCode(r)
	if err != nil {
		return Version{}, 0, "", err
	}
	msg, _, err := r.ReadLine()
	return version, code, string(msg), err
}

// ReadHeader reads a http header.
func (resp *Response) ReadHeader(r *bufio.Reader) (string, string, bool, error) {
	line, err := resp.readLine(r)
	if err != nil {
		return "", "", false, err
	}
	if line := string(line); line == "\r\n" || line == "\n" {
		return "", "", true, nil
	}
	v := bytes.SplitN(line, []byte(":"), 2)
	if len(v) != 2 {
		return "", "", false, fmt.Errorf("%w: %q", errInvalidHeaderLine, line)
	}
	return string(bytes.TrimSpace(v[0])), string(bytes.TrimSpace(v[1])), false, nil
}

func (resp *Response) ReadBody(r *bufio.Reader) io.Reader {
	l := resp.ContentLength()
	if l > 0 {
		// No preallocation: Content-Length is the server's claim.
		resp.body, _ = io.ReadAll(io.LimitReader(r, l))
		return bytes.NewReader(resp.body)
	}

	return r
}

// readLine returns a []byte terminated by a \r\n.
func (resp *Response) readLine(r *bufio.Reader) ([]byte, error) {
	return r.ReadBytes('\n')
}
