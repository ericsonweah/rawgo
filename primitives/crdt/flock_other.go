//go:build !unix

package crdt

import (
	"os"
	"path/filepath"
	"sync"
)

var nonUnixStoreLocks sync.Map

func lockStoreFile(dir string) (*os.File, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		absDir = filepath.Clean(dir)
	}
	if _, loaded := nonUnixStoreLocks.LoadOrStore(absDir, struct{}{}); loaded {
		return nil, ErrStoreLocked
	}
	lockPath := filepath.Join(dir, "LOCK")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		nonUnixStoreLocks.Delete(absDir)
		return nil, err
	}
	return f, nil
}

func unlockStoreFile(dir string, f *os.File) error {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		absDir = filepath.Clean(dir)
	}
	nonUnixStoreLocks.Delete(absDir)
	if f == nil {
		return nil
	}
	return f.Close()
}

func syncDir(_ string) error {
	return nil
}
