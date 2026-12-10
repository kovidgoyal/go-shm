// License: GPLv3 Copyright: 2022, Kovid Goyal, <kovid at kovidgoyal.net>

package shm

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"runtime"
	"strings"
)

var _ = fmt.Print

// ErrInvalidName is returned (wrapped) for names of shared memory objects
// that are not acceptable, see ValidateName().
var ErrInvalidName = errors.New("invalid name for a shared memory object")

// ErrNotRegularFile is returned (wrapped) when the file backing a shared
// memory object exists but is not a regular file, for example a FIFO, a
// device or a directory.
var ErrNotRegularFile = errors.New("the shared memory object is not a regular file")

// NAME_MAX for the file systems used for shared memory objects
const fs_name_max = 255

// The longest name accepted where the name is hashed and so has no file
// system limit. OpenBSD libc has no limit at all, this one is arbitrary.
const hashed_name_max = 1023

// Prefixes that libc adds to the names to get the file names, see
// lib/librt/shm.c in NetBSD and usr/src/lib/libc/port/rt/pos4obj.[ch] in
// illumos
const netbsd_prefix = ".shmobj_"
const illumos_prefix = ".SHMD"

// is_file_based reports whether shared memory objects are files in a
// directory on goos, that is, whether SHM_DIR is non empty.
func is_file_based(goos string) bool {
	switch goos {
	case "darwin", "freebsd":
		return false
	}
	return true
}

// shm_dirs returns the directories that libc uses for shared memory objects
// on goos, in order of preference. libc uses the first one that can be opened.
func shm_dirs(goos string) []string {
	switch goos {
	case "linux":
		return []string{"/dev/shm"}
	case "netbsd":
		return []string{"/var/shm"}
	case "dragonfly":
		// posixshm.c falls back to /tmp when /var/run/shm cannot be opened
		return []string{"/var/run/shm", "/tmp"}
	case "openbsd", "illumos":
		return []string{"/tmp"}
	}
	return nil
}

// validate_name implements ValidateName() for goos
func validate_name(goos, name string) error {
	invalid := func(reason string) error {
		return fmt.Errorf("%w: %q %s", ErrInvalidName, name, reason)
	}
	if strings.IndexByte(name, 0) > -1 {
		return invalid("contains a NUL byte")
	}
	base := strings.TrimLeft(name, "/")
	switch base {
	case "":
		return invalid("is empty")
	case ".", "..":
		return invalid("is a reserved name")
	}
	switch goos {
	case "darwin", "freebsd":
		// Kernel objects, the name is passed to the shm_open() syscall as
		// returned by canonical_name(). A / inside the name is allowed, as
		// sandboxed applications on macOS can only use names of the form
		// group-id/name
		if limit := syscall_name_max(goos); len(canonical_name(goos, name)) > limit {
			return invalid(fmt.Sprintf("is longer than %d bytes", limit))
		}
		return nil
	case "openbsd":
		// The file name is the SHA-256 of the name, so the name cannot refer
		// to any other file, and libc accepts any name. Slashes inside
		// the name are therefore allowed, as with libc.
		if len(name) > hashed_name_max {
			return invalid(fmt.Sprintf("is longer than %d bytes", hashed_name_max))
		}
		return nil
	}
	// The name is used to build a path, so it must not be able to refer to
	// anything outside the shared memory directory. This is stricter than
	// DragonFly libc, which accepts .. and slashes.
	if strings.IndexByte(base, '/') > -1 {
		return invalid("contains a / after the leading slashes")
	}
	limit := fs_name_max
	switch goos {
	case "netbsd":
		limit -= len(netbsd_prefix)
	case "illumos":
		// Longer names are mapped by libc to a path based on an MD5 hash in
		// a sub-directory, which is not supported
		limit -= len(illumos_prefix)
	}
	if len(base) > limit {
		return invalid(fmt.Sprintf("is longer than %d bytes", limit))
	}
	return nil
}

func syscall_name_max(goos string) int {
	if goos == "darwin" {
		return 31 // PSHMNAMLEN
	}
	return 1023 // MAXPATHLEN - 1
}

// ValidateName checks that name is acceptable as the name of a shared memory
// object on the current platform, returning an error wrapping ErrInvalidName
// if it is not. All functions in this package that take the name of an
// existing object call it, so names from untrusted sources can be passed to
// them directly.
//
// Rejected everywhere: empty names, names consisting only of slashes, the
// names . and .. (with or without leading slashes), names containing a NUL
// byte and names longer than the platform limit.
//
// Where shared memory objects are files in SHM_DIR (Linux, NetBSD, DragonFly,
// illumos) a / after the leading slashes is also rejected, so a name can never
// refer to a file outside SHM_DIR. On OpenBSD the file name is a hash of
// the name, on macOS and FreeBSD objects are not files, so there a / inside
// the name is allowed. On macOS sandboxed applications must use names of the
// form group-id/name.
func ValidateName(name string) error {
	return validate_name(runtime.GOOS, name)
}

// shm_file_name returns the name of the file that libc uses for the shared
// memory object name, relative to the shared memory directory, see
// shm_dirs(). Only meaningful when is_file_based(goos).
//
//   - glibc/musl: the name without its leading slashes
//   - NetBSD librt: ".shmobj_" + the name without its leading slash. libc
//     requires exactly one leading slash, names without one or with more are
//     normalized to that form here, so they reach the object libc would use
//     for PosixName(name).
//   - OpenBSD libc: hex(SHA-256(name)) + ".shm", the name is hashed exactly as
//     given, so "foo" and "/foo" are different objects, as with libc.
//   - DragonFly libc: the name without its leading slashes
//   - illumos libc: ".SHMD" + the name without its leading slash (like
//     NetBSD, normalized to a single leading slash)
func shm_file_name(goos, name string) (string, error) {
	if err := validate_name(goos, name); err != nil {
		return "", err
	}
	base := strings.TrimLeft(name, "/")
	switch goos {
	case "openbsd":
		return openbsd_shm_file_name(name), nil
	case "netbsd":
		return netbsd_prefix + base, nil
	case "illumos":
		return illumos_prefix + base, nil
	}
	return base, nil
}

// openbsd_shm_file_name mirrors makeshmpath() from OpenBSD libc:
//
//	SHA256Data(origpath, strlen(origpath), buf);
//	snprintf(shmpath, len, "/tmp/%s.shm", buf);
//
// The name is hashed exactly as it was given, without normalization.
// See https://github.com/openbsd/src/blob/master/lib/libc/gen/shm_open.c
func openbsd_shm_file_name(name string) string {
	hash := sha256.Sum256([]byte(name))
	return hex.EncodeToString(hash[:]) + ".shm"
}

// canonical_name returns the form of name that identifies the same object as
// libc shm_open(name) does. It is what MMap.Name() returns for objects opened
// by name and, on macOS and FreeBSD, what is passed to the kernel.
//
//   - macOS: the kernel uses the name verbatim (pshm_get_name() in
//     bsd/kern/posix_shm.c), so "foo" and "/foo" are different objects
//   - OpenBSD: libc hashes the name verbatim
//   - FreeBSD: the kernel requires a leading slash and uses the name
//     verbatim, a slash is prepended to names without one
//   - everywhere else libc strips the leading slashes, or requires exactly
//     one, so PosixName(name) identifies the same object
func canonical_name(goos, name string) string {
	switch goos {
	case "openbsd", "darwin":
		return name
	case "freebsd":
		if strings.HasPrefix(name, "/") {
			return name
		}
		return "/" + name
	}
	return PosixName(name)
}
