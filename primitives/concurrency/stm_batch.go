package concurrency

import (
	"sync"
	"sync/atomic"
)

// Origin: RawGo Optimistic MVCC State Map (synchronized with primitives/stm).
// Maintains standalone independence of primitives/concurrency while allowing worker pools
// and pipelines to commit optimistic compare-and-swap batch updates atomically.

// OptimisticStateMap is a versioned key-value state store supporting atomic multi-key read/write transactions.
type OptimisticStateMap struct {
	mu       sync.RWMutex
	clock    atomic.Uint64
	values   map[string]int64
	versions map[string]uint64
}

// NewOptimisticStateMap creates a new MVCC OptimisticStateMap.
func NewOptimisticStateMap() *OptimisticStateMap {
	return &OptimisticStateMap{
		values:   make(map[string]int64),
		versions: make(map[string]uint64),
	}
}

// UpdateAtomically runs fn with a snapshot view and commits its returned key-value mutations
// if and only if none of the read keys changed version concurrently (retrying automatically on conflict).
func (m *OptimisticStateMap) UpdateAtomically(fn func(read func(key string) int64) (map[string]int64, error)) error {
	for {
		readVers := make(map[string]uint64)
		readFn := func(key string) int64 {
			m.mu.RLock()
			defer m.mu.RUnlock()
			if _, seen := readVers[key]; !seen {
				readVers[key] = m.versions[key]
			}
			return m.values[key]
		}
		writes, err := fn(readFn)
		if err != nil {
			return err
		}

		m.mu.Lock()
		conflict := false
		for k, ver := range readVers {
			if m.versions[k] != ver {
				conflict = true
				break
			}
		}
		if !conflict {
			nextVer := m.clock.Add(1)
			for k, v := range writes {
				m.values[k] = v
				m.versions[k] = nextVer
			}
			m.mu.Unlock()
			return nil
		}
		m.mu.Unlock()
	}
}

// Get returns the current committed value for key.
func (m *OptimisticStateMap) Get(key string) int64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.values[key]
}
