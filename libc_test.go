// License: GPLv3 Copyright: 2022, Kovid Goyal, <kovid at kovidgoyal.net>
//go:build cgo && (linux || darwin || freebsd || netbsd || openbsd || dragonfly || illumos)

package shm

import (
	"bytes"
	"errors"
	"io/fs"
	"runtime"
	"strings"
	"testing"

	"github.com/kovidgoyal/go-shm/v3/internal/libcshm"
)

// Checks that objects created by libc shm_open() are found by this package and
// the reverse, that is, that the name to object mapping is identical.

func TestLibcCreatesGoReads(t *testing.T) {
	data := []byte("data written by libc")
	base := "go-shm-libc-" + RandomFilename()
	type tc struct{ c_name, go_name string }
	cases := []tc{{"/" + base + "a", "/" + base + "a"}}
	switch runtime.GOOS {
	case "linux", "dragonfly":
		// libc ignores the leading slashes as does this package
		cases = append(cases, tc{base + "b", "/" + base + "b"}, tc{"/" + base + "c", base + "c"})
	case "netbsd", "illumos", "freebsd":
		// libc requires a single leading slash, this package adds it
		cases = append(cases, tc{"/" + base + "c", base + "c"})
	case "openbsd", "darwin":
		// names are used exactly as given, by libc and this package
		cases = append(cases, tc{base + "b", base + "b"})
	}
	for _, c := range cases {
		if err := libcshm.Create(c.c_name, data); err != nil {
			t.Fatalf("libc shm_open(%q) failed: %v", c.c_name, err)
		}
		m, err := Open(c.go_name, uint64(len(data)))
		if err != nil {
			_ = libcshm.Unlink(c.c_name)
			t.Fatalf("Open(%q) of an object created by libc as %q failed: %v", c.go_name, c.c_name, err)
		}
		if !bytes.Equal(m.Slice(), data) {
			t.Errorf("Open(%q) read the wrong data", c.go_name)
		}
		m.Close()
		data2, err := ReadWithSizeAndUnlink(c.go_name, func(fs.FileInfo) error { return errors.New("x") })
		if err == nil || data2 != nil {
			t.Fatalf("callback not called")
		}
		r, err := OpenReader(c.go_name)
		if err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, len(data))
		if n, _ := r.ReadAt(buf, 0); n != len(buf) || !bytes.Equal(buf, data) {
			t.Errorf("OpenReader(%q) read the wrong data", c.go_name)
		}
		r.Close()
		if err = ShmUnlink(c.go_name); err != nil {
			t.Fatalf("ShmUnlink(%q) failed: %v", c.go_name, err)
		}
		if _, err = libcshm.Read(c.c_name); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("libc can still open %q after ShmUnlink(%q): %v", c.c_name, c.go_name, err)
		}
	}
	if runtime.GOOS == "openbsd" || runtime.GOOS == "darwin" {
		name := "/" + base + "d"
		if err := libcshm.Create(name, data); err != nil {
			t.Fatal(err)
		}
		defer libcshm.Unlink(name)
		if _, err := Open(strings.TrimLeft(name, "/"), 0); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("On OpenBSD and macOS names with and without a leading slash must be different objects: %v", err)
		}
	}
}

func TestGoCreatesLibcReads(t *testing.T) {
	data := []byte("data written by go")
	mm, err := CreateTemp("go-shm-libc-", uint64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	copy(mm.Slice(), data)
	mm.Close()
	actual, err := libcshm.Read(mm.Name())
	if err != nil {
		_ = mm.Unlink()
		t.Fatalf("libc shm_open(%q) failed: %v", mm.Name(), err)
	}
	if !bytes.HasPrefix(actual, data) { // rounded up to the page size on macOS
		t.Errorf("libc read the wrong data: %q", actual)
	}
	if err = libcshm.Unlink(mm.Name()); err != nil {
		t.Fatalf("libc shm_unlink(%q) failed: %v", mm.Name(), err)
	}
	if _, err = Open(mm.Name(), 0); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Open(%q) still works after libc shm_unlink(): %v", mm.Name(), err)
	}
}
