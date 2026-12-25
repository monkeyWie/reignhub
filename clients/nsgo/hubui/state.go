package hubui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/monkeyWie/reignhub/pkg/appdb"
	"github.com/monkeyWie/reignhub/pkg/persistence"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/device"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/nsgo-dev/nsgo/core"
)

type draftState struct {
	References             composerReferences
	History                *switchHistory
	Text, Model, ModelBase string
	Uploads                []*Upload
}

type State struct {
	usageSnapshots           map[usageRoute]provider.Usage
	usageRevisions           map[usageRoute]int64
	quotaPrompt              *quotaSubmission
	quotaList                quotaListState
	profileSettingsState     *profileSettingsState
	profileCreation          *profileCreation
	recentReferences         composerReferences
	homeReferences           composerReferences
	delegationLinks          []Object
	delegationParents        map[string]bool
	workflowOpen             map[string]bool
	operationHistory         []Object
	activitySources          map[string]*activitySource
	deviceCards              map[activityTurn][]deviceLinkCard
	deviceCardOpen           map[deviceCardKey]bool
	gallery                  galleryPreferences
	shortcuts                *core.Signal[shortcutMap]
	searchDirectory          func(string)
	reviewChanges            turnChanges
	cacheWriteMu             sync.RWMutex
	cacheGeneration          atomic.Uint64
	portMappings             []portMapping
	pendingPorts             map[*portMapping]context.CancelFunc
	previewWindows           map[*core.Window]servicePreview
	webPreview               servicePreview
	mobilePreview            *core.Signal[*servicePreview]
	previewFraction          *core.Signal[float32]
	switchSelection          *modelBrowse
	sessionMenuTarget        Object
	preferredHost            string
	homeChoice               composerDestination
	draftModels              draftModelCache
	modelCatalogueRevision   uint64
	projectDrafts            map[string]*projectDraft
	lastCaption              modelCaption
	sessionModelsReady       bool
	composerControls         []Object
	composerControlsRevision uint64
	composerContentRevision  uint64
	composerControlsModel    string
	composerWrites           map[string]bool
	pendingFirstSettings     map[string][]Object
	confirmedRowKeys         map[string]string
	cancelEntry              context.CancelFunc
	cancelPageRead           context.CancelFunc
	terminalPanels           map[string]*terminalPanel
	terminalCache            []*terminalTab
	composerRef              *core.Ref
	composerComposing        bool
	draftWriter              *draftWriter
	draftSaveFailed          bool
	draftLoads               map[string]string
	restoreSession           Object
	pinnedRefs               map[string]*core.Ref
	pinDrag                  *pinnedDrag

	submittedDraft, submittedDraftSession                   string
	directoryGeneration                                     uint64
	mobileSidebarOpen                                       *core.Signal[bool]
	mobileClient                                            bool
	clientName                                              string
	drafts                                                  map[string]draftState
	expanded                                                map[string]bool
	homeModels                                              *core.Signal[*modelBrowse]
	createProject                                           *directoryRow
	cx                                                      *core.Scope
	api                                                     API
	ctx                                                     context.Context
	cancel                                                  context.CancelFunc
	revision                                                *core.Signal[int]
	width                                                   *core.Signal[core.Points]
	dialog                                                  *core.Signal[string]
	hostAuthorization                                       *core.Signal[string]
	devices, localProviders, providers, sessions, approvals []Object
	agentDefinitions                                        Object
	host, selected, transcript, scanned                     Object
	accountLogin, accountStatus                             Object
	accountStatusLoading                                    bool
	accountGeneration                                       uint64
	accountDevices, savedDevices, retiredDevices            []Object
	accountOrigin                                           string
	accountChecked                                          time.Time
	accountRefreshPending                                   bool
	accountWatchCancel                                      context.CancelFunc
	accountWatchOrigin                                      string
	accountWatchReady                                       bool
	accountReadFailures                                     int
	deviceListReady                                         bool
	target, error, notice, model                            string
	modelBase                                               string
	noticeGeneration                                        uint64
	noticeTimer                                             func() bool
	failure                                                 *sessionOperationError
	imageCopyCancel                                         context.CancelFunc
	imageCopyError                                          *core.Signal[string]
	copiedValue                                             string
	copyVersion                                             uint64
	copyTimer                                               func() bool
	ready, polling, dark                                    bool
	manualRefresh                                           bool
	actions                                                 map[string]bool
	questionDrafts                                          map[string]map[string]questionDraft
	draft, homeDraft                                        *core.Signal[string]
	sessionWidth                                            *core.Signal[core.Points]
	sidebarHidden                                           *core.Signal[bool]
	workingExpanded                                         *core.Signal[bool]
	collapsed                                               map[string]bool
	models                                                  []Object
	messageRows                                             []Message
	uploads                                                 []*Upload
	uploadQueue                                             []*Upload
	attachmentReads                                         map[string]int
	uploadActive                                            int
	uploadActiveByTarget                                    map[string]int
	transfers                                               transferBudget
	downloads                                               downloadManager
	images                                                  map[string][]byte
	webImageFetch                                           webImageFetcher
	loadingImages                                           map[string]bool
	imageOrder                                              []string
	imageBytes                                              int
	linkLookup                                              messageLinkLookup
	imageContext                                            context.Context
	imageCancel                                             context.CancelFunc
	preview                                                 []Object
	textPreview                                             textFilePreview
	previewIndex                                            *core.Signal[int]
	watchCancel                                             context.CancelFunc
	prompted                                                map[string]bool
	retrying                                                map[string]time.Time
	connections                                             map[string]*connectionHealth
	connectionDetailTarget                                  string
	presencePolling                                         bool
	presenceGeneration                                      uint64
	devicePresence                                          map[string]Object
	onlineWaits                                             map[string]context.CancelFunc
	directoryChecking                                       bool
	directoryChecked                                        time.Time
	directoryDelay                                          time.Duration
	directoryCancel                                         context.CancelFunc
	timezone                                                *time.Location
	timeline                                                *messageScrollAnchor
	loadingMotion                                           *loadingMotion
	pendingSends                                            map[string]string
	firstCodexTurns                                         map[string]time.Time // Zero until the first turn starts or submission settles, then the history retry deadline.
	outgoing                                                map[string][]*outgoingMessage
	outgoingRemoved                                         map[string]map[string]bool
	streamKey, streamEpoch                                  string
	streamCursor                                            int64
	connectAttempt                                          *connectAttempt
	workspaces                                              map[string]workspaceCache
	catalogues                                              map[string]*catalogueState
	projectSort                                             projectSortOrder
	grouping                                                string
	sessionSearch                                           string
	modelRequest                                            uint64
	promptSearcher                                          persistence.PromptSearcher
	promptSearch                                            promptSearchState
	promptTarget                                            *persistence.PromptHit
	beforeSessionSearch                                     *directorySearchPosition
	devicePairingVersion                                    uint64
	filters                                                 sessionFilters
	removedSessions                                         map[string]bool
	removalTarget                                           Object
	uncertainRemovals                                       map[string]bool
	unreadSessions                                          map[string]bool
	sessionActivity                                         map[string]string
	pinned                                                  map[string]int64
	deviceMenuTarget                                        string
	sessionCache                                            map[string]Object
	sessionCacheOrder                                       []string
	livePage                                                Object
	openingRow                                              historyRowID
	openingCacheChecked                                     bool
	historyPrefix                                           historyPrefix
	reading, readingOverlap                                 Object
	landmarks                                               []persistence.Landmark
	landmarksKey                                            string
	landmarksVersion                                        uint64
	readingPages                                            []persistence.HistoryPage
	cacheLoading, transcriptLoading, localPolling           bool
	localRuntimeRevision                                    uint64
	localProviderGeneration                                 uint64
	catalogueVersion, sessionGeneration                     uint64
	transcriptSyncing, snapshotScheduled                    bool
	syncVisible                                             bool
	stream                                                  *sessionStream
	animateText                                             map[string]bool
	snapshots                                               *snapshotWriter
	backgrounded, keepAlive, notificationAsked              bool
	nativeBackgroundState                                   string
	pendingNativeSession                                    Object
	nativeTasks                                             map[string]Object
	nativeTaskMonitors                                      map[string]*nativeTaskMonitor

	appearance, dialogReturn string
	locale, accent           string
	fontScale, monoFont      string
	sendKey, closeBehavior   string
	settingsSection          string
	keepScreenAwake          bool
	launchAtLogin            *core.Signal[bool]
	cacheStatsVersion        *core.Signal[int]
	settingsChild            *core.Signal[string]
	rootBackDeadline         time.Time
	navigation               workspaceHistory
}

