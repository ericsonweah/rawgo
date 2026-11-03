package rawmongo

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"strings"
	"sync"
	"time"
)

// TopologyType describes the overall classification of a MongoDB deployment.
type TopologyType string

const (
	TopologyUnknown               TopologyType = "Unknown"
	TopologySingle                TopologyType = "Single"
	TopologyReplicaSetNoPrimary   TopologyType = "ReplicaSetNoPrimary"
	TopologyReplicaSetWithPrimary TopologyType = "ReplicaSetWithPrimary"
	TopologySharded               TopologyType = "Sharded"
)

// TopologyDescription snapshots the current state of all known servers in the deployment.
type TopologyDescription struct {
	Type    TopologyType                 `json:"type"`
	SetName string                       `json:"set_name,omitempty"`
	Servers map[string]ServerDescription `json:"servers"`
}

type topology struct {
	opts *ClientOptions

	mu      sync.RWMutex
	tpType  TopologyType
	setName string
	servers map[string]ServerDescription
	pools   map[string]*serverPool
	closed  bool
}

func newTopology(opts *ClientOptions) *topology {
	t := &topology{
		opts:    opts,
		tpType:  TopologyUnknown,
		setName: opts.ReplicaSet,
		servers: make(map[string]ServerDescription),
		pools:   make(map[string]*serverPool),
	}
	if opts.DirectConnection {
		t.tpType = TopologySingle
	}
	for _, h := range opts.Hosts {
		addr := normalizeAddr(h)
		t.servers[addr] = ServerDescription{Address: addr, Kind: ServerUnknown}
		t.pools[addr] = newServerPool(addr, opts, t.updateServerDescription)
	}
	return t
}

func normalizeAddr(addr string) string {
	trimmed := strings.TrimSpace(addr)
	if strings.HasPrefix(trimmed, "/") || strings.HasSuffix(trimmed, ".sock") {
		return trimmed
	}
	return strings.ToLower(trimmed)
}

func (t *topology) description() TopologyDescription {
	t.mu.RLock()
	defer t.mu.RUnlock()
	cp := make(map[string]ServerDescription, len(t.servers))
	for k, v := range t.servers {
		cp[k] = v
	}
	return TopologyDescription{
		Type:    t.tpType,
		SetName: t.setName,
		Servers: cp,
	}
}

func (t *topology) poolStats() []PoolStats {
	t.mu.RLock()
	pools := make([]*serverPool, 0, len(t.pools))
	for _, p := range t.pools {
		pools = append(pools, p)
	}
	t.mu.RUnlock()

	stats := make([]PoolStats, len(pools))
	for i, p := range pools {
		stats[i] = p.stats()
	}
	return stats
}

func (t *topology) updateServerDescription(desc ServerDescription) {
	addr := normalizeAddr(desc.Address)
	desc.Address = addr

	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return
	}

	// Verify replicaSet name match if configured and not directConnection.
	if !t.opts.DirectConnection && t.setName != "" && desc.SetName != "" && desc.SetName != t.setName {
		desc.Kind = ServerUnknown
		desc.LastError = fmt.Errorf("replicaSet mismatch: expected %q, got %q", t.setName, desc.SetName)
		t.servers[addr] = desc
		t.recomputeTopologyTypeLocked()
		return
	}

	if t.setName == "" && desc.SetName != "" && !t.opts.DirectConnection {
		t.setName = desc.SetName
	}

	// Compute EWMA RTT if previous RTT exists.
	if prev, ok := t.servers[addr]; ok && prev.RTT > 0 && desc.RTT > 0 {
		desc.RTT = (prev.RTT*4 + desc.RTT) / 5
	}
	t.servers[addr] = desc
	if _, exists := t.pools[addr]; !exists {
		t.pools[addr] = newServerPool(addr, t.opts, t.updateServerDescription)
	}

	// If this server is a primary and we are not in DirectConnection mode,
	// ensure only one primary is marked and add discovered replica-set hosts.
	if !t.opts.DirectConnection {
		if desc.Kind == ServerRSPrimary {
			for otherAddr, otherDesc := range t.servers {
				if otherAddr != addr && otherDesc.Kind == ServerRSPrimary {
					otherDesc.Kind = ServerUnknown
					t.servers[otherAddr] = otherDesc
				}
			}
		}
		if desc.Kind == ServerRSPrimary || desc.Kind == ServerRSSecondary {
			for _, h := range desc.Hosts {
				normH := normalizeAddr(h)
				if normH == "" {
					continue
				}
				if _, exists := t.servers[normH]; !exists {
					t.servers[normH] = ServerDescription{Address: normH, Kind: ServerUnknown}
					t.pools[normH] = newServerPool(normH, t.opts, t.updateServerDescription)
				}
			}
		}
	}

	t.recomputeTopologyTypeLocked()
}

