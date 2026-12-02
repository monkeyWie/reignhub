package hubui

import (
	"encoding/base64"
	"encoding/json"
	"sort"
	"strings"
)

// Filters are temporary view state. An empty dimension includes everything;
// choices within it are ORed, while the two dimensions are ANDed.
type sessionFilters struct {
	Devices, Agents map[string]bool
}

func (f sessionFilters) matches(device, agent string) bool {
	return (len(f.Devices) == 0 || f.Devices[device]) && (len(f.Agents) == 0 || f.Agents[agent])
}

func (f sessionFilters) count() int { return len(f.Devices) + len(f.Agents) }

func sessionProjectKey(ss Object) string {
	identity := []string{"repository", str(ss, "projectKey")}
	if identity[1] == "" {
		identity = []string{"directory", str(ss, "deviceId"), projectDirectory(ss).Key}
	}
	b, _ := json.Marshal(identity)
	return string(b)
}

func (s *State) filteredSessions() []Object { return s.sessionsMatching(s.filters) }

func (s *State) sessionsMatching(f sessionFilters) []Object {
	result := uniqueSessions(s.sessions)
	filtered := result[:0]
	query := strings.ToLower(strings.TrimSpace(s.sessionSearch))
	for _, ss := range result {
		if s.removedSessions[sessionIdentity(ss)] {
			continue
		}
		if f.matches(str(ss, "deviceId"), s.sessionAgent(ss)) &&
			(query == "" || strings.Contains(strings.ToLower(str(ss, "title")), query)) {
			filtered = append(filtered, ss)
		}
	}
	return filtered
}

func (s *State) filtersChanged() {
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
	for _, ss := range s.sessions {
		id := s.sessionAgent(ss)
		agents[id] = s.providerName(str(ss, "deviceId"), id)
	}
	return sortedAgentOptions(agents)
}

func sortedAgentOptions(agents map[string]string) []sessionFilterOption {
	var options []sessionFilterOption
	for id, name := range agents {
		options = append(options, sessionFilterOption{id, name})
	}
	sort.Slice(options, func(i, j int) bool {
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
