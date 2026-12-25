package hubui

import (
	"context"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/pkg/persistence"

	"github.com/nsgo-dev/nsgo/core"
)

type workspaceCache struct{ providers, sessions []Object }

func (s *State) rememberSession() {
	if s.hasSessionError() {
		s.error, s.failure = "", nil
	}
	if s.cancelPageRead != nil {
		s.cancelPageRead()
		s.cancelPageRead = nil
	}
	s.persistSnapshot()
	s.confirmedRowKeys = nil
	s.landmarks = nil
	s.landmarksKey = ""
	s.landmarksVersion++
	s.historyPrefix = historyPrefix{}
	s.openingRow = historyRowID{}
	s.livePage = nil
	s.reading = nil
	s.readingPages = nil
	s.readingOverlap = nil
	s.resetImages()
	if s.selected == nil || s.transcript == nil {
		return
	}
	if s.snapshots != nil && s.snapshots.storage != nil {
		return
	}
	if s.sessionCache == nil {
		s.sessionCache = map[string]Object{}
	}
	key := s.key()
	if _, exists := s.sessionCache[key]; !exists {
		s.sessionCacheOrder = append(s.sessionCacheOrder, key)
	}
	s.sessionCache[key] = s.snapshotProjection()
	// Disk remains the source for other sessions; bound the in-memory history.
	for len(s.sessionCacheOrder) > 6 {
		delete(s.sessionCache, s.sessionCacheOrder[0])
		s.sessionCacheOrder = s.sessionCacheOrder[1:]
	}
}

func (s *State) loadCachedWorkspace(target string) {
	if target == "" {
		return
	}
	c := s.catalogue(target)
	if c.cached {
		return
	}
	c.cached, c.cacheLoading = true, true
	s.catalogueProgress()
	go func() {
		v, err := s.api.Call(s.ctx, "client.cached", nil, target, nil)
		s.cx.Post(func() {
			if s.ctx.Err() != nil || s.catalogues[target] != c {
				return
			}
			c.cacheLoading = false
			s.catalogueProgress()
			// A slow disk result must never replace a newer remote catalogue.
			if err == nil {
				cached := object(v)
				w := s.workspace(target)
				if p := objects(cached["providers"]); len(p) > 0 && len(w.providers) == 0 {
					w.providers = visibleProviders(p)
				}
				known := map[string]bool{}
				for _, session := range w.sessions {
					known[sessionIdentity(session)] = true
				}
				for _, session := range objects(cached["sessions"]) {
					if visibleSession(session) && !c.completed[str(session, "providerId")] && !known[sessionIdentity(session)] {
						w.sessions = append(w.sessions, session)
					}
				}
				s.workspaces[target] = w
				s.publishWorkspaces()
			}
			s.changed()
		})
	}()
}

func (s *State) cancelSessionEntry() {
	if s.cancelEntry != nil {
		s.cancelEntry()
		s.cancelEntry = nil
	}
}

func openingPageQuery() persistence.PageQuery {
	return persistence.PageQuery{ExtendTurn: func(turn Object, items []Object) bool {
		if terminalTurn(turn) {
			for _, item := range items {
				if visibleTool(item) || str(item, "phase") == "commentary" {
					return true
				}
			}
		}
		return false
	}}
}

// The raw tail owns sync and persistence. Older folded pages only participate
// in presentation and retain their database cursors for subsequent scrolling.
type sessionOpening struct {
	checked bool
	tail    Object
	prefix  historyPrefix
}

func (o *sessionOpening) fill(ctx context.Context, dao historyStorage, route persistence.Session, page persistence.HistoryPage, height core.Points) {
	view := o.tail
	// Use a compact single-line row as a lower bound before layout. After the
	// handoff the mounted list uses its actual measurements for further paging.
	const compactRowHeight = 32
	for page.Before != nil && len(o.prefix.pages) < historyWindowPages-1 && core.Points(len(messages(view)))*compactRowHeight < height {
		older, err := readDisplayedPage(ctx, dao, route, persistence.PageQuery{Before: page.Before}, page.Transcript)
		if err != nil || older.Revision != page.Revision || len(objects(older.Transcript["turns"])) == 0 {
			return
		}
		size := persistence.PagePayloadBytes(older.Transcript)
		if o.prefix.bytes+size > persistence.PageBytes {
			return
		}
		older.View()
		o.prefix.bytes += size
		o.prefix.pages = append([]persistence.HistoryPage{older}, o.prefix.pages...)
		view = joinPages(pageView(o.prefix.pages), o.tail, persistence.WindowSize)
		page = older
	}
}

// Switch the heading, editor and history together when the local page is
// ready. A slow store gets the usual loading view and can never hold navigation.
func (s *State) prepareSession(session Object, target string) {
	route := persistence.Session{Env: target, Provider: str(session, "providerId"), ID: str(session, "id")}
	ctx, cancel := context.WithCancel(s.ctx)
	s.cancelEntry = cancel
	// Keep a single read alive across the handoff if the disk is slow.
	var opened, waitingForTail bool
	var generation uint64
	open := func(page sessionOpening) {
		s.cancelEntry = nil
		s.openSession(session, target, &page)
		generation = s.sessionGeneration
		opened = true
		s.cancelPageRead = cancel
	}
	const handoffBudget = 100 * time.Millisecond
	height := s.cx.Env().Window().Height
	deadline := time.Now().Add(handoffBudget)
	// If only the optional prefix is slow, show the already readable tail.
	available := make(chan Object, 1)
	timer := time.AfterFunc(handoffBudget, func() {
		s.cx.Post(func() {
			if ctx.Err() == nil && !opened {
				var tail Object
				select {
				case tail = <-available:
				default:
				}
				open(sessionOpening{tail: tail})
				waitingForTail = tail == nil
				s.transcriptLoading = waitingForTail
				s.changed()
			}
		})
	})
	dao := s.snapshots.storage
	go func() {
		defer timer.Stop()
		page, err := dao.ReadPage(ctx, route, openingPageQuery())
		var cached sessionOpening
		if err == nil {
			cached.checked = true
			cached.tail = page.View()
			cached.prefix.end = page.Start
			available <- cached.tail
			fill, stop := context.WithDeadline(ctx, deadline)
			if fill.Err() == nil {
				cached.fill(fill, dao, route, page, height)
			}
			stop()
		}
		s.cx.Post(func() {
			if ctx.Err() != nil {
				return
			}
			if !opened {
				open(cached)
			} else if waitingForTail && generation == s.sessionGeneration {
				s.openingCacheChecked = cached.checked
				if s.transcript == nil {
					s.historyPrefix = cached.prefix
				}
				s.applyCachedTranscript(cached.tail)
			}
			s.cancelPageRead = nil
			cancel()
		})
	}()
}

