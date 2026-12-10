// License: GPLv3 Copyright: 2022, Kovid Goyal, <kovid at kovidgoyal.net>
//go:build linux || openbsd || dragonfly || illumos

package shm

func check_shm_dir(fd int, path string) error { return nil }