func newState(cx *core.Scope, api API) *State {
	identified := &identifiedAPI{API: api}
	info := platformClientInfo()
	identified.setInfo(info)
	api = identified
	ctx, cancel := context.WithCancel(context.Background())
	s := &State{clientName: platformDeviceName(), drafts: map[string]draftState{}, expanded: map[string]bool{}, cx: cx, api: api, ctx: ctx, cancel: cancel, revision: core.NewSignal(cx, 0), width: core.NewSignal(cx, core.Points(1320)), dialog: core.NewSignal(cx, ""), draft: core.NewSignal(cx, ""), homeDraft: core.NewSignal(cx, ""), homeModels: core.NewSignal[*modelBrowse](cx, nil), sessionWidth: core.NewSignal(cx, core.Points(300)), collapsed: map[string]bool{}, images: map[string][]byte{}, loadingImages: map[string]bool{}, previewIndex: core.NewSignal(cx, 0), prompted: map[string]bool{}, retrying: map[string]time.Time{}, keepScreenAwake: true, launchAtLogin: core.NewSignal(cx, false), cacheStatsVersion: core.NewSignal(cx, 0)}
	s.linkLookup.pending = core.NewSignal(cx, "")
	s.gallery.store, _ = identified.API.(galleryShortcutStore)
	s.shortcuts = core.NewSignalFunc(cx, readShortcuts(cx), nil)
	s.promptSearcher, _ = identified.API.(persistence.PromptSearcher)
	s.gallery.used = core.NewSignal(cx, appdb.GalleryShortcut(0))
	s.gallery.ready = core.NewSignal(cx, s.gallery.store == nil)
	s.mobilePreview = core.NewSignal[*servicePreview](cx, nil)
	s.previewFraction = core.NewSignal(cx, float32(0))
	s.mobileClient = isMobile(cx) || info.Kind == "browser" && (info.Platform == "android" || info.Platform == "ios")
	s.snapshots = newSnapshotWriter(ctx, identified.API, s.historySaved)
	s.downloads = newDownloadManager(cx)
	s.hostAuthorization = core.NewSignal(cx, "")
	s.loadingMotion = newLoadingMotion(cx)
	s.openDraftModels(cx)
	s.loadUsageSnapshots()
	s.mobileSidebarOpen = core.NewSignal(cx, false)
	s.sidebarHidden = core.NewSignal(cx, false)
	s.workingExpanded = core.NewSignal(cx, false)
	s.loadSidebarPreferences()
	s.loadProjectDrafts()
	s.preferredHost, _ = cx.Storage().GetItem(preferredHostKey)
	s.loadLastSession()
	s.observeOperationHistory(cx)
	cx.Cleanup(func() {
		cancel()
		if s.watchCancel != nil {
			s.watchCancel()
		}
	})
	cx.OnQuit(func(ctx context.Context) {
		s.persistDraft()
		if s.draftWriter != nil {
			_ = s.draftWriter.flush(ctx)
		}
		if !isWeb() {
			cancel()
			// Give the native listener time to unlink registered Skills
			// within the framework's existing quit deadline.
			closed := make(chan struct{})
			go func() { defer close(closed); api.Close() }()
			select {
			case <-closed:
			case <-ctx.Done():
			}
		}
	})
	return s
}
func (s *State) read()    { s.revision.Get() }
func (s *State) changed() { s.revision.Update(func(n int) int { return n + 1 }) }
func (s *State) messages() locales.Messages {
	if s != nil && s.cx != nil {
		return locales.For(s.cx)
	}
	return locales.Current()
}
func (s *State) async(work func(context.Context) (any, error), done func(any)) {
	go func() {
		v, err := work(s.ctx)
		s.cx.Post(func() {
			if s.ctx.Err() != nil {
				return
			}
			if err != nil {
				s.error = err.Error()
				s.failure = nil
				_ = errors.As(err, &s.failure)
			} else if done != nil {
				done(v)
			}
			s.changed()
		})
	}()
}
func (s *State) call(action, method string, p Object, done func(any)) {
	s.runAction(action, func(ctx context.Context) (any, error) { return s.api.Call(ctx, method, p, "", nil) }, func(v any) {
		if done != nil {
			done(v)
		}
		s.poll()
	})
}
func (s *State) initialize() {
	s.draftLoads = map[string]string{}
	s.draftWriter = newDraftWriter(s.ctx, s.api, func(err error) {
		s.cx.Post(func() {
			if s.ctx.Err() == nil {
				s.draftSaveFailed = s.draftWriter.hasFailures()
				prefix := s.messages().DraftSaveFailedPrefix()
				if err != nil {
					s.error = prefix + err.Error()
				} else if !s.draftSaveFailed && strings.HasPrefix(s.error, prefix) {
					s.error = ""
				}
				s.changed()
			}
		})
	})
	// Saved devices are local data; native host startup must not delay browsing.
	s.pollPresence()
	s.observeLifecycle()
	s.refreshTimezone()
	resolveClientInfo(s.cx, func(info device.ClientInfo) {
		s.clientName = info.Name
		s.api.(*identifiedAPI).setInfo(info)
		s.changed()
	})
	s.async(func(ctx context.Context) (any, error) {
		if s.api.CanHost() {
			if _, e := s.api.Call(ctx, "host.bootstrap", nil, "", nil); e != nil {
				return nil, e
			}
			v, e := s.api.Call(ctx, "host.info", nil, "", nil)
			if e != nil {
				return nil, e
			}
			info := object(v)
			params := Object{"serviceUrl": str(info, "serviceUrl"), "name": str(info, "name")}
			configure := false
			if str(info, "serviceUrl") == "" {
				params["serviceUrl"] = serviceOrigin()
				configure = true
			}
			if name := str(info, "name"); name == "" || name == "RAS" || name == "Agent Hub" {
				params["name"] = platformDeviceName()
				configure = true
			}
			if configure {
				if _, e = s.api.Call(ctx, "host.configure", params, "", nil); e != nil {
					return nil, e
				}
			}
		}
		return nil, nil
	}, func(any) { s.ready = true; s.poll() })
	go func() {
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-tick.C:
				s.cx.Post(s.poll)
			}
		}
	}()
}

