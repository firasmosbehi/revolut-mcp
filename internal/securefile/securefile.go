// Package securefile reads files that must be private to the current user:
// the payment policy and request-signing keys.
package securefile

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

var getuid = os.Getuid // replaced in tests

// Read returns up to 1 MiB of a regular, non-symlink file owned by the current
// user, closed to group and others, in a directory only the owner can write.
// Errors never contain file contents.
func Read(path string) ([]byte, error) {
	li, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if li.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("file must not be a symlink")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != getuid() {
		return nil, errors.New("file must be owned by the current user")
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("file must not be accessible by group or others (chmod 600)")
	}
	pi, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	if pi.Mode().Perm()&0o022 != 0 {
		return nil, errors.New("parent directory must not be group or world writable")
	}
	b, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}
	return b, nil
}
