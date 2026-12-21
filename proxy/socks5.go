package proxy

import (
	"context"
	"net"
	"net/url"
	"time"

	"golang.org/x/net/proxy"
)

func Socks5Dialer(proxyAddr string, timeout time.Duration) DialFunc {
	var (
		u      *url.URL
		err    error
		dialer proxy.Dialer
	)
	if u, err = url.Parse(proxyAddr); err == nil {
		dialer, err = proxy.FromURL(u, proxy.Direct)
	}
	if err != nil {
		if urlErr, ok := err.(*url.Error); ok {
			urlErr.URL = RedactProxyURL(urlErr.URL)
		}
	}
	return func(addr string) (net.Conn, error) {
		if err != nil {
			return nil, err
		}
		// Dial with a deadline when there is a timeout. It bounds both the
		// connection to the proxy and the socks5 handshake, so a proxy that
		// never answers cannot hold the dial forever.
		if contextDialer, ok := dialer.(proxy.ContextDialer); ok && timeout > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			return contextDialer.DialContext(ctx, "tcp", addr)
		}
		return dialer.Dial("tcp", addr)
	}
}
