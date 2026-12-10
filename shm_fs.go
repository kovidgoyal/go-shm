// License: GPLv3 Copyright: 2022, Kovid Goyal, <kovid at kovidgoyal.net>
//go:build linux || netbsd || openbsd || dragonfly || illumos

package shm

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"golang.org/x/sys/unix"
)

var _ = fmt.Print

type file_based_mmap struct {
	f        *os.File
	pos      int64
	region   []byte
	unlinked bool
	closed   bool
	name     string
}

// open_shm_dir opens the directory libc uses for shared memory objects,
// falling back to the next candidate like libc does on DragonFly.
func open_shm_dir() (fd int, dir string, err error) {
	for _, dir = range shm_dirs(runtime.GOOS) {
		for {
			fd, err = unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
			if err != unix.EINTR {
				break
			}
		}
		if err == nil {
			if err = check_shm_dir(fd, dir); err != nil {
				unix.Close(fd)
				return -1, "", err
			}
			return fd, dir, nil
		}
	}
	return -1, "", &ErrNotSupported{err: &os.PathError{Op: "open", Path: dir, Err: err}}
}

// shm_path returns the path of the file backing the shared memory object
// name, or an error if name is invalid or no shared memory directory exists.
func shm_path(name string) (string, error) {
	fname, err := shm_file_name(runtime.GOOS, name)
	if err != nil {
		return "", err
	}
	dfd, dir, err := open_shm_dir()
	if err != nil {
		return "", err
	}
	unix.Close(dfd)
	return filepath.Join(dir, fname), nil
}

