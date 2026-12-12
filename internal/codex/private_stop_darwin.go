//go:build darwin && !ios

package codex

import (
	"bytes"
	"encoding/binary"
	"golang.org/x/sys/unix"
)

func privateSocketPeer(fd int) (int, error) {
	return unix.GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID)
}

func privateProcessArgs(pid int) ([]string, error) {
	data, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return nil, err
	}
	if len(data) < 4 {
		return nil, errPrivateOwner
	}
	count := binary.NativeEndian.Uint32(data[:4])
	if count == 0 || count > 64 {
		return nil, errPrivateOwner
	}
	// KERN_PROCARGS2 starts with the executable path and padding before argv.
	_, data, ok := bytes.Cut(data[4:], []byte{0})
	if !ok {
		return nil, errPrivateOwner
	}
	data = bytes.TrimLeft(data, "\x00")
	args := make([]string, 0, count)
	for range count {
		var arg []byte
		arg, data, ok = bytes.Cut(data, []byte{0})
		if !ok {
			return nil, errPrivateOwner
		}
		args = append(args, string(arg))
	}
	return args, nil
}
