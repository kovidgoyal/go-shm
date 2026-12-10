// License: GPLv3 Copyright: 2022, Kovid Goyal, <kovid at kovidgoyal.net>

package shm

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"golang.org/x/sys/unix"
)

func test_name() string { return "/go-shm-test-" + RandomFilename() }

// The contents of a file that ReadWithSizeAndUnlink() would accept
func with_size(data []byte) []byte {
	ans := make([]byte, NUM_BYTES_FOR_SIZE+len(data))
	ans[3] = byte(len(data))
	copy(ans[NUM_BYTES_FOR_SIZE:], data)
	return ans
}

func assert_file_unchanged(t *testing.T, path string, data []byte) {
	t.Helper()
	actual, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s was damaged: %v", path, err)
	}
	if !bytes.Equal(actual, data) {
		t.Fatalf("%s was modified", path)
	}
}

func TestTraversalNamesRejected(t *testing.T) {
	victim_data := with_size([]byte("secret"))
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, victim_data, 0600); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, dir := range append(shm_dirs(runtime.GOOS), "/tmp", "/dev/shm") {
		if rel, err := filepath.Rel(dir, victim); err == nil {
			names = append(names, rel, "/"+rel)
		}
	}
	hashed := runtime.GOOS == "openbsd"
	for _, name := range names {
		check := func(which string, err error) {
			t.Helper()
			if err == nil {
				t.Fatalf("%s(%q) succeeded", which, name)
			}
			if is_file_based(runtime.GOOS) && !hashed && !errors.Is(err, ErrInvalidName) {
				t.Fatalf("%s(%q) failed with an error other than ErrInvalidName: %v", which, name, err)
			}
			assert_file_unchanged(t, victim, victim_data)
		}
		m, err := Open(name, 0)
		if err == nil {
			m.Close()
		}
		check("Open", err)
		r, err := OpenReader(name)
		if err == nil {
			r.Close()
		}
		check("OpenReader", err)
		_, err = ReadWithSizeAndUnlink(name)
		check("ReadWithSizeAndUnlink", err)
		check("ShmUnlink", ShmUnlink(name))
	}
}