// open_shm_file opens the file backing the shared memory object name, the
// equivalent of libc shm_open(). Only a single path component inside the
// shared memory directory is ever opened, symlinks are not followed, FIFOs
// do not block, and anything other than a regular file is refused.
func open_shm_file(name string, flags int, perm uint32) (*os.File, error) {
	fname, err := shm_file_name(runtime.GOOS, name)
	if err != nil {
		return nil, err
	}
	dfd, dir, err := open_shm_dir()
	if err != nil {
		return nil, err
	}
	defer unix.Close(dfd)
	path := filepath.Join(dir, fname)
	var fd int
	for {
		fd, err = unix.Openat(dfd, fname, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, perm)
		if err != unix.EINTR {
			break
		}
	}
	if err != nil {
		return nil, &os.PathError{Op: "shm_open", Path: path, Err: err}
	}
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return nil, &os.PathError{Op: "fstat", Path: path, Err: err}
	}
	if uint32(st.Mode)&unix.S_IFMT != unix.S_IFREG {
		unix.Close(fd)
		return nil, &os.PathError{Op: "shm_open", Path: path, Err: ErrNotRegularFile}
	}
	if runtime.GOOS == "openbsd" && st.Uid != uint32(os.Geteuid()) {
		// As done by OpenBSD libc
		unix.Close(fd)
		return nil, &os.PathError{Op: "shm_open", Path: path, Err: unix.EPERM}
	}
	// O_NONBLOCK was only needed for the open() itself
	if err = unix.SetNonblock(fd, false); err != nil {
		unix.Close(fd)
		return nil, &os.PathError{Op: "fcntl", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}

// ShmUnlink removes the shared memory object name. name is validated with
// ValidateName() and mapped to the same file as Open() and libc shm_unlink()
// use, so it can come from an untrusted source, it can only ever refer to
// shared memory objects.
func ShmUnlink(name string) error {
	fname, err := shm_file_name(runtime.GOOS, name)
	if err != nil {
		return err
	}
	dfd, dir, err := open_shm_dir()
	if err != nil {
		return err
	}
	defer unix.Close(dfd)
	if err = unix.Unlinkat(dfd, fname, 0); err != nil {
		return &os.PathError{Op: "shm_unlink", Path: filepath.Join(dir, fname), Err: err}
	}
	return nil
}

// file_mmap maps f, taking ownership of it. f is closed on error, but never
// removed.
func file_mmap(f *os.File, size uint64, access AccessFlags, name string) (MMap, error) {
	if size > uint64(^uint(0)>>1) {
		f.Close()
		return nil, fmt.Errorf("size %d of shared memory object %s is too large", size, name)
	}
	region := []byte{}
	if size > 0 {
		var err error
		if region, err = mmap(int(size), access, int(f.Fd()), 0); err != nil {
			f.Close()
			return nil, fmt.Errorf("mmap of shared memory object %s failed with error: %w", name, err)
		}
	}
	return &file_based_mmap{f: f, region: region, name: name}, nil
}

func (self *file_based_mmap) Seek(offset int64, whence int) (ret int64, err error) {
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

func (self *file_based_mmap) Read(b []byte) (n int, err error) {
	return Read(self, b)
}

func (self *file_based_mmap) Write(b []byte) (n int, err error) {
	return Write(self, b)
}

func (self *file_based_mmap) Stat() (fs.FileInfo, error) {
	return self.f.Stat()
}

func (self *file_based_mmap) Name() string {
	return self.name
}

func (self *file_based_mmap) Flush() error {
	if len(self.region) == 0 {
		return nil
	}
	return unix.Msync(self.region, unix.MS_SYNC)
}

func (self *file_based_mmap) FileSystemName() string {
	return self.f.Name()
}

func (self *file_based_mmap) Slice() []byte {
	return self.region
}

func (self *file_based_mmap) file() *os.File { return self.f }

func (self *file_based_mmap) Close() (err error) {
	if !self.closed {
		self.closed = true
		self.f.Close()
		if len(self.region) > 0 {
			err = munmap(self.region)
		}
		self.region = nil
	}
	return err
}

// Unlink removes the shared memory object, by the same name it was opened or
// created with
func (self *file_based_mmap) Unlink() (err error) {
	if self.unlinked {
		return nil
	}
	self.unlinked = true
	return ShmUnlink(self.name)
}

func (self *file_based_mmap) IsFileSystemBacked() bool { return true }

func create_temp(pattern string, size uint64) (ans MMap, err error) {
	var prefix, suffix string
	prefix, suffix, err = prefix_and_suffix(pattern)
	if err != nil {
		return
	}
	var f *os.File
	var name string
	try := 0
	for {
		name = prefix + RandomFilename() + suffix
		if err = ValidateName(name); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrPatternTooLong, err)
		}
		f, err = open_shm_file(name, unix.O_EXCL|unix.O_CREAT|unix.O_RDWR, 0600)
		if err != nil {
			if errors.Is(err, fs.ErrExist) {
				try += 1
				if try > 10000 {
					return nil, &os.PathError{Op: "createtemp", Path: prefix + "*" + suffix, Err: fs.ErrExist}
				}
				continue
			}
			return
		}
		break
	}
	// Only here, for an object that was just created, is anything removed on
	// failure.
	remove := func(string) error { return ShmUnlink(name) }
	if err = truncate_or_unlink(f, size, remove); err != nil {
		return nil, err
	}
	if ans, err = file_mmap(f, size, WRITE, name); err != nil {
		_ = remove(name)
	}
	return
}

func open_reader(name string) (stat_reader, error) {
	f, err := open_shm_file(name, unix.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	s, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("Failed to stat SHM file with error: %w", err)
	}
	return &file_reader{f: f, size: s.Size()}, nil
}

// Open opens the existing shared memory object name read-only and maps size
// bytes of it into memory, or all of it if size is zero. A zero size object is
// returned with an empty Slice(). name is validated with ValidateName(), the
// file backing it is opened without following symlinks or blocking, and
// anything other than a regular file is refused. Open never deletes anything.
//
// The mapping is shared with the owner of the object, if the owner truncates
// it, accessing Slice() causes a SIGBUS. Use OpenReader() to read objects
// from untrusted sources.
func Open(name string, size uint64) (MMap, error) {
	f, err := open_shm_file(name, unix.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	s, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("Failed to stat SHM file with error: %w", err)
	}
	if size, err = check_open_size(size, s.Size()); err != nil {
		f.Close()
		return nil, err
	}
	return file_mmap(f, size, READ, canonical_name(runtime.GOOS, name))
}
