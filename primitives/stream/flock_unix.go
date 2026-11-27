//go:build unix

package stream

// Provenance: RawGo single-writer advisory flock helper pattern maintained
// independently in primitives/{store,journal,queue,raft,stream} with zero sibling imports.

import (
	"os"
	"syscall"
)

func tryLockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

func unlockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
