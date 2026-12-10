Tools to create and manage shared memory (POSIX Shared memory) across all Unix
variants. Pure Go, no external dependencies. Implements Go versions of
shm_open() and shm_unlink() that interoperate with the libc versions.

```go
import "github.com/kovidgoyal/go-shm/v3"
```

## Names and interoperability with libc

`Open(n)`, `OpenReader(n)` and `ShmUnlink(n)` reach the same object as libc
`shm_open(n)`/`shm_unlink(n)` for every name `n` that libc accepts:

| Platform  | Object for the name `/foo`             | Leading slashes |
|-----------|----------------------------------------|-----------------|
| Linux     | `/dev/shm/foo`                         | ignored, like glibc and musl |
| NetBSD    | `/var/shm/.shmobj_foo` (must be a tmpfs with mode `01777`, else `ErrNotSupported`) | libc requires exactly one, other forms are normalized to it |
| OpenBSD   | `/tmp/<hex sha256 of the name>.shm`    | significant, the name is hashed exactly as given |
| DragonFly | `/var/run/shm/foo`, or `/tmp/foo` if `/var/run/shm` cannot be opened | ignored, like libc |
| illumos   | `/tmp/.SHMDfoo`                        | libc requires exactly one, other forms are normalized to it |
| FreeBSD   | kernel object                          | a slash is added to names without one, otherwise significant |
| macOS     | kernel object                          | significant, `foo` and `/foo` are different objects |

Names created by `CreateTemp()` always have a single leading slash, so they
are the same everywhere. Use `PosixName()` to put names into that form.

## Security

These functions can be passed names from untrusted sources, for instance the
name of a shared memory object sent by a program over a terminal protocol:

* Names are checked with `ValidateName()`, errors wrap `ErrInvalidName`.
  Empty names, names that are only slashes, `.` and `..`, names containing a
  NUL byte and names longer than the platform limit are rejected everywhere.
  Where objects are files in `SHM_DIR` (Linux, NetBSD, DragonFly, illumos) a
  `/` after the leading slashes is rejected too, so a name can never refer to
  a file outside that directory. This is stricter than DragonFly libc, which
  allows `..`. On OpenBSD the file name is a hash of the name, and on macOS and
  FreeBSD objects are not files, so there a `/` inside the name is allowed. On
  macOS sandboxed applications can only use names of the form `group-id/name`.
* Files are opened relative to the shared memory directory with
  `O_NOFOLLOW|O_NONBLOCK`, so symlinks are refused and FIFOs do not block,
  and anything that is not a regular file is refused with `ErrNotRegularFile`.
  On OpenBSD, files not owned by the effective user are refused, as libc does.
* `Open()`, `OpenReader()` and `ReadWithSizeAndUnlink()` (before its unlink)
  never delete anything. Only `CreateTemp()` removes the object it just
  created when it cannot be sized or mapped.
* `Open()` maps the object into memory. If its owner truncates it, accessing
  the mapping raises `SIGBUS`. To read objects from untrusted sources use
  `OpenReader()`, which reads with `pread()` and so gives a short read
  instead. On macOS, where shared memory cannot be read with `pread()`, it
  maps the object and turns the memory fault into an error wrapping
  `ErrFault`. `ReadWithSizeAndUnlink()` uses `OpenReader()`.
* `ShmUnlink()` validates the name in the same way. It can only remove a
  shared memory object, or whatever non-directory entry is in its place in the
  shared memory directory, never the target of a symlink.

## Changes in v3

* All functions validate names, see above. Names that refer to files outside
  the shared memory directory are no longer accepted.
* The paths used on NetBSD, OpenBSD (names without a leading slash) and
  illumos now match libc, DragonFly falls back to `/tmp` like libc, and names
  are no longer normalized on macOS.
* `Open()` no longer deletes the object if it cannot be mapped, supports
  zero length objects and fails if asked to map more than the object size.
* New: `ValidateName()`, `OpenReader()`, `ErrInvalidName`,
  `ErrNotRegularFile`, `ErrFault`. `*ErrNotSupported` now matches
  `errors.ErrUnsupported`.
