package terminallog

import (
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func moveLog(from *logDirectory, src string, to *logDirectory, dst string) error {
	srcName, err := windows.NewNTUnicodeString(src)
	if err != nil {
		return err
	}
	attrs := windows.OBJECT_ATTRIBUTES{
		RootDirectory: windows.Handle(from.handle.Fd()),
		ObjectName:    srcName,
		Attributes:    windows.OBJ_CASE_INSENSITIVE,
	}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&handle, windows.DELETE|windows.SYNCHRONIZE, &attrs, &status, nil, 0,
		windows.FILE_SHARE_DELETE|windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		windows.FILE_OPEN, windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if e, ok := err.(windows.NTStatus); ok {
		return e.Errno()
	} else if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	dstName, err := windows.UTF16FromString(dst)
	if err != nil {
		return err
	}
	type renameInfo struct {
		replace uint32
		root    windows.Handle
		length  uint32
		name    [1]uint16
	}
	var layout renameInfo
	length := uint32((len(dstName) - 1) * 2)
	buf := make([]byte, int(unsafe.Offsetof(layout.name))+int(length)+2)
	record := (*renameInfo)(unsafe.Pointer(&buf[0]))
	record.root, record.length = windows.Handle(to.handle.Fd()), length
	copy(unsafe.Slice(&record.name[0], len(dstName)), dstName)
	err = windows.NtSetInformationFile(handle, &status, &buf[0], uint32(len(buf)), windows.FileRenameInformation)
	if e, ok := err.(windows.NTStatus); ok {
		return e.Errno()
	}
	return err
}

func setFileTimes(f *os.File, mtime time.Time) error {
	t := windows.NsecToFiletime(mtime.UnixNano())
	return windows.SetFileTime(windows.Handle(f.Fd()), nil, &t, &t)
}
