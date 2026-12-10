// License: GPLv3 Copyright: 2022, Kovid Goyal, <kovid at kovidgoyal.net>

package shm

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime/debug"

	"golang.org/x/sys/unix"
)

var _ = fmt.Print

// ErrFault is returned (wrapped) by the Reader of a shared memory object that
// is mapped into memory when reading it causes a memory fault, which happens
// when the object is truncated by its owner while it is read.
var ErrFault = errors.New("memory fault reading the shared memory object, it was probably truncated")

// Reader reads a shared memory object without mapping it into the caller,
// so the object being truncated by its owner while it is read results in a
// short read or an error, never a SIGBUS.
type Reader interface {
	io.ReaderAt
	// Size is the size of the object when it was opened
	Size() int64
	Close() error
}

type stat_reader interface {
	Reader
	Stat() (fs.FileInfo, error)
}

// file_reader reads with pread() on the file descriptor of the object
type file_reader struct {
	f    *os.File
	size int64
}

func (self *file_reader) ReadAt(p []byte, off int64) (int, error) {
	return self.f.ReadAt(p, off)
}
func (self *file_reader) Size() int64                { return self.size }
func (self *file_reader) Close() error               { return self.f.Close() }
func (self *file_reader) Stat() (fs.FileInfo, error) { return self.f.Stat() }

// mmap_reader is used where the file descriptors of shared memory objects
// cannot be read (macOS). It maps the object and copies from the mapping,
// turning memory faults into errors.
type mmap_reader struct {
	f      *os.File
	region []byte
}

// new_mmap_reader takes ownership of f, closing it on error
func new_mmap_reader(f *os.File, size int64) (*mmap_reader, error) {
	if size < 0 || uint64(size) > uint64(^uint(0)>>1) {
		f.Close()
		return nil, fmt.Errorf("shared memory object %s has invalid size: %d", f.Name(), size)
	}
	ans := &mmap_reader{f: f}
	if size > 0 {
		region, err := unix.Mmap(int(f.Fd()), 0, int(size), unix.PROT_READ, unix.MAP_SHARED)
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("mmap of shared memory object %s failed with error: %w", f.Name(), err)
		}
		ans.region = region
	}
	return ans, nil
}

// The amount copied at a time, so that the number of bytes read before a
// fault is known approximately
const mmap_reader_chunk_size = 64 * 1024

func (self *mmap_reader) ReadAt(p []byte, off int64) (n int, err error) {
	if self.f == nil {
		return 0, fs.ErrClosed
	}
	if off < 0 {
		return 0, fmt.Errorf("negative offset: %d", off)
	}
	if off >= int64(len(self.region)) {
		return 0, io.EOF
	}
	src := self.region[off:]
	defer debug.SetPanicOnFault(debug.SetPanicOnFault(true))
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%w: %v", ErrFault, r)
		}
	}()
	for n < len(p) && n < len(src) {
		n += copy(p[n:min(len(p), n+mmap_reader_chunk_size)], src[n:])
	}
	if n < len(p) {
		err = io.EOF
	}
	return
}

func (self *mmap_reader) Size() int64                { return int64(len(self.region)) }
func (self *mmap_reader) Stat() (fs.FileInfo, error) { return self.f.Stat() }
func (self *mmap_reader) Close() (err error) {
	if self.f == nil {
		return fs.ErrClosed
	}
	if self.region != nil {
		err = unix.Munmap(self.region)
		self.region = nil
	}
	if cerr := self.f.Close(); err == nil {
		err = cerr
	}
	self.f = nil
	return
}

// OpenReader opens the existing shared memory object name for reading,
// without mapping it into memory where possible. name is validated with
// ValidateName() and opened as safely as possible, see Open(), so it can come
// from an untrusted source. Nothing is ever deleted.
func OpenReader(name string) (Reader, error) {
	return open_reader(name)
}

// ReadWithSizeAndUnlink reads the data written by WriteWithSize() at offset
// zero of the shared memory object name and then unlinks it. The callbacks,
// if any, are called with the result of stat() before anything is read and if
// any of them return an error, that error is returned and the object is not
// unlinked. The object is opened with OpenReader(), so name can come from an
// untrusted source.
func ReadWithSizeAndUnlink(name string, file_callback ...func(fs.FileInfo) error) ([]byte, error) {
	r, err := open_reader(name)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	if len(file_callback) > 0 {
		s, err := r.Stat()
		if err != nil {
			return nil, fmt.Errorf("Failed to stat SHM file with error: %w", err)
		}
		for _, f := range file_callback {
			if err = f(s); err != nil {
				return nil, err
			}
		}
	}
	defer func() { _ = ShmUnlink(name) }()
	return read_with_size(r)
}

func read_with_size(r Reader) ([]byte, error) {
	var header [NUM_BYTES_FOR_SIZE]byte
	if n, err := r.ReadAt(header[:], 0); n < len(header) {
		if err == nil || errors.Is(err, io.EOF) {
			err = ErrRegionTooSmall
		}
		return nil, err
	}
	size := int64(binary.BigEndian.Uint32(header[:]))
	if size > r.Size()-NUM_BYTES_FOR_SIZE {
		return nil, ErrRegionTooSmall
	}
	ans := make([]byte, size)
	if n, err := r.ReadAt(ans, NUM_BYTES_FOR_SIZE); int64(n) < size {
		if err == nil || errors.Is(err, io.EOF) {
			err = ErrRegionTooSmall
		}
		return nil, err
	}
	return ans, nil
}
