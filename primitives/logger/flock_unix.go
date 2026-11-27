//go:build unix

package logger

import "syscall"

// First-party RawGo incorporation provenance:
// Adapted from github.com/ericsonweah/rawgo/primitives/queue/flock_unix.go (v0.2.0) and maintained
// independently by github.com/ericsonweah/rawgo/primitives/logger with zero runtime or build dependency
// on any sibling module.

func tryFlockExclusive(fd uintptr) error {
	return syscall.Flock(int(fd), syscall.LOCK_EX|syscall.LOCK_NB)
}

func unlockFlock(fd uintptr) error {
	return syscall.Flock(int(fd), syscall.LOCK_UN)
}
