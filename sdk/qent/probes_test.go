package qent_test

import (
	"net"
	"testing"
	"time"

	"github.com/monkeyWie/qent/punch"
	"github.com/monkeyWie/qent/server"
	"github.com/pion/stun/v3"
)

func TestBinding(t *testing.T) {
	tcp, e := server.ListenTCPSTUN("127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer tcp.Close()
	c, e := net.Dial("tcp", tcp.Addr().String())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	addr, e := punch.TCPBinding(t.Context(), c)
	if e != nil || addr.String() != c.LocalAddr().String() {
		t.Fatal(addr, e)
	}
	udp, e := server.ListenSTUN("127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer udp.Close()
	d, e := net.Dial("udp", udp.Addr().String())
	if e != nil {
		t.Fatal(e)
	}
	defer d.Close()
	d.SetDeadline(time.Now().Add(2 * time.Second))
	request := stun.MustBuild(stun.TransactionID, stun.BindingRequest, stun.Fingerprint)
	if _, e = d.Write(request.Raw); e != nil {
		t.Fatal(e)
	}
	var buf [1024]byte
	n, e := d.Read(buf[:])
	if e != nil {
		t.Fatal(e)
	}
	res := stun.New()
	res.Raw = buf[:n]
	var got stun.XORMappedAddress
	if res.Decode() != nil || got.GetFrom(res) != nil || got.String() != d.LocalAddr().String() {
		t.Fatal("wrong UDP binding")
	}
}
