package traversal

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

func check(t *testing.T, g Gateway, network string) {
	t.Helper()
	l, e := g.Map(t.Context(), network, 24567, time.Minute)
	if e != nil {
		t.Fatal(e)
	}
	if l.Endpoint().String() != "203.0.113.7:24567" {
		t.Fatal(l.Endpoint())
	}
	if e = l.Renew(t.Context()); e != nil {
		t.Fatal(e)
	}
	if e = l.Close(); e != nil {
		t.Fatal(e)
	}
	if l.Renew(t.Context()) == nil {
		t.Fatal("renewed closed mapping")
	}
}
func TestGateways(t *testing.T) {
	for _, network := range []string{"tcp", "udp"} {
		for _, proto := range []string{"pcp", "nat-pmp", "upnp"} {
			t.Run(proto+"/"+network, func(t *testing.T) {
				g := Gateway{Router: netip.MustParseAddr("127.0.0.1"), Protocols: []string{proto}}
				var lock sync.Mutex
				var ops []int
				note := func(v int) { lock.Lock(); ops = append(ops, v); lock.Unlock() }
				if proto == "upnp" {
					h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if r.Method == "GET" {
							fmt.Fprint(w, "<root><service><serviceType>urn:schemas-upnp-org:service:WANIPConnection:1</serviceType><controlURL>/ctl</controlURL></service></root>")
							return
						}
						if strings.Contains(r.Header.Get("Soapaction"), "GetExternalIPAddress") {
							fmt.Fprint(w, "<Envelope><Body><GetExternalIPAddressResponse><NewExternalIPAddress>203.0.113.7</NewExternalIPAddress></GetExternalIPAddressResponse></Body></Envelope>")
							return
						}
						b, _ := io.ReadAll(r.Body)
						if !strings.Contains(string(b), strings.ToUpper(network)) {
							w.WriteHeader(400)
							return
						}
						if strings.Contains(string(b), "DeletePortMapping") {
							note(0)
						} else if strings.Contains(string(b), "<NewLeaseDuration>60") {
							note(60)
						}
					}))
					defer h.Close()
					g.description = h.URL
				} else {
					u, e := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
					if e != nil {
						t.Fatal(e)
					}
					defer u.Close()
					g.port = uint16(u.LocalAddr().(*net.UDPAddr).Port)
					go func() {
						for {
							var b [100]byte
							n, a, e := u.ReadFromUDP(b[:])
							if e != nil {
								return
							}
							be := binary.BigEndian
							b[1] |= 128
							if n == 60 {
								if network == "tcp" && b[36] != 6 || network == "udp" && b[36] != 17 {
									return
								}
								note(int(be.Uint32(b[4:])))
								clear(b[8:24])
								be.PutUint16(b[42:], 24567)
								copy(b[44:], net.IPv4(203, 0, 113, 7))
							} else if n == 2 {
								n = 12
								copy(b[8:], []byte{203, 0, 113, 7})
							} else {
								if network == "tcp" && b[1] != 130 || network == "udp" && b[1] != 129 {
									return
								}
								n = 16
								note(int(be.Uint32(b[8:])))
								copy(b[8:16], b[4:12])
								be.PutUint16(b[10:], 24567)
							}
							u.WriteToUDP(b[:n], a)
						}
					}()
				}
				check(t, g, network)
				lock.Lock()
				defer lock.Unlock()
				if fmt.Sprint(ops) != "[60 60 0]" {
					t.Fatal(ops)
				}
			})
		}
	}
}

func TestDetectGatewayBypassesSplitTUN(t *testing.T) {
	gw, err := detectGateway(func(dst net.IP) (*net.Interface, net.IP, net.IP, error) {
		if dst.Equal(net.IPv4(192, 0, 2, 1)) {
			// Split-TUN fake-IP proxy hijacks 128.0/1.
			return nil, net.IPv4(198, 18, 0, 1), net.IPv4(198, 18, 0, 1), nil
		}
		if dst.Equal(net.IPv4zero) {
			return nil, net.IPv4(10, 0, 0, 253), net.IPv4(10, 0, 4, 191), nil
		}
		return nil, nil, nil, io.EOF
	})
	if err != nil {
		t.Fatal(err)
	}
	if gw != netip.MustParseAddr("10.0.0.253") {
		t.Fatalf("got gateway %v, want 10.0.0.253", gw)
	}
}
