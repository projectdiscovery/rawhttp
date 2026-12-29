package rawhttp

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"math/big"
	"net"
	"testing"
	"time"
)

func TestConnReleaseInitializesPoolMap(t *testing.T) {
	c1, c2 := net.Pipe()
	defer func() { _ = c1.Close() }()
	defer func() { _ = c2.Close() }()

	d := new(dialer) // conns map is nil until first DialTimeout
	wrapped := &conn{Conn: c1, dialer: d}
	wrapped.Release()

	if len(d.conns[c1.RemoteAddr().String()]) != 1 {
		t.Fatalf("expected released conn to be stored in pool map")
	}
}

func TestDialTimeoutReturnsNilConnOnError(t *testing.T) {
	d := new(dialer)
	c, err := d.DialTimeout("tcp", "127.0.0.1:0", 100*time.Millisecond, &Options{})
	if err == nil {
		_ = c.Close()
		t.Fatal("expected dial error")
	}
	if c != nil {
		t.Fatalf("expected nil conn on dial error, got %T", c)
	}
}

func TestTLSHandshakeStripsIPv6BracketsAndPort(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}

	serverNameCh := make(chan string, 1)
	c1, c2 := net.Pipe()
	defer func() { _ = c1.Close() }()
	defer func() { _ = c2.Close() }()

	go func() {
		srv := tls.Server(c2, &tls.Config{
			Certificates: []tls.Certificate{cert},
			GetConfigForClient: func(chi *tls.ClientHelloInfo) (*tls.Config, error) {
				serverNameCh <- chi.ServerName
				return nil, nil
			},
		})
		_ = srv.Handshake()
		_ = srv.Close()
	}()

	// RFC 6066 forbids IP literals in SNI, so Go's tls.Client omits ServerName
	// when given a valid parsed IP "::1", whereas malformed "[::1" is sent on the wire.
	tc, err := tlsHandshake(c1, "[2001:db8::1]", "", 2*time.Second)
	if err != nil {
		t.Fatalf("tlsHandshake failed: %v", err)
	}
	_ = tc.Close()

	got := <-serverNameCh
	if got != "" {
		t.Fatalf("expected empty SNI for IPv6 literal [2001:db8::1], got %q", got)
	}
}
