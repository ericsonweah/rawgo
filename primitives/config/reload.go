package config

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"sort"
	"sync"
	"time"
)

// MinWatchInterval is the minimum polling interval enforced by Config.Watch
// to prevent accidental CPU busy-spinning.
const MinWatchInterval = 10 * time.Millisecond

// ChangeEvent describes an atomic configuration transition from Old to New.
type ChangeEvent struct {
	Old         *Snapshot
	New         *Snapshot
	ChangedKeys []string
}

// ChangeListener receives notifications after a new Snapshot is validated and activated.
type ChangeListener func(event ChangeEvent)

type listenerEntry struct {
	id uint64
	fn ChangeListener
}

// ComputeChangedKeys returns the sorted list of canonical flat keys whose presence,
// kind, or value differs between oldSnap and newSnap.
func ComputeChangedKeys(oldSnap, newSnap *Snapshot) []string {
	if oldSnap == nil && newSnap == nil {
		return nil
	}
	if oldSnap == nil {
		return newSnap.Keys()
	}
	if newSnap == nil {
		return oldSnap.Keys()
	}

	changed := make(map[string]struct{})
	for k, oldE := range oldSnap.flat {
		newE, ok := newSnap.flat[k]
		if !ok || !entriesEqual(oldE, newE) {
			changed[k] = struct{}{}
		}
	}
	for k := range newSnap.flat {
		if _, ok := oldSnap.flat[k]; !ok {
			changed[k] = struct{}{}
		}
	}
	if len(changed) == 0 {
		return nil
	}
	out := make([]string, 0, len(changed))
	for k := range changed {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func entriesEqual(a, b entry) bool {
	if a.kind != b.kind || a.str != b.str || a.boolVal != b.boolVal || a.intVal != b.intVal || a.floatVal != b.floatVal {
		return false
	}
	if len(a.sliceVal) != len(b.sliceVal) {
		return false
	}
	for i := range a.sliceVal {
		if !entriesEqual(a.sliceVal[i], b.sliceVal[i]) {
			return false
		}
	}
	return true
}

// Watcher polls file-backed Sources registered on a Config at a bounded interval
// and triggers Config.Reload whenever an underlying file digest changes.
// Zero background goroutines exist unless Config.Watch is explicitly called.
type Watcher struct {
	cancel    context.CancelFunc
	done      chan struct{}
	closeOnce sync.Once
}

// Close stops the Watcher and blocks until its polling goroutine has exited cleanly.
func (w *Watcher) Close() error {
	if w == nil {
		return nil
	}
	w.closeOnce.Do(func() {
		w.cancel()
	})
	<-w.done
	return nil
}

type fileFingerprint struct {
	exists  bool
	size    int64
	modNano int64
	sha256  [32]byte
}

func snapshotFileFingerprints(paths []string, maxBytes int64) map[string]fileFingerprint {
	out := make(map[string]fileFingerprint, len(paths))
	for _, p := range paths {
		out[p] = computeFileFingerprint(p, maxBytes)
	}
	return out
}

func computeFileFingerprint(path string, maxBytes int64) fileFingerprint {
	f, err := os.Open(path)
	if err != nil {
		return fileFingerprint{exists: false}
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.IsDir() || !info.Mode().IsRegular() {
		return fileFingerprint{exists: false}
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFileBytes
	}
	h := sha256.New()
	_, _ = io.Copy(h, io.LimitReader(f, maxBytes))
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return fileFingerprint{
		exists:  true,
		size:    info.Size(),
		modNano: info.ModTime().UnixNano(),
		sha256:  sum,
	}
}

func fingerprintsDiffer(prev, next map[string]fileFingerprint) bool {
	if len(prev) != len(next) {
		return true
	}
	for k, pv := range prev {
		nv, ok := next[k]
		if !ok || pv.exists != nv.exists || pv.size != nv.size || pv.sha256 != nv.sha256 {
			return true
		}
	}
	return false
}

// Watch starts an explicit, context-bounded file watcher for all FileWatchSource
// sources registered on c (such as JSONFile). When a file content change is detected,
// c.Reload(ctx) is invoked; if Reload fails, the active configuration remains intact
// and onError (if non-nil) receives the error.
func (c *Config) Watch(ctx context.Context, interval time.Duration, onError func(error)) (*Watcher, error) {
	root := c.rootConfig()
	if ctx == nil {
		ctx = context.Background()
	}
	paths := root.watchedFilePaths()
	if len(paths) == 0 {
		return nil, errors.New("config: Watch requires at least one file-backed Source (e.g. JSONFile)")
	}
	if interval < MinWatchInterval {
		interval = MinWatchInterval
	}

	watchCtx, cancel := context.WithCancel(ctx)
	w := &Watcher{
		cancel: cancel,
		done:   make(chan struct{}),
	}

	baseline := snapshotFileFingerprints(paths, DefaultMaxFileBytes)

	root.mu.Lock()
	root.watchers = append(root.watchers, w)
	root.mu.Unlock()

	go func() {
		defer close(w.done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		current := baseline
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-ticker.C:
				latestPaths := root.watchedFilePaths()
				next := snapshotFileFingerprints(latestPaths, DefaultMaxFileBytes)
				if !fingerprintsDiffer(current, next) {
					continue
				}
				if err := root.Reload(watchCtx); err != nil {
					if onError != nil && watchCtx.Err() == nil {
						onError(err)
					}
					// Keep `current` updated to `next` so a broken file on disk reports once
					// per edit rather than spamming onError on every tick until fixed.
					current = next
					continue
				}
				current = next
			}
		}
	}()

	return w, nil
}
