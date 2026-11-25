//go:build !windows

package service

import "syscall"

// setUmask makes new files (personal.sqlite and its WAL) private to the user.
func setUmask() { syscall.Umask(0o077) }
