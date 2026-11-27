//go:build !darwin

package main

import (
	"context"
	"path/filepath"
	"time"
)

type nativeFileWatcher struct {
	root string
}

func newNativeFileWatcher(root string) (*nativeFileWatcher, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	return &nativeFileWatcher{root: absRoot}, nil
}

func (w *nativeFileWatcher) watcherBackend() string {
	return "stat-poll"
}

func (w *nativeFileWatcher) Watch(ctx context.Context, out chan<- string) {
	snap := snapshotModTimes(w.root)
	ticker := time.NewTicker(120 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			next := snapshotModTimes(w.root)
			for p, mt := range next {
				if prev, ok := snap[p]; !ok || !prev.Equal(mt) {
					select {
					case out <- p:
					case <-ctx.Done():
						return
					}
				}
			}
			snap = next
		}
	}
}

func (w *nativeFileWatcher) Close() error {
	return nil
}
