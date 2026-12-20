package proxy

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/url"
	"time"

	"github.com/projectdiscovery/fastdialer/fastdialer"
	"github.com/projectdiscovery/rawhttp/client"
)

func httpDialer(proxyAddr string, timeout time.Duration, fd *fastdialer.Dialer) DialFunc {
	return func(addr string) (net.Conn, error) {
		var netConn net.Conn
		var err error
		var auth string
		// close the connection when an error occurs
		defer func() {
			if err != nil && netConn != nil {
				_ = netConn.Close()
			}
		}()
		u, err := url.Parse(proxyAddr)
		if err != nil {
			if urlErr, ok := err.(*url.Error); ok {
				urlErr.URL = RedactProxyURL(urlErr.URL)
			}
			return nil, err
		}
		if u.User != nil {
			// Basic auth carries "user:password", not the scheme in front
			// of them.
			password, _ := u.User.Password()
			auth = base64.StdEncoding.EncodeToString([]byte(u.User.Username() + ":" + password))
		}
		// keep the credentials out of the error messages; a local, so the
		// returned DialFunc can be called again and concurrently
		proxyHost := u.Host
		if fd != nil {
			ctx := context.TODO()
			if timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(context.Background(), timeout)
				defer cancel()
			}
			netConn, err = fd.Dial(ctx, "tcp", u.Host)
		} else {
			netConn, err = net.DialTimeout("tcp", u.Host, timeout)
		}

		if err != nil {
			return nil, err
		}
		if timeout > 0 {
			if err = netConn.SetDeadline(time.Now().Add(timeout)); err != nil {
				return nil, err
			}
		}
		conn := client.NewClient(netConn)

		req := "CONNECT " + addr + " HTTP/1.1\r\n"
		if auth != "" {
			req += "Proxy-Authorization: Basic " + auth + "\r\n"
		}
		req += "\r\n"
		clientReq := &client.Request{
			RawBytes: []byte(req),
		}
		if err = conn.WriteRequest(clientReq); err != nil {
			return nil, err
		}
		resp, err := conn.ReadResponse(false)
		if err != nil {
			return nil, err
		}
		if resp.Status.Code != 200 {
			err = fmt.Errorf("could not connect to proxy: %s status code: %d", proxyHost, resp.Status.Code)
			return nil, err
		}
		if timeout > 0 {
			if err = netConn.SetDeadline(time.Time{}); err != nil {
				return nil, err
			}
		}

		return netConn, nil
	}
}

func HTTPDialer(proxyAddr string, timeout time.Duration) DialFunc {
	return httpDialer(proxyAddr, timeout, nil)
}

func HTTPFastDialer(proxyAddr string, timeout time.Duration, fd *fastdialer.Dialer) DialFunc {
	return httpDialer(proxyAddr, timeout, fd)
}