func (s *State) loadCachedSession(pageRead bool) {
	key, generation := s.key(), s.sessionGeneration
	target, provider, session := s.target, str(s.selected, "providerId"), str(s.selected, "id")
	s.transcriptLoading = !pageRead && s.transcript == nil
	if !pageRead {
		go func() {
			request := Object{"method": "transcript", "provider": provider, "session": session}
			v, err := s.api.Call(s.ctx, "client.cached", nil, target, request)
			s.cx.Post(func() {
				if s.ctx.Err() != nil || s.key() != key || s.sessionGeneration != generation {
					return
				}
				var cached Object
				if err == nil && v != nil {
					cached = object(v)
				}
				s.applyCachedTranscript(cached)
			})
		}()
	}
	go func() {
		v, err := s.api.Call(s.ctx, "client.cached", nil, target, Object{"method": "models", "provider": provider, "session": session})
		s.cx.Post(func() {
			if s.ctx.Err() == nil && s.key() == key && s.sessionGeneration == generation && err == nil && !s.sessionModelsReady && len(s.models) == 0 {
				s.models = objects(v)
				s.changed()
			}
		})
	}()
}

func (s *State) applyCachedTranscript(cached Object) {
	s.transcriptLoading = false
	if cached != nil && s.transcript == nil {
		s.openingRow = firstHistoryRow(cached)
		s.applyTranscript(cached, false, true)
		// A disk baseline may arrive after the initial watch was launched.
		// Resume only before any remote baseline or snapshot has started.
		if resume := object(cached["resume"]); str(resume, "epoch") != "" && s.stream != nil && s.stream.current() && !s.stream.baseline && !s.stream.snapshotInFlight {
			s.streamKey, s.streamEpoch, s.streamCursor = s.key(), str(resume, "epoch"), number(resume, "cursor")
			s.startSessionWatch()
		}
	} else if cached != nil {
		s.restoreOutgoing(cached)
		s.reconcileOutgoing(time.Time{})
		s.rebuildMessages()
	}
	s.changed()
}

func (s *State) cataloguePending() bool {
	if s.cacheLoading {
		return true
	}
	if s.polling {
		if len(s.catalogues) == 0 {
			return true
		}
		for _, c := range s.catalogues {
			if c.polling && (!c.loaded || c.manual) {
				return true
			}
		}
	}
	for _, h := range s.connections {
		if h.reconnecting {
			return true
		}
	}
	return false
}

func (s *State) emptyTranscript(cx *core.Scope) core.Node {
	return core.Show{When: func() bool {
		s.read()
		if s.selected == nil || s.transcript != nil {
			return false
		}
		w := s.stream
		if w != nil && w.current() && (w.historyError == nil || firstTurnPending(w.historyError)) {
			pending := s.outgoing[w.key]
			if len(pending) > 0 && pending[len(pending)-1].Status == "failed" {
				return false
			}
		}
		return true
	}, Then: func(cx *core.Scope) core.Node {
		pending := func() bool {
			s.read()
			return s.transcriptLoading || s.transcriptSyncing || s.connection(s.target).reconnecting || s.stream != nil && s.stream.current() && s.stream.snapshotInFlight
		}
		l := locales.For(cx)
		return core.View{TestID: "transcript-placeholder", Style: core.Style{Position: core.Absolute, Top: core.Pct(40), Left: core.Pt(24), Right: core.Pt(24), Gap: 12, AlignItems: core.AlignCenter}, Children: []core.Node{
			core.Show{When: pending, Then: func(*core.Scope) core.Node {
				return s.loadingRing("transcript-loading", l.LoadingMessages(), 20)
			}},
			dynamicText(cx, func() string {
				if pending() {
					if w := s.stream; w != nil && w.current() && w.snapshotInFlight && time.Now().Before(s.firstCodexTurns[w.key]) {
						return l.WaitingForFirstHistory()
					}
					return l.LoadingMessagesEllipsis()
				}
				if s.connected() {
					if s.stream != nil && s.stream.current() && s.stream.historyError != nil {
						if firstTurnPending(s.stream.historyError) {
							return l.WaitingForFirstHistory()
						}
						_, detail := operationErrorText(l, s.stream.historyError.Error(), nil)
						return l.LoadMessagesFailed(detail)
					}
					return l.MessagesNotLoaded()
				}
				return l.NoCachedMessages()
			}, 13, true),
			core.Show{When: func() bool { return !pending() && s.connected() }, Then: func(cx *core.Scope) core.Node {
				return button(cx, "retry-transcript", l.RetryLoadMessages(), nil, "outline", s.startSessionWatch)
			}},
		}}
	}}
}
