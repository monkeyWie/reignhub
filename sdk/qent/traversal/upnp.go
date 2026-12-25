package traversal

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

type service struct {
	Type    string `xml:"serviceType"`
	Control string `xml:"controlURL"`
}

func (g Gateway) location(ctx context.Context) (string, error) {
	if g.description != "" {
		return g.description, nil
	}
	var bind *net.UDPAddr
	if probe, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(g.Router, 1900))); err == nil {
		if ip := probe.LocalAddr().(*net.UDPAddr).IP.To4(); ip != nil {
			bind = &net.UDPAddr{IP: ip}
		}
		_ = probe.Close()
	}
	u, e := net.ListenUDP("udp4", bind)
	if e != nil && bind != nil {
		u, e = net.ListenUDP("udp4", nil)
	}
	if e != nil {
		return "", e
	}
	defer u.Close()
	stop := context.AfterFunc(ctx, func() { u.Close() })
	defer stop()
	u.SetDeadline(time.Now().Add(time.Second))
	dest := &net.UDPAddr{IP: net.IPv4(239, 255, 255, 250), Port: 1900}
	for _, st := range []string{
		"urn:schemas-upnp-org:device:InternetGatewayDevice:1",
		"urn:schemas-upnp-org:device:InternetGatewayDevice:2",
	} {
		req := "M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 1\r\nST: " + st + "\r\n\r\n"
		if _, e = u.WriteToUDP([]byte(req), dest); e != nil {
			return "", e
		}
	}
	var b [4096]byte
	for {
		n, src, e := u.ReadFromUDPAddrPort(b[:])
		if e != nil {
			return "", e
		}
		if src.Addr().Unmap() != g.Router {
			continue
		}
		res, e := http.ReadResponse(bufio.NewReader(bytes.NewReader(b[:n])), nil)
		if e == nil {
			res.Body.Close()
			if loc := res.Header.Get("Location"); loc != "" {
				return loc, nil
			}
		}
	}
}
func (g Gateway) igd(ctx context.Context, network string, port uint16) (func(context.Context, uint32, netip.AddrPort) (netip.AddrPort, error), error) {
	loc, e := g.location(ctx)
	if e != nil {
		return nil, e
	}
	u, e := url.Parse(loc)
	if e != nil {
		return nil, e
	}
	// An SSDP reply cannot redirect requests outside the selected router.
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return invalid }}
	fetch := func(ctx context.Context, uri *url.URL, action, body string) ([]byte, error) {
		if uri.Hostname() != g.Router.String() || uri.Scheme != "http" || uri.User != nil {
			return nil, invalid
		}
		method := "GET"
		if action != "" {
			method = "POST"
		}
		r, e := http.NewRequestWithContext(ctx, method, uri.String(), strings.NewReader(body))
		if e != nil {
			return nil, e
		}
		if action != "" {
			r.Header.Set("SOAPAction", `"`+action+`"`)
			r.Header.Set("Content-Type", "text/xml; charset=utf-8")
		}
		res, e := client.Do(r)
		if e != nil {
			return nil, e
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return nil, invalid
		}
		return io.ReadAll(io.LimitReader(res.Body, 256<<10))
	}
	desc, e := fetch(ctx, u, "", "")
	if e != nil {
		return nil, e
	}
	dec := xml.NewDecoder(bytes.NewReader(desc))
	var s service
	for {
		tok, e := dec.Token()
		if e != nil {
			return nil, e
		}
		if start, ok := tok.(xml.StartElement); ok && start.Name.Local == "service" {
			if e = dec.DecodeElement(&s, &start); e != nil {
				return nil, e
			}
			if s.Type == "urn:schemas-upnp-org:service:WANIPConnection:1" || s.Type == "urn:schemas-upnp-org:service:WANIPConnection:2" || s.Type == "urn:schemas-upnp-org:service:WANPPPConnection:1" {
				break
			}
			s = service{}
		}
	}
	ctrl, e := u.Parse(s.Control)
	if e != nil {
		return nil, e
	}
	call := func(ctx context.Context, method, args string) ([]byte, error) {
		body := fmt.Sprintf(`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:%s xmlns:u="%s">%s</u:%s></s:Body></s:Envelope>`, method, s.Type, args, method)
		return fetch(ctx, ctrl, s.Type+"#"+method, body)
	}
	raw, e := call(ctx, "GetExternalIPAddress", "")
	if e != nil {
		return nil, e
	}
	var result struct {
		IP string `xml:"Body>GetExternalIPAddressResponse>NewExternalIPAddress"`
	}
	if e = xml.Unmarshal(raw, &result); e != nil {
		return nil, e
	}
	ip, e := netip.ParseAddr(result.IP)
	if e != nil || !ip.IsGlobalUnicast() {
		return nil, invalid
	}
	c, e := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(g.Router, 1900)))
	if e != nil {
		return nil, e
	}
	local := c.LocalAddr().(*net.UDPAddr).IP.String()
	c.Close()
	base := fmt.Sprintf("<NewRemoteHost></NewRemoteHost><NewExternalPort>%d</NewExternalPort><NewProtocol>%s</NewProtocol>", port, strings.ToUpper(network))
	return func(ctx context.Context, ttl uint32, _ netip.AddrPort) (netip.AddrPort, error) {
		var err error
		if ttl == 0 {
			_, err = call(ctx, "DeletePortMapping", base)
		} else {
			args := fmt.Sprintf("<NewInternalPort>%d</NewInternalPort><NewInternalClient>%s</NewInternalClient><NewEnabled>1</NewEnabled><NewPortMappingDescription>Qent</NewPortMappingDescription><NewLeaseDuration>%d</NewLeaseDuration>", port, local, ttl)
			_, err = call(ctx, "AddPortMapping", base+args)
		}
		return netip.AddrPortFrom(ip, port), err
	}, nil
}
