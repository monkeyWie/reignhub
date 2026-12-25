package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/monkeyWie/reignhub/pkg/appdb"
	"log"
	"path/filepath"
	"sync"

	"github.com/monkeyWie/reignhub/internal/agents"
	"github.com/monkeyWie/reignhub/internal/assets"
	"github.com/monkeyWie/reignhub/internal/codex"
	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/device"
	"github.com/monkeyWie/reignhub/internal/events"
	"github.com/monkeyWie/reignhub/internal/host"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/store"
	"github.com/monkeyWie/reignhub/internal/syncstate"
	"github.com/monkeyWie/reignhub/internal/terminal"
	"github.com/monkeyWie/reignhub/internal/webpreview"
)

// Embedded runs the host in the caller's process. Calls go straight to the
// dispatcher; there is no helper executable or local HTTP control listener.
type Embedded struct {
	Dispatcher *control.Dispatcher
	Directory  *syncstate.Index
	ctx        context.Context
	cancel     context.CancelFunc
	done       chan struct{}
	db         *store.DB
	closers    []func() error
	calls      sync.RWMutex
	closed     bool
	closeOnce  sync.Once
	closeErr   error
}

func StartEmbedded(ctx context.Context, c config.Config, factories ...terminal.Factory) (*Embedded, error) {
	key, err := config.AccessKey(c.DataDir)
	if err != nil {
		return nil, err
	}
	agents.PrepareLoginPath(ctx)
	attachments := assets.NewInDatabase(filepath.Join(c.DataDir, "attachments"), appdb.Path(c.DataDir))
	backend := codex.New(c, key, events.New(), attachments)
	providers := map[string]provider.Provider{"codex-app": backend}
	closers := []func() error{backend.Close}
	for id, def := range agents.Catalog(c.Agents) {
		if err := agents.Validate(id, def); err != nil {
			log.Printf("Agent %s: %v", id, err)
			continue
		}
		p := agents.New(ctx, id, def, c.DataDir, attachments)
		agents.UseZCodeLogin(p)
		providers[id] = p
		closers = append(closers, p.Close)
	}
	var factory terminal.Factory
	if len(factories) > 0 {
		factory = factories[0]
	}
	r, err := startEmbeddedWithTerminals(ctx, c, providers, factory, attachments)
	if err != nil {
		for _, close := range closers {
			_ = close()
		}
		return nil, err
	}
	r.closers = append(r.closers, closers...)
	return r, nil
}

func startEmbedded(ctx context.Context, c config.Config, providers map[string]provider.Provider, stores ...*assets.Store) (*Embedded, error) {
	return startEmbeddedWithTerminals(ctx, c, providers, nil, stores...)
}
func startEmbeddedWithTerminals(ctx context.Context, c config.Config, providers map[string]provider.Provider, factory terminal.Factory, stores ...*assets.Store) (*Embedded, error) {
	db, err := store.Open(appdb.Path(c.DataDir))
	if err != nil {
		return nil, err
	}
	life, cancel := context.WithCancel(ctx)
	attachments := assets.NewInDatabase(filepath.Join(c.DataDir, "attachments"), appdb.Path(c.DataDir))
	if len(stores) > 0 {
		attachments = stores[0]
	}
	d := &control.Dispatcher{Providers: providers, Execute: db.Execute, Assets: attachments, Preview: webpreview.NewHost(life)}
	index := &syncstate.Index{DB: db, Epoch: device.Random()[:16]}
	d.Directory = index
	d.Sync = func(ctx context.Context, p provider.Provider, req control.Request) (any, error) {
		return index.Sync(ctx, p, req.Provider, req.Epoch, req.After)
	}
	manager := host.New(c, d, ICE)
	d.SetQuotaStore(db)
	d.Local = manager.Local
	d.Network = manager.Network
	r := &Embedded{Dispatcher: d, Directory: index, ctx: life, cancel: cancel, done: make(chan struct{}), db: db}
	if factory != nil {
		d.Terminals = terminal.New(life, factory)
		r.closers = append(r.closers, d.Terminals.Close)
	}
	go func() {
		defer close(r.done)
		var workers sync.WaitGroup
		workers.Go(func() { d.RunQuota(life) })
		manager.Run(life)
		workers.Wait()
	}()
	return r, nil
}

func (r *Embedded) HostFeatures() control.HostFeatures { return r.Dispatcher.HostFeatures() }

func (r *Embedded) Call(ctx context.Context, req control.Request, out any) error {
	r.calls.RLock()
	defer r.calls.RUnlock()
	if r.closed || r.ctx.Err() != nil {
		return fmt.Errorf("ReignHub 已退出")
	}
	callCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	defer stop()
	defer cancel()
	if req.ID == "" {
		req.ID = "local/" + device.Random()
	}
	response := r.Dispatcher.HandleRequest(callCtx, req)
	if response.Error != "" {
		return &control.ResponseError{Code: response.Code, Message: response.Error}
	}
	if out != nil {
		return json.Unmarshal(response.Result, out)
	}
	return nil
}

func (r *Embedded) Path() string { return "In-process" }

func (r *Embedded) Close() error {
	r.closeOnce.Do(func() {
		r.cancel()
		r.calls.Lock()
		defer r.calls.Unlock()
		r.closed = true
		<-r.done
		for _, close := range r.closers {
			r.closeErr = errors.Join(r.closeErr, close())
		}
		r.closeErr = errors.Join(r.closeErr, r.db.Close())
	})
	return r.closeErr
}
