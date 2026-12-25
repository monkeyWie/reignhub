//go:build !android && !ios

package bridge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/monkeyWie/reignhub/internal/agentcli"
	"github.com/monkeyWie/reignhub/internal/clienthub"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/swarm"
)

var cliMu sync.Mutex
var cliServers = map[*clienthub.Hub]*agentcli.Server{}
var cliIssues = map[*clienthub.Hub]string{}

var swarmEnabled = map[*clienthub.Hub]bool{}

// Every desktop can issue Device Link requests. Incoming access belongs to
// the remote host, independently of the Agent Swarm preference here.
func configureCLI(h *clienthub.Hub, dir string, choice *bool) error {
	cliMu.Lock()
	defer cliMu.Unlock()
	if err := bridgeContext.Err(); err != nil {
		return err
	}
	marker := filepath.Join(dir, "delegation.disabled")
	info, err := os.Lstat(marker)
	if err != nil && !errors.Is(err, os.ErrNotExist) || err == nil && !info.IsDir() {
		cliIssues[h] = "preference"
		return fmt.Errorf("无法读取连接设置")
	}
	enabled := errors.Is(err, os.ErrNotExist)
	if choice != nil && *choice != enabled {
		if *choice {
			err = os.Remove(marker)
		} else {
			err = os.Mkdir(marker, 0700)
		}
		if err != nil {
			return fmt.Errorf("无法保存连接设置")
		}
		enabled = *choice
	}
	delete(cliIssues, h)
	srv := cliServers[h]
	if srv == nil {
		srv, err = agentcli.StartWithDelegation(bridgeContext, h, h.DB.DB, enabled)
		if err != nil {
			cliIssues[h] = "listener"
			return fmt.Errorf("无法启动本机 Agent 连接，请检查是否已有其他实例运行")
		}
		cliServers[h] = srv
	} else {
		srv.SetDelegation(enabled)
	}
	// The embedded host serves paired controllers through its Dispatcher. Keep
	// the callback on that boundary so a remote watch observes the same task
	// stream as the local controller without opening a second listener.
	hostMu.Lock()
	if embedded := hosts[dir]; embedded != nil && embedded.Dispatcher != nil {
		// Device Link also uses the managed Skill when Agent Swarm is off.
		embedded.Dispatcher.SetDelegationSkill(func() string {
			cliMu.Lock()
			available := cliServers[h] == srv && cliIssues[h] == ""
			cliMu.Unlock()
			if !available {
				return ""
			}
			return agentcli.InstalledSkill()
		})
		// Device Link operations share the activity stream with Agent Swarm
		// links, so it stays available while Agent Swarm is off.
		embedded.Dispatcher.SetOperationHistory(func(ctx context.Context, agent, session, cursor string, local bool) (any, error) {
			return srv.OperationHistory(ctx, agent, session, cursor, local)
		})
		embedded.Dispatcher.SetActivityWatch(func(ctx context.Context, revision string) (any, error) {
			return srv.Watch(ctx, revision)
		})
		embedded.Dispatcher.SetProfileAccess(control.ProfileAccess{Network: h, Resolve: func(ctx context.Context, ref string) (swarm.Profile, error) {
			return swarm.Resolve(ctx, h.DB.DB, ref)
		}})
		embedded.Dispatcher.SetComposerTargets(func(ctx context.Context) ([]control.ComposerTarget, error) {
			return localComposerTargets(ctx, h)
		})
		embedded.Dispatcher.SetDelegationEnabled(enabled)
		if enabled {
			embedded.Dispatcher.SetProfileTargets(func(ctx context.Context) ([]control.ComposerTarget, error) {
				return profileTargets(ctx, h)
			})
		} else {
			embedded.Dispatcher.SetProfileTargets(nil)
		}
	}
	hostMu.Unlock()
	swarmEnabled[h] = enabled
	if err := agentcli.SyncSkills(true); err != nil {
		cliIssues[h] = "skill"
	}
	if !enabled {
		if _, err := h.DB.ExecContext(bridgeContext, "DELETE FROM delegation_tasks"); err != nil {
			cliIssues[h] = "preference"
			return fmt.Errorf("无法清除 Agent 协同记录")
		}
	}
	return nil
}

// The local listener reports Agent Swarm links and Device Link operations.
// Links are empty while Agent Swarm is off.
func watchActivity(ctx context.Context, h *clienthub.Hub, revision string) (any, error) {
	cliMu.Lock()
	srv := cliServers[h]
	cliMu.Unlock()
	if srv == nil {
		return nil, fmt.Errorf("本机 Agent 连接不可用")
	}
	return srv.WatchLocal(ctx, revision)
}

// PrepareDelegationQuit checks the user-scoped listener before a desktop quit.
// Call off the UI thread because configuration also updates Skill files.
func PrepareDelegationQuit() bool {
	cliMu.Lock()
	defer cliMu.Unlock()
	for _, srv := range cliServers {
		if !srv.PrepareQuit() {
			return false
		}
	}
	return true
}

// Remove registrations before releasing the user-scoped listener. A hidden
// window keeps the listener alive and never reaches this path.
func closeCLI() {
	cliMu.Lock()
	defer cliMu.Unlock()
	if len(cliServers) > 0 {
		_ = agentcli.SyncSkills(false)
	}
	for _, srv := range cliServers {
		srv.Close()
	}
	hostMu.Lock()
	for _, embedded := range hosts {
		if embedded.Dispatcher != nil {
			embedded.Dispatcher.SetActivityWatch(nil)
			embedded.Dispatcher.SetOperationHistory(nil)
			embedded.Dispatcher.SetDelegationEnabled(false)
			embedded.Dispatcher.SetProfileTargets(nil)
			embedded.Dispatcher.SetComposerTargets(nil)
			embedded.Dispatcher.SetDelegationSkill(nil)
		}
	}
	hostMu.Unlock()
	clear(cliServers)
	clear(cliIssues)
	clear(swarmEnabled)
}