func (t *topology) recomputeTopologyTypeLocked() {
	if t.opts.DirectConnection {
		t.tpType = TopologySingle
		return
	}
	hasPrimary := false
	hasRS := t.setName != ""
	hasMongos := false
	hasStandalone := false

	for _, s := range t.servers {
		switch s.Kind {
		case ServerRSPrimary:
			hasPrimary = true
			hasRS = true
		case ServerRSSecondary, ServerRSArbiter, ServerRSOther:
			hasRS = true
		case ServerMongos:
			hasMongos = true
		case ServerStandalone:
			hasStandalone = true
		}
	}

	switch {
	case hasRS && hasPrimary:
		t.tpType = TopologyReplicaSetWithPrimary
	case hasRS:
		t.tpType = TopologyReplicaSetNoPrimary
	case hasMongos:
		t.tpType = TopologySharded
	case hasStandalone && len(t.servers) == 1:
		t.tpType = TopologySingle
	default:
		t.tpType = TopologyUnknown
	}
}

func (t *topology) handleCommandError(addr string, err error) {
	if err == nil {
		return
	}
	normAddr := normalizeAddr(addr)

	var se *ServerError
	if errors.As(err, &se) {
		if se.IsNotWritablePrimary() || se.IsNodeRecovering() {
			t.mu.Lock()
			if desc, ok := t.servers[normAddr]; ok {
				if se.IsNodeRecovering() {
					desc.Kind = ServerUnknown
					desc.LastError = err
					if p, ok := t.pools[normAddr]; ok {
						p.clear()
					}
				} else if desc.Kind == ServerRSPrimary {
					desc.Kind = ServerRSSecondary
				}
				t.servers[normAddr] = desc
				t.recomputeTopologyTypeLocked()
			}
			t.mu.Unlock()
		}
		return
	}

	// Network / I/O error (excluding caller-initiated context cancellation).
	if !errors.Is(err, context.Canceled) {
		var netErr net.Error
		if errors.As(err, &netErr) || errors.Is(err, net.ErrClosed) {
			t.mu.Lock()
			if desc, ok := t.servers[normAddr]; ok {
				desc.Kind = ServerUnknown
				desc.LastError = err
				t.servers[normAddr] = desc
				t.recomputeTopologyTypeLocked()
			}
			p := t.pools[normAddr]
			t.mu.Unlock()
			if p != nil {
				p.clear()
			}
		}
	}
}

