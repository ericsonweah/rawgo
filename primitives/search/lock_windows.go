//go:build windows

package search

import (
	"os"
	"path/filepath"
)

type dirLock struct {
	file *os.File
	path string
}

func acquireDirLock(dir string) (*dirLock, error) {
	lockPath := filepath.Join(dir, "LOCK")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return nil, ErrIndexLocked
	}
	return &dirLock{file: f, path: lockPath}, nil
}

func (l *dirLock) release() error {
	if l == nil || l.file == nil {
		return nil
	}
	err := l.file.Close()
	_ = os.Remove(l.path)
	l.file = nil
	return err
}
