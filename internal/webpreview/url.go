// Package webpreview carries device-scoped HTTP development previews.
package webpreview

import (
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// Parse recognizes literal loopback web links. Never resolve a message-supplied hostname.
func Parse(raw string) (*url.URL, error) {
	if strings.ContainsAny(raw, " \r\n\t\\") {
		return nil, errors.New("请输入本地网页服务地址")
	}
	if !strings.HasPrefix(strings.ToLower(raw), "http://") && !strings.HasPrefix(strings.ToLower(raw), "https://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 8192 || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("请输入本地网页服务地址")
	}
	host := strings.ToLower(u.Hostname())
	if host != "localhost" && host != "127.0.0.1" && host != "::1" {
		return nil, errors.New("仅支持 localhost 或回环地址")
	}
	port := u.Port()
	if port == "" {
		if strings.HasSuffix(u.Host, ":") {
			return nil, errors.New("无效端口")
		}
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return nil, errors.New("无效端口")
	}
	u.Host = net.JoinHostPort(host, strconv.Itoa(n))
	return u, nil
}

func Origin(u *url.URL) string { return u.Scheme + "://" + u.Host }
