package hubui

import (
	"encoding/base64"
	"encoding/json"
	"sort"
	"strings"
)

// Filters are temporary view state. An empty dimension includes everything;
// choices within it are ORed, while dimensions are ANDed.
type sessionFilters struct {
	Devices, Agents, Projects map[string]bool
}

func (f sessionFilters) matches(device, agent string) bool {
	return (len(f.Devices) == 0 || f.Devices[device]) && (len(f.Agents) == 0 || f.Agents[agent])
}

func (f sessionFilters) count() int { return len(f.Devices) + len(f.Agents) + len(f.Projects) }

func assignedProjectID(ss Object) string {
	if flag(ss, "projectAssigned") {
		return str(object(ss["project"]), "id")
	}
	return ""
}

// Only an explicit project spanning distinct host directories needs its own group.
func hasMultipleProjectRoots(ss Object) bool {
	first := ""
	for _, root := range projectRoots(ss) {
		path := projectPath(root)
		if path == "" {
			continue
		}
		if first != "" && first != path {
			return true
		}
		first = path
	}
	return false
}

// The picker groups visible names per device independently of repository ownership.
func projectFilterKey(ss Object) string {
	return str(ss, "deviceId") + "\x00" + strings.TrimSpace(projectDirectory(ss).Title)
}

func sessionProjectKey(ss Object) string {
	identity := []string{"repository", str(ss, "projectKey")}
	if id := assignedProjectID(ss); id != "" && hasMultipleProjectRoots(ss) {
		agent := str(ss, "providerId")
		if agent == projectDraftProvider {
			agent = str(ss, "draftAgent")
		}
		if origin := object(object(ss["project"])["origin"]); str(origin, "id") != "" && str(origin, "provider") != "" {
			agent, id = str(origin, "provider"), str(origin, "id")
		}
		identity = []string{"native", str(ss, "deviceId"), agent, id}
	} else if identity[1] == "" {
		identity = []string{"directory", str(ss, "deviceId"), projectDirectory(ss).Key}
	}
	b, _ := json.Marshal(identity)
	return string(b)
}

func (s *State) filteredSessions() []Object { return s.sessionsMatching(s.filters) }

func (s *State) sessionsMatching(f sessionFilters) []Object {
	return s.matchCatalogue(f, strings.ToLower(strings.TrimSpace(s.sessionSearch)))
}

func (s *State) matchCatalogue(f sessionFilters, query string) []Object {
	result := uniqueSessions(s.sessions)
	filtered := result[:0]
	for _, ss := range result {
		if s.removedSessions[sessionIdentity(ss)] {
			continue
		}
		if f.matches(str(ss, "deviceId"), s.sessionAgent(ss)) &&
			(len(f.Projects) == 0 || f.Projects[projectFilterKey(ss)]) &&
			(query == "" || strings.Contains(strings.ToLower(str(ss, "title")), query)) {
			filtered = append(filtered, ss)
		}
	}
	return filtered
}

func (s *State) filtersChanged() {
	if len(s.filters.Devices) > 0 {
		for key := range s.filters.Projects {
			device, _, _ := strings.Cut(key, "\x00")
			if !s.filters.Devices[device] {
				delete(s.filters.Projects, key)
			}
		}
	}
	s.searchPrompts(promptPageSize)
	s.catalogueVersion++
	s.changed()
}

type sessionFilterOption struct{ Key, Title string }

func (s *State) sessionFilterOptions(dimension string) []sessionFilterOption {
	var options []sessionFilterOption
	if dimension == "device" {
		for _, d := range s.devices {
			id := str(d, "id")
			options = append(options, sessionFilterOption{id, s.environmentName(id)})
		}
		return options
	}
	agents := map[string]string{}
	ready := map[string]bool{}
	for _, ss := range s.sessions {
		id := s.sessionAgent(ss)
		agents[id] = s.providerName(str(ss, "deviceId"), id)
	}
	for _, device := range s.devices {
		target := str(device, "id")
		if s.connectionReady(target) {
			for _, p := range s.workspace(target).providers {
				if agentAvailable(p) {
					ready[str(p, "id")] = true
				}
			}
		}
	}
	return sortedAgentOptions(agents, ready)
}

func sortedAgentOptions(agents map[string]string, ready map[string]bool) []sessionFilterOption {
	var options []sessionFilterOption
	for id, name := range agents {
		options = append(options, sessionFilterOption{id, name})
	}
	sort.Slice(options, func(i, j int) bool {
		a, b := options[i].Key, options[j].Key
		if order := compareAgents(a, b, ready[a], ready[b]); order != 0 {
			return order < 0
		}
		if options[i].Title == options[j].Title {
			return options[i].Key < options[j].Key
		}
		return options[i].Title < options[j].Title
	})
	return options
}

func sessionFilterID(dimension, key string) string {
	return "filter-" + dimension + "-" + base64.RawURLEncoding.EncodeToString([]byte(key))
}
