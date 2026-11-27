package proxy

import (
	"strings"
	"sync"
	"time"
)

// XDSEndpointEntry describes an upstream endpoint pushed by an xDS Service Mesh control plane.
type XDSEndpointEntry struct {
	ID      string            `json:"id"`
	Address string            `json:"address"`
	Weight  int               `json:"weight"`
	Zone    string            `json:"zone,omitempty"`
	Labels  map[string]string `json:"labels,omitempty"`
}

// XDSSnapshotSyncRecord records an xDS snapshot applied to a proxy backend pool.
type XDSSnapshotSyncRecord struct {
	Version       string    `json:"version"`
	PoolName      string    `json:"pool_name"`
	EndpointCount int       `json:"endpoint_count"`
	SyncedAt      time.Time `json:"synced_at"`
}

// XDSSnapshotSyncTracker tracks xDS control-plane snapshot pushes into proxy pools.
type XDSSnapshotSyncTracker struct {
	mu      sync.RWMutex
	records []XDSSnapshotSyncRecord
}

// NewXDSSnapshotSyncTracker creates a new XDSSnapshotSyncTracker.
func NewXDSSnapshotSyncTracker() *XDSSnapshotSyncTracker {
	return &XDSSnapshotSyncTracker{}
}

// ConvertXDSEndpointsToBackends converts XDSEndpointEntries into proxy BackendConfigs.
func ConvertXDSEndpointsToBackends(entries []XDSEndpointEntry) []BackendConfig {
	out := make([]BackendConfig, 0, len(entries))
	for _, e := range entries {
		addr := strings.TrimSpace(e.Address)
		if addr == "" {
			continue
		}
		if !strings.HasPrefix(addr, "http://") && !strings.HasPrefix(addr, "https://") {
			addr = "http://" + addr
		}
		w := e.Weight
		if w <= 0 {
			w = 1
		}
		meta := make(map[string]string, len(e.Labels)+1)
		for k, v := range e.Labels {
			meta[k] = v
		}
		if e.Zone != "" {
			meta["zone"] = e.Zone
		}
		out = append(out, BackendConfig{
			ID:       e.ID,
			URL:      addr,
			Weight:   w,
			Metadata: meta,
		})
	}
	return out
}

// RecordSync logs an applied xDS pool update.
func (t *XDSSnapshotSyncTracker) RecordSync(version, poolName string, count int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.records = append(t.records, XDSSnapshotSyncRecord{
		Version:       version,
		PoolName:      poolName,
		EndpointCount: count,
		SyncedAt:      time.Now().UTC(),
	})
}

// History returns a copy of all recorded xDS sync records.
func (t *XDSSnapshotSyncTracker) History() []XDSSnapshotSyncRecord {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make([]XDSSnapshotSyncRecord, len(t.records))
	copy(out, t.records)
	return out
}
