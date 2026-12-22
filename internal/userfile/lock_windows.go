package userfile

import (
	"errors"
	"os"
	"syscall"
)

const (
	deleteAccess   = 0x00010000
	deleteOnClose  = 0x04000000
	sharingViolate = syscall.Errno(32)
)

func tryLock(path string) (func(), error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_WRITE|deleteAccess, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL|deleteOnClose, 0)
	if errors.Is(err, sharingViolate) || errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
		return nil, errHeld
	}
	if err != nil {
		return nil, &os.PathError{Op: "lock", Path: path, Err: err}
	}
	return func() { _ = syscall.CloseHandle(h) }, nil
}
