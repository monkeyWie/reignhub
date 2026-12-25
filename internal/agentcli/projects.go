package agentcli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/workspace"
)

const (
	autoWorkspace   = "auto"
	currentProject  = "@current"
	deviceWorkspace = "@device"
	repoPrefix      = "@repo-"
)

func isWorkspaceSelector(id string) bool {
	return id == autoWorkspace || id == currentProject || id == deviceWorkspace || strings.HasPrefix(id, repoPrefix)
}

// Only the parent sees its own paths. Selectors bind to checkout identity,
// independent of catalogue order. Paths and selectors never cross the relay.
type checkoutChoice struct {
	Directory string `json:"directory"`
	Current   bool   `json:"current,omitempty"`
	State     string `json:"state"`
	Selector  string `json:"selector,omitempty"`
	key       string
}

// Codex can return an assigned project ID before its listing is populated.
// Resolve only that verified ID, never a project supplied by the caller.
func (s *Server) parentRoots(ctx context.Context, owner string, source provider.Session) (provider.Session, error) {
	pr := source.Project
	if !source.ProjectAssigned || pr == nil || pr.ID == "" || len(pr.Roots) > 0 || pr.Root != "" {
		return source, nil
	}
	params, err := json.Marshal(provider.ProjectRef{Provider: owner, ID: pr.ID})
	var project provider.Project
	if err != nil || s.call(ctx, control.LocalTarget, control.Request{Method: "project.read", Provider: owner, Params: params}, &project) != nil || project.ID != pr.ID {
		return source, errors.New("Cannot verify the parent project directories.")
	}
	source.Project = &project
	return source, nil
}

func checkoutChoices(source provider.Session) []checkoutChoice {
	dirs := []string{source.CWD}
	if p := source.Project; source.ProjectAssigned && p != nil {
		if len(p.Roots) > 0 {
			dirs = append(dirs, p.Roots...)
		} else if p.Root != "" {
			dirs = append(dirs, p.Root)
		}
	}
	var resolver workspace.Resolver
	choices := []checkoutChoice{}
	seen := map[string]bool{}
	for i, dir := range dirs {
		if !filepath.IsAbs(dir) || seen[dir] {
			continue
		}
		seen[dir] = true
		c := checkoutChoice{Directory: dir, Current: i == 0, State: "no-origin", key: resolver.CheckoutKey(dir)}
		if c.key != "" {
			if seen[c.key] {
				continue
			}
			seen[c.key] = true
			digest := sha256.Sum256([]byte(c.key))
			c.Selector = repoPrefix + hex.EncodeToString(digest[:8])
		}
		choices = append(choices, c)
	}
	return choices
}

func (s *Server) match(ctx context.Context, r request) response {
	target, agent := r.Args[1], r.Args[2]
	if target == control.LocalTarget {
		return response{Error: "Use '@current' for this computer."}
	}
	parent, source := s.parent(ctx, r)
	if parent.session == "" {
		return response{Error: "Cannot verify the active session. Run ReignHub directly with the literal device and Agent IDs."}
	}
	source, err := s.parentRoots(ctx, parent.agent, source)
	if err != nil {
		return response{Error: err.Error()}
	}
	choices := checkoutChoices(source)
	var match control.ProjectMatch
	for _, choice := range choices {
		if choice.key != "" {
			match.Keys = append(match.Keys, choice.key)
		}
	}
	if len(match.Keys) == 0 {
		return response{Result: choices}
	}
	params, err := json.Marshal(match)
	var states []string
	if err != nil || s.call(ctx, target, control.Request{Method: "project.match", Provider: agent, Params: params}, &states) != nil || len(states) != len(match.Keys) {
		return response{Error: "Could not verify destination projects. Check the connection and ReignHub on both devices."}
	}
	for i := range choices {
		c := &choices[i]
		if c.key == "" {
			continue
		}
		c.State, states = states[0], states[1:]
		switch c.State {
		case control.MatchUnique:
		case control.MatchMissing, control.MatchAmbiguous:
			c.Selector = ""
		default:
			return response{Error: "Unknown project match result. Stop without submitting."}
		}
	}
	return response{Result: choices}
}

