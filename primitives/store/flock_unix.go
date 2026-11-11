//go:build unix

package store

import (
	"fmt"
	"os"
	"syscall"
)

func acquireStoreFlock(f *os.File) error {
	if f == nil {
		return nil
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("%w: %v", ErrStoreLocked, err)
	}
	return nil
}

func releaseStoreFlock(f *os.File) {
	if f != nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	}
}
