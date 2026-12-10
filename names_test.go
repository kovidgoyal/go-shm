// License: GPLv3 Copyright: 2022, Kovid Goyal, <kovid at kovidgoyal.net>

package shm

import (
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var all_goos = []string{"linux", "darwin", "freebsd", "netbsd", "openbsd", "dragonfly", "illumos"}

// The path of the object in the preferred shared memory directory of goos
func path_for(goos, name string) (string, error) {
	fname, err := shm_file_name(goos, name)
	if err != nil {
		return "", err
	}
	return filepath.Join(shm_dirs(goos)[0], fname), nil
}

func TestNameToPathMapping(t *testing.T) {
	// The OpenBSD digests are of the names exactly as passed to shm_open(),
	// as hashed by makeshmpath() in OpenBSD libc. Independently verifiable
	// with: printf '/foo' | sha256sum
	const sha_slash_foo = "6f64c6e6261f492ac220b0a4cd9a14c6373181b92a4a8040c1fcde5db31ffc94"
	const sha_foo = "2c26b46b68ffc68ff99b453c1d30413413422d706483bfa0f98a5e886266e7ae"
	type tc struct{ goos, name, path string }
	for _, c := range []tc{
		{"linux", "/foo", "/dev/shm/foo"},
		{"linux", "foo", "/dev/shm/foo"},
		{"linux", "//foo", "/dev/shm/foo"},
		{"linux", "/.foo", "/dev/shm/.foo"},
		{"netbsd", "/foo", "/var/shm/.shmobj_foo"},
		{"netbsd", "foo", "/var/shm/.shmobj_foo"},
		{"netbsd", "//foo", "/var/shm/.shmobj_foo"},
		{"openbsd", "/foo", "/tmp/" + sha_slash_foo + ".shm"},
		{"openbsd", "foo", "/tmp/" + sha_foo + ".shm"},
		{"openbsd", "/../etc/passwd", "/tmp/" + openbsd_shm_file_name("/../etc/passwd")},
		{"dragonfly", "/foo", "/var/run/shm/foo"},
		{"dragonfly", "foo", "/var/run/shm/foo"},
		{"illumos", "/foo", "/tmp/.SHMDfoo"},
		{"illumos", "foo", "/tmp/.SHMDfoo"},
	} {
		actual, err := path_for(c.goos, c.name)
		if err != nil {
			t.Errorf("%s: %q unexpectedly rejected: %v", c.goos, c.name, err)
		} else if actual != c.path {
			t.Errorf("%s: the path for %q was %q instead of %q", c.goos, c.name, actual, c.path)
		}
	}
	if openbsd_shm_file_name("//foo") == openbsd_shm_file_name("/foo") {
		t.Errorf("OpenBSD names must be hashed without normalization, like libc does")
	}
	if d := shm_dirs("dragonfly"); len(d) != 2 || d[1] != "/tmp" {
		t.Errorf("DragonFly must fall back to /tmp like libc, got: %v", d)
	}
	for _, goos := range []string{"darwin", "freebsd"} {
		if is_file_based(goos) || len(shm_dirs(goos)) != 0 {
			t.Errorf("%s must not be file based", goos)
		}
	}
	if runtime.GOOS != "dragonfly" && is_file_based(runtime.GOOS) && shm_dirs(runtime.GOOS)[0] != SHM_DIR {
		t.Errorf("SHM_DIR %q does not match the mapping %q", SHM_DIR, shm_dirs(runtime.GOOS)[0])
	}
	if is_file_based(runtime.GOOS) != (SHM_DIR != "") {
		t.Errorf("SHM_DIR %q does not match is_file_based()", SHM_DIR)
	}
}

func TestCanonicalName(t *testing.T) {
	type tc struct{ goos, name, expected string }
	for _, c := range []tc{
		{"linux", "foo", "/foo"}, {"linux", "//foo", "/foo"},
		{"netbsd", "foo", "/foo"}, {"illumos", "//foo", "/foo"}, {"dragonfly", "foo", "/foo"},
		{"openbsd", "foo", "foo"}, {"openbsd", "//foo", "//foo"},
		{"darwin", "foo", "foo"}, {"darwin", "//foo", "//foo"}, {"darwin", "g/foo", "g/foo"},
		{"freebsd", "foo", "/foo"}, {"freebsd", "/foo", "/foo"}, {"freebsd", "//foo", "//foo"},
	} {
		if actual := canonical_name(c.goos, c.name); actual != c.expected {
			t.Errorf("%s: canonical_name(%q) = %q, expected %q", c.goos, c.name, actual, c.expected)
		}
	}
}

func TestValidateName(t *testing.T) {
	invalid_everywhere := []string{"", "/", "///", ".", "..", "/.", "/..", "//..", "a\x00b", "/\x00"}
	for _, goos := range all_goos {
		for _, name := range invalid_everywhere {
			if err := validate_name(goos, name); !errors.Is(err, ErrInvalidName) {
				t.Errorf("%s: %q not rejected: %v", goos, name, err)
			}
		}
		for _, name := range []string{"a", "/a", "//a", "/.a", "/..a", "/a.b-c_d", "/" + strings.Repeat("x", 20)} {
			if err := validate_name(goos, name); err != nil {
				t.Errorf("%s: %q rejected: %v", goos, name, err)
			}
		}
		slash_ok := goos == "darwin" || goos == "freebsd" || goos == "openbsd"
		for _, name := range []string{"group-id/name", "/group-id/name", "a/", "../../etc/passwd", "/a/../../b"} {
			err := validate_name(goos, name)
			if slash_ok && err != nil {
				t.Errorf("%s: %q rejected: %v", goos, name, err)
			} else if !slash_ok && !errors.Is(err, ErrInvalidName) {
				t.Errorf("%s: %q not rejected: %v", goos, name, err)
			}
		}
	}
	// Length limits
	for goos, limit := range map[string]int{
		"linux": 255, "dragonfly": 255, "netbsd": 255 - len(".shmobj_"), "illumos": 255 - len(".SHMD"),
		"darwin": 30, "freebsd": 1022,
	} {
		ok := "/" + strings.Repeat("x", limit)
		if err := validate_name(goos, ok); err != nil {
			t.Errorf("%s: a name of length %d rejected: %v", goos, limit, err)
		}
		if err := validate_name(goos, ok+"x"); !errors.Is(err, ErrInvalidName) {
			t.Errorf("%s: a name of length %d not rejected", goos, limit+1)
		}
		if is_file_based(goos) {
			if fname, err := shm_file_name(goos, ok); err != nil || len(fname) > 255 {
				t.Errorf("%s: file name too long: %d %v", goos, len(fname), err)
			}
		}
	}
	if err := validate_name("openbsd", strings.Repeat("x", 1024)); !errors.Is(err, ErrInvalidName) {
		t.Errorf("openbsd: overlong name not rejected")
	}
	// The exported function uses the current platform
	err := ValidateName("group-id/name")
	if is_file_based(runtime.GOOS) && runtime.GOOS != "openbsd" {
		if !errors.Is(err, ErrInvalidName) {
			t.Errorf("group-id/name not rejected on %s", runtime.GOOS)
		}
	} else if err != nil {
		t.Errorf("group-id/name rejected on %s: %v", runtime.GOOS, err)
	}
	if err := ValidateName("/ok-name"); err != nil {
		t.Error(err)
	}
}
