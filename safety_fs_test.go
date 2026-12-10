// License: GPLv3 Copyright: 2022, Kovid Goyal, <kovid at kovidgoyal.net>
//go:build linux || netbsd || openbsd || dragonfly || illumos

package shm

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Returns a fresh name and the path of the file libc would use for it
func name_and_path(t *testing.T) (string, string) {
	t.Helper()
	name := test_name()
	path, err := shm_path(name)
	if err != nil {
		t.Skipf("No usable shared memory directory: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(path) })
	return name, path
}

// Runs f with a deadline, so that something that blocks fails the test
// instead of hanging it
func with_deadline(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s blocked", what)
	}
}

func TestFIFORejected(t *testing.T) {
	name, path := name_and_path(t)
	if err := unix.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	check := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, ErrNotRegularFile) {
			t.Errorf("%s of a FIFO did not fail with ErrNotRegularFile: %v", what, err)
		}
		if s, err := os.Lstat(path); err != nil || s.Mode().Type() != fs.ModeNamedPipe {
			t.Fatalf("%s removed the FIFO: %v", what, err)
		}
	}
	with_deadline(t, "Open", func() {
		m, err := Open(name, 0)
		if err == nil {
			m.Close()
		}
		check("Open", err)
	})
	with_deadline(t, "OpenReader", func() {
		r, err := OpenReader(name)
		if err == nil {
			r.Close()
		}
		check("OpenReader", err)
	})
	with_deadline(t, "ReadWithSizeAndUnlink", func() {
		_, err := ReadWithSizeAndUnlink(name)
		check("ReadWithSizeAndUnlink", err)
	})
}

func TestSymlinkRejected(t *testing.T) {
	target_data := with_size([]byte("secret"))
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, target_data, 0600); err != nil {
		t.Fatal(err)
	}
	name, path := name_and_path(t)
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	m, err := Open(name, 0)
	if err == nil {
		m.Close()
		t.Fatalf("Open() followed a symlink")
	}
	r, err := OpenReader(name)
	if err == nil {
		r.Close()
		t.Fatalf("OpenReader() followed a symlink")
	}
	if _, err = ReadWithSizeAndUnlink(name); err == nil {
		t.Fatalf("ReadWithSizeAndUnlink() followed a symlink")
	}
	assert_file_unchanged(t, target, target_data)
	if _, err = os.Lstat(path); err != nil {
		t.Fatalf("The symlink was removed: %v", err)
	}
	// Unlinking removes the symlink itself, like libc does, never its target
	if err = ShmUnlink(name); err != nil {
		t.Fatal(err)
	}
	assert_file_unchanged(t, target, target_data)
}

func TestOpenDoesNotDelete(t *testing.T) {
	// An empty file created by someone else
	name, path := name_and_path(t)
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	m, err := Open(name, 0)
	if err != nil {
		t.Fatal(err)
	}
	m.Close()
	if _, err := Open(name, 4096); err == nil {
		t.Fatalf("Opening with a size larger than the object succeeded")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("Open() deleted an empty object: %v", err)
	}
	// A directory
	name, path = name_and_path(t)
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if m, err = Open(name, 0); !errors.Is(err, ErrNotRegularFile) {
		t.Fatalf("Opening a directory did not fail with ErrNotRegularFile: %v %v", m, err)
	}
	if _, err = ReadWithSizeAndUnlink(name); !errors.Is(err, ErrNotRegularFile) {
		t.Fatalf("ReadWithSizeAndUnlink of a directory did not fail with ErrNotRegularFile: %v", err)
	}
	if s, err := os.Stat(path); err != nil || !s.IsDir() {
		t.Fatalf("Open() deleted a directory: %v", err)
	}
}

func TestFileSystemName(t *testing.T) {
	mm, err := CreateTemp("go-shm-test-", 16)
	if err != nil {
		t.Fatal(err)
	}
	defer mm.Close()
	defer mm.Unlink()
	path, err := shm_path(mm.Name())
	if err != nil {
		t.Fatal(err)
	}
	if mm.FileSystemName() != path {
		t.Fatalf("FileSystemName() %q != %q", mm.FileSystemName(), path)
	}
	if s, err := os.Stat(path); err != nil || s.Mode().Perm() != 0600 {
		t.Fatalf("Wrong permissions: %v %v", s, err)
	}
}