func selectedKeys(source provider.Session, selector string) ([]string, error) {
	if selector == currentProject || selector == autoWorkspace {
		var resolver workspace.Resolver
		key := resolver.CheckoutKey(source.CWD)
		if key == "" {
			return nil, errors.New("No verifiable Git origin for the current workspace. No task created.")
		}
		return []string{key}, nil
	}
	available := map[string]string{}
	for _, c := range checkoutChoices(source) {
		if c.key != "" {
			available[c.Selector] = c.key
		}
	}
	var keys []string
	for _, id := range strings.Split(selector, ",") {
		key, ok := available[id]
		if !ok {
			return nil, errors.New("Invalid, repeated or changed workspace selection. No task created.")
		}
		keys = append(keys, key)
		delete(available, id)
	}
	return keys, nil
}

// Only the verified live parent supplies the directory. Never accept a caller's
// path or resolve a workspace by name, shell working directory or UI selection.
func (s *Server) currentWorkspace(ctx context.Context, owner, agent string, source provider.Session) (provider.CreateOptions, error) {
	var options provider.CreateOptions
	if !filepath.IsAbs(source.CWD) {
		return options, errors.New("Cannot determine the parent working directory. No task created.")
	}
	pr := source.Project
	// An unassigned session or a separate worktree must stay in its own
	// directory. A repository root inferred for grouping may be different.
	if !source.ProjectAssigned || pr == nil || pr.ID == "" || (pr.Root != "" && !workspace.SameProjectRoot(pr.Root, source.CWD)) {
		return provider.CreateOptions{CWD: source.CWD}, nil
	}
	ref := provider.ProjectRef{Provider: owner, ID: pr.ID}
	if pr.Origin != nil {
		ref = *pr.Origin
	}
	method := "project.sync"
	if ref.Provider == agent {
		method = "project.read"
	}
	params, err := json.Marshal(ref)
	if err != nil {
		return options, err
	}
	var project provider.Project
	if s.call(ctx, control.LocalTarget, control.Request{Method: method, Provider: agent, Params: params}, &project) != nil || project.ID == "" {
		return options, errors.New("Cannot confirm the project in the target Agent. No task created. Check ReignHub before retrying.")
	}
	if !workspace.SameProjectRoot(project.Root, source.CWD) {
		return options, errors.New("The project directory changed. No task created. Check the current project in ReignHub.")
	}
	return provider.CreateOptions{ProjectID: project.ID, CWD: project.Root}, nil
}

func (s *Server) delegationCreate(ctx context.Context, target, agent, selector, owner string, source provider.Session, options provider.CreateOptions) (control.Request, error) {
	// Match and create in one host operation. A missing or ambiguous checkout
	// must never degrade to the device's generic workspace.
	if selector == autoWorkspace {
		selector = currentProject
	}
	create := control.Request{Method: "create", Provider: agent, Options: options}
	switch {
	case selector == deviceWorkspace:
		var folder workspace.Folder
		if s.call(ctx, target, control.Request{Method: "directory.workspace", Provider: agent}, &folder) != nil || folder.Path == "" {
			return control.Request{}, errors.New("Cannot confirm the device workspace. No task created. Stop and report the problem.")
		}
		create.Options.CWD = folder.Path
	case selector == currentProject || strings.HasPrefix(selector, repoPrefix):
		if target == control.LocalTarget {
			if selector != currentProject {
				return control.Request{}, errors.New("Use @current on this computer.")
			}
			var err error
			create.Options, err = s.currentWorkspace(ctx, owner, agent, source)
			return create, err
		}
		if selector != currentProject {
			var err error
			source, err = s.parentRoots(ctx, owner, source)
			if err != nil {
				return control.Request{}, err
			}
		}
		keys, err := selectedKeys(source, selector)
		if err != nil {
			return control.Request{}, err
		}
		params, err := json.Marshal(control.ProjectMatch{Keys: keys})
		if err != nil {
			return control.Request{}, err
		}
		create.Method, create.Params = "session.createMatched", params
	}
	return create, nil
}

func creationFailure(err error) string {
	switch control.ErrorCode(err) {
	case control.ProjectMissing:
		return "No exact repository and subdirectory match on that device. No task created."
	case control.ProjectAmbiguous:
		return "Multiple checkouts match on that device. No task created. Stop and ask which checkout to use."
	case control.ProjectUnconfirmed:
		return "The created session did not confirm the matched workspace. No prompt sent. Check ReignHub and do not retry."
	case control.ProjectUnavailable:
		return "Could not verify all destination projects. No task created."
	}
	return "Session creation not confirmed. No prompt sent. Check ReignHub. Do not retry automatically."
}
