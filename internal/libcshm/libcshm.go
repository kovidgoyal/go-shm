// License: GPLv3 Copyright: 2022, Kovid Goyal, <kovid at kovidgoyal.net>
//go:build cgo && (linux || darwin || freebsd || netbsd || openbsd || dragonfly || illumos)

// Package libcshm calls the libc shm_open() and shm_unlink(), it exists only
// so that the tests can check that go-shm interoperates with libc, cgo cannot
// be used in test files.
package libcshm

/*
#cgo linux netbsd LDFLAGS: -lrt
#include <errno.h>
#include <fcntl.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <unistd.h>

static int create_shm(const char *name, const void *data, size_t sz) {
	int fd = shm_open(name, O_CREAT | O_EXCL | O_RDWR, 0600);
	if (fd < 0) return errno;
	if (ftruncate(fd, sz) != 0) { int e = errno; close(fd); shm_unlink(name); return e; }
	void *m = mmap(NULL, sz, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
	if (m == MAP_FAILED) { int e = errno; close(fd); shm_unlink(name); return e; }
	memcpy(m, data, sz);
	munmap(m, sz);
	close(fd);
	return 0;
}

// Returns a malloc()ed copy of the object, which must be at least min_sz bytes
static int read_shm(const char *name, void **data, size_t *sz) {
	int fd = shm_open(name, O_RDONLY, 0);
	if (fd < 0) return errno;
	struct stat st;
	if (fstat(fd, &st) != 0) { int e = errno; close(fd); return e; }
	*sz = st.st_size;
	*data = malloc(*sz ? *sz : 1);
	if (*sz) {
		void *m = mmap(NULL, *sz, PROT_READ, MAP_SHARED, fd, 0);
		if (m == MAP_FAILED) { int e = errno; close(fd); free(*data); return e; }
		memcpy(*data, m, *sz);
		munmap(m, *sz);
	}
	close(fd);
	return 0;
}

static int unlink_shm(const char *name) {
	return shm_unlink(name) == 0 ? 0 : errno;
}
*/
import "C"

import (
	"syscall"
	"unsafe"
)

func errno(e C.int) error {
	if e == 0 {
		return nil
	}
	return syscall.Errno(e)
}

// Create creates the shared memory object name with libc shm_open() and
// fills it with data, which must not be empty.
func Create(name string, data []byte) error {
	cname := C.CString(name)
	defer C.free(unsafe.Pointer(cname))
	cdata := C.CBytes(data)
	defer C.free(cdata)
	return errno(C.create_shm(cname, cdata, C.size_t(len(data))))
}

// Read returns the contents of the shared memory object name, opened with
// libc shm_open(). On macOS the size is rounded up to the page size.
func Read(name string) ([]byte, error) {
	cname := C.CString(name)
	defer C.free(unsafe.Pointer(cname))
	var data unsafe.Pointer
	var sz C.size_t
	if err := errno(C.read_shm(cname, &data, &sz)); err != nil {
		return nil, err
	}
	defer C.free(data)
	return C.GoBytes(data, C.int(sz)), nil
}

// Unlink calls libc shm_unlink()
func Unlink(name string) error {
	cname := C.CString(name)
	defer C.free(unsafe.Pointer(cname))
	return errno(C.unlink_shm(cname))
}
