//go:build darwin || linux || freebsd || openbsd || netbsd || dragonfly

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/codexipc"
	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/events"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/rpc"
)

func TestScheduledSessionAfterQuotaFailure(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	p := New(config.Config{DataDir: t.TempDir()}, "", events.New())
	backendFixture(t, p, func(m rpc.Message) (any, *rpc.Error) {
		switch m.Method {
		case "thread/read":
			return json.RawMessage(`{"thread":{"id":"unloaded","status":{"type":"notLoaded"}}}`), nil
		case "thread/turns/list":
			return json.RawMessage(`{"data":[{"id":"last","status":"failed","items":[]}]}`), nil
		case "thread/queue/list", "project/list":
			return json.RawMessage(`{"data":[]}`), nil
		default:
			t.Errorf("preflight issued unexpected RPC %s", m.Method)
			return nil, nil
		}
	})
	f := attachIPCFixture(t, p, nil)
	ctx := provider.WithHistoryItems(provider.WithRecentTurns(t.Context(), 1), 1)
	h, err := p.Transcript(ctx, "unloaded", "")
	if err != nil || h.Session.Status != "notLoaded" || len(h.Turns) != 1 || h.Turns[0].Status != "failed" || h.Queue == nil || h.Queue.State != "ready" {
		t.Fatalf("unexpected history after restart: %+v, %v", h, err)
	}
	if !p.ScheduledSessionReady(ctx, h) {
		t.Fatal("unlocked conversation cannot recover from a failed turn")
	}
	dir := filepath.Join(f.b.home, "thread-writer-locks")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	lock, err := os.Create(filepath.Join(dir, "unloaded.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if p.ScheduledSessionReady(ctx, h) {
		t.Fatal("unloaded history bypassed the live writer")
	}
	h.Session.Status = "systemError"
	if p.ScheduledSessionReady(ctx, h) {
		t.Fatal("held thread without a confirmed owner was considered ready")
	}
	snapshot := func(turn string) {
		f.b.mu.Lock()
		defer f.b.mu.Unlock()
		f.b.followed["unloaded"] = &followedThread{owner: "owner", state: rawJSON(map[string]any{
			"id": "unloaded", "threadRuntimeStatus": map[string]string{"type": "systemError"},
			"turns": []any{map[string]string{"turnId": turn, "status": "failed"}},
		})}
	}
	snapshot("newer")
	if p.ScheduledSessionReady(ctx, h) {
		t.Fatal("stale turn was accepted")
	}
	snapshot("last")
	if !p.ScheduledSessionReady(ctx, h) {
		t.Fatal("owner confirmed the same failed turn")
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if !p.ScheduledSessionReady(ctx, h) {
		t.Fatal("unlocked thread with a terminal error cannot recover")
	}
	p.mu.Lock()
	p.pending["approval"] = pending{approval: provider.Approval{SessionID: "unloaded"}}
	p.mu.Unlock()
	if p.ScheduledSessionReady(ctx, h) {
		t.Fatal("pending approval bypassed")
	}
}

func TestDirectoryUsesLiveAppOwnerWithoutOpeningConversation(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	p := New(config.Config{}, "", events.New())
	backendFixture(t, p, func(m rpc.Message) (any, *rpc.Error) {
		switch m.Method {
		case "thread/turns/list":
			return json.RawMessage(`{"data":[]}`), nil
		case "thread/list":
			return json.RawMessage(`{"data":[{"id":"external","source":"vscode","originator":"Codex Desktop","status":{"type":"notLoaded"}}]}`), nil
		case "project/list":
			return map[string]any{"data": []any{}}, nil
		default:
			t.Errorf("directory issued non-metadata RPC %s", m.Method)
			return nil, nil
		}
	})
	var fixture *ipcFixture
	fixture = attachIPCFixture(t, p, func(m codexipc.Message) (codexipc.Message, bool) {
		if m.Method == "thread-stream-following-changed" {
			var params struct{ Following bool }
			_ = json.Unmarshal(m.Params, &params)
			if params.Following {
				go fixture.snapshot("external", 1, "fixture text remains host-local")
			}
		}
		return codexipc.Message{}, false
	})
	dir := filepath.Join(fixture.b.home, "thread-writer-locks")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "external.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	page, err := p.Sessions(ctx, "")
	if err != nil || len(page.Sessions) != 1 || page.Sessions[0].Status != "running" || page.Sessions[0].ActiveTurnID != "t" {
		t.Fatalf("App execution missing from directory: %+v %v", page, err)
	}
	fixture.send(codexipc.Message{Type: "broadcast", Method: "thread-stream-state-changed", Source: "app-owner", Version: 11, Params: rawJSON(map[string]any{"hostId": "local", "conversationId": "external", "change": map[string]any{
		"type": "snapshot", "revision": 2, "conversationState": map[string]any{"id": "external", "threadRuntimeStatus": map[string]any{"type": "idle"}, "turns": []any{map[string]any{"turnId": "t", "status": "completed"}}},
	}})})
	for {
		page, err = p.Sessions(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		if page.Sessions[0].Status == "completed" {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("completion did not reach the directory")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if page.Sessions[0].ActiveTurnID != "" {
		t.Fatal("completed session retains active turn")
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	page, err = p.Sessions(ctx, "")
	if err != nil || page.Sessions[0].Status != "completed" {
		t.Fatal("writer release lost the final completion", err)
	}
	fixture.b.mu.Lock()
	remaining := len(fixture.b.followed)
	fixture.b.mu.Unlock()
	if remaining != 0 {
		t.Fatal("inactive directory-only follower was not released")
	}
}

func TestLockedMissingOwnerWarnsOnlyAffectedSessionAndClearsOnRecovery(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	p := New(config.Config{}, "", events.New())
	backendFixture(t, p, func(m rpc.Message) (any, *rpc.Error) {
		switch m.Method {
		case "thread/list":
			return json.RawMessage(`{"data":[{"id":"held","source":"vscode"},{"id":"unlocked","source":"vscode"}]}`), nil
		case "thread/read":
			return json.RawMessage(`{"thread":{"id":"held","status":{"type":"notLoaded"}}}`), nil
		case "thread/turns/list", "thread/queue/list", "project/list":
			return json.RawMessage(`{"data":[]}`), nil
		default:
			t.Errorf("availability check reached executor: %s", m.Method)
			return nil, nil
		}
	})
	var misses atomic.Int32
	var reachable atomic.Bool
	var f *ipcFixture
	f = attachIPCFixture(t, p, func(m codexipc.Message) (codexipc.Message, bool) {
		switch m.Method {
		case "thread-owner-discovery":
			if !reachable.Load() {
				misses.Add(1)
				return codexipc.Message{ResultType: "error", Error: "no-client-found"}, true
			}
		case "thread-stream-following-changed":
			go f.snapshot("held", 1, "isolated fixture")
		}
		return codexipc.Message{}, false
	})
	dir := filepath.Join(f.b.home, "thread-writer-locks")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	lock, err := os.Create(filepath.Join(dir, "held.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	checkRows := func(warn bool) {
		t.Helper()
		page, err := p.Sessions(ctx, "")
		if err != nil || len(page.Sessions) != 2 || (page.Sessions[0].WriteAccess == provider.WriteReadOnly) != warn || page.Sessions[1].WriteAccess == provider.WriteReadOnly {
			t.Fatalf("directory/restart availability: %+v %v", page, err)
		}
	}
	checkRows(true)
	if misses.Load() != 2 {
		t.Fatalf("expected two read-only discovery attempts, got %d", misses.Load())
	}
	history, err := p.Transcript(ctx, "held", "")
	if err != nil || history.Session.WriteAccess != provider.WriteReadOnly {
		t.Fatalf("persisted history failed to retain session warning: %+v %v", history.Session, err)
	}
	if batch, err := p.Probe(ctx, "held", "", 0); !errors.Is(err, errOwnerUnreachable) || batch.WriteAccess == provider.WriteAllowed {
		t.Fatalf("probe acknowledged an unreachable owner: %v", err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	checkRows(false)
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	checkRows(true)
	reachable.Store(true)
	if batch, err := p.Probe(ctx, "held", "", 0); err != nil || batch.WriteAccess != provider.WriteAllowed {
		t.Fatalf("recovery probe: %+v, %v", batch, err)
	}
	checkRows(false)
}
