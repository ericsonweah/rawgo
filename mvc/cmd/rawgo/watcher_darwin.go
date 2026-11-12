//go:build darwin

package main

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

type nativeFileWatcher struct {
	root    string
	kq      int
	mu      sync.Mutex
	fds     map[string]int
	fdPaths map[int]string
	closed  bool
}

func newNativeFileWatcher(root string) (*nativeFileWatcher, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	kq, err := syscall.Kqueue()
	if err != nil {
		return nil, err
	}
	w := &nativeFileWatcher{
		root:    absRoot,
		kq:      kq,
		fds:     make(map[string]int),
		fdPaths: make(map[int]string),
	}
	w.syncTree()
	return w, nil
}

func (w *nativeFileWatcher) watcherBackend() string {
	return "kqueue+evtonly"
}

func (w *nativeFileWatcher) syncTree() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}

	var newlyAdded []string
	_ = filepath.WalkDir(w.root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if shouldSkipWatchDir(d.Name(), path == w.root) {
				return filepath.SkipDir
			}
			w.registerPathLocked(path, false)
			return nil
		}
		if !isWatchedSourceFile(path) {
			return nil
		}
		if w.registerPathLocked(path, true) {
			newlyAdded = append(newlyAdded, path)
		}
		return nil
	})
	return newlyAdded
}

func (w *nativeFileWatcher) registerPathLocked(path string, isFile bool) bool {
	if _, exists := w.fds[path]; exists {
		return false
	}
	fd, err := syscall.Open(path, syscall.O_EVTONLY, 0)
	if err != nil {
		return false
	}
	syscall.CloseOnExec(fd)
	ev := syscall.Kevent_t{
		Ident:  uint64(fd),
		Filter: syscall.EVFILT_VNODE,
		Flags:  syscall.EV_ADD | syscall.EV_ENABLE | syscall.EV_CLEAR,
		Fflags: syscall.NOTE_WRITE | syscall.NOTE_EXTEND | syscall.NOTE_ATTRIB | syscall.NOTE_DELETE | syscall.NOTE_RENAME,
	}
	if _, err := syscall.Kevent(w.kq, []syscall.Kevent_t{ev}, nil, nil); err != nil {
		_ = syscall.Close(fd)
		return false
	}
	w.fds[path] = fd
	w.fdPaths[fd] = path
	return isFile
}

func (w *nativeFileWatcher) Watch(ctx context.Context, out chan<- string) {
	events := make([]syscall.Kevent_t, 32)
	snap := snapshotModTimes(w.root)

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		ts := syscall.NsecToTimespec((120 * time.Millisecond).Nanoseconds())
		n, err := syscall.Kevent(w.kq, nil, events, &ts)
		if err != nil && err != syscall.EINTR {
			return
		}

		triggered := make(map[string]struct{})
		if n > 0 {
			w.mu.Lock()
			for i := 0; i < n; i++ {
				fd := int(events[i].Ident)
				p, ok := w.fdPaths[fd]
				if !ok {
					continue
				}
				if (events[i].Fflags & (syscall.NOTE_DELETE | syscall.NOTE_RENAME)) != 0 {
					_ = syscall.Close(fd)
					delete(w.fdPaths, fd)
					delete(w.fds, p)
				}
				if isWatchedSourceFile(p) {
					triggered[p] = struct{}{}
				}
			}
			w.mu.Unlock()

			for _, added := range w.syncTree() {
				triggered[added] = struct{}{}
			}
		}

		// Reconcile atomic rename-on-save editors or new files via fast mtime snapshot diff
		nextSnap := snapshotModTimes(w.root)
		for p, mt := range nextSnap {
			if prev, ok := snap[p]; !ok || !prev.Equal(mt) {
				triggered[p] = struct{}{}
				_ = w.syncTree()
			}
		}
		snap = nextSnap

		for p := range triggered {
			select {
			case out <- p:
			case <-ctx.Done():
				return
			}
		}
	}
}

func (w *nativeFileWatcher) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	for _, fd := range w.fds {
		_ = syscall.Close(fd)
	}
	w.fds = nil
	w.fdPaths = nil
	return syscall.Close(w.kq)
}
