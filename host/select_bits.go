//go:build darwin || linux

package host

import "syscall"

const bitsPerWord = 8 * int(unsafeSizeofFdSetWord)

func fdSet(s *syscall.FdSet, fd int) { s.Bits[fd/bitsPerWord] |= 1 << uint(fd%bitsPerWord) }
func fdIsSet(s *syscall.FdSet, fd int) bool {
	return s.Bits[fd/bitsPerWord]&(1<<uint(fd%bitsPerWord)) != 0
}