// Local host discovery and the selected remote catalogue have independent
// lifetimes. A slow local Agent or remote device cannot block cached navigation.
func (s *State) pollLocal() {
	if !s.ready || !s.api.CanHost() || s.localPolling {
		return
	}
	s.localPolling = true
	generation := s.localProviderGeneration
	go func() {
		info, err := s.api.Call(s.ctx, "host.info", nil, "", nil)
		var providers any
		if err == nil {
			providers, err = s.api.Call(s.ctx, "providers", nil, "", nil)
		}
		s.cx.Post(func() {
			s.localPolling = false
			if s.ctx.Err() != nil {
				return
			}
			if info != nil {
				s.applyHostInfo(object(info))
			}
			if providers != nil && generation == s.localProviderGeneration {
				s.localProviders = visibleProviders(objects(providers))
			}
			s.setConnectionIssue("", "catalogue", err)
			s.changed()
			s.promptHost()
			if generation != s.localProviderGeneration {
				s.pollLocal()
			}
		})
	}()
}

func (s *State) applyHostInfo(info Object) {
	// A remote child link may now resolve to this host. The sidebar memo
	// reads the catalogue version separately from the message cards.
	if str(s.host, "deviceId") != str(info, "deviceId") || str(s.host, "serviceUrl") != str(info, "serviceUrl") {
		s.catalogueVersion++
	}
	s.host = info
	s.observeAgentActivity()
}

