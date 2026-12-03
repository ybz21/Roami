//go:build windows

package okr

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func openNoFollowRead(root *os.Root, name string) (*os.File, error) {
	return openProjectWindowsFile(root, name, windows.FILE_GENERIC_READ, windows.FILE_OPEN)
}

func openNoFollowCreateExcl(root *os.Root, name string) (*os.File, error) {
	return openProjectWindowsFile(root, name, windows.FILE_GENERIC_WRITE, windows.FILE_CREATE)
}

func openNoFollowLock(root *os.Root, name string) (*os.File, error) {
	return openProjectWindowsFile(root, name, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE, windows.FILE_OPEN_IF)
}

func openProjectWindowsFile(root *os.Root, name string, access, disposition uint32) (*os.File, error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	h, err := openWindowsRelative(windows.Handle(dir.Fd()), name, access, disposition, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), filepath.Join(root.Name(), name)), nil
}

func openWindowsRelative(dir windows.Handle, name string, access, disposition, options uint32) (windows.Handle, error) {
	if !fs.ValidPath(name) || !filepath.IsLocal(name) || strings.ContainsAny(name, `\:`) {
		return 0, ErrInvalid
	}
	objectName, err := windows.NewNTUnicodeString(filepath.FromSlash(name))
	if err != nil {
		return 0, err
	}
	attrs := windows.OBJECT_ATTRIBUTES{
		RootDirectory: dir,
		ObjectName:    objectName,
		Attributes:    windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE,
	}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var handle windows.Handle
	err = windows.NtCreateFile(&handle, access|windows.SYNCHRONIZE, &attrs, &windows.IO_STATUS_BLOCK{}, nil,
		windows.FILE_ATTRIBUTE_NORMAL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		disposition, options|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	return handle, windowsFileError(err)
}

func windowsFileError(err error) error {
	if status, ok := err.(windows.NTStatus); ok {
		return status.Errno()
	}
	return err
}

func renameInDir(directory *os.Root, oldName, newName string) error {
	return changeWindowsEntry(directory, oldName, newName, windows.DELETE, windows.FileRenameInformation, true)
}

func linkInDir(directory *os.Root, oldName, newName string) error {
	const fileLinkInformation = 11
	return changeWindowsEntry(directory, oldName, newName, windows.FILE_WRITE_ATTRIBUTES, fileLinkInformation, false)
}

func changeWindowsEntry(directory *os.Root, oldName, newName string, access, class uint32, replace bool) error {
	if oldName == "." || newName == "." || !filepath.IsLocal(newName) || strings.ContainsAny(oldName+newName, `/\:`) {
		return ErrInvalid
	}
	dir, err := directory.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	parent := windows.Handle(dir.Fd())
	handle, err := openWindowsRelative(parent, oldName, access, windows.FILE_OPEN, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	name, err := windows.UTF16FromString(newName)
	if err != nil {
		return err
	}
	// The rename and link information structures share this layout on supported architectures.
	info := struct {
		replace    uint8
		directory  windows.Handle
		nameLength uint32
		name       [256]uint16
	}{directory: parent}
	if len(name) > len(info.name) {
		return ErrInvalid
	}
	if replace {
		info.replace = 1
	}
	info.nameLength = uint32((len(name) - 1) * 2)
	copy(info.name[:], name)
	return windowsFileError(windows.NtSetInformationFile(handle, &windows.IO_STATUS_BLOCK{},
		(*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), class))
}

func syncProjectDirectory(*os.Root, string) error { return nil }
