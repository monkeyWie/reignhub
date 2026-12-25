package hubui

import (
	"cmp"
	"encoding/json"
	"github.com/nsgo-dev/nsgo/core"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/pkg/persistence"
)

const (
	groupFlat    = "flat"
	groupProject = "project"
	groupDevice  = "device"
	groupAgent   = "device-agent"
)

type projectSortOrder string

const (
	sortByActivity    projectSortOrder = "activity"
	sortNewestCreated projectSortOrder = "newest"
	sortOldestCreated projectSortOrder = "oldest"
)

func (o projectSortOrder) timestamp(ss Object) int64 {
	if o == sortNewestCreated || o == sortOldestCreated {
		return sessionCreated(ss)
	}
	return sessionRecency(ss)
}

// Unknown times stay last in either direction.
func (o projectSortOrder) compareTime(a, b int64) int {
	if a == 0 || b == 0 || o != sortOldestCreated {
		return cmp.Compare(b, a)
	}
	return cmp.Compare(a, b)
}

func (o projectSortOrder) sortSessions(sessions []Object) {
	slices.SortFunc(sessions, func(a, b Object) int {
		if order := o.compareTime(o.timestamp(a), o.timestamp(b)); order != 0 {
			return order
		}
		return strings.Compare(sessionIdentity(a), sessionIdentity(b))
	})
}

type sidebarPreferences struct {
	Width             core.Points      `json:"width"`
	Sort              projectSortOrder `json:"sort,omitempty"`
	Hidden            bool             `json:"hidden,omitempty"`
	Unread            map[string]bool  `json:"unread,omitempty"`
	View              string           `json:"view,omitempty"`
	Pinned            map[string]int64 `json:"pinned"`
	Collapsed         map[string]bool  `json:"collapsed"`
	Removed           map[string]bool  `json:"removed,omitempty"`
	UncertainRemovals map[string]bool  `json:"uncertainRemovals,omitempty"`
}

func (s *State) loadSidebarPreferences() {
	s.grouping = groupFlat
	s.projectSort = sortByActivity
	s.pinned = map[string]int64{}
	s.unreadSessions = map[string]bool{}
	s.sessionActivity = map[string]string{}
	var p sidebarPreferences
	if raw, ok := s.cx.Storage().GetItem("session-sidebar"); ok && json.Unmarshal([]byte(raw), &p) == nil {
		s.sidebarHidden.Set(p.Hidden)
		if p.Width >= 260 && p.Width <= 480 {
			s.sessionWidth.Set(p.Width)
		}
		if p.Sort == sortNewestCreated || p.Sort == sortOldestCreated {
			s.projectSort = p.Sort
		}
		if p.Unread != nil {
			s.unreadSessions = p.Unread
		}
		if validListView(p.View) {
			s.grouping = p.View
		}
		if p.Pinned != nil {
			s.pinned = p.Pinned
		}
		s.removedSessions = p.Removed
		s.uncertainRemovals = p.UncertainRemovals
		if p.Collapsed != nil {
			s.collapsed = p.Collapsed
		}
	}
}
func (s *State) saveSidebarPreferences() {
	raw, err := json.Marshal(sidebarPreferences{Width: s.sessionWidth.GetUntracked(), Sort: s.projectSort, Hidden: s.sidebarHidden.GetUntracked(), Unread: s.unreadSessions, View: s.grouping, Pinned: s.pinned, Collapsed: s.collapsed, Removed: s.removedSessions, UncertainRemovals: s.uncertainRemovals})
	if err == nil {
		err = s.cx.Storage().SetItem("session-sidebar", string(raw))
	}
	if err != nil {
		s.error = err.Error()
	}
	s.catalogueVersion++
	s.changed()
}
func validListView(value string) bool {
	return value == groupFlat || value == groupProject || value == groupDevice || value == groupAgent
}

func (s *State) setGrouping(value string) {
	if !validListView(value) {
		return
	}
	s.grouping = value
	s.saveSidebarPreferences()
}
func sessionIdentity(session Object) string {
	b, _ := json.Marshal([]string{str(session, "deviceId"), str(session, "providerId"), str(session, "id")})
	return string(b)
}
func (s *State) togglePinned(session Object) {
	key := sessionIdentity(session)
	if s.pinned == nil {
		s.pinned = map[string]int64{}
	}
	if s.pinned[key] != 0 {
		delete(s.pinned, key)
	} else {
		s.pinned[key] = time.Now().UnixMilli()
	}
	s.saveSidebarPreferences()
}
func sessionCreated(session Object) int64 {
	return provider.TimestampMillis(number(session, "createdAt"))
}
func sessionUpdated(session Object) int64 {
	return provider.TimestampMillis(number(session, "updatedAt"))
}

