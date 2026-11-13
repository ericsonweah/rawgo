//go:build unix

package discovery

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

var (
	inProcLocksMu sync.Mutex
	inProcLocks   = make(map[string]struct{})
)

type dirLock struct {
	key  string
	file *os.File
}

func canonicalLockPath(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = filepath.Clean(dir)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}

func acquireDirLock(dir string) (*dirLock, error) {
	key := canonicalLockPath(dir)
	lockPath := filepath.Join(dir, "LOCK")

	inProcLocksMu.Lock()
	defer inProcLocksMu.Unlock()

	if _, held := inProcLocks[key]; held {
		return nil, newError(
			CodePersistenceFailure,
			fmt.Sprintf("persistence directory %s is already locked in-process: %v", dir, ErrStoreLocked),
			ErrStoreLocked,
		)
	}

	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, newError(
			CodePersistenceFailure,
			fmt.Sprintf("open lock file %s: %v", lockPath, err),
			ErrPersistenceFailure,
		)
	}

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, newError(
				CodePersistenceFailure,
				fmt.Sprintf("persistence directory %s is locked by another process: %v", dir, ErrStoreLocked),
				ErrStoreLocked,
			)
		}
		return nil, newError(
			CodePersistenceFailure,
			fmt.Sprintf("flock %s: %v", lockPath, err),
			ErrPersistenceFailure,
		)
	}

	inProcLocks[key] = struct{}{}
	return &dirLock{
		key:  key,
		file: f,
	}, nil
}

func (l *dirLock) release() error {
	if l == nil {
		return nil
	}
	inProcLocksMu.Lock()
	defer inProcLocksMu.Unlock()

	delete(inProcLocks, l.key)
	if l.file == nil {
		return nil
	}
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	err := l.file.Close()
	l.file = nil
	return err
}
