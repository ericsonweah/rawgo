//go:build !unix

package lsm

import (
	"os"
	"path/filepath"
	"sync"
)

type dirLock struct {
	mu        sync.Mutex
	canonical string
	lockPath  string
	file      *os.File
	released  bool
}

func acquireDirLock(dir string) (*dirLock, error) {
	canonical, err := inProcessClaimDir(dir)
	if err != nil {
		return nil, err
	}

	lockPath := filepath.Join(dir, "LOCK")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o644)
	if err != nil {
		if os.IsExist(err) {
			// Attempt to remove a stale LOCK file from an unclean shutdown.
			// On Windows, os.OpenFile opens without FILE_SHARE_DELETE, so os.Remove
			// fails while another live process holds the handle open.
			if rmErr := os.Remove(lockPath); rmErr != nil {
				inProcessReleaseDir(canonical)
				return nil, ErrDirLocked
			}
			f, err = os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o644)
			if err != nil {
				inProcessReleaseDir(canonical)
				if os.IsExist(err) {
					return nil, ErrDirLocked
				}
				return nil, err
			}
		} else {
			inProcessReleaseDir(canonical)
			return nil, err
		}
	}

	return &dirLock{
		canonical: canonical,
		lockPath:  lockPath,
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
		closeErr = l.file.Close()
		l.file = nil
	}
	if l.lockPath != "" {
		_ = os.Remove(l.lockPath)
	}
	inProcessReleaseDir(l.canonical)
	return closeErr
}

func syncDir(_ string) {}