func sessionRecency(session Object) int64 {
	if recent := number(session, "recencyAt"); recent > 0 {
		return recent
	}
	return sessionCreated(session)
}

// Deduplication is confined to an environment and known adapter family. A
// remote conversation with the same vendor ID is still a different session.
func uniqueSessions(sessions []Object) []Object {
	unique := map[string]Object{}
	for _, session := range sessions {
		if !visibleSession(session) {
			continue
		}
		b, _ := json.Marshal([]string{str(session, "deviceId"), agentFamily(str(session, "providerId")), str(session, "id")})
		key := string(b)
		old := unique[key]
		if old == nil || sessionUpdated(session) > sessionUpdated(old) {
			unique[key] = session
		}
	}
	result := make([]Object, 0, len(unique))
	for _, session := range unique {
		result = append(result, session)
	}
	sort.Slice(result, func(i, j int) bool {
		if a, b := sessionCreated(result[i]), sessionCreated(result[j]); a != b {
			return a > b
		}
		return sessionIdentity(result[i]) < sessionIdentity(result[j])
	})
	return result
}
func sessionRunning(session Object) bool {
	switch strings.ToLower(str(session, "status")) {
	case "active", "inprogress", "running", "waiting", "waitingforinput", "waitingforapproval", "needsinput":
		return true
	case "completed", "failed", "interrupted", "idle", "notloaded":
		return false
	}
	return str(session, "activeTurnId") != ""
}
func (s *State) environmentName(target string) string {
	if target == control.LocalTarget {
		return s.messages().LocalDevice()
	}
	for _, d := range s.devices {
		if str(d, "id") == target {
			return deviceName(d)
		}
	}
	return s.messages().UnnamedDevice()
}
func (s *State) providerName(target, id string) string {
	if id == "codex-app" {
		return "Codex"
	}
	for _, p := range s.workspaces[target].providers {
		if str(p, "id") == id && str(p, "name") != "" {
			return str(p, "name")
		}
	}
	for _, p := range s.providers {
		if str(p, "id") == id && str(p, "name") != "" {
			return str(p, "name")
		}
	}
	return id
}

// A hosted child's work changes only the directory indicator. Keep the
// Provider's native status for approvals, steering and interruption.
func (s *State) delegationRunning(session Object) bool {
	target := str(session, "deviceId")
	if target == "" {
		target = s.target
	}
	if target == control.LocalTarget {
		return len(s.delegationParents) > 0 && s.delegationParents[sessionIdentity(session)]
	}
	return flag(session, "delegationRunning") && s.sessionActivity[sessionIdentity(session)] == "running"
}

func (s *State) sessionActive(session Object) bool {
	if !s.delegationRunning(session) && (!sessionRunning(session) || s.sessionActivity[sessionIdentity(session)] != "running") {
		return false
	}
	target := str(session, "deviceId")
	if target == "" {
		target = s.target
	}
	return s.connectionReady(target)
}

func (s *State) directoryWaiting(session Object) bool {
	return sessionWaiting(session) && !s.delegationRunning(session)
}

type sessionTreeNode struct {
	Key, Title, Kind, Path, Target, Provider, Project string
	Sessions                                          []Object
	Children                                          []*sessionTreeNode
	childrenByKey                                     map[string]*sessionTreeNode
	SortTime                                          int64
	Count                                             int
	named                                             bool
	Unread                                            bool
	Active                                            int
	Repositories                                      []string
	Directories                                       []groupDirectory
}

func (s *State) sessionTree(sessions []Object) []*sessionTreeNode {
	return s.sessionTreeBy(sessions, s.grouping)
}

func (s *State) sessionTreeBy(sessions []Object, grouping string) []*sessionTreeNode {
	return s.buildSessionTree(sessions, grouping, sessionProjectKey)
}

