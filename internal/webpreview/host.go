package webpreview

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const chunkSize = 64 << 10
const assetChunkSize = 256 << 10
const maxUpload = 512 << 10

type Request struct {
	ID     string      `json:"id,omitempty"`
	URL    string      `json:"url,omitempty"`
	Method string      `json:"method,omitempty"`
	Header http.Header `json:"header,omitempty"`
	Data   []byte      `json:"data,omitempty"`
}
type Response struct {
	ID     string      `json:"id,omitempty"`
	Status int         `json:"status,omitempty"`
	Header http.Header `json:"header,omitempty"`
	Data   []byte      `json:"data,omitempty"`
	End    bool        `json:"end,omitempty"`
}

func token() string {
	var b [24]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

type stream struct {
	owner, origin   string
	socket          io.Writer
	life            context.Context
	cancel          context.CancelFunc
	parts           chan part
	idle            *time.Timer
	readMu, writeMu sync.Mutex
}
type part struct {
	data []byte
	err  error
}

type Host struct {
	life      context.Context
	mu        sync.Mutex
	shared    map[string]bool
	streams   map[string]*stream
	transport *http.Transport
}

func NewHost(life context.Context) *Host {
	dial := net.Dialer{Timeout: 4 * time.Second}
	h := &Host{life: life, shared: map[string]bool{}, streams: make(map[string]*stream), transport: &http.Transport{
		MaxIdleConns: 16, IdleConnTimeout: 30 * time.Second, ResponseHeaderTimeout: 12 * time.Second,
		MaxResponseHeaderBytes: 64 << 10, DisableCompression: true, TLSHandshakeTimeout: 5 * time.Second,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			// Pin localhost to numeric loopback on both families, including for HTTPS.
			if host == "localhost" {
				conn, err := dial.DialContext(ctx, "tcp4", net.JoinHostPort("127.0.0.1", port))
				if err == nil {
					return conn, nil
				}
				host = "::1"
			}
			if host != "::1" && host != "127.0.0.1" {
				return nil, errors.New("invalid preview host")
			}
			return dial.DialContext(ctx, network, net.JoinHostPort(host, port))
		},
	}}
	context.AfterFunc(life, func() { h.transport.CloseIdleConnections(); h.CloseStreams() })
	return h
}

// Share grants access to an individual origin even when automatic preview is off.
func (h *Host) Share(raw string, enable bool) error {
	u, err := Parse(raw)
	if err != nil {
		return err
	}
	origin := Origin(u)
	h.mu.Lock()
	defer h.mu.Unlock()
	if enable {
		if len(h.shared) >= 64 && !h.shared[origin] {
			return errors.New("共享端口数量已达上限")
		}
		h.shared[origin] = true
	} else {
		delete(h.shared, origin)
		for id, s := range h.streams {
			if s.origin == origin {
				delete(h.streams, id)
				s.idle.Stop()
				s.cancel()
			}
		}
	}
	return nil
}
func (h *Host) Shared() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	origins := make([]string, 0, len(h.shared))
	for origin := range h.shared {
		origins = append(origins, origin)
	}
	slices.Sort(origins)
	return origins
}

func (h *Host) CloseStreams() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, s := range h.streams {
		delete(h.streams, id)
		s.idle.Stop()
		s.cancel()
	}
}

func (h *Host) Call(ctx context.Context, owner, method string, p Request, automatic bool) (Response, error) {
	if method == "preview.request" {
		return h.request(ctx, owner, p, automatic)
	}
	h.mu.Lock()
	s := h.streams[p.ID]
	if s == nil || s.owner != owner {
		h.mu.Unlock()
		return Response{}, errors.New("网页连接已结束")
	}
	if !automatic && !h.shared[s.origin] {
		h.mu.Unlock()
		h.close(p.ID, s)
		return Response{}, errors.New("远程网页预览已关闭")
	}
	s.idle.Reset(45 * time.Second)
	h.mu.Unlock()
	switch method {
	case "preview.close":
		h.close(p.ID, s)
		return Response{}, nil
	case "preview.read":
		s.readMu.Lock()
		defer s.readMu.Unlock()
		timer := time.NewTimer(6 * time.Second)
		defer timer.Stop()
		select {
		case message, ok := <-s.parts:
			if s.life.Err() != nil {
				return Response{}, errors.New("网页连接已结束")
			}
			if !ok || message.err != nil {
				h.close(p.ID, s)
			}
			if message.err != nil && !errors.Is(message.err, io.EOF) {
				return Response{}, errors.New("读取网页连接失败")
			}
			return Response{Data: message.data, End: !ok || message.err != nil}, nil
		case <-timer.C:
			return Response{}, nil
		case <-ctx.Done():
			return Response{}, ctx.Err()
		}
	case "preview.write":
		if s.socket == nil || len(p.Data) > chunkSize {
			return Response{}, errors.New("无效的网页写入")
		}
		s.writeMu.Lock()
		defer s.writeMu.Unlock()
		writeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		stop := context.AfterFunc(writeCtx, s.cancel)
		defer stop()
		_, err := s.socket.Write(p.Data)
		return Response{}, err
	}
	return Response{}, errors.New("未知的网页操作")
}

