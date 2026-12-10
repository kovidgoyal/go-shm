// License: GPLv3 Copyright: 2022, Kovid Goyal, <kovid at kovidgoyal.net>
//go:build darwin || freebsd

package shm

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

var _ = fmt.Print

// ByteSliceFromString makes a zero terminated byte slice from the string
func ByteSliceFromString(s string) []byte {
	a := make([]byte, len(s)+1)
	copy(a, s)
	return a
}

func BytePtrFromString(s string) *byte {
	a := ByteSliceFromString(s)
	return &a[0]
}

func shm_unlink(name string) (err error) {
	bname := BytePtrFromString(name)
	for {
		_, _, errno := unix.Syscall(unix.SYS_SHM_UNLINK, uintptr(unsafe.Pointer(bname)), 0, 0)
		if errno != unix.EINTR {
			if errno != 0 {
				if errno == unix.ENOENT {
					err = fs.ErrNotExist
				} else {
					err = fmt.Errorf("shm_unlink() failed with error: %w", errno)
				}
			}
			break
		}
	}
	return
}

// ShmUnlink removes the shared memory object name. name is validated with
// ValidateName() so it can come from an untrusted source.
func ShmUnlink(name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	return shm_unlink(canonical_name(runtime.GOOS, name))
}

func shm_open(name string, flags, perm int) (ans *os.File, err error) {
	bname := BytePtrFromString(name)
	var fd uintptr
	var errno unix.Errno
	for {
		fd, _, errno = unix.Syscall(unix.SYS_SHM_OPEN, uintptr(unsafe.Pointer(bname)), uintptr(flags), uintptr(perm))
		if errno != unix.EINTR {
			if errno != 0 {
				err = &os.PathError{Op: "shm_open", Path: name, Err: errno}
			}
			break
		}
	}
	if err == nil {
		ans = os.NewFile(fd, name)
	}
	return
}

type syscall_based_mmap struct {
	f        *os.File
	pos      int64
	region   []byte
	unlinked bool
	closed   bool
}

// syscall_mmap maps f, taking ownership of it. f is closed on error, but the
// object is never unlinked.
func syscall_mmap(f *os.File, size uint64, access AccessFlags) (MMap, error) {
	if size > uint64(^uint(0)>>1) {
		_ = f.Close()
		return nil, fmt.Errorf("size %d of shared memory object %s is too large", size, f.Name())
	}
	region := []byte{}
	if size > 0 {
		var err error
		if region, err = mmap(int(size), access, int(f.Fd()), 0); err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("mmap failed with error: %w", err)
		}
	}
	return &syscall_based_mmap{f: f, region: region}, nil
}

func (self *syscall_based_mmap) Name() string {
	return self.f.Name()
}
func (self *syscall_based_mmap) Stat() (fs.FileInfo, error) {
	return self.f.Stat()
}

func (self *syscall_based_mmap) Flush() error {
	if len(self.region) == 0 {
		return nil
	}
	return unix.Msync(self.region, unix.MS_SYNC)
}

func (self *syscall_based_mmap) file() *os.File { return self.f }

func (self *syscall_based_mmap) Slice() []byte {
	return self.region
}

func (self *syscall_based_mmap) Close() (err error) {
	if !self.closed {
		self.closed = true
		self.f.Close()
		if len(self.region) > 0 {
			err = munmap(self.region)
		}
		self.region = nil
	}
	return
}

func (self *syscall_based_mmap) Unlink() (err error) {
	if self.unlinked {
		return nil
	}
	self.unlinked = true
	return shm_unlink(self.Name())
}

func (self *syscall_based_mmap) Seek(offset int64, whence int) (ret int64, err error) {
	switch whence {
	case io.SeekStart:
		self.pos = offset
	case io.SeekEnd:
		self.pos = int64(len(self.region)) + offset
	case io.SeekCurrent:
		self.pos += offset
	}
	return self.pos, nil
}

func (self *syscall_based_mmap) Read(b []byte) (n int, err error) {
	return Read(self, b)
}

func (self *syscall_based_mmap) Write(b []byte) (n int, err error) {
	return Write(self, b)
}

func (self *syscall_based_mmap) IsFileSystemBacked() bool { return false }
func (self *syscall_based_mmap) FileSystemName() string   { return "" }

func create_temp(pattern string, size uint64) (ans MMap, err error) {
	var prefix, suffix string
	prefix, suffix, err = prefix_and_suffix(pattern)
	if err != nil {
		return
	}
	var f *os.File
	try := 0
	for {
		name := prefix + RandomFilename() + suffix
		if len(name) > SHM_NAME_MAX {
			return nil, ErrPatternTooLong
		}
		f, err = shm_open(name, os.O_EXCL|os.O_CREATE|os.O_RDWR, 0600)
		if err != nil && (errors.Is(err, fs.ErrExist) || errors.Unwrap(err) == unix.EEXIST) {
			try += 1
			if try > 10000 {
				return nil, &os.PathError{Op: "createtemp", Path: prefix + "*" + suffix, Err: fs.ErrExist}
			}
			continue
		}
		break
	}
	if err != nil {
		return nil, err
	}
	// Only here, for an object that was just created, is anything removed on
	// failure.
	if err = truncate_or_unlink(f, size, shm_unlink); err != nil {
		return nil, fmt.Errorf("truncate failed with error: %w", err)
	}
	if ans, err = syscall_mmap(f, size, WRITE); err != nil {
		_ = shm_unlink(f.Name())
	}
	return
}

func open_shm(name string) (*os.File, int64, error) {
	if err := ValidateName(name); err != nil {
		return nil, 0, err
	}
	f, err := shm_open(canonical_name(runtime.GOOS, name), os.O_RDONLY, 0)
	if err != nil {
		return nil, 0, err
	}
	var st unix.Stat_t
	if err = unix.Fstat(int(f.Fd()), &st); err != nil {
		f.Close()
		return nil, 0, fmt.Errorf("Failed to stat SHM object with error: %w", err)
	}
	// FreeBSD reports S_IFREG for shared memory objects, macOS does not
	if runtime.GOOS == "freebsd" && uint32(st.Mode)&unix.S_IFMT != unix.S_IFREG {
		f.Close()
		return nil, 0, &os.PathError{Op: "shm_open", Path: name, Err: ErrNotRegularFile}
	}
	return f, st.Size, nil
}

func open_reader(name string) (stat_reader, error) {
	f, size, err := open_shm(name)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS == "darwin" {
		// shm file descriptors on macOS do not support read()/pread()
		return new_mmap_reader(f, size)
	}
	return &file_reader{f: f, size: size}, nil
}

// Open opens the existing shared memory object name read-only and maps size
// bytes of it into memory, or all of it if size is zero. A zero size object is
// returned with an empty Slice(). name is validated with ValidateName().
// Open never deletes anything.
//
// The mapping is shared with the owner of the object, if the owner truncates
// it, accessing Slice() causes a SIGBUS. Use OpenReader() to read objects
// from untrusted sources.
func Open(name string, size uint64) (MMap, error) {
	f, actual, err := open_shm(name)
	if err != nil {
		return nil, err
	}
	if size, err = check_open_size(size, actual); err != nil {
		f.Close()
		return nil, err
	}
	return syscall_mmap(f, size, READ)
}