func (s *State) buildSessionTree(sessions []Object, grouping string, projectKey func(Object) string) []*sessionTreeNode {
	root := &sessionTreeNode{}
	for _, ss := range sessions {
		target, p := str(ss, "deviceId"), s.sessionAgent(ss)
		dir := projectDirectory(ss)
		project := projectKey(ss)
		levels := []sessionTreeNode{}
		if grouping == groupDevice || grouping == groupAgent {
			levels = append(levels, sessionTreeNode{Key: target, Title: s.environmentName(target), Kind: "device", Target: target})
		}
		if grouping == groupAgent {
			levels = append(levels, sessionTreeNode{Key: p, Title: s.providerName(target, p), Kind: "agent", Target: target, Provider: p})
		}
		levels = append(levels, sessionTreeNode{Key: project, Project: project, Title: dir.Title, Kind: "project", Path: dir.Path, Target: target, Provider: p})
		parent := root
		for _, level := range levels {
			encoded, _ := json.Marshal([]string{parent.Key, level.Kind, level.Key})
			level.Key = string(encoded)
			if parent.childrenByKey == nil {
				parent.childrenByKey = map[string]*sessionTreeNode{}
			}
			found := parent.childrenByKey[level.Key]
			if found == nil {
				copy := level
				found = &copy
				parent.Children = append(parent.Children, found)
				parent.childrenByKey[level.Key] = found
			}
			if level.Kind == "project" && str(object(ss["project"]), "name") != "" && !found.named {
				found.Title = dir.Title
				found.named = true
			}
			found.Count++
			if s.sessionActive(ss) {
				found.Active++
			}
			if level.Kind == "project" {
				found.Repositories, found.Directories = appendProjectDetails(found.Repositories, found.Directories, ss)
			}
			found.Unread = found.Unread || s.sessionUnread(ss)
			found.SortTime = max(found.SortTime, s.projectSort.timestamp(ss))
			if found.Provider != p {
				found.Provider = ""
			}
			if found.Target != target {
				found.Target = ""
				found.Provider = ""
				found.Path = ""
			}
			parent = found
		}
		parent.Sessions = append(parent.Sessions, ss)
	}
	var order func(*sessionTreeNode)
	order = func(node *sessionTreeNode) {
		node.childrenByKey = nil
		s.projectSort.sortSessions(node.Sessions)
		var ready map[string]bool
		if grouping == groupAgent && node.Kind == "device" && s.connectionReady(node.Target) {
			ready = make(map[string]bool)
			for _, agent := range s.workspace(node.Target).providers {
				ready[str(agent, "id")] = agentAvailable(agent)
			}
		}
		sort.Slice(node.Children, func(i, j int) bool {
			a, b := node.Children[i], node.Children[j]
			if order := availabilityOrder(ready[a.Provider], ready[b.Provider]); order != 0 {
				return order < 0
			}
			if order := s.projectSort.compareTime(a.SortTime, b.SortTime); order != 0 {
				return order < 0
			}
			if a.Title != b.Title {
				return a.Title < b.Title
			}
			return a.Key < b.Key
		})
		for _, child := range node.Children {
			order(child)
		}
	}
	order(root)
	return root.Children
}

type directoryRow struct {
	Prompt                                                           *persistence.PromptHit
	ID, Title, Path, Group, Kind, Section, Target, Provider, Project string
	Session                                                          Object
	Header, More, AfterPins                                          bool
	Unread                                                           bool
	Depth, Count                                                     int
	Active                                                           int
	Repositories                                                     []string
	Directories                                                      []groupDirectory
}

func (node *sessionTreeNode) headerRow(depth int) directoryRow {
	return directoryRow{ID: "tree:" + node.Key, Group: node.Key, Title: node.Title, Path: node.Path, Target: node.Target, Provider: node.Provider, Project: node.Project, Kind: node.Kind, Count: node.Count, Depth: depth, Header: true, Unread: node.Unread, Active: node.Active, Repositories: node.Repositories, Directories: node.Directories}
}

func (s *State) sessionWorking(ss Object) bool {
	return !s.directoryWaiting(ss) && s.sessionActive(ss)
}

// Linked children stay accessible from the parent without occupying rows
// in the default list. Explicit pins, search and filters can reveal them.
func (s *State) sidebarSessions() []Object {
	sessions := s.filteredSessions()
	children := s.delegatedChildren()
	if children == nil {
		return sessions
	}
	return slices.DeleteFunc(sessions, func(ss Object) bool {
		key := sessionIdentity(ss)
		return s.pinned[key] == 0 && (flag(ss, "delegated") || children[key] || zcodeScratchSession(ss))
	})
}

func (s *State) sidebarProjectSessions() []Object {
	return slices.DeleteFunc(s.sidebarSessions(), func(ss Object) bool {
		return s.pinned[sessionIdentity(ss)] != 0
	})
}

type sidebarRows struct {
	browse, working       []directoryRow
	emptyID, emptyMessage string
}

func sessionDirectoryRow(section string, ss Object, depth int) directoryRow {
	return directoryRow{ID: section + ":" + sessionIdentity(ss), Title: str(ss, "title"), Path: str(ss, "cwd"), Session: ss, Section: section, Depth: depth}
}

func (s *State) directoryRows() sidebarRows {
	result := s.catalogueRows()
	s.appendPromptRows(&result)
	return result
}

