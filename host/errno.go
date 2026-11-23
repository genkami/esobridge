package host

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"strings"
	"syscall"

	"github.com/genkami/llm-lab/esobridge/protocol"
)

// toErrno maps a Go error to a protocol status.
func toErrno(err error) protocol.Errno {
	if err == nil {
		return protocol.OK
	}
	var pe protocol.Errno
	if errors.As(err, &pe) {
		return pe
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return protocol.ETIMEDOUT
	}
	var se syscall.Errno
	if errors.As(err, &se) {
		switch se {
		case syscall.ENOENT:
			return protocol.ENOENT
		case syscall.EEXIST:
			return protocol.EEXIST
		case syscall.EACCES, syscall.EPERM, syscall.EROFS, syscall.ELOOP:
			return protocol.EACCES
		case syscall.ENOTDIR:
			return protocol.ENOTDIR
		case syscall.EISDIR:
			return protocol.EISDIR
		case syscall.ENOTEMPTY:
			return protocol.ENOTEMPTY
		case syscall.EMFILE, syscall.ENFILE:
			return protocol.EMFILE
		case syscall.EINVAL, syscall.ENAMETOOLONG, syscall.EXDEV:
			return protocol.EINVAL
		case syscall.ETIMEDOUT:
			return protocol.ETIMEDOUT
		case syscall.ECONNREFUSED:
			return protocol.ECONNREFUSED
		case syscall.ECONNRESET, syscall.ECONNABORTED:
			return protocol.ECONNRESET
		case syscall.EADDRINUSE:
			return protocol.EADDRINUSE
		case syscall.EPIPE:
			return protocol.EPIPE
		case syscall.EBADF:
			return protocol.EBADF
		}
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return protocol.ENOENT
	case errors.Is(err, fs.ErrExist):
		return protocol.EEXIST
	case errors.Is(err, fs.ErrPermission):
		return protocol.EACCES
	case errors.Is(err, fs.ErrClosed), errors.Is(err, net.ErrClosed):
		return protocol.EBADF
	case errors.Is(err, fs.ErrInvalid):
		return protocol.EINVAL
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return protocol.ETIMEDOUT
	}
	var de *net.DNSError
	if errors.As(err, &de) && de.IsNotFound {
		return protocol.ENOENT
	}
	// os.Root reports attempts to leave the root (for example through a
	// symbolic link) with an unexported error value.
	if strings.Contains(err.Error(), "path escapes from parent") {
		return protocol.EACCES
	}
	return protocol.EIO
}
