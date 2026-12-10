// License: GPLv3 Copyright: 2022, Kovid Goyal, <kovid at kovidgoyal.net>

package shm

import (
	"bytes"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// check_shm_dir mirrors _shm_check_fs() from NetBSD lib/librt/shm.c: the
// directory must be on a tmpfs and have mode S_ISVTX|0777, otherwise libc
// fails with ENOTSUP.
func check_shm_dir(fd int, path string) error {
	var sv unix.Statvfs_t
	if err := unix.Fstatvfs1(fd, &sv, unix.ST_NOWAIT); err != nil {
		return &ErrNotSupported{err: &os.PathError{Op: "fstatvfs1", Path: path, Err: err}}
	}
	if fstype, _, _ := bytes.Cut(sv.Fstypename[:], []byte{0}); string(fstype) != "tmpfs" {
		return &ErrNotSupported{err: fmt.Errorf("%s is not a tmpfs but: %s: %w", path, fstype, unix.ENOTSUP)}
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return &ErrNotSupported{err: &os.PathError{Op: "fstat", Path: path, Err: err}}
	}
	const needed = unix.S_ISVTX | 0o777
	if uint32(st.Mode)&needed != needed {
		return &ErrNotSupported{err: fmt.Errorf("%s does not have mode 01777: %w", path, unix.ENOTSUP)}
	}
	return nil
}