func (s *State) catalogueRows() sidebarRows {
	s.read()
	sessions := s.sidebarSessions()
	var result sidebarRows
	if len(sessions) == 0 {
		if strings.TrimSpace(s.sessionSearch) != "" {
			result.emptyID, result.emptyMessage = "search-empty", s.messages().NoSessionSearchResults()
		} else if s.filters.count() > 0 {
			result.emptyID, result.emptyMessage = "all-filter-empty", s.messages().NoFilterMatches()
		}
		return result
	}
	var rows []directoryRow
	var pinned, working, projects []Object
	for _, ss := range sessions {
		running := s.sessionWorking(ss)
		if running {
			working = append(working, ss)
		}
		if s.pinned[sessionIdentity(ss)] != 0 {
			if !running {
				pinned = append(pinned, ss)
			}
		} else if !running || s.grouping != groupFlat {
			projects = append(projects, ss)
		}
	}
	sortByActivity.sortSessions(working)
	for _, ss := range working {
		result.working = append(result.working, sessionDirectoryRow("working", ss, 0))
	}
	sort.Slice(pinned, func(i, j int) bool {
		a, b := s.pinned[sessionIdentity(pinned[i])], s.pinned[sessionIdentity(pinned[j])]
		if a != b {
			return a > b
		}
		return sessionIdentity(pinned[i]) < sessionIdentity(pinned[j])
	})
	for _, ss := range pinned {
		rows = append(rows, sessionDirectoryRow("pinned", ss, 0))
	}
	if s.grouping == groupFlat {
		s.projectSort.sortSessions(projects)
		for _, ss := range projects {
			rows = append(rows, sessionDirectoryRow("all", ss, 0))
		}
	} else {
		var walk func([]*sessionTreeNode, int)
		walk = func(nodes []*sessionTreeNode, depth int) {
			for _, node := range nodes {
				rows = append(rows, node.headerRow(depth))
				if s.collapsed[node.Key] {
					continue
				}
				walk(node.Children, depth+1)
				for _, ss := range node.Sessions {
					if !s.sessionWorking(ss) {
						rows = append(rows, sessionDirectoryRow("all", ss, depth+1))
					}
				}
			}
		}
		walk(s.sessionTree(projects), 0)
	}
	if len(pinned) > 0 && len(rows) > len(pinned) {
		rows[len(pinned)].AfterPins = true
	}
	result.browse = rows
	return result
}

func sessionWaiting(session Object) bool {
	switch strings.ToLower(str(session, "status")) {
	case "waiting", "waitingforinput", "waitingforapproval", "needsinput":
		return true
	}
	return false
}

// Live selected-session events update the shared summary without changing its
// creation time. Background directories still own all other conversations.
func (s *State) updateSelectedSummary() {
	if s.selected == nil {
		return
	}
	w := s.workspace(s.target)
	for i, row := range w.sessions {
		if str(row, "providerId") != str(s.selected, "providerId") || str(row, "id") != str(s.selected, "id") {
			continue
		}
		next := copyObject(row)
		summary := object(s.transcript["session"])
		if str(summary, "id") == str(row, "id") && str(summary, "providerId") == str(row, "providerId") {
			for k, v := range summary {
				if k == "title" && (strings.TrimSpace(str(row, "title")) != "" || strings.TrimSpace(str(summary, "title")) == "") {
					continue
				}
				// Cached history can arrive after current owner discovery.
				if k != "deviceId" && k != "writeAccess" {
					next[k] = v
				}
			}
		}
		next["recencyAt"] = max(number(row, "recencyAt"), number(next, "recencyAt"))
		turns := objects(s.transcript["turns"])
		if len(turns) > 0 {
			status := str(turns[len(turns)-1], "status")
			if status == "inProgress" {
				next["status"] = "running"
				if sessionWaiting(summary) || len(s.approvals) > 0 {
					next["status"] = "waiting"
				}
				next["activeTurnId"] = str(turns[len(turns)-1], "id")
			} else if status == "completed" || status == "failed" || status == "interrupted" {
				next["status"] = status
				next["activeTurnId"] = ""
			}
		}
		s.observeSessionActivity(s.target, []Object{next})
		if !reflect.DeepEqual(next, row) {
			w.sessions = append([]Object(nil), w.sessions...)
			w.sessions[i] = next
			s.workspaces[s.target] = w
			s.publishWorkspaces()
		}
		return
	}
}

func decodeSessionIdentity(key string) []string {
	var identity []string
	_ = json.Unmarshal([]byte(key), &identity)
	return identity
}
