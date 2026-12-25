// Package webapi adapts the unchanged Agent Hub protocol to browser storage.
package webapi

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	qroute "github.com/monkeyWie/qent/route"
	"github.com/monkeyWie/reignhub/clients/nsgo/browserclient"
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/connectivity"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/device"
	"github.com/monkeyWie/reignhub/internal/relay"
	"github.com/monkeyWie/reignhub/pkg/composerdraft"
	"github.com/monkeyWie/reignhub/pkg/persistence"
)

type Storage interface {
	persistence.HistoryDAO
	persistence.DirectoryDAO
	persistence.ReadDAO
	composerdraft.DAO
	Download(context.Context, string, string, Object) (any, error)
	LoadIdentity(context.Context, string) (Object, error)
	SaveIdentity(context.Context, string, Object) error
	Environments() ([]Object, error)
	SaveEnvironment(context.Context, Object) error
	Route(context.Context, string) (string, error)
	Get(string) (any, error)
	Put(string, any) error
	Delete(string) error
	Keys() ([]string, error)
}
type API struct {
	store                      Storage
	mu, edit, identity, assets sync.Mutex
	clients                    map[string]*browserclient.Client
	busy                       map[string]context.CancelFunc
	generation                 map[string]int
	closed                     bool
}

func New(s Storage) *API {
	return &API{store: s, clients: map[string]*browserclient.Client{}, busy: map[string]context.CancelFunc{}, generation: map[string]int{}}
}
func (*API) CanHost() bool { return false }
func (a *API) Close() {
	a.mu.Lock()
	a.closed = true
	cs := a.clients
	a.clients = map[string]*browserclient.Client{}
	for id, stop := range a.busy {
		stop()
		a.generation[id]++
	}
	a.mu.Unlock()
	for _, c := range cs {
		c.Close()
	}
}
func (a *API) saved() ([]Object, error) { return a.store.Environments() }
func (a *API) list() (any, error) {
	v, e := a.saved()
	if e != nil {
		return nil, e
	}
	out := []Object{}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, d := range v {
		r := clone(d)
		delete(r, "key")
		delete(r, "routes")
		var routes relay.Routes
		if raw, err := json.Marshal(d["routes"]); err == nil && json.Unmarshal(raw, &routes) == nil {
			r["relayNodes"] = routes.DiagnosticNodes(nil)
		}
		c := a.clients[str(d, "id")]
		r["path"] = locales.Current().NetworkOffline()
		r["connected"] = false
		if c != nil {
			r["path"] = c.Path()
			r["connected"] = c.Connected()
			features := c.HostFeatures()
			r["terminal"], r["terminalProfiles"], r["delegationEnabled"] = features.Terminal, features.TerminalProfiles, features.Delegation
			r["network"] = c.Metrics()
		}
		r["accountLinked"] = str(d, "accountBinding") != ""
		// Browser environments are first persisted after the peer handshake.
		r["hasConnected"] = true
		r["autoReconnect"] = d["reconnectDisabled"] != true && str(d, "key") != "" && (num(d, "expires") == 0 || num(d, "expires") > time.Now().Unix())
		out = append(out, r)
	}
	return out, nil
}
func (a *API) loadIdentity(ctx context.Context, service, name string) (Object, error) {
	a.identity.Lock()
	defer a.identity.Unlock()
	if info := device.ClientInfoFrom(ctx); info.Name != "" {
		name = info.Name
	}
	v, e := a.store.LoadIdentity(ctx, service)
	if e != nil {
		return nil, e
	}
	if v != nil {
		i := clone(obj(v))
		if name != "" && name != str(i, "name") {
			_, e = post(ctx, service, str(i, "token"), "/p2p/v1/devices/profile", Object{"name": name})
			device.ReportService(ctx, e)
			if e != nil {
				return nil, e
			}
			i["name"] = name
		}
		var previous device.ClientInfo
		raw, _ := json.Marshal(i["info"])
		_ = json.Unmarshal(raw, &previous)
		info := device.CurrentClientInfo(ctx, previous)
		info.Name = str(i, "name")
		if info != previous {
			i["info"] = info
			if e = a.store.SaveIdentity(ctx, service, i); e != nil {
				return nil, e
			}
		}
		return i, nil
	}
	k, e := ecdh.X25519().GenerateKey(rand.Reader)
	if e != nil {
		return nil, e
	}
	pub := hex.EncodeToString(k.PublicKey().Bytes())
	r, e := post(ctx, service, "", "/p2p/v1/devices/register", Object{"name": name, "public": pub, "isHost": false})
	device.ReportService(ctx, e)
	if e != nil {
		return nil, e
	}
	r["info"] = device.CurrentClientInfo(ctx, device.ClientInfo{Name: name})
	r["private"] = hex.EncodeToString(k.Bytes())
	r["public"] = pub
	e = a.store.SaveIdentity(ctx, service, r)
	return r, e
}
func (a *API) current(id string, g int) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !a.closed && a.generation[id] == g
}
func (a *API) connect(ctx context.Context, p Object) (any, error) {
	l := locales.Current()
	service := strings.TrimRight(str(p, "service"), "/")
	name := str(p, "name")
	if name == "" && p["reconnectOnly"] != true {
		name = l.WebBrowserClientName()
	}
	qroute.Report(ctx, "service", l.ConnStepService(), qroute.StageTimeout)
	var i Object
	var e error
	if p["reconnectOnly"] == true {
		i, e = a.store.LoadIdentity(ctx, service)
	}
	if e == nil && i == nil {
		i, e = a.loadIdentity(ctx, service, name)
	}
	if e != nil {
		return nil, e
	}
	token := str(i, "token")
	qroute.Note(ctx, "service", "service", l.WebIdentityVerified(), service, "success")
	var r Object
	cached := obj(p["cached"])
	saved, e := a.saved()
	if e != nil {
		return nil, e
	}
	if len(cached) > 0 {
		r = Object{"online": true, "device": Object{"id": cached["host"], "public": cached["public"], "name": cached["name"], "connectionId": cached["connectionId"]}}
	} else {
		qroute.Report(ctx, "lookup", l.WebLookingUpHost(), device.ResolveTimeout)
		accountAccess := true
		code := strings.NewReplacer(" ", "", "-", "").Replace(str(p, "code"))
		for _, v := range saved {
			if p["accountOnly"] != true && str(v, "service") == service && str(v, "connectionId") == code && str(v, "accountBinding") == "" && str(v, "key") != "" && (num(v, "expires") == 0 || num(v, "expires") > time.Now().Unix()) {
				accountAccess = false
				break
			}
		}
		e = device.Resolve(ctx, service, token, str(p, "code"), accountAccess, &r)
		device.ReportLookup(ctx, e, r["online"] == true)
		if e != nil {
			return nil, e
		}
	}
	d := obj(r["device"])
	if r["online"] == false {
		return nil, errors.New(l.WebHostOfflineError())
	}
	qroute.Note(ctx, "lookup", "lookup", l.WebHostFound(), str(d, "name"), "success")
	id, e := a.store.Route(ctx, service+"|"+str(d, "id"))
	if e != nil {
		return nil, e
	}
	if str(d, "id") == "" || str(d, "public") == "" {
		return nil, errors.New(l.WebInvalidDeviceInfo())
	}
	a.mu.Lock()
	if a.closed || a.busy[id] != nil {
		a.mu.Unlock()
		return nil, errors.New(l.WebAlreadyConnecting())
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	a.busy[id] = stop
	a.generation[id]++
	g := a.generation[id]
	a.mu.Unlock()
	defer func() { a.mu.Lock(); delete(a.busy, id); a.mu.Unlock() }()
	if str(p, "public") != "" && p["public"] != d["public"] {
		return nil, errors.New(l.WebQRKeyMismatch())
	}
	s := Object{}
	for _, v := range saved {
		if v["id"] == id {
			s = clone(v)
			break
		}
	}
	expired := num(s, "expires") > 0 && num(s, "expires") <= time.Now().Unix()
	if p["reconnectOnly"] == true && (s["reconnectDisabled"] == true || str(s, "key") == "" || expired) {
		return nil, errors.New(l.WebAutoReconnectStopped())
	}
	if str(s, "public") != "" && s["public"] != d["public"] {
		return nil, errors.New(l.WebDeviceIdentityChanged())
	}
	if p["accountOnly"] == true && (str(r, "accountBinding") == "" || p["automatic"] == true && s["reconnectDisabled"] == true) {
		return nil, errors.New(l.WebAccountAccessUnavailable())
	}
	if binding := str(r, "accountBinding"); binding != "" {
		key, err := device.AccountKey(str(i, "private"), str(d, "public"), binding)
		if err != nil {
			return nil, err
		}
		if err = device.WaitAccountHost(ctx, service, token, binding); err != nil {
			return nil, err
		}
		if key != str(s, "key") {
			s = Object{"id": id, "service": service, "host": d["id"], "connectionId": d["connectionId"], "public": d["public"], "name": d["name"], "key": key, "accountBinding": binding}
			expired = false
		}
	} else if len(cached) == 0 && str(s, "accountBinding") != "" {
		if p["reconnectOnly"] == true {
			return nil, errors.New(l.WebAccountDeviceRemoved())
		}
		delete(s, "key")
	}
	if str(s, "key") == "" || expired {
		qroute.Report(ctx, "authorize", l.WebWaitingApproval(), qroute.StageTimeout)
		request := randomHex(16)
		envelope, e := seal(i, str(d, "public"), "reignhub/pair/request/"+request, Object{"password": p["password"], "info": i["info"]})
		if e != nil {
			return nil, e
		}
		if _, e = post(ctx, service, token, "/p2p/v1/pairings/request", Object{"id": request, "host": d["id"], "envelope": envelope}); e != nil {
			return nil, e
		}
		message := l.WebApproveOnHostPrompt()
		if p["password"] != "" && p["password"] != nil {
			message = l.WebVerifyingPasswordPrompt()
		}
		qroute.Report(ctx, "approval", message, connectivity.ApprovalTimeout)
		approvalCtx, stopApproval := context.WithTimeout(ctx, connectivity.ApprovalTimeout)
		defer stopApproval()
		var result Object
		for approvalCtx.Err() == nil {
			if !a.current(id, g) {
				return nil, errors.New(l.WebConnectionCancelled())
			}
			result, e = post(approvalCtx, service, token, "/p2p/v1/pairings/result", Object{"id": request})
			if e != nil {
				return nil, e
			}
			if result["state"] == "denied" {
				return nil, errors.New(l.WebHostDeniedOrBadPassword())
			}
			if result["state"] == "approved" {
				break
			}
			select {
			case <-approvalCtx.Done():
				return nil, wrapError(l.WebApprovalTimedOutOrCancelled(approvalCtx.Err().Error()), approvalCtx.Err())
			case <-time.After(time.Second):
			}
		}
		if result["state"] != "approved" {
			return nil, errors.New(l.WebApprovalTimedOut())
		}
		reply, e := openEnvelope(i, str(d, "public"), "reignhub/pair/reply/"+request, str(result, "reply"))
		if e != nil {
			return nil, e
		}
		if reply["host"] != d["id"] || reply["public"] != d["public"] {
			return nil, errors.New(l.WebInvalidHostGrant())
		}
		s = Object{"id": id, "service": service, "connectionId": d["connectionId"], "name": d["name"], "host": d["id"], "public": d["public"], "key": reply["key"], "expires": reply["expires"]}
	}
	qroute.Note(ctx, "authorize", "authorize", l.WebAuthorizationReady(), "", "success")
	deviceID, hostID := str(i, "id"), str(d, "id")
	var routes relay.Routes
	raw, _ := json.Marshal(s["routes"])
	_ = json.Unmarshal(raw, &routes)
	// A fresh enrollment can arrive on either side of the first verified RPC.
	// Serialize it with publication, disconnect and forgetting this environment.
	published := false
	saveRoutes := func(refresh context.Context, fresh relay.Routes) error {
		a.edit.Lock()
		defer a.edit.Unlock()
		if !a.current(id, g) || refresh.Err() != nil {
			return context.Canceled
		}
		s["routes"] = fresh
		s["independentRoutes"] = fresh.Node != nil && fresh.Node.WSS != "" && fresh.Node.Device == deviceID && fresh.Node.Host == hostID && fresh.Node.Role == "client"
		if published {
			return a.store.SaveEnvironment(refresh, s)
		}
		return nil
	}
	fetch := func(refresh context.Context) (relay.Routes, error) {
		result, err := post(refresh, service, token, "/p2p/v1/routes", Object{"host": hostID})
		var fresh relay.Routes
		if err != nil {
			return fresh, err
		}
		encoded, err := json.Marshal(result)
		if err == nil {
			err = json.Unmarshal(encoded, &fresh)
		}
		if err != nil {
			return fresh, err
		}
		return fresh, nil
	}
	c, relayOnly, e := connectivity.DialRoutes(ctx, p["relayOnly"] == true, func(ctx context.Context, relayOnly bool) (*browserclient.Client, error) {
		pairing := browserclient.Pairing{Relay: strings.Replace(service, "http", "ws", 1), Host: hostID, Key: str(s, "key"), Token: token, RelayOnly: relayOnly}
		pairing.SaveRoutes = saveRoutes
		if !pairing.RelayOnly {
			entry, _ := a.store.Get("network:" + service)
			policy := obj(obj(entry)["policy"])
			pairing.ICE = browserclient.STUN(policy)
			if !connectivity.SkipService(ctx) && num(obj(entry), "at") < time.Now().Add(-6*time.Hour).Unix() {
				ready := make(chan struct{})
				var refreshed []string
				// Start discovery alongside dialing. A cold ICE attempt waits briefly for
				// local STUN settings; independent relay connections never wait for HTTP.
				go func() {
					defer close(ready)
					next, err := post(ctx, service, "", "/p2p/v1/config", Object{})
					if err == nil {
						refreshed = browserclient.STUN(next)
						_ = a.store.Put("network:"+service, Object{"policy": next, "at": time.Now().Unix()})
					}
				}()
				fallback := pairing.ICE
				pairing.ICEServers = func(setup context.Context) []string {
					timer := time.NewTimer(time.Second)
					defer timer.Stop()
					select {
					case <-ready:
						if refreshed != nil {
							return refreshed
						}
					case <-timer.C:
					case <-setup.Done():
					}
					return fallback
				}
			}
		}
		return browserclient.ConnectRoutes(ctx, pairing, deviceID, routes, fetch)
	}, (*browserclient.Client).Close)
	if e != nil {
		return nil, e
	}
	a.edit.Lock()
	if !a.current(id, g) {
		a.edit.Unlock()
		c.Close()
		return nil, errors.New(l.WebConnectionCancelled())
	}
	if platform := device.NormalizePlatform(c.HostFeatures().Platform); platform != "" {
		s["platform"] = platform
	}
	s["name"], s["connectionId"] = d["name"], d["connectionId"]
	s["relayOnly"] = relayOnly
	s["reconnectDisabled"] = false
	e = a.store.SaveEnvironment(ctx, s)
	published = e == nil
	if e != nil {
		a.edit.Unlock()
		c.Close()
		return nil, e
	}
	a.mu.Lock()
	old := a.clients[id]
	a.clients[id] = c
	a.mu.Unlock()
	a.edit.Unlock()
	if old != nil {
		old.Close()
	}
	if info := device.ClientInfoFrom(ctx); info.Name != "" {
		publishClientInfo(c, info)
	} else {
		publishClientInfo(c, i["info"])
	}
	return a.list()
}
func (a *API) client(id string) *browserclient.Client {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.clients[id]
}
func (a *API) Call(ctx context.Context, method string, p Object, target string, command Object) (any, error) {
	if strings.HasPrefix(method, "client.account.") {
		service := strings.TrimRight(str(p, "service"), "/")
		i, err := a.loadIdentity(ctx, service, str(p, "name"))
		if err != nil {
			return nil, err
		}
		result, err := device.AccountAction(ctx, service, str(i, "token"), strings.TrimPrefix(method, "client.account."), device.AccountRequest{ID: str(p, "id")})
		if err == nil && method == "client.account.status" {
			return device.AccountDirectory(ctx, result, service, "", a.store.Route)
		}
		return result, err
	}
	switch method {
	case "client.list":
		return a.list()
	case "client.checkConnection":
		if c := a.client(target); c != nil {
			c.CheckPaths()
		}
		return nil, nil
	case "client.cached":
		return a.cached(target, command)
	case "client.draft.get", "client.draft.put":
		return composerdraft.Dispatch(ctx, a.store, method, target, p)
	case "client.snapshot":
		if target == "" || str(p, "provider") == "" || str(p, "session") == "" || p["transcript"] == nil {
			return nil, errors.New("invalid local transcript snapshot")
		}
		return nil, a.ApplyHistory(ctx, persistence.Session{Env: target, Provider: str(p, "provider"), ID: str(p, "session")}, persistence.Diff("", nil, obj(p["transcript"])))
	case "client.waitOnline", "client.presence":
		saved, err := a.saved()
		if err != nil {
			return nil, err
		}
		targets := []device.PresenceTarget{}
		ids := map[string]bool{}
		switch values := p["ids"].(type) {
		case []string:
			for _, id := range values {
				ids[id] = true
			}
		case []any:
			for _, v := range values {
				if id, ok := v.(string); ok {
					ids[id] = true
				}
			}
		}
		for _, s := range saved {
			if len(ids) > 0 && !ids[str(s, "id")] {
				continue
			}
			identity, _ := a.store.LoadIdentity(ctx, str(s, "service"))
			targets = append(targets, device.PresenceTarget{ID: str(s, "id"), Service: str(s, "service"), Host: str(s, "host"), Token: str(obj(identity), "token")})
		}
		if method == "client.waitOnline" {
			for _, target := range targets {
				if target.ID == str(p, "id") {
					return nil, device.WaitOnline(ctx, target)
				}
			}
			return nil, errors.New(locales.Current().WebPairingMissing())
		}
		out := []Object{}
		for _, status := range device.Presence(ctx, targets) {
			item := Object{"id": status.ID, "host": status.Host, "name": status.Name, "checkedAt": status.CheckedAt, "serviceCheckedAt": status.ServiceCheckedAt, "serviceState": status.ServiceState, "online": nil}
			if status.Online != nil {
				item["online"] = *status.Online
			}
			out = append(out, item)
		}
		return out, ctx.Err()
	case "client.accountConnect":
		return a.connect(ctx, Object{"service": p["service"], "code": p["code"], "public": p["public"], "name": p["name"], "accountOnly": true, "automatic": p["automatic"]})
	case "client.connect":
		return a.connect(ctx, p)
	case "client.reconnect":
		l := locales.Current()
		v, e := a.saved()
		if e != nil {
			return nil, e
		}
		for _, s := range v {
			if s["id"] == p["id"] {
				service := s["service"]
				if str(p, "service") != "" {
					service = p["service"]
				}
				if s["reconnectDisabled"] == true || str(s, "key") == "" || (num(s, "expires") > 0 && num(s, "expires") <= time.Now().Unix()) {
					return nil, errors.New(l.WebAutoReconnectStopped())
				}
				old := a.client(str(s, "id"))
				savedMode := s["relayOnly"] == true
				if old != nil && connectivity.RequestedRelayOnly(ctx, savedMode) == savedMode {
					qroute.Report(ctx, "resume", l.WebResumingConnection(), qroute.StageTimeout)
					probe, stop := context.WithTimeout(ctx, qroute.ResumeTimeout)
					err := old.Resume(probe)
					stop()
					if err == nil && connectivity.RequestedRelayOnly(ctx, savedMode) == savedMode {
						info := device.ClientInfoFrom(ctx)
						if info.Name != "" {
							publishClientInfo(old, info)
						}
						return a.list()
					}
					if ctx.Err() != nil {
						return nil, ctx.Err()
					}
				}
				if old != nil {
					old.Close()
				}
				params := Object{"service": service, "code": s["connectionId"], "public": s["public"], "relayOnly": s["relayOnly"], "reconnectOnly": true, "cached": s}
				qroute.Report(ctx, "resume", l.WebReusingPairing(), qroute.StageTimeout)
				return a.connect(ctx, params)
			}
		}
		return nil, errors.New(l.WebPairingMissing())
	case "client.disconnect", "client.forget":
		l := locales.Current()
		id := str(p, "id")
		if id == "" || id == control.LocalTarget {
			return nil, errors.New(l.WebSelectRemoteDevice())
		}
		a.edit.Lock()
		a.mu.Lock()
		c := a.clients[id]
		if p["disconnectedOnly"] == true && (a.busy[id] != nil || c != nil && c.Connected()) {
			a.mu.Unlock()
			a.edit.Unlock()
			return nil, errors.New(l.WebDeviceBusyRefresh())
		}
		a.generation[id]++
		if stop := a.busy[id]; stop != nil {
			stop()
		}
		delete(a.clients, id)
		a.mu.Unlock()
		if c != nil {
			c.Close()
		}
		var e error
		if method == "client.forget" {
			e = a.store.ForgetHistory(ctx, id)
		} else {
			var v []Object
			v, e = a.saved()
			if e == nil {
				for _, d := range v {
					if d["id"] == id {
						d["reconnectDisabled"] = true
						e = a.store.SaveEnvironment(ctx, d)
						break
					}
				}
			}
		}

		a.edit.Unlock()
		if e != nil {
			return nil, e
		}
		if method == "client.forget" {

			_, e = a.Call(ctx, "client.assetCache.clear", nil, id, nil)
			if e != nil {
				return nil, e
			}

		}
		return nil, nil
	case "client.call":
		kind := persistence.ReadKind(str(command, "method"))
		scope := persistence.Session{Env: target, Provider: str(command, "provider"), ID: str(command, "session")}
		projectModels := kind == persistence.ModelList && scope.ID == "" && str(obj(command["options"]), "cwd") != ""
		read := false
		switch str(command, "method") {
		case "providers", "sessions", "models", "transcript", "approvals":
			read = true
		}
		c := a.client(target)
		if c == nil || !c.Connected() {
			if !projectModels && read && command["fresh"] != true {
				if str(command, "method") == "transcript" && str(command, "cursor") == "" {
					v, e := a.cached(target, command)
					if e != nil || v != nil {
						return v, e
					}
				}
				if str(command, "method") == "sessions" && str(command, "cursor") == "" {
					rows, e := a.store.ListSessions(ctx, persistence.DirectoryKey{Env: target, Provider: str(command, "provider")})
					if e != nil {
						return nil, e
					}
					if len(rows) > 0 {
						return Object{"sessions": rows}, nil
					}
				}
				v, e := a.store.LoadList(ctx, scope, kind)
				if e != nil || v != nil {
					return v, e
				}
			}
			return nil, errors.New(locales.Current().WebDeviceOfflineReconnect())
		}
		v, e := c.Call(ctx, command)
		if e == nil {
			persistence.CacheCreatedSession(ctx, a.store, persistence.DirectoryKey{Env: target, Provider: str(command, "provider")}, str(command, "method"), v)
		}
		if e == nil && str(command, "method") == "sessions" {
			e = a.store.WriteDirectory(ctx, persistence.DirectoryKey{Env: target, Provider: str(command, "provider")}, persistence.DirectoryHead{}, persistence.DirectoryBatch{Preview: true, Upserts: arr(obj(v)["sessions"])})
		} else if e == nil && !projectModels && kind.Table() != "" {
			e = a.store.SaveList(ctx, scope, kind, arr(v))
		}
		return v, e
	case "client.sync":
		k := persistence.DirectoryKey{Env: target, Provider: str(p, "provider")}
		old, e := a.store.DirectoryPosition(ctx, k)
		if e != nil {
			return nil, e
		}
		c := a.client(target)
		if c == nil || !c.Connected() {
			return nil, errors.New(locales.Current().WebDeviceOfflineCached())
		}
		v, e := c.Call(ctx, Object{"method": "sync", "provider": k.Provider, "epoch": old.Epoch, "after": old.Cursor})
		if e != nil {
			return nil, e
		}
		d := obj(v)
		batch := persistence.DirectoryBatch{Reset: d["reset"] == true, Head: persistence.DirectoryHead{Epoch: str(d, "epoch"), Cursor: num(d, "cursor")}, Upserts: arr(d["items"])}
		for _, change := range arr(d["changes"]) {
			if change["deleted"] == true {
				batch.Changes = append(batch.Changes, persistence.DirectoryChange{ID: str(change, "id")})
			} else {
				batch.Changes = append(batch.Changes, persistence.DirectoryChange{ID: str(change, "id"), Value: obj(change["value"])})
			}
		}
		if e = a.store.WriteDirectory(ctx, k, old, batch.Coalesced()); e != nil {
			return nil, e
		}
		return a.store.ListSessions(ctx, k)
	case "client.assetCache.get", "client.assetCache.put", "client.assetCache.clear", "client.assetCache.removePrefix", "client.assetCache.stats":
		return a.store.Download(ctx, method, target, p)
	default:
		return nil, errors.New(locales.Current().WebRemoteOnlyError())
	}
}

type wrappedError struct {
	msg string
	err error
}

func (e wrappedError) Error() string { return e.msg }
func (e wrappedError) Unwrap() error { return e.err }

func wrapError(msg string, err error) error { return wrappedError{msg: msg, err: err} }
func publishClientInfo(c *browserclient.Client, info any) {
	if info == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = c.Call(ctx, Object{"method": "peer.info", "params": info})
	}()
}

func (a *API) ApplyHistory(ctx context.Context, k persistence.Session, p persistence.HistoryPatch) error {
	return a.store.ApplyHistory(ctx, k, p)
}
func (a *API) ReadPage(ctx context.Context, k persistence.Session, q persistence.PageQuery) (persistence.HistoryPage, error) {
	return a.store.ReadPage(ctx, k, q)
}

func (a *API) Navigation(ctx context.Context, k persistence.Session) ([]persistence.Landmark, error) {
	if dao, ok := a.store.(persistence.NavigationDAO); ok {
		return dao.Navigation(ctx, k)
	}
	return nil, nil
}

func (a *API) IndexPrompts(ctx context.Context, k persistence.Session, ids []string) error {
	if dao, ok := a.store.(persistence.PromptIndexer); ok {
		return dao.IndexPrompts(ctx, k, ids)
	}
	return nil
}

func (a *API) SearchPrompts(ctx context.Context, q persistence.PromptQuery) ([]persistence.PromptHit, error) {
	if dao, ok := a.store.(persistence.PromptSearcher); ok {
		return dao.SearchPrompts(ctx, q)
	}
	return nil, nil
}