func TestOpenReader(t *testing.T) {
	data := make([]byte, 3*mmap_reader_chunk_size+17)
	for i := range data {
		data[i] = byte(i)
	}
	mm, err := CreateTemp("go-shm-test-", uint64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer mm.Unlink()
	copy(mm.Slice(), data)
	mm.Close()
	r, err := OpenReader(mm.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if r.Size() < int64(len(data)) { // rounded up to page size on macOS
		t.Fatalf("Wrong size: %d", r.Size())
	}
	buf := make([]byte, len(data))
	if n, err := r.ReadAt(buf, 0); n != len(buf) || (err != nil && err != io.EOF) {
		t.Fatalf("ReadAt failed: %d %v", n, err)
	}
	if !bytes.Equal(buf, data) {
		t.Fatalf("Wrong data read")
	}
	if n, err := r.ReadAt(buf[:10], 7); n != 10 || err != nil || !bytes.Equal(buf[:10], data[7:17]) {
		t.Fatalf("ReadAt at offset failed: %d %v", n, err)
	}
	if n, err := r.ReadAt(buf, r.Size()); n != 0 || err != io.EOF {
		t.Fatalf("ReadAt at end did not return EOF: %d %v", n, err)
	}
}

type has_file interface{ file() *os.File }

func TestOpenReaderTruncated(t *testing.T) {
	if runtime.GOOS == "darwin" {
		// shm objects can only be sized once on macOS, the mmap based reader
		// used there is tested by TestMmapReaderTruncated
		t.Skip("shared memory objects cannot be truncated on macOS")
	}
	const size = 256 * 1024
	mm, err := CreateTemp("go-shm-test-", size)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { mm.Close(); mm.Unlink() }()
	r, err := OpenReader(mm.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err = unix.Ftruncate(int(mm.(has_file).file().Fd()), 100); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, size)
	n, err := r.ReadAt(buf, 0)
	if n >= size || err == nil {
		t.Fatalf("Reading a truncated object did not report a short read: %d %v", n, err)
	}
	// A size header that was valid before truncation
	f := mm.(has_file).file()
	if _, err = f.WriteAt(with_size(make([]byte, 200)), 0); err != nil {
		t.Fatal(err)
	}
	if err = unix.Ftruncate(int(f.Fd()), 100); err != nil {
		t.Fatal(err)
	}
	if _, err = ReadWithSizeAndUnlink(mm.Name()); !errors.Is(err, ErrRegionTooSmall) {
		t.Fatalf("ReadWithSizeAndUnlink of a truncated object did not fail with ErrRegionTooSmall: %v", err)
	}
}

func TestMmapReaderTruncated(t *testing.T) {
	// The reader used on macOS, tested with a regular file so that it runs
	// everywhere
	const size = 4 * mmap_reader_chunk_size
	path := filepath.Join(t.TempDir(), "x")
	if err := os.WriteFile(path, bytes.Repeat([]byte{1}, size), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	r, err := new_mmap_reader(f, size)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	buf := make([]byte, size)
	if n, err := r.ReadAt(buf, 0); n != size || err != nil {
		t.Fatalf("Read failed: %d %v", n, err)
	}
	if err = os.Truncate(path, 100); err != nil {
		t.Fatal(err)
	}
	n, err := r.ReadAt(buf, 0)
	if n >= size || !errors.Is(err, ErrFault) {
		t.Fatalf("Reading a truncated mapping did not fail: %d %v", n, err)
	}
	// and the reader keeps working for the part that still exists
	if n, err := r.ReadAt(buf[:50], 0); n != 50 || err != nil {
		t.Fatalf("Read failed: %d %v", n, err)
	}
	if r.Close() != nil || r.Close() == nil {
		t.Fatalf("Close() did not work")
	}
}

func TestReadWithSizeAndUnlink(t *testing.T) {
	payload := []byte("hello, world")
	mm, err := CreateTemp("go-shm-test-", 64)
	if err != nil {
		t.Fatal(err)
	}
	if err = WriteWithSize(mm, payload, 0); err != nil {
		t.Fatal(err)
	}
	mm.Close()
	callback_err := errors.New("refused")
	if _, err = ReadWithSizeAndUnlink(mm.Name(), func(fs.FileInfo) error { return callback_err }); err != callback_err {
		t.Fatalf("callback error not returned: %v", err)
	}
	data, err := ReadWithSizeAndUnlink(mm.Name(), func(s fs.FileInfo) error {
		if s.Size() < 64 {
			t.Errorf("wrong size in callback: %d", s.Size())
		}
		return nil
	})
	if err != nil || !bytes.Equal(data, payload) {
		t.Fatalf("Wrong data read: %q %v", data, err)
	}
	if _, err = OpenReader(mm.Name()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Object not unlinked: %v", err)
	}
	// A size in the header larger than the object
	mm, err = CreateTemp("go-shm-test-", 64)
	if err != nil {
		t.Fatal(err)
	}
	copy(mm.Slice(), []byte{0xff, 0xff, 0xff, 0xff})
	mm.Close()
	if _, err = ReadWithSizeAndUnlink(mm.Name()); !errors.Is(err, ErrRegionTooSmall) {
		t.Fatalf("Bogus size not rejected: %v", err)
	}
}

func TestEmptyObject(t *testing.T) {
	mm, err := CreateTemp("go-shm-test-", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer mm.Unlink()
	if len(mm.Slice()) != 0 || mm.Flush() != nil || mm.Close() != nil {
		t.Fatalf("Empty object not handled")
	}
	for range 2 {
		m, err := Open(mm.Name(), 0)
		if err != nil {
			t.Fatalf("Opening an empty object failed: %v", err)
		}
		if len(m.Slice()) != 0 {
			t.Fatalf("Empty object has non-empty slice")
		}
		if err = m.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Open(mm.Name(), 10); !errors.Is(err, ErrRegionTooSmall) {
		t.Fatalf("Opening an object with a size larger than it did not fail: %v", err)
	}
	r, err := OpenReader(mm.Name())
	if err != nil {
		t.Fatal(err)
	}
	if r.Size() != 0 {
		t.Fatalf("Empty object has size: %d", r.Size())
	}
	if n, err := r.ReadAt(make([]byte, 1), 0); n != 0 || err != io.EOF {
		t.Fatalf("Reading an empty object did not give EOF: %d %v", n, err)
	}
	r.Close()
	if _, err := ReadWithSizeAndUnlink(mm.Name()); !errors.Is(err, ErrRegionTooSmall) {
		t.Fatalf("ReadWithSizeAndUnlink of an empty object did not fail: %v", err)
	}
	if mm.IsFileSystemBacked() {
		if _, err := os.Stat(mm.FileSystemName()); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("ReadWithSizeAndUnlink did not unlink: %v", err)
		}
	}
}
