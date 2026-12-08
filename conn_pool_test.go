package rawhttp

import "testing"

type poolTestConn struct {
	Conn
	id int
}

func TestDialerReusesPooledConnOnce(t *testing.T) {
	first, second := &poolTestConn{id: 1}, &poolTestConn{id: 2}
	d := &dialer{conns: map[string][]Conn{"127.0.0.1:80": {first, second}}}

	got := make([]Conn, 0, 2)
	for i := 0; i < 2; i++ {
		c, err := d.Dial("tcp", "127.0.0.1:80", &Options{})
		if err != nil {
			t.Fatalf("dial %d: %v", i, err)
		}
		got = append(got, c)
	}
	if got[0] == got[1] {
		t.Fatalf("the same pooled connection was handed out twice")
	}
	if n := len(d.conns["127.0.0.1:80"]); n != 0 {
		t.Fatalf("pool still holds %d connections after both were taken", n)
	}
}