func (t *topology) selectPool(ctx context.Context, writable bool, rp ReadPreference) (*serverPool, ServerDescription, error) {
	selTimeout := t.opts.ServerSelectionTimeout
	if selTimeout <= 0 {
		selTimeout = 10 * time.Second
	}
	deadline := time.Now().Add(selTimeout)
	if ctxDL, ok := ctx.Deadline(); ok && ctxDL.Before(deadline) {
		deadline = ctxDL
	}

	var lastErr error
	for {
		if pool, desc, ok := t.trySelectKnown(writable, rp); ok {
			return pool, desc, nil
		}

		// Probe unknown or candidate servers to refresh descriptions.
		probeErr := t.probeServers(ctx)
		if probeErr != nil {
			lastErr = probeErr
			var authErr *AuthError
			if errors.As(probeErr, &authErr) {
				return nil, ServerDescription{}, authErr
			}
			if errors.Is(probeErr, ErrIncompatibleServer) {
				return nil, ServerDescription{}, probeErr
			}
		}

		if pool, desc, ok := t.trySelectKnown(writable, rp); ok {
			return pool, desc, nil
		}

		if time.Now().After(deadline) || ctx.Err() != nil {
			if ctx.Err() != nil {
				return nil, ServerDescription{}, ctx.Err()
			}
			if lastErr != nil {
				var authErr *AuthError
				if errors.As(lastErr, &authErr) {
					return nil, ServerDescription{}, authErr
				}
				if errors.Is(lastErr, ErrIncompatibleServer) {
					return nil, ServerDescription{}, lastErr
				}
				return nil, ServerDescription{}, fmt.Errorf("%w: %v", ErrServerSelectionTimeout, lastErr)
			}
			return nil, ServerDescription{}, ErrServerSelectionTimeout
		}

		select {
		case <-ctx.Done():
			return nil, ServerDescription{}, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func (t *topology) probeServers(ctx context.Context) error {
	t.mu.RLock()
	if t.closed {
		t.mu.RUnlock()
		return ErrClientClosed
	}
	pools := make([]*serverPool, 0, len(t.pools))
	for _, p := range t.pools {
		pools = append(pools, p)
	}
	t.mu.RUnlock()

	var firstErr error
	for _, p := range pools {
		conn, err := p.checkout(ctx)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			t.mu.Lock()
			if desc, ok := t.servers[p.addr]; ok {
				desc.Kind = ServerUnknown
				desc.LastError = err
				t.servers[p.addr] = desc
				t.recomputeTopologyTypeLocked()
			}
			t.mu.Unlock()
			continue
		}
		p.checkin(conn)
	}
	return firstErr
}

func (t *topology) trySelectKnown(writable bool, rp ReadPreference) (*serverPool, ServerDescription, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.closed {
		return nil, ServerDescription{}, false
	}

	// Single / DirectConnection mode: any known non-arbiter server is eligible.
	if t.opts.DirectConnection || t.tpType == TopologySingle {
		for addr, desc := range t.servers {
			if desc.Kind != ServerUnknown && desc.Kind != ServerRSArbiter {
				if writable && desc.ReadOnly {
					continue
				}
				return t.pools[addr], desc, true
			}
		}
		return nil, ServerDescription{}, false
	}

	if writable {
		for addr, desc := range t.servers {
			if desc.IsWritable() {
				return t.pools[addr], desc, true
			}
		}
		return nil, ServerDescription{}, false
	}

	mode := rp.Mode
	if mode == "" {
		mode = ReadPrefPrimary
	}

	// Find primary and matching secondaries.
	var primaryDesc *ServerDescription
	var secondaries []ServerDescription
	for _, desc := range t.servers {
		switch desc.Kind {
		case ServerRSPrimary, ServerStandalone, ServerMongos:
			cp := desc
			primaryDesc = &cp
		case ServerRSSecondary:
			secondaries = append(secondaries, desc)
		}
	}

	switch mode {
	case ReadPrefPrimary:
		if primaryDesc != nil {
			return t.pools[primaryDesc.Address], *primaryDesc, true
		}
	case ReadPrefPrimaryPreferred:
		if primaryDesc != nil {
			return t.pools[primaryDesc.Address], *primaryDesc, true
		}
		if sec, ok := pickBestCandidate(secondaries, rp); ok {
			return t.pools[sec.Address], sec, true
		}
	case ReadPrefSecondary:
		if sec, ok := pickBestCandidate(secondaries, rp); ok {
			return t.pools[sec.Address], sec, true
		}
	case ReadPrefSecondaryPreferred:
		if sec, ok := pickBestCandidate(secondaries, rp); ok {
			return t.pools[sec.Address], sec, true
		}
		if primaryDesc != nil {
			return t.pools[primaryDesc.Address], *primaryDesc, true
		}
	case ReadPrefNearest:
		all := make([]ServerDescription, 0, len(secondaries)+1)
		if primaryDesc != nil {
			all = append(all, *primaryDesc)
		}
		all = append(all, secondaries...)
		if cand, ok := pickBestCandidate(all, rp); ok {
			return t.pools[cand.Address], cand, true
		}
	}
	return nil, ServerDescription{}, false
}

func pickBestCandidate(candidates []ServerDescription, rp ReadPreference) (ServerDescription, bool) {
	if len(candidates) == 0 {
		return ServerDescription{}, false
	}
	var filtered []ServerDescription
	if len(rp.TagSets) == 0 {
		filtered = candidates
	} else {
		for _, tagSet := range rp.TagSets {
			for _, cand := range candidates {
				if matchesTags(cand.Tags, tagSet) {
					filtered = append(filtered, cand)
				}
			}
			if len(filtered) > 0 {
				break
			}
		}
	}
	if len(filtered) == 0 {
		return ServerDescription{}, false
	}

	// Select server with lowest RTT within the 15ms latency window.
	best := filtered[0]
	minRTT := best.RTT
	if minRTT <= 0 {
		minRTT = time.Duration(math.MaxInt64)
	}
	for _, c := range filtered[1:] {
		if c.RTT > 0 && c.RTT < minRTT {
			best = c
			minRTT = c.RTT
		}
	}
	return best, true
}

func matchesTags(serverTags, filterTags map[string]string) bool {
	if len(filterTags) == 0 {
		return true
	}
	for k, v := range filterTags {
		if serverTags[k] != v {
			return false
		}
	}
	return true
}

func (t *topology) close() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	pools := make([]*serverPool, 0, len(t.pools))
	for _, p := range t.pools {
		pools = append(pools, p)
	}
	t.mu.Unlock()

	for _, p := range pools {
		p.close()
	}
}
