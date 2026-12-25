package agentcli

import (
	"encoding/binary"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// A directory junction works without Developer Mode or symlink privileges.
// Both the Skill and its entries live under the user's local home directory.
func linkSkillDir(source, link string) error {
	if !filepath.IsAbs(source) || len(filepath.VolumeName(source)) != 2 {
		return os.ErrInvalid
	}
	name, err := windows.UTF16FromString(`\??\` + source)
	if err != nil {
		return err
	}
	// REPARSE_DATA_BUFFER with a mount point payload. The substitute name
	// includes its terminator and the print name is an empty UTF-16 string.
	size := 16 + len(name)*2 + 2
	if size > windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE {
		return os.ErrInvalid
	}
	buf := make([]byte, size)
	binary.LittleEndian.PutUint32(buf, windows.IO_REPARSE_TAG_MOUNT_POINT)
	binary.LittleEndian.PutUint16(buf[4:], uint16(size-8))
	binary.LittleEndian.PutUint16(buf[10:], uint16((len(name)-1)*2))
	binary.LittleEndian.PutUint16(buf[12:], uint16(len(name)*2))
	for i, v := range name {
		binary.LittleEndian.PutUint16(buf[16+2*i:], v)
	}
	path, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	if err := os.Mkdir(link, 0700); err != nil {
		return err
	}
	h, err := windows.CreateFile(path, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err == nil {
		var written uint32
		err = windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT, &buf[0], uint32(len(buf)), nil, 0, &written, nil)
		windows.CloseHandle(h)
	}
	if err != nil {
		_ = os.Remove(link)
	}
	return err
}