func (s *State) cancelCatalogue() {
	for target := range s.catalogues {
		s.cancelTargetCatalogue(target)
	}
	s.polling = false
	s.manualRefresh = false
}

func (s *State) refreshSessions() {
	if s.manualRefresh || !s.anyConnected() || s.ctx.Err() != nil {
		return
	}
	// A manual refresh supersedes a background read instead of showing its
	// progress or accepting an older response as the user's fresh result.
	s.cancelCatalogue()
	s.manualRefresh = true
	s.poll()
}

func (s *State) poll() {
	if s.ctx.Err() != nil {
		return
	}
	if s.ready && !s.accountStatusLoading && time.Since(s.accountChecked) >= s.accountRefreshInterval() && (s.accountStatus == nil || flag(s.accountStatus, "linked") || s.accountLogin != nil) {
		s.refreshAccountStatus()
	}
	s.pollPresence()
	s.pollLocal()
	s.pollCatalogues()
}

// Presence is local transport state. Never block reconnect detection behind a
// slow transcript/catalogue transfer, and never impose a business-read deadline.
func (s *State) pollPresence() {
	if s.presencePolling {
		return
	}
	s.presencePolling = true
	s.presenceGeneration++
	generation := s.presenceGeneration
	go func() {
		v, err := s.api.Call(s.ctx, "client.list", nil, "", nil)
		s.cx.Post(func() {
			if generation != s.presenceGeneration {
				return
			}
			s.presencePolling = false
			if s.ctx.Err() != nil {
				return
			}
			s.setConnectionIssue("", "presence", err)
			if err == nil {
				s.savedDevices = objects(v)
				s.deviceListReady = true
				s.mergeDevices()
				s.observeAgentActivity()
				s.reconcileEnvironments()
				s.observeTransports()
				s.openNativeSession()
				s.refreshDevicePresence()
			}
			s.changed()
			s.autoReconnect()
		})
	}()
}
func visibleProviders(in []Object) []Object {
	out := []Object{}
	for _, p := range in {
		if str(p, "id") != "codex-vscode" && str(p, "id") != "codex-cli" {
			if str(p, "id") == "codex-app" {
				p = copyObject(p)
				p["name"] = "Codex"
			}
			out = append(out, p)
		}
	}
	return availableAgentsFirst(out, agentAvailable)
}

// Cached and live catalogues use the same order even when a host returns
// Agents alphabetically or a previously disabled Agent becomes available.
func availableAgentsFirst(rows []Object, available func(Object) bool) []Object {
	slices.SortStableFunc(rows, func(a, b Object) int {
		return compareAgents(str(a, "id"), str(b, "id"), available(a), available(b))
	})
	return rows
}

func compareAgents(a, b string, readyA, readyB bool) int {
	if order := availabilityOrder(readyA, readyB); order != 0 {
		return order
	}
	return provider.CompareDefaultOrder(a, b)
}

func availabilityOrder(a, b bool) int {
	if a == b {
		return 0
	}
	if a {
		return -1
	}
	return 1
}

func agentAvailable(p Object) bool { return p["enabled"] != false && providerReady(p) }

func providerReady(p Object) bool {
	return str(p, "state") == "ready" || str(p, "state") == "connected"
}
func (s *State) device() Object {
	for _, d := range s.devices {
		if str(d, "id") == s.target {
			return d
		}
	}
	return Object{}
}
func (s *State) connected() bool { s.read(); return s.connectionReady(s.target) }
func (s *State) key() string {
	return s.target + "|" + str(s.selected, "providerId") + "|" + str(s.selected, "id")
}
func (s *State) rememberDraft() {
	if s.selected != nil && s.draftReady() {
		s.drafts[s.key()] = draftState{References: s.references(false), History: s.drafts[s.key()].History, Text: s.draft.GetUntracked(), Model: s.model, ModelBase: s.modelBase, Uploads: s.uploads}
	}
}
func (s *State) selectDevice(id string) {
	s.cancelSessionEntry()
	if s.target == id {
		return
	}
	s.persistDraft()
	s.rememberDraft()
	s.rememberSession()
	if s.watchCancel != nil {
		s.watchCancel()
	}
	s.target = id
	s.selected = nil
	s.transcriptSyncing = false
	s.transcript = nil
	s.messageRows = nil
	s.approvals = nil
	s.providers = s.workspaces[id].providers
	s.draft.Set("")
	s.uploads = nil
	s.changed()
	s.loadCachedWorkspace(id)
	s.poll()
}
func (s *State) selectSession(session Object) {
	s.promptTarget = nil
	if str(session, "providerId") == projectDraftProvider && s.projectDraft(session) == nil {
		return
	}
	if str(session, "deviceId") == "" {
		session = copyObject(session)
		session["deviceId"] = s.target
	}
	s.clearRootBack()
	s.navigation.record(session)
	s.enterSession(session)
	s.changed()
}

