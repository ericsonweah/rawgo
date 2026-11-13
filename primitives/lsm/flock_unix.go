//go:build unix

package lsm

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

type dirLock struct {
	mu        sync.Mutex
	canonical string
	file      *os.File
	released  bool
}

func acquireDirLock(dir string) (*dirLock, error) {
	canonical, err := inProcessClaimDir(dir)
	if err != nil {
		return nil, err
	}

	lockPath := filepath.Join(dir, "LOCK")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		inProcessReleaseDir(canonical)
		return nil, err
	}

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		inProcessReleaseDir(canonical)
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EACCES) {
			return nil, ErrDirLocked
		}
		return nil, err
	}

	return &dirLock{
		canonical: canonical,
		file:      f,
	}, nil
}

func (l *dirLock) Release() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.released {
		return nil
	}
	l.released = true

	var closeErr error
	if l.file != nil {
		_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
		closeErr = l.file.Close()
		l.file = nil
	}
	inProcessReleaseDir(l.canonical)
	return closeErr
}

func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}
