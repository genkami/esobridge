package host

import (
	"syscall"
	"unsafe"
)

const (
	canSelect             = true
	maxSelectFD           = len(syscall.FdSet{}.Bits) * bitsPerWord
	unsafeSizeofFdSetWord = unsafe.Sizeof(syscall.FdSet{}.Bits[0])
)

func selectFDs(n int, r, w *syscall.FdSet) error {
	_, err := syscall.Select(n, r, w, nil, nil)
	return err
}
