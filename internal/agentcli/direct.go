package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/device"
	"github.com/monkeyWie/reignhub/internal/terminal"
)

func directCommand(name string) bool { return name == "exec" || name == "push" || name == "pull" }

func (s *Server) runDirect(ctx context.Context, r request) response {
	s.mu.Lock()
	if s.quitting || s.directCount >= 4 {
		s.mu.Unlock()
		return response{Error: "Device Link is busy. Nothing was sent."}
	}
	s.directCount++
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.directCount--; s.mu.Unlock() }()
	a := r.Args
	target := a[1]
	if target == control.LocalTarget {
		return response{Error: "Choose a connected remote computer from agent devices."}
	}
	var cmd terminal.Command
	if a[0] == "exec" && (json.Unmarshal([]byte(r.Prompt), &cmd) != nil || len(cmd.Argv) == 0 || cmd.Argv[0] == "") {
		return response{Error: "Provide JSON with a nonempty argv array and optional cwd on stdin."}
	}
	op := s.beginOperation(ctx, r, cmd)
	result, err := s.performDirect(ctx, target, a, cmd, op)
	s.finishOperation(op, result, err, err != nil && ctx.Err() != nil)
	if err != nil {
		return response{Error: err.Error()}
	}
	return response{Result: result}
}

func (s *Server) performDirect(ctx context.Context, target string, a []string, cmd terminal.Command, op *operation) (any, error) {
	rows, err := s.hub.List()
	ready := false
	for _, row := range rows {
		if row["id"] == target && row["local"] != true {
			s.mu.Lock()
			op.DeviceName, _ = row["name"].(string)
			op.Platform, _ = row["platform"].(string)
			if op.ParentSession != "" {
				s.signalLocked()
			}
			s.mu.Unlock()
			if row["connected"] != true {
				break
			}
			if row["deviceLink"] != true {
				return nil, &directError{"unsupported", "DEVICE_LINK_UNSUPPORTED: Update ReignHub on the target computer and reconnect. Nothing was sent."}
			}
			ready = true
		}
	}
	if err != nil || !ready {
		return nil, &directError{"offline", "Connect the paired computer in ReignHub first."}
	}
	if a[0] == "exec" {
		cmd.ID = device.Random()
		var out terminal.CommandResult
		if err := s.directCall(ctx, target, "deviceLink.exec", cmd, &out); err != nil {
			return nil, err
		}
		return out, nil
	}
	return s.transfer(ctx, target, a[0] == "push", a[2], a[3], op)
}

func (s *Server) directCall(ctx context.Context, target, method string, params, out any) error {
	b, err := json.Marshal(params)
	if err != nil {
		return err
	}
	budget := timeout
	if method == "deviceLink.exec" {
		budget = 130 * time.Second
	}
	call, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	err = s.call(call, target, control.Request{Method: method, Params: b}, out)
	if err == nil {
		return nil
	}
	switch control.ErrorCode(err) {
	case control.WriteOutcomeUnknown:
		return &directError{"unconfirmed", err.Error()}
	case "DEVICE_LINK_CHECKSUM":
		return &directError{"checksum", err.Error()}
	case "DEVICE_LINK_DESTINATION":
		return &directError{"destination", err.Error()}
	case "DEVICE_LINK_DENIED":
		return &directError{"denied", "DEVICE_LINK_DENIED: Enable Device Link in ReignHub Settings → Connection on the target computer."}
	case "DEVICE_LINK_UNSUPPORTED":
		return &directError{"unsupported", "DEVICE_LINK_UNSUPPORTED: Update ReignHub on the target computer and reconnect."}
	}
	var refusal *control.ResponseError
	if errors.As(err, &refusal) {
		return err
	}
	return &directError{"unconfirmed", "Operation not confirmed. Check the destination before attempting any further changes. Do not retry automatically."}
}

func (s *Server) transfer(ctx context.Context, target string, push bool, source, dest string, op *operation) (any, error) {
	var local *terminal.Transfer
	var err error
	open := terminal.FileRequest{Path: source}
	if push {
		local, err = terminal.OpenTransfer(open)
		if err != nil {
			return nil, err
		}
		defer local.Close()
		open = terminal.FileRequest{Path: dest, Write: true, Size: local.Size()}
	}
	var remote terminal.FileResult
	if err = s.directCall(ctx, target, "deviceLink.fileOpen", open, &remote); err != nil {
		return nil, err
	}
	if !validDigest(remote.ID) || remote.Size < 0 {
		return nil, errors.New("Invalid transfer response")
	}
	finished := false
	defer func() {
		if finished {
			return
		}
		cleanup, cancel := context.WithTimeout(s.life, 3*time.Second)
		defer cancel()
		_ = s.directCall(cleanup, target, "deviceLink.fileAbort", terminal.FileRequest{ID: remote.ID}, nil)
	}()
	if !push {
		local, err = terminal.OpenTransfer(terminal.FileRequest{Path: dest, Size: remote.Size, Write: true})
		if err != nil {
			return nil, err
		}
		defer local.Close()
	}
	if remote.Size != local.Size() {
		return nil, errors.New("File size mismatch")
	}
	s.progress(op, 0, remote.Size)
	for offset := int64(0); offset < remote.Size; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		req := terminal.FileRequest{ID: remote.ID, Offset: offset}
		if push {
			req.Data, err = local.Block(offset, nil)
			if err != nil {
				return nil, err
			}
		}
		var block terminal.FileResult
		if err = s.directCall(ctx, target, "deviceLink.fileBlock", req, &block); err != nil {
			return nil, err
		}
		if !push {
			if _, err = local.Block(offset, block.Data); err != nil {
				return nil, err
			}
		}
		offset += min(remote.Size-offset, terminal.BlockSize)
		s.progress(op, offset, remote.Size)
	}
	finish := terminal.FileRequest{ID: remote.ID}
	if push {
		finish.SHA256, err = local.Finish("")
		if err != nil {
			return nil, err
		}
	}
	var out terminal.FileResult
	if err = s.directCall(ctx, target, "deviceLink.fileFinish", finish, &out); err != nil {
		return nil, err
	}
	finished = true
	if push && out.SHA256 != finish.SHA256 {
		return nil, &directError{"unconfirmed", "Destination checksum unconfirmed"}
	}
	if !push {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, err = local.Finish(out.SHA256); err != nil {
			return nil, err
		}
	}
	return transferResult{Size: remote.Size, SHA256: out.SHA256, Path: dest, localPath: local.Destination()}, nil
}
