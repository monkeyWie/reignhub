//go:build (darwin && !ios) || (linux && !android)

package agentcli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/delegation"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/terminal"
)

type directHub struct {
	denied    atomic.Bool
	received  []byte
	download  []byte
	paused    chan struct{}
	resume    chan struct{}
	mismatch  bool
	uncertain bool
}

func (h *directHub) List() ([]map[string]any, error) {
	return []map[string]any{{"id": "remote", "connected": true, "name": "Lab Mac", "platform": "darwin", "deviceLink": true}}, nil
}

func (h *directHub) Call(_ context.Context, target string, r control.Request) (any, error) {
	if target == control.LocalTarget && r.Method == "transcript" && r.Session == "parent" {
		turn := provider.Turn{ID: "active", Status: "inProgress"}
		return provider.Transcript{Session: provider.Session{ID: "parent"}, Turns: []provider.Turn{turn}}, nil
	}
	if target != "remote" {
		return nil, errors.New("unexpected route")
	}
	if h.denied.Load() {
		return nil, &control.ResponseError{Code: "DEVICE_LINK_DENIED", Message: "denied"}
	}
	var f terminal.FileRequest
	_ = json.Unmarshal(r.Params, &f)
	switch r.Method {
	case "deviceLink.exec":
		if h.uncertain {
			return nil, &control.ResponseError{Code: control.WriteOutcomeUnknown, Message: "private error"}
		}
		return terminal.CommandResult{ExitCode: 2, Stdout: "private output", Truncated: true}, nil
	case "deviceLink.fileOpen":
		if !f.Write {
			f.Size = int64(len(h.download))
		}
		return terminal.FileResult{ID: strings.Repeat("a", 64), Size: f.Size}, nil
	case "deviceLink.fileBlock":
		if h.download != nil {
			if h.paused != nil && f.Offset > 0 {
				close(h.paused)
				<-h.resume
			}
			return terminal.FileResult{Data: h.download[f.Offset:min(f.Offset+terminal.BlockSize, int64(len(h.download)))]}, nil
		}
		h.received = append(h.received, f.Data...)
		return terminal.FileResult{}, nil
	case "deviceLink.fileFinish":
		sum := sha256.Sum256(h.received)
		if h.download != nil && !h.mismatch {
			sum = sha256.Sum256(h.download)
		}
		return terminal.FileResult{SHA256: hex.EncodeToString(sum[:])}, nil
	}
	return nil, errors.New("unsupported")
}

