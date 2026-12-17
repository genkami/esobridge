//go:build !darwin && !linux

package host

import "syscall"

// Elsewhere sessions use responseWriter.
const (
	canSelect   = false
	maxSelectFD = 0
)

func selectFDs(n int, r, w *syscall.FdSet) error { return syscall.ENOSYS }
func fdSet(s *syscall.FdSet, fd int)             {}
func fdIsSet(s *syscall.FdSet, fd int) bool      { return false }
