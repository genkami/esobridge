package host

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"sort"
	"strings"

	"github.com/genkami/llm-lab/esobridge/protocol"
)

// vfs is the guest's view of the file system: a set of host directories
// mounted at guest paths. Each mount is an os.Root, so no path — however it
// is spelled and whatever symbolic links it crosses — can leave its mount.
type vfs struct {
	mounts []*mount // longest guest path first
}

type mount struct {
	guest string // cleaned absolute path
	root  *os.Root
	ro    bool
}

func newVFS(specs []Mount) (*vfs, error) {
	v := &vfs{}
	seen := map[string]bool{}
	for _, s := range specs {
		if !strings.HasPrefix(s.GuestPath, "/") {
			v.close()
			return nil, fmt.Errorf("mount %q: guest path %q must be absolute", s.HostPath, s.GuestPath)
		}
		guest := path.Clean(s.GuestPath)
		if seen[guest] {
			v.close()
			return nil, fmt.Errorf("mount %q: guest path %q is mounted twice", s.HostPath, guest)
		}
		seen[guest] = true
		root, err := os.OpenRoot(s.HostPath)
		if err != nil {
			v.close()
			return nil, fmt.Errorf("mount %q: %w", s.HostPath, err)
		}
		v.mounts = append(v.mounts, &mount{guest: guest, root: root, ro: s.ReadOnly})
	}
	sort.SliceStable(v.mounts, func(i, j int) bool {
		return len(v.mounts[i].guest) > len(v.mounts[j].guest)
	})
	return v, nil
}

func (v *vfs) close() error {
	var errs []error
	for _, m := range v.mounts {
		errs = append(errs, m.root.Close())
	}
	v.mounts = nil
	return errors.Join(errs...)
}

// resolve maps a guest path to a mount and a path relative to its root.
func (v *vfs) resolve(p []byte) (*mount, string, protocol.Errno) {
	if p == nil {
		return nil, "", protocol.EINVAL // over-long name
	}
	if bytes.IndexByte(p, 0) >= 0 {
		return nil, "", protocol.EINVAL
	}
	clean := path.Clean("/" + string(p))
	for _, m := range v.mounts {
		switch {
		case m.guest == "/":
			if clean == "/" {
				return m, ".", protocol.OK
			}
			return m, clean[1:], protocol.OK
		case clean == m.guest:
			return m, ".", protocol.OK
		case strings.HasPrefix(clean, m.guest) && clean[len(m.guest)] == '/':
			return m, clean[len(m.guest)+1:], protocol.OK
		}
	}
	return nil, "", protocol.ENOENT
}

func (v *vfs) open(p []byte, flags uint8) (handle, protocol.Errno) {
	if !protocol.ValidOpenFlags(flags) {
		return nil, protocol.EINVAL
	}
	m, rel, e := v.resolve(p)
	if e != protocol.OK {
		return nil, e
	}
	wantDir := flags&protocol.OpenDirectory != 0
	osFlags := os.O_RDONLY
	if !wantDir {
		switch flags & (protocol.OpenRead | protocol.OpenWrite) {
		case protocol.OpenWrite:
			osFlags = os.O_WRONLY
		case protocol.OpenRead | protocol.OpenWrite:
			osFlags = os.O_RDWR
		}
		if flags&protocol.OpenWrite != 0 && m.ro {
			return nil, protocol.EACCES
		}
		if flags&protocol.OpenCreate != 0 {
			osFlags |= os.O_CREATE
		}
		if flags&protocol.OpenTrunc != 0 {
			osFlags |= os.O_TRUNC
		}
		if flags&protocol.OpenAppend != 0 {
			osFlags |= os.O_APPEND
		}
		if flags&protocol.OpenExcl != 0 {
			osFlags |= os.O_EXCL
		}
	}
	f, err := m.root.OpenFile(rel, osFlags, 0o644)
	if err != nil {
		return nil, toErrno(err)
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, toErrno(err)
	}
	switch {
	case wantDir && !fi.IsDir():
		f.Close()
		return nil, protocol.ENOTDIR
	case !wantDir && fi.IsDir():
		f.Close()
		return nil, protocol.EISDIR
	case wantDir:
		return &dirHandle{f: f}, protocol.OK
	}
	return &fileHandle{f: f}, protocol.OK
}

func (v *vfs) stat(p []byte) (os.FileInfo, protocol.Errno) {
	m, rel, e := v.resolve(p)
	if e != protocol.OK {
		return nil, e
	}
	fi, err := m.root.Stat(rel)
	return fi, toErrno(err)
}

// resolveMutable resolves a path that is about to be created, removed or
// renamed.
func (v *vfs) resolveMutable(p []byte) (*mount, string, protocol.Errno) {
	m, rel, e := v.resolve(p)
	switch {
	case e != protocol.OK:
		return nil, "", e
	case rel == ".":
		return nil, "", protocol.EINVAL // the mount point itself
	case m.ro:
		return nil, "", protocol.EACCES
	}
	return m, rel, protocol.OK
}

func (v *vfs) mkdir(p []byte) protocol.Errno {
	m, rel, e := v.resolve(p)
	switch {
	case e != protocol.OK:
		return e
	case rel == ".":
		return protocol.EEXIST
	case m.ro:
		return protocol.EACCES
	}
	return toErrno(m.root.Mkdir(rel, 0o755))
}

func (v *vfs) remove(p []byte) protocol.Errno {
	m, rel, e := v.resolveMutable(p)
	if e != protocol.OK {
		return e
	}
	return toErrno(m.root.Remove(rel))
}

func (v *vfs) rename(from, to []byte) protocol.Errno {
	m1, rel1, e := v.resolveMutable(from)
	if e != protocol.OK {
		return e
	}
	m2, rel2, e := v.resolveMutable(to)
	if e != protocol.OK {
		return e
	}
	if m1 != m2 {
		return protocol.EINVAL
	}
	return toErrno(m1.root.Rename(rel1, rel2))
}

func fileType(m os.FileMode) uint8 {
	switch {
	case m.IsRegular():
		return protocol.TypeRegular
	case m.IsDir():
		return protocol.TypeDir
	}
	return protocol.TypeOther
}