func directServer(t *testing.T) (*Server, *directHub, context.Context) {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "rh-direct-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("HOME", home)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	h := &directHub{}
	s, err := Start(ctx, h, testDB(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, h, ctx
}

func TestDeviceLinkOperationsJoinParentTurn(t *testing.T) {
	s, h, ctx := directServer(t)
	origin := delegation.Origin("claude-code", "parent")
	source := filepath.Join(t.TempDir(), "ReignHub-1.4.dmg")
	data := []byte(strings.Repeat("x", int(terminal.BlockSize)+10))
	if err := os.WriteFile(source, data, 0600); err != nil {
		t.Fatal(err)
	}
	argv := `{"argv":["/usr/bin/hdiutil","attach","/Volumes/Release Disk/ReignHub.dmg"]}`
	if reply := s.runDirect(ctx, request{Args: []string{"exec", "remote"}, Prompt: argv, Origin: origin}); reply.Error != "" {
		t.Fatal(reply.Error)
	}
	if reply := s.runDirect(ctx, request{Args: []string{"push", "remote", source, "/Users/me/Downloads/ReignHub-1.4.dmg"}, Origin: origin}); reply.Error != "" {
		t.Fatal(reply.Error)
	}
	h.denied.Store(true)
	if reply := s.runDirect(ctx, request{Args: []string{"pull", "remote", "/tmp/log.txt", filepath.Join(t.TempDir(), "log.txt")}, Origin: origin}); !strings.Contains(reply.Error, "DEVICE_LINK_DENIED") {
		t.Fatal("denied pull", reply)
	}
	// An unverified caller still runs, but does not appear in a conversation.
	h.denied.Store(false)
	if reply := s.runDirect(ctx, request{Args: []string{"exec", "remote"}, Prompt: argv}); reply.Error != "" {
		t.Fatal(reply.Error)
	}

	snap, err := operationHistory(ctx, s, false)
	if err != nil || len(snap.Operations) != 3 {
		t.Fatalf("operations = %+v, %v", snap.Operations, err)
	}
	exec, push, pull := snap.Operations[0], snap.Operations[1], snap.Operations[2]
	for _, op := range snap.Operations {
		if op.ParentAgent != "claude-code" || op.ParentSession != "parent" || op.ParentTurn != "active" || op.Target != "remote" || op.Finished == 0 {
			t.Fatalf("parent route missing: %+v", op)
		}
	}
	if exec.Kind != "exec" || exec.State != "failed" || exec.ExitCode == nil || *exec.ExitCode != 2 || !exec.Truncated || exec.Name != "hdiutil" {
		t.Fatalf("exec = %+v", exec)
	}
	sum := sha256.Sum256(data)
	if push.Kind != "push" || push.State != "completed" || push.Name != "ReignHub-1.4.dmg" || push.Size != int64(len(data)) || push.Done != push.Size || push.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("push = %+v", push)
	}
	if pull.Kind != "pull" || pull.State != "failed" || pull.Failure != "denied" {
		t.Fatalf("pull = %+v", pull)
	}
	encoded, _ := json.Marshal(snap)
	if strings.Contains(string(encoded), "private output") || strings.Contains(string(encoded), "/Volumes/") || strings.Contains(string(encoded), "/Users/") {
		t.Fatal("command output entered the activity stream")
	}
	restarted := restartController(t, s, h)
	got, err := operationHistory(ctx, restarted, false)
	if err != nil || !reflect.DeepEqual(got.Operations, snap.Operations) {
		t.Fatal("restart changed verified operation cards", err)
	}
}

func operationHistory(ctx context.Context, s *Server, local bool) (OperationPage, error) {
	page, err := s.OperationHistory(ctx, "claude-code", "parent", "", local)
	slices.Reverse(page.Operations)
	return page, err
}

func TestOperationHistoryFollowsSession(t *testing.T) {
	s, h, ctx := directServer(t)
	for i := 1; i <= 151; i++ {
		o := Operation{ID: strconv.Itoa(i), Kind: "exec", Order: uint64(i), ParentAgent: "claude-code", ParentSession: "parent", ParentTurn: "turn", Target: "remote", State: "running"}
		if i == 151 {
			o.ParentSession = "other"
		}
		s.saveOperation(o)
		o.Finished = time.Now().Add(-30 * 24 * time.Hour).UnixMilli()
		o.State = "completed"
		s.saveOperation(o)
	}
	s = restartController(t, s, h)
	snap, err := s.Watch(ctx, "")
	if err != nil || len(snap.Operations) != 0 || s.operationOrder != 151 {
		t.Fatal("history loaded as live activity", err)
	}
	expected := 150
	for cursor := ""; ; {
		page, err := s.OperationHistory(ctx, "claude-code", "parent", cursor, false)
		if err != nil || len(page.Operations) > operationPageSize {
			t.Fatal("page", err)
		}
		for _, op := range page.Operations {
			if op.ID != strconv.Itoa(expected) {
				t.Fatal("missing or unrelated record", op.ID, expected)
			}
			expected--
		}
		if page.Next == "" {
			break
		}
		cursor = page.Next
	}
	if expected != 0 {
		t.Fatal("lost records", expected)
	}
}

func TestDeviceLinkPullWhileSwarmDisabled(t *testing.T) {
	s, h, ctx := directServer(t)
	s.SetDelegation(false)
	h.download = []byte(strings.Repeat("x", terminal.BlockSize+1))
	h.paused, h.resume = make(chan struct{}), make(chan struct{})
	req := request{Args: []string{"pull", "remote", "/private/results.log", "~/local-results.log"}, Origin: delegation.Origin("claude-code", "parent")}
	completed := make(chan response, 1)
	go func() { completed <- s.runDirect(ctx, req) }()
	select {
	case <-h.paused:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	running, err := s.Watch(ctx, "")
	for err == nil && len(running.Operations) == 0 {
		running, err = s.Watch(ctx, running.Revision)
	}
	close(h.resume)
	if err != nil || len(running.Links) != 0 || len(running.Operations) != 1 {
		t.Fatal("missing live download", err)
	}
	op := running.Operations[0]
	if op.State != "running" || op.Path != "" || op.Done != terminal.BlockSize || op.Size != int64(len(h.download)) || op.DeviceName != "Lab Mac" || op.Platform != "darwin" {
		t.Fatalf("progress: %+v", op)
	}
	if r := <-completed; r.Error != "" {
		t.Fatal(r.Error)
	}
	peer, err := operationHistory(ctx, s, false)
	if err != nil || len(peer.Operations) != 1 || peer.Operations[0].Path != "" || peer.Operations[0].State != "completed" {
		t.Fatal("invalid remote download metadata", err)
	}
	local, err := operationHistory(ctx, s, true)
	if err != nil || len(local.Operations) != 1 || local.Operations[0].Path != filepath.Join(os.Getenv("HOME"), "local-results.log") {
		t.Fatal("missing local reveal path", err)
	}
	if data, err := os.ReadFile(local.Operations[0].Path); err != nil || string(data) != string(h.download) {
		t.Fatal("download not published correctly", err)
	}
}

func TestDeviceLinkFailedVerificationAndUncertainExec(t *testing.T) {
	s, h, ctx := directServer(t)
	h.mismatch = true
	h.download = []byte("fixture")
	h.uncertain = true
	origin := delegation.Origin("claude-code", "parent")
	path := filepath.Join(t.TempDir(), "file.log")
	if r := s.runDirect(ctx, request{Args: []string{"pull", "remote", "/tmp/file.log", path}, Origin: origin}); r.Error == "" {
		t.Fatal("accepted a corrupt download")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("corrupt download published")
	}
	if r := s.runDirect(ctx, request{Args: []string{"exec", "remote"}, Prompt: `{"argv":["sh","-c","private script"]}`, Origin: origin}); r.Error == "" {
		t.Fatal("lost acknowledgement treated as success")
	}
	snap, err := operationHistory(ctx, s, true)
	if err != nil || len(snap.Operations) != 2 {
		t.Fatal("missing activity", err)
	}
	file, command := snap.Operations[0], snap.Operations[1]
	if file.State != "failed" || file.Failure != "checksum" || file.Path != "" || file.SHA256 != "" || command.State != "unconfirmed" || command.Name != "sh" {
		t.Fatalf("unexpected outcomes: %+v", snap.Operations)
	}
	b, _ := json.Marshal(snap)
	if strings.Contains(string(b), "private") {
		t.Fatal("sensitive command metadata in watch")
	}
}

func TestDeviceLinkRestartWhileSwarmDisabled(t *testing.T) {
	s, h, ctx := directServer(t)
	s.SetDelegation(false)
	req := request{Args: []string{"exec", "remote"}, Origin: delegation.Origin("claude-code", "parent"), Prompt: `{"argv":["echo","sensitive"]}`}
	op := s.beginOperation(ctx, req, terminal.Command{Argv: []string{"echo", "sensitive"}})
	<-op.resolved
	s.Close()
	restarted, err := StartWithDelegation(ctx, h, s.db, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restarted.Close)
	got, err := operationHistory(ctx, restarted, false)
	if err != nil || len(got.Operations) != 1 {
		t.Fatal("missing interrupted operation", err)
	}
	o := got.Operations[0]
	if o.ID != op.ID || o.Name != "echo" || o.State != "unconfirmed" || o.Finished == 0 {
		t.Fatal("unsafe recovery", o)
	}
	if reply := restarted.runDirect(ctx, req); reply.Error != "" {
		t.Fatal(reply.Error)
	}
	again := restartController(t, restarted, h)
	next, err := operationHistory(ctx, again, false)
	if err != nil || len(next.Operations) != 2 || next.Operations[0].Finished != o.Finished || next.Operations[1].Order <= o.Order {
		t.Fatal("operation identity or order changed", err)
	}
}
