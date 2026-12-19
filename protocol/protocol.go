// Package protocol defines the Esobridge wire protocol: the opcodes, status
// codes and flags, and the encoding of the three primitive types (u8, int and
// bytes) that every request and response is built from.
//
// See docs/protocol.md for the normative description.
package protocol

import (
	"errors"
	"io/fs"
)

// Opcodes.
const (
	OpExit      = 0x01
	OpArgsCount = 0x02
	OpArgsGet   = 0x03
	OpEnvGet    = 0x04
	OpClockGet  = 0x05
	OpRandom    = 0x06
	OpSleep     = 0x07

	OpRead       = 0x10
	OpWrite      = 0x11
	OpClose      = 0x12
	OpSetTimeout = 0x13

	OpOpen    = 0x20
	OpSeek    = 0x21
	OpStat    = 0x22
	OpReaddir = 0x23
	OpMkdir   = 0x24
	OpRemove  = 0x25
	OpRename  = 0x26

	OpListen   = 0x30
	OpAccept   = 0x31
	OpDial     = 0x32
	OpShutdown = 0x33
	OpAddr     = 0x34
)

// Open flags.
const (
	OpenRead      = 0x01
	OpenWrite     = 0x02
	OpenCreate    = 0x04
	OpenTrunc     = 0x08
	OpenAppend    = 0x10
	OpenExcl      = 0x20
	OpenDirectory = 0x40

	openKnown = 0x7f
)

// ValidOpenFlags reports whether flags is a combination accepted by open.
func ValidOpenFlags(flags uint8) bool {
	if flags&^openKnown != 0 {
		return false
	}
	const writeOnly = OpenCreate | OpenTrunc | OpenAppend | OpenExcl
	if flags&OpenDirectory != 0 {
		return flags&(OpenWrite|writeOnly) == 0
	}
	if flags&(OpenRead|OpenWrite) == 0 {
		return false
	}
	if flags&writeOnly != 0 && flags&OpenWrite == 0 {
		return false
	}
	if flags&OpenExcl != 0 && flags&OpenCreate == 0 {
		return false
	}
	return true
}

// File types reported by stat and readdir.
const (
	TypeNone    = 0 // end of directory
	TypeRegular = 1
	TypeDir     = 2
	TypeOther   = 3
)

// Seek origins.
const (
	SeekStart   = 0
	SeekCurrent = 1
	SeekEnd     = 2
)

// Clock identifiers.
const (
	ClockRealtime  = 0
	ClockMonotonic = 1
)

// Shutdown directions.
const (
	ShutdownRead  = 0
	ShutdownWrite = 1
	ShutdownBoth  = 2
)

// Address selectors.
const (
	AddrLocal  = 0
	AddrRemote = 1
)

// Standard handles.
const (
	Stdin  = 0
	Stdout = 1
	Stderr = 2
)

// Limits.
const (
	// MaxChunk is the largest chunk of a bytes value.
	MaxChunk = 255
	// MaxName bounds bytes values that name things (paths, addresses, ...).
	MaxName = 4096
	// MaxRead is the largest number of bytes a single read returns.
	MaxRead = 65535
	// MaxHandles is the size of the handle table.
	MaxHandles = 256
	// PipelineSafe is the largest response a guest may leave unread while it
	// sends its next request.
	PipelineSafe = 1024
)

// Errno is the status byte that starts every response.
type Errno uint8

// Status codes.
const (
	OK Errno = iota
	EINVAL
	EBADF
	ENOENT
	EEXIST
	EACCES
	ENOTDIR
	EISDIR
	EMFILE
	ENOTSUP
	EIO
	ETIMEDOUT
	ECONNREFUSED
	ECONNRESET
	EADDRINUSE
	EPIPE
	ENOTEMPTY
)

var errnoText = [...]struct{ name, desc string }{
	OK:           {"OK", "success"},
	EINVAL:       {"EINVAL", "invalid argument"},
	EBADF:        {"EBADF", "bad handle"},
	ENOENT:       {"ENOENT", "no such file or directory"},
	EEXIST:       {"EEXIST", "already exists"},
	EACCES:       {"EACCES", "permission denied"},
	ENOTDIR:      {"ENOTDIR", "not a directory"},
	EISDIR:       {"EISDIR", "is a directory"},
	EMFILE:       {"EMFILE", "too many open handles"},
	ENOTSUP:      {"ENOTSUP", "operation not supported"},
	EIO:          {"EIO", "input/output error"},
	ETIMEDOUT:    {"ETIMEDOUT", "timed out"},
	ECONNREFUSED: {"ECONNREFUSED", "connection refused"},
	ECONNRESET:   {"ECONNRESET", "connection reset"},
	EADDRINUSE:   {"EADDRINUSE", "address in use"},
	EPIPE:        {"EPIPE", "broken pipe"},
	ENOTEMPTY:    {"ENOTEMPTY", "directory not empty"},
}

// String returns the symbolic name, e.g. "ENOENT".
func (e Errno) String() string {
	if int(e) < len(errnoText) {
		return errnoText[e].name
	}
	return "E" + itoa(int64(e))
}

// Error implements error.
func (e Errno) Error() string {
	if int(e) < len(errnoText) {
		return errnoText[e].desc
	}
	return "unknown error " + itoa(int64(e))
}

// Is lets errors.Is match Errno values against the standard sentinel errors.
func (e Errno) Is(target error) bool {
	switch target {
	case fs.ErrNotExist:
		return e == ENOENT
	case fs.ErrExist:
		return e == EEXIST
	case fs.ErrPermission:
		return e == EACCES
	case fs.ErrInvalid:
		return e == EINVAL
	case fs.ErrClosed:
		return e == EBADF
	}
	return false
}

// Timeout reports whether the error is a timeout (see net.Error).
func (e Errno) Timeout() bool { return e == ETIMEDOUT }

// ErrMalformed reports input that violates the wire format. The stream cannot
// be resynchronised after it.
var ErrMalformed = errors.New("esobridge: malformed message")