func (s *State) enterSession(session Object) {
	s.cancelSessionEntry()
	s.restoreSession = nil
	target := str(session, "deviceId")
	if s.key() == target+"|"+str(session, "providerId")+"|"+str(session, "id") {
		s.markSessionRead(session)
		s.closeMobileSidebar()
		s.changed()
		return
	}
	if s.projectDraft(session) == nil && s.snapshots != nil && s.snapshots.storage != nil {
		s.prepareSession(session, target)
		return
	}
	s.openSession(session, target, nil)
}

func (s *State) openSession(session Object, target string, cached *sessionOpening) {
	if s.dialog.GetUntracked() == "text-preview" {
		s.closeDialog()
	}
	if target != s.target {
		s.selectDevice(target)
	}
	s.markSessionRead(session)
	s.persistDraft()
	s.rememberDraft()
	s.rememberSession()
	s.sessionGeneration++
	if s.watchCancel != nil {
		s.watchCancel()
	}
	s.selected = session
	s.saveLastSession()
	s.transcriptSyncing = false
	s.openingCacheChecked = cached != nil && cached.checked
	if cached != nil {
		s.transcript = cached.tail
		s.openingRow = firstHistoryRow(cached.tail)
		s.historyPrefix = cached.prefix
	} else {
		s.transcript = s.sessionCache[s.key()]
	}
	s.restoreOutgoing(s.transcript)
	s.reconcileOutgoing(time.Time{})
	s.approvals = nil
	s.rebuildMessages()
	s.models = nil
	s.composerControlsModel = ""
	s.sessionModelsReady = false
	s.restoreModelCaption()
	s.model = str(session, "model")
	s.modelBase = s.model
	d := s.drafts[s.key()]
	s.draft.Set(d.Text)
	s.uploads = d.Uploads
	s.restoreDraftModel(d)
	if pending, ok := s.pendingFirstSettings[s.key()]; ok && len(pending) > 0 {
		s.composerControls = slices.Clone(pending)
		s.composerControlsModel = s.model
	} else {
		s.composerControls = s.loadSessionPermissions(target, str(session, "providerId"), str(session, "id"))
	}
	s.composerContentRevision++
	s.loadDraft()
	s.timeline = nil
	s.closeMobileSidebar()
	s.changed()
	if d := s.projectDraft(session); d != nil {
		s.transcript = d.History.transcript(session)
		s.rebuildMessages()
		s.cacheLoading, s.transcriptLoading = false, false
		s.model, s.modelBase = d.Model, ""
		s.startSessionWatch()
		return
	}
	s.loadCachedSession(cached != nil)
	s.startSessionWatch()
}
func (s *State) startSessionWatch() {
	if s.ctx.Err() != nil || s.selected == nil || !s.connected() {
		return
	}
	if s.watchCancel != nil {
		s.watchCancel()
	}
	s.resumeSessionTransfers()
	if d := s.projectDraft(s.selected); d != nil {
		s.loadProjectModels(d, false)
		return
	}
	s.transcriptSyncing = false
	s.syncVisible = false
	s.animateText = map[string]bool{}
	target, p, id, key := s.target, str(s.selected, "providerId"), str(s.selected, "id"), s.key()
	if s.streamKey != key {
		resume := object(s.transcript["resume"])
		s.streamKey, s.streamEpoch, s.streamCursor = key, str(resume, "epoch"), number(resume, "cursor")
	}
	epoch, cursor := s.streamEpoch, s.streamCursor
	if s.transcript == nil {
		// A replay cursor cannot replace a missing history baseline.
		epoch, cursor = "", 0
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.watchCancel = cancel
	s.modelRequest++
	request := s.modelRequest
	go func() {
		v, err := rpc(ctx, s.api, target, p, id, "models", nil)
		s.cx.Post(func() {
			if ctx.Err() != nil || key != s.key() || request != s.modelRequest {
				return
			}
			recovered := s.connection(target).issues["models"] != ""
			s.setConnectionIssue(target, "models", err)
			if err != nil || s.applySessionModels(objects(v)) || recovered {
				s.changed()
			}
		})
	}()
	w := &sessionStream{s: s, ctx: ctx, target: target, provider: p, session: id, key: key, epoch: epoch, cursor: cursor, baseline: epoch != "", approvals: make(chan struct{}, 1)}
	if previous := s.stream; previous != nil && previous.key == key {
		w.verified = previous.verified
	}
	s.stream = w
	if epoch == "" || !w.verified {
		// Do not gate the first readable messages on IPC/live subscription setup.
		// A persisted cursor proves cache consistency, not current freshness.
		w.startSnapshot()
	}
	go w.run(epoch, cursor)
}
func (s *State) setTranscript(t Object) { s.applyTranscript(t, true, true) }

func (s *State) applyTranscript(t Object, live, keepLiveTail bool) {
	s.transcriptLoading = false
	s.restoreOutgoing(t)
	s.transcript = persistence.Align(s.transcript, mergeHistory(s.transcript, t, keepLiveTail))
	summary := copyObject(object(s.transcript["session"]))
	summary["recencyAt"] = transcriptRecency(s.transcript)
	s.transcript["session"] = summary
	// Disk history can restore the conversation before the host confirms a turn.
	if live {
		s.updateSelectedSummary()
	}
	s.reconcileOutgoing(time.Time{})
	s.rebuildMessages()
	s.syncModel(str(object(t["session"]), "model"))
	s.scheduleSnapshot()
	s.changed()
}
func (s *State) older() { s.loadOlder(s.ctx, false, func() bool { return true }) }

func (s *State) loadOlder(owner context.Context, fill bool, current func() bool) {
	if s.olderPage(owner, fill, current) {
		return
	}
	cursor := str(s.transcript, "nextCursor")
	if cursor == "" {
		return
	}
	key, target, p, id := s.key(), s.target, str(s.selected, "providerId"), str(s.selected, "id")
	connected := s.connected()
	s.runScopedAction(owner, "history:"+key, false, func(ctx context.Context) (any, error) {
		v, err := s.api.Call(ctx, "client.cached", nil, target, Object{"method": "transcript", "provider": p, "session": id, "cursor": cursor})
		if err == nil && v != nil {
			return v, nil
		}
		if !connected {
			return nil, fmt.Errorf("%s", s.messages().OlderMessagesNotCached())
		}
		options := Object{"cursor": cursor}
		if target != control.LocalTarget {
			options["historyItems"] = persistence.PageSize
		}
		return rpc(ctx, s.api, target, p, id, "transcript", options)
	}, func(v any) {
		if key != s.key() || str(s.transcript, "nextCursor") != cursor {
			return
		}
		page := object(v)
		seen := map[string]bool{}
		current := objects(s.transcript["turns"])
		for _, t := range current {
			seen[str(t, "id")] = true
		}
		older := []Object{}
		for _, t := range objects(page["turns"]) {
			if len(current) > 0 && str(t, "id") == str(current[0], "id") {
				// The older page can end in the same turn as the mounted page.
				// Keep the current version of overlapping records.
				items := objects(current[0]["items"])
				existing := map[string]bool{}
				for _, v := range items {
					existing[str(v, "id")] = true
				}
				var prefix []Object
				for _, v := range objects(t["items"]) {
					if !existing[str(v, "id")] {
						prefix = append(prefix, v)
					}
				}
				current = append([]Object{}, current...)
				current[0] = copyObject(current[0])
				current[0]["items"] = append(prefix, items...)
			}
			if !seen[str(t, "id")] {
				seen[str(t, "id")] = true
				older = append(older, t)
			}
		}
		s.transcript = copyObject(s.transcript)
		s.transcript["turns"] = append(older, current...)
		s.transcript["nextCursor"] = page["nextCursor"]
		s.rebuildMessages()
		s.scheduleSnapshot()
	}, func() bool { return key == s.key() && current() })
}
func (s *State) pendingSend() string {
	s.read()
	return s.pendingSends[s.key()]
}
func (s *State) canWriteSession() bool {
	return s.sessionWriteAccess() == writeAllowed
}
func (s *State) inputMethod(running bool) string {
	if !running {
		return "send"
	}
	if s.agentCapability("steer") {
		return "steer"
	}
	if s.agentCapability("queueInput") {
		return "queue.add"
	}
	return "steer"
}

func (s *State) canSendMethod(method string) bool {
	if method == "interrupt" {
		return s.canInterrupt()
	}
	if !s.canSend() {
		return false
	}
	running := activeTurn(s.transcript) != nil
	switch method {
	case "send":
		return !running
	case "steer":
		return running && s.agentCapability("steer")
	case "queue.add":
		return running && s.agentCapability("queueInput")
	default:
		return false
	}
}

func (s *State) waitingForQueue() bool {
	if !s.agentCapability("queueInput") || activeTurn(s.transcript) != nil {
		return false
	}
	for _, m := range objects(object(s.transcript["queue"])["messages"]) {
		if !flag(m, "readOnly") {
			return true
		}
	}
	return false
}

func (s *State) canSubmitMessage() bool {
	s.read()
	if !s.canWriteSession() || !s.draftReady() || s.pendingSend() != "" || s.composerWrites[s.key()] || s.quotaBusy() {
		return false
	}
	if d := s.projectDraft(s.selected); d != nil && (d.Creating || !s.canCreateAt(d.Target, d.Agent)) {
		return false
	}
	if s.waitingForQueue() || activeTurn(s.transcript) != nil && !s.agentCapability("steer") && !s.agentCapability("queueInput") {
		return false
	}
	return true
}
func (s *State) canSend() bool {
	if !s.canSubmitMessage() || s.attachmentReads[s.key()] > 0 {
		return false
	}
	for _, u := range s.uploads {
		if u.Status != "ready" || s.projectDraft(s.selected) != nil && attachmentLimitError(s.agentCapabilities(), u.MIME, u.Data) != "" {
			return false
		}
	}
	return s.hasDraftContent()
}
func (s *State) hasDraftContent() bool {
	return strings.TrimSpace(s.draft.Get()) != "" || len(s.uploads) > 0
}
func (s *State) canInterrupt() bool {
	return s.canWriteSession() && s.draftReady() && s.pendingSend() == "" && activeTurn(s.transcript) != nil && s.agentCapability("interrupt")
}
func (s *State) send(method string) {
	// A desktop popover passes an outside press through to the composer.
	if s.switchSelection != nil && s.switchSelection.source == s.key() {
		return
	}
	if !s.canSendMethod(method) {
		return
	}
	refs := s.references(false)
	if method != "interrupt" && !refs.match(s.referenceRoute(false)) {
		s.error = s.messages().ReferenceChanged()
		s.changed()
		return
	}
	if d := s.projectDraft(s.selected); d != nil {
		s.bindProjectDraft(d)
		return
	}
	if method != "interrupt" && s.quotaLimited() {
		s.checkQuotaSend(method)
		return
	}
	s.sendNow(method)
}

func (s *State) sendNow(method string) {
	refs := s.references(false)
	draftText := s.draft.Get()
	history := s.drafts[s.key()].History
	body := draftState{Text: draftText, History: history, References: refs}.submission()
	sent := append([]*Upload{}, s.uploads...)
	ids := []string{}
	for _, u := range sent {
		if u.Status == "ready" {
			ids = append(ids, u.ID)
		}
	}
	extra := Object{"turn": str(activeTurn(s.transcript), "id")}
	if method != "interrupt" {
		extra["text"], extra["attachments"] = body.text, ids
		if s.model != "" {
			extra["model"] = s.model
		}
	}
	var outgoing *outgoingMessage
	if method != "interrupt" {
		outgoing = s.queueOutgoingFor(body, sent, "", method)
	}
	key := s.key()
	restore := func() bool {
		if outgoing == nil || s.key() != key || s.submittedDraftSession != key || s.draft.GetUntracked() != "" || len(s.uploads) > 0 {
			return false
		}
		s.beginDraftEdit()
		d := s.drafts[key]
		d.History, d.References = history, refs
		s.drafts[key] = d
		s.draft.Set(draftText)
		s.uploads = sent
		s.persistDraft()
		return true
	}
	s.submitToSession(s.selected, s.target, method, extra, outgoing, restore)
}

// Initial sends and explicit retries share completion, session isolation and
// delivery tracking. Retrying never consumes the current composer's draft.
func (s *State) submitMessage(method string, extra Object, outgoing *outgoingMessage) {
	s.submitToSession(s.selected, s.target, method, extra, outgoing, nil)
}
func (s *State) submitToSession(session Object, target, method string, extra Object, outgoing *outgoingMessage, restoreDraft func() bool) {
	p, id := str(session, "providerId"), str(session, "id")
	key := target + "|" + p + "|" + id
	if s.pendingSends == nil {
		s.pendingSends = map[string]string{}
	}
	if outgoing != nil {
		outgoing.References.apply(extra, outgoing.PromptSpans)
	}
	s.pendingSends[key] = method
	s.error, s.failure = "", nil
	s.changed()
	failure := &sessionOperationError{target: target, device: s.environmentName(target), provider: p, session: id, source: str(session, "sourceKind"), method: method}
	go func() {
		_, err := rpc(s.ctx, s.api, target, p, id, method, extra)
		s.cx.Post(func() {
			if s.ctx.Err() != nil {
				return
			}
			delete(s.pendingSends, key)
			confirmed := outgoing != nil && outgoing.Status == "confirmed"
			code := control.ErrorCode(err)
			staleTurn := (method == "steer" || method == "queue.add") && code == control.TurnChanged
			readOnly := code == control.SessionReadOnly && s.connectionReady(target)
			if err != nil && !confirmed && readOnly {
				s.cancelTargetCatalogue(target)
				s.recordWriteAccess(target, p, id, writeLocked)
			}
			queued := method == "queue.add" && err == nil
			rejected := staleTurn || readOnly || method == "queue.add" && err != nil && !control.OutcomeUnknown(err)
			removed := outgoing != nil && !confirmed && (queued || rejected && restoreDraft != nil && restoreDraft())
			// A retained message owns its delivery status and retry action.
			if err != nil && !confirmed && !readOnly && (outgoing == nil || removed) && s.key() == key {
				failure.cause = err
				s.error, s.failure = err.Error(), failure
			}
			if removed {
				s.markOutgoingRemovedFor(key, outgoing.ID)
				if key == s.key() {
					s.replaceOutgoingAnchor(outgoing.ID, outgoing.Anchors)
				}
				s.outgoing[key] = slices.DeleteFunc(s.outgoing[key], func(m *outgoingMessage) bool { return m == outgoing })
			}
			if outgoing != nil {
				outgoing.FinishedAt = time.Now()
				if !confirmed {
					outgoing.Status = "accepted"
				}
				if err != nil && !confirmed {
					outgoing.Status, outgoing.Error = "failed", err.Error()
					outgoing.KeepForRetry = staleTurn || method == "queue.add" || len(outgoing.PromptSpans) > 0
					if control.OutcomeUnknown(err) {
						outgoing.Status = "uncertain"
					} else if safe := provider.FailureMessage(code); safe != "" {
						outgoing.Error, outgoing.FailureCode = safe, code
					}
				}
				if s.key() == key {
					s.rebuildMessages()
					if s.transcript == nil {
						s.persistSending()
					} else {
						s.persistSnapshot()
					}
				} else if s.snapshots != nil && s.snapshots.storage != nil {
					s.writeSnapshot(target, p, id, Object{"_deliveryOnly": true, "localMessages": s.outgoing[key]})
				} else if cached := s.sessionCache[key]; cached != nil {
					cached["localMessages"] = s.outgoing[key]
					s.writeSnapshot(target, p, id, cached)
				}
				if (err == nil || control.OutcomeUnknown(err) || staleTurn) && s.key() == key && s.connected() {
					s.refreshAfterSend(key, target, p, id, control.OutcomeUnknown(err) || staleTurn)
				}
			}
			if outgoing != nil && outgoing.PendingTitle != "" && (err == nil || confirmed) {
				title := outgoing.PendingTitle
				outgoing.PendingTitle = ""
				s.runAction("rename:"+key, func(ctx context.Context) (any, error) {
					return rpc(ctx, s.api, target, p, id, "session.rename", Object{"text": title})
				}, func(any) { s.applyRenamedTitle(session, title) })
			}
			s.releaseFirstCodexHistory(key)
			s.changed()
		})
	}()
}
func (s *State) decision(a Object, decision string) {
	s.approvalAction(a, Object{"decision": decision})
}
func (s *State) autoReconnect() {
	if s.ctx.Err() != nil {
		return
	}
	s.syncOnlineWaits()
	for _, d := range s.devices {
		id := str(d, "id")
		h := s.connection(id)
		if flag(d, "connected") && h.attempt == nil {
			h.established = true
		}
		if flag(d, "connected") || h.reconnecting || s.deviceOffline(id) {
			continue
		}
		if flag(d, "accountMember") && !flag(d, "reconnectDisabled") && s.deviceListReady && time.Now().After(s.retrying[id]) {
			s.connectDevice(id, true, !flag(d, "autoReconnect"))
			continue
		}
		if s.directoryChecking && !h.established {
			continue
		}
		if h.waitingOnline {
			if online, known := s.deviceOnline(d); known && online {
				// A click on an offline device queues one initial attempt, not
				// an infinite retry loop after a failed first connection.
				s.connectDevice(id, h.established, !flag(d, "autoReconnect"))
			}
			continue
		}
		if flag(d, "autoReconnect") && (h.established || h.startupResumed || h.attempt == nil) && time.Now().After(s.retrying[id]) {
			if h.attempt == nil {
				h.startupResumed = true
			}
			s.reconnect(id, true)
		}
	}
}
func (s *State) promptHost() {
	if s.hostAuthorization.GetUntracked() != "" {
		return
	}
	for _, p := range objects(s.host["pending"]) {
		id := str(p, "id")
		if id != "" && !s.prompted[id] {
			s.prompted[id] = true
			s.hostAuthorization.Set(id)
			return
		}
	}
}
func (s *State) copy(value string) {
	if value == "" {
		return
	}
	s.resetImageCopy()
	s.cx.SetClipboard(value)
	if s.copyTimer != nil {
		s.copyTimer()
		s.copyTimer = nil
	}
	s.copiedValue = value
	s.copyVersion++
	version := s.copyVersion
	s.changed()
	// Bind the timer to the workspace, not the button's event scope: the
	// confirmation replaces that button as soon as its label/icon changes.
	s.cx.Post(func() {
		if s.ctx.Err() != nil || s.copyVersion != version {
			return
		}
		s.copyTimer = s.cx.AfterFunc(2*time.Second, func() {
			s.copyTimer = nil
			s.copiedValue = ""
			s.changed()
		})
	})
}
func (s *State) toggleTheme() {
	s.setAppearance(choose(s.cx.Dark(), "light", "dark"))
}

func pairingCode(v Object) string { b, _ := json.Marshal(v); return "agenthub2:" + base64URL(b) }

func (s *State) agentCapabilities() Object {
	s.read()
	id := s.sessionAgent(s.selected)
	for _, p := range s.providers {
		if str(p, "id") == id {
			return object(p["capabilities"])
		}
	}
	return nil
}
func (s *State) agentCapability(name string) bool {
	s.read()
	if d := s.projectDraft(s.selected); d != nil {
		switch name {
		case "fileInput", "imageInput", "composerSettings":
		default:
			return false
		}
	}
	return flag(s.agentCapabilities(), name)
}
func (s *State) answerApproval(a Object, value string) {
	s.approvalAction(a, Object{"decision": "input", "answers": Object{"value": Object{"answers": []string{value}}}})
}