func (h *Host) close(id string, s *stream) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.streams[id] == s {
		delete(h.streams, id)
		s.idle.Stop()
		s.cancel()
	}
}

func (h *Host) request(ctx context.Context, owner string, p Request, automatic bool) (Response, error) {
	u, err := Parse(p.URL)
	if err != nil {
		return Response{}, err
	}
	switch p.Method {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS":
	default:
		return Response{}, errors.New("不支持的 HTTP 方法")
	}
	if len(p.Data) > maxUpload {
		return Response{}, errors.New("网页请求体过大")
	}
	upgrade := p.Header.Get("Upgrade")
	if upgrade != "" && (!strings.EqualFold(upgrade, "websocket") || p.Method != "GET" || p.Header.Get("Sec-WebSocket-Key") == "") {
		return Response{}, errors.New("不支持的网页协议升级")
	}
	life, cancel := context.WithCancel(h.life)
	id := token()
	s := &stream{owner: owner, origin: Origin(u), parts: make(chan part, 1), life: life, cancel: cancel}
	h.mu.Lock()
	if !automatic && !h.shared[s.origin] {
		h.mu.Unlock()
		cancel()
		return Response{}, errors.New("此服务尚未在被控设备的端口面板中共享")
	}
	if len(h.streams) >= 40 {
		h.mu.Unlock()
		cancel()
		return Response{}, errors.New("网页连接繁忙")
	}
	s.idle = time.AfterFunc(45*time.Second, func() { h.close(id, s) })
	h.streams[id] = s
	h.mu.Unlock()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	req, err := http.NewRequestWithContext(life, p.Method, u.String(), bytes.NewReader(p.Data))
	if err != nil {
		h.close(id, s)
		return Response{}, err
	}
	if p.Header != nil {
		req.Header = p.Header.Clone()
	}
	resp, err := h.transport.RoundTrip(req)
	if err != nil {
		h.close(id, s)
		return Response{}, errors.New("无法连接被控端的网页服务")
	}
	// Only a negotiated WebSocket may expose a writable response body.
	if resp.StatusCode == 101 && (!strings.EqualFold(upgrade, "websocket") || !strings.EqualFold(resp.Header.Get("Upgrade"), "websocket")) {
		resp.Body.Close()
		h.close(id, s)
		return Response{}, errors.New("无效的网页协议升级")
	}
	if resp.StatusCode == http.StatusSwitchingProtocols {
		h.mu.Lock()
		s.socket, _ = resp.Body.(io.Writer)
		h.mu.Unlock()
	}
	stopBody := context.AfterFunc(life, func() { resp.Body.Close() })
	kind, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	go func() {
		defer stopBody()
		defer close(s.parts)
		defer resp.Body.Close()
		// Large static assets pay a network round trip on every preview.read.
		// Stream events and upgraded sockets still deliver each upstream read immediately.
		remaining := resp.ContentLength
		bulk := p.Method == "GET" && resp.StatusCode == http.StatusOK && remaining >= assetChunkSize &&
			(kind == "text/javascript" || kind == "application/javascript" || kind == "text/css")
		for {
			size := chunkSize
			if bulk {
				size = int(min(int64(assetChunkSize), remaining))
			}
			buf := make([]byte, size)
			var n int
			var err error
			if bulk {
				n, err = io.ReadFull(resp.Body, buf)
				remaining -= int64(n)
				if err == io.EOF && remaining > 0 {
					err = io.ErrUnexpectedEOF
				} else if remaining == 0 && err == nil {
					err = io.EOF
				}
			} else {
				n, err = resp.Body.Read(buf)
			}
			select {
			case s.parts <- part{buf[:n], err}:
			case <-life.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return Response{ID: id, Status: resp.StatusCode, Header: resp.Header}, nil
}
