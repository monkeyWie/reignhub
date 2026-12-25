package remote

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/monkeyWie/qent/packet"
	qroute "github.com/monkeyWie/qent/route"
	"github.com/monkeyWie/reignhub/internal/connectivity"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/device"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/relay"
	"github.com/monkeyWie/reignhub/internal/transport"
)

// RunHost reconnects the authenticated signal lease independently of existing
// authenticated direct data paths.
func RunHost(ctx context.Context, p Pairing, opts Options, d *control.Dispatcher) {
	RunHostObserved(ctx, p, opts, d, nil)
}
func RunHostObserved(ctx context.Context, p Pairing, opts Options, d *control.Dispatcher, status *HostStatus) {
	defer status.DisconnectAll()
	defer status.set("stopped", "后台连接已停止")
	delay := 3 * time.Second
	report := opts.HostSignal
	opts.HostSignal = func(online bool) {
		if online {
			delay = 3 * time.Second
		}
		if report != nil {
			report(online)
		}
	}
	for ctx.Err() == nil {
		status.set("connecting", "正在连接中继服务器")
		if err := serveHostObserved(ctx, p, opts, d, status); err != nil && ctx.Err() == nil {
			log.Printf("relay host: %v", err)
			status.set("error", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(connectivity.RetryJitter(delay)):
			delay = min(2*time.Minute, delay*2)
		}
	}
}
func serveHost(ctx context.Context, p Pairing, opts Options, d *control.Dispatcher) error {
	return serveHostObserved(ctx, p, opts, d, nil)
}
func serveHostObserved(ctx context.Context, p Pairing, opts Options, d *control.Dispatcher, status *HostStatus) error {
	ws, dataWS, welcome, err := dialService(ctx, p, "host", qroute.StageTimeout, opts)
	opts.status = status
	hostPeer, allowRelay := welcome.Peer, welcome.AllowRelay
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	if welcome.RoutePlan != nil && opts.HostRoutes != nil {
		opts.HostRoutes(*welcome.RoutePlan)
	}
	if opts.HostSignal != nil {
		opts.HostSignal(true)
		defer opts.HostSignal(false)
	}
	if dataWS != nil {
		defer dataWS.CloseNow()
	}
	if dataWS != nil {
		status.set("connected", "信令与备用中继已连接，等待控制端配对")
	} else if allowRelay {
		status.set("connected", "信令已连接，直连可用，备用中继在后台准备")
	} else {
		status.set("connected", "信令已连接，可尝试 P2P 直连；暂无可用中继")
	}
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	heartbeat := newSocketHeartbeat()
	if welcome.IdleSignal && opts.HasAccountPeers != nil {
		heartbeat.skipRenew = func() bool { return !opts.HasAccountPeers() }
	}
	go heartbeat.run(life, ws, true, opts.Progress)
	var replyRelay *relayLink
	if allowRelay {
		replyRelay = &relayLink{}
		replyRelay.socket.Store(dataWS)
		defer replyRelay.close()
		go replyRelay.run(life, p, "host", hostPeer, status)
	}
	peers := map[string]*wire{}
	defer func() {
		for _, w := range peers {
			if ctx.Err() == nil && w.hasDirectPath() {
				w.detachSignal(status)
			} else {
				w.close()
				status.remove(w.peer, w)
			}
		}
	}()
	for {
		_, raw, err := ws.Read(life)
		if err != nil {
			return err
		}
		heartbeat.received()
		var f relay.Frame
		if json.Unmarshal(raw, &f) != nil {
			continue
		}
		if f.Kind == "directory-changed" && f.Peer == "" {
			if opts.DirectoryChanged != nil {
				opts.DirectoryChanged()
			}
			continue
		}
		if f.Peer == "" {
			continue
		}
		if f.Kind == "account-removed" {
			if opts.AccountRemoved != nil {
				opts.AccountRemoved(f.Device, f.Peer)
			}
			continue
		}
		if f.Kind == "lease" && f.Peer == hostPeer {
			if f.AllowRelay != allowRelay && (welcome.IdleSignal || f.RoutePlan != nil) {
				return errors.New("host relay policy changed")
			}
			if f.RoutePlan != nil && opts.HostRoutes != nil {
				opts.HostRoutes(*f.RoutePlan)
			}
			continue
		}
		if f.Kind == "bye" {
			for id, w := range peers {
				if id != f.Peer && !strings.HasPrefix(id, f.Peer+"/") {
					continue
				}
				if w.hasDirectPath() {
					w.detachSignal(status)
				} else {
					w.close()
					delete(peers, id)
					status.remove(id, w)
				}
			}
			continue
		}
		if f.Kind == "lease" {
			for id, w := range peers {
				if id == f.Peer || strings.HasPrefix(id, f.Peer+"/") {
					w.grantMu.Lock()
					w.grant = f.Grant
					w.grantMu.Unlock()
				}
			}
			continue
		}
		if !packet.ValidChannel(f.Channel) {
			continue
		}
		if f.Channel != "" {
			f.Peer += "/" + f.Channel
		}
		w := peers[f.Peer]
		if w == nil {
			for id, old := range peers {
				if old.ctx.Err() != nil {
					delete(peers, id)
				}
			}
			if len(peers) >= 16 {
				continue
			}
			key := p.Key
			deviceID := f.Device
			if opts.ResolveKey != nil {
				var ok bool
				key, ok = opts.ResolveKey(deviceID)
				if !ok {
					continue
				}
			}
			mode := opts
			mode.channel = f.Channel
			mode.directOnly = f.Channel != ""
			peer, err := newHostPeer(ctx, ws, f.Peer, key, p.Host, deviceID, mode, d)
			if err != nil {
				continue
			}
			peer.device = deviceID
			peer.relayLink = replyRelay
			peer.grant = f.Grant
			w = peer
			if !status.reserve(f.Peer, w) {
				w.close()
				continue
			}
			peers[f.Peer] = w
		}
		if f.Grant != "" {
			w.grantMu.Lock()
			w.grant = f.Grant
			w.grantMu.Unlock()
		}
		w.receive(f)
	}
}

func newHostPeer(ctx context.Context, ws *websocket.Conn, peerID, key, hostID, deviceID string, opts Options, d *control.Dispatcher) (*wire, error) {
	var peer *wire
	var err error
	admission := newPeerAdmission(opts.status.admissionPool())
	terminalPacer := transport.NewTerminalPacer()
	replySlots := make(chan struct{}, 64)
	var reads hostReads
	sendReply := func(method, reqID string, encoded []byte) {
		select {
		case replySlots <- struct{}{}:
		default:
			return
		}
		go func() {
			defer func() { <-replySlots }()
			_ = peer.sendContext(transport.WithResponse(peer.ctx, method, reqID), reqID, encoded)
		}()
	}
	peer, err = newWire(ctx, ws, peerID, key, true, opts, func(data []byte) {
		if opts.ResolveKey != nil {
			if liveKey, ok := opts.ResolveKey(deviceID); !ok || liveKey != key {
				return
			}
		}
		var req control.Request
		if len(data) > 1<<20 || json.Unmarshal(data, &req) != nil || req.ID == "" {
			return
		}
		if err := peer.authorize(hostID, deviceID, req); err != nil {
			encoded, _ := json.Marshal(authorizationFailure(req.ID, err))
			sendReply(req.Method, req.ID, encoded)
			return
		}
		if req.Method == "peer.select" {
			var generation uint64
			response := control.Response{ID: req.ID, Sequence: 1, Result: json.RawMessage(`{}`)}
			if json.Unmarshal(req.Params, &generation) != nil || !opts.status.selectPath(peer, generation) {
				response.Error = "连接路径已被替换"
			}
			raw, _ := json.Marshal(response)
			sendReply(req.Method, req.ID, raw)
			return
		}
		if req.Method == control.CancelRead {
			reads.cancel(req.Cancel)
			return
		}
		// Agent work can outlive a fixed RPC budget. Cancel with the peer
		// instead; connection liveness is checked independently.
		callCtx, stop := context.WithCancel(peer.ctx)
		flowID := req.ID
		if req.Method == "attachment.read" {
			var ap struct{ ID string }
			if json.Unmarshal(req.Params, &ap) == nil && ap.ID != "" {
				flowID = "att:" + req.Provider + ":" + req.Session + ":" + ap.ID
			}
		}
		callCtx = transport.WithResponse(callCtx, req.Method, flowID)
		identity := ""
		if deviceID != "" {
			identity = hostID + "/" + deviceID
		}
		callCtx = control.WithRemoteIdentity(callCtx, identity)
		busy := func() {
			stop()
			encoded, _ := json.Marshal(control.Response{ID: req.ID, Sequence: 1, Code: "HOST_BUSY", Error: "设备读取繁忙，请稍后重试"})
			sendReply(req.Method, req.ID, encoded)
		}
		release, ok := admission.acquire(req, reads.hasWatch(req))
		if !ok {
			busy()
			return
		}
		read, ok := reads.add(req, stop)
		if !ok {
			release()
			busy()
			return
		}
		go func() {
			defer reads.remove(req.ID, read)
			defer release()
			defer stop()
			originalID := req.ID
			if deviceID != "" {
				req.ID = deviceID + "/" + req.ID
			}
			var partsSent uint32
			if req.Progress && req.Method == "transcript" {
				callCtx = provider.WithTranscriptObserver(callCtx, func(fragment provider.Transcript) error {
					if opts.ResolveKey != nil {
						if liveKey, ok := opts.ResolveKey(deviceID); !ok || liveKey != key {
							return errors.New("远控授权已过期")
						}
					}
					if err := peer.authorize(hostID, deviceID, req); err != nil {
						return err
					}
					raw, err := json.Marshal(fragment)
					if err != nil {
						return err
					}
					fragmentResponse := control.Response{ID: originalID, Partial: true, Result: raw, Sequence: partsSent + 1}
					encoded, err := json.Marshal(fragmentResponse)
					if err != nil {
						return err
					}
					if len(encoded) > 16<<20 {
						return errors.New("消息超过 16 MiB")
					}
					if err := peer.sendContext(callCtx, originalID, encoded); err != nil {
						return err
					}
					partsSent++
					return nil
				})
			}
			var result control.Response
			if req.Method == "peer.info" && opts.OnClientInfo != nil && opts.ResolveKey != nil {
				var info device.ClientInfo
				err := json.Unmarshal(req.Params, &info)
				if err == nil {
					err = opts.OnClientInfo(deviceID, info.Normalize())
				}
				if err != nil {
					result.Error = err.Error()
				} else {
					result.Result = json.RawMessage(`{}`)
				}
			} else {
				result = d.HandleRemote(callCtx, req)
			}
			if partsSent > 0 && result.Error == "" {
				var metadata provider.Transcript
				if json.Unmarshal(result.Result, &metadata) == nil {
					metadata.Turns = nil
					result.Result, _ = json.Marshal(metadata)
				}
			}
			result.ID = originalID
			if opts.ResolveKey != nil {
				if liveKey, ok := opts.ResolveKey(deviceID); !ok || liveKey != key {
					return
				}
			}
			if err := peer.authorize(hostID, deviceID, req); err != nil {
				result = authorizationFailure(originalID, err)
			}
			result.Sequence = partsSent + 1
			encoded, _ := json.Marshal(result)
			if len(encoded) > 16<<20 {
				encoded, _ = json.Marshal(control.Response{ID: originalID, Sequence: partsSent + 1, Error: "响应超过 16 MiB，请缩小查询范围"})
			}
			sendCtx := callCtx
			if read != nil && read.replaced.Load() && peer.ctx.Err() == nil {
				var stopReply context.CancelFunc
				sendCtx, stopReply = context.WithTimeout(peer.ctx, 2*time.Second)
				defer stopReply()
				sendCtx = transport.WithResponse(sendCtx, req.Method, flowID)
			}
			if req.Method == "terminal.read" && !terminalPacer.AllowNormal(time.Now(), len(encoded)) {
				sendCtx = transport.WithPriority(sendCtx, transport.Bulk)
			}
			_ = peer.sendContext(sendCtx, originalID, encoded)
		}()
	})
	return peer, err
}
