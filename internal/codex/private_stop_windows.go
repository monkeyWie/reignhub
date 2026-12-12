package codex

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"

	"github.com/monkeyWie/reignhub/internal/system"
	"golang.org/x/sys/windows"
)

const canStopPrivateListener = true

// Keep the verified process handle open through termination so a recycled PID
// cannot select a different process. A proxy has different launch arguments.
func stopPrivateListener(ctx context.Context, cli, path string, detach func()) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snap)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	var owner windows.Handle
	defer func() {
		if owner != 0 {
			windows.CloseHandle(owner)
		}
	}()
	for err = windows.Process32First(snap, &entry); err == nil; err = windows.Process32Next(snap, &entry) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), filepath.Base(cli)) {
			continue
		}
		h, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, entry.ProcessID)
		if e != nil {
			continue
		}
		args, e := system.ProcessArgs(h)
		if e != nil || len(args) == 0 || !slices.Equal(args[1:], privateServerArgs(path)) {
			windows.CloseHandle(h)
			continue
		}
		var token windows.Token
		if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &token); err != nil {
			windows.CloseHandle(h)
			return err
		}
		info, err := token.GetTokenUser()
		token.Close()
		if err != nil || !user.User.Sid.Equals(info.User.Sid) {
			windows.CloseHandle(h)
			return errPrivateOwner
		}
		if owner != 0 {
			windows.CloseHandle(h)
			return errPrivateOwner
		}
		owner = h
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return err
	}
	if owner == 0 {
		return errPrivateOwner
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := windows.TerminateProcess(owner, 0); err != nil {
		return err
	}
	detach()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		result, err := windows.WaitForSingleObject(owner, 100)
		if err != nil {
			return err
		}
		if result == windows.WAIT_OBJECT_0 {
			return nil
		}
	}
}
