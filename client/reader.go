package client

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// DefaultMaxResponseHeaderBytes bounds a response's header section when the
// caller sets no limit of its own.
const DefaultMaxResponseHeaderBytes = 1 << 20

// errHeaderBound reports a header section that ran past the limit; the caller
// that knows the limit turns it into the message the user sees.
var errHeaderBound = errors.New("response header section past its bound")

type reader struct {
	*bufio.Reader
	// maxHeaderBytes bounds a header section read from this connection. A
	// budget that is already spent refuses the next line instead of reading it
	// unbounded, so this is never a licence to read one line of any size.
	maxHeaderBytes int
	// statusLineBytes is the size of the last status line read. It is charged
	// to the same budget as the header section that follows it, so one response
	// cannot hold twice the limit.
	statusLineBytes int
	// consumed counts the bytes read one at a time, which is how the status
	// line is parsed.
	consumed int
}

// readByte reads one byte and counts it, so the status line's size is known
// exactly rather than reconstructed from what was parsed out of it.
func (r *reader) readByte() (byte, error) {
	c, err := r.ReadByte()
	if err == nil {
		r.consumed++
	}
	return c, err
}

// readLineBounded returns a []byte terminated by \n, refusing a line longer
// than limit so a server cannot allocate one of any size. A limit that is zero
// or less is a spent budget, not an unbounded read.
func (r *reader) readLineBounded(limit int) ([]byte, error) {
	if limit <= 0 {
		return nil, errHeaderBound
	}
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		line = append(line, chunk...)
		if len(line) > limit {
			return nil, errHeaderBound
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		return line, err
	}
}

// ReadVersion reads a HTTP version string from the wire.
func (r *reader) ReadVersion() (Version, error) {
	var major, minor int
	for pos := 0; pos < len("HTTP/x.x "); pos++ {
		c, err := r.readByte()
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
			// For HTTP/2 and HTTP/3 there is no any '.', just do nothing
			if c != '.' && major == 1 {
				return readVersionErr(pos, '.', c)
			}
			if c != ' ' && (major == 2 || major == 3) {
				return readVersionErr(pos, ' ', c)
			}
			if c == ' ' && (major == 2 || major == 3) {
				return Version{Major: major, Minor: minor}, nil
			}
		case 7:
			switch c {
			case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
				minor = int(int(c) - 0x30)
			case ' ':
				// HTTP/2 case
				minor = 0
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

const maxStatusCodeLength = 25

// ReadStatusCode reads the HTTP status code from the wire.
// - numbers of arbitrary size are accepted
// - non rfc status codes are supported
func (r *reader) ReadStatusCode() (int, error) {
	var pattern string
	// read until: space, \r
	for p := 0; p < maxStatusCodeLength; p++ {
		c, err := r.readByte()
		if err != nil {
			return 0, err
		}
		if c == ' ' || c == '\r' {
			break
		}
		pattern += string(c)
	}
	return strconv.Atoi(pattern)
}

// ReadStatusLine reads the status line. The line is part of the header
// section, so it is charged to the same budget: the reason phrase is read with
// what the limit leaves after the version and the status code, and the size of
// the whole line is left in statusLineBytes.
func (r *reader) ReadStatusLine() (Version, int, string, error) {
	start := r.consumed
	version, err := r.ReadVersion()
	if err != nil {
		return Version{}, 0, "", err
	}
	code, err := r.ReadStatusCode()
	if err != nil {
		return Version{}, 0, "", err
	}
	line, err := r.readLineBounded(r.maxHeaderBytes - (r.consumed - start))
	r.statusLineBytes = r.consumed - start + len(line)
	return version, code, string(bytes.TrimRight(line, "\r\n")), err
}

// ReadHeader reads a http header.
func (r *reader) ReadHeader() (string, string, bool, error) {
	line, err := r.readLine()
	if err != nil {
		return "", "", false, err
	}
	return parseHeaderLine(line)
}

// parseHeaderLine parses a single header line. done reports whether the line
// is the blank line that ends the header section.
func parseHeaderLine(line []byte) (key, value string, done bool, err error) {
	if string(line) == "\r\n" || string(line) == "\n" {
		return "", "", true, nil
	}
	v := bytes.SplitN(line, []byte(":"), 2)
	if len(v) != 2 {
		return "", "", false, fmt.Errorf("invalid header line: %q", line)
	}
	return string(bytes.TrimSpace(v[0])), string(bytes.TrimSpace(v[1])), false, nil
}

func (r *reader) ReadBody() io.Reader {
	return r
}

// readLine returns a []byte terminated by a \r\n.
func (r *reader) readLine() ([]byte, error) {
	return r.ReadBytes('\n')
}
