package mesh

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"sort"
	"sync"
)

// SWIMPeerHealth summarizes a mesh peer's Phi-Accrual suspicion and SWIM status.
type SWIMPeerHealth struct {
	PeerID      string  `json:"peer_id"`
	Status      string  `json:"status"`
	Incarnation uint64  `json:"incarnation"`
	Phi         float64 `json:"phi"`
}

// MeshGossipMonitor tracks peer heartbeats via Hayashibara Phi-Accrual and Merkle state digests inside primitives/mesh.
type MeshGossipMonitor struct {
	mu          sync.RWMutex
	phiSuspect  float64
	phiDead     float64
	lastBeatMs  map[string]int64
	intervalsMs map[string][]float64
	incarnation map[string]uint64
	kvState     map[string]string
}

// NewMeshGossipMonitor creates a SWIM/Phi-Accrual monitor for mesh peers.
func NewMeshGossipMonitor(phiSuspect, phiDead float64) *MeshGossipMonitor {
	if phiSuspect <= 0 {
		phiSuspect = 5.0
	}
	if phiDead <= phiSuspect {
		phiDead = 10.0
	}
	return &MeshGossipMonitor{
		phiSuspect:  phiSuspect,
		phiDead:     phiDead,
		lastBeatMs:  make(map[string]int64),
		intervalsMs: make(map[string][]float64),
		incarnation: make(map[string]uint64),
		kvState:     make(map[string]string),
	}
}

// RecordPeerHeartbeat records a heartbeat from peerID at timestampMs with its incarnation number.
func (m *MeshGossipMonitor) RecordPeerHeartbeat(peerID string, timestampMs int64, incarnation uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if prev, ok := m.lastBeatMs[peerID]; ok && timestampMs > prev {
		win := append(m.intervalsMs[peerID], float64(timestampMs-prev))
		if len(win) > 24 {
			win = win[len(win)-24:]
		}
		m.intervalsMs[peerID] = win
	}
	m.lastBeatMs[peerID] = timestampMs
	if incarnation > m.incarnation[peerID] {
		m.incarnation[peerID] = incarnation
	}
}

// EvaluatePeer computes the current Phi suspicion value and ALIVE/SUSPECT/DEAD status for peerID at nowMs.
func (m *MeshGossipMonitor) EvaluatePeer(peerID string, nowMs int64) SWIMPeerHealth {
	m.mu.RLock()
	defer m.mu.RUnlock()

	inc := m.incarnation[peerID]
	last, ok := m.lastBeatMs[peerID]
	win := m.intervalsMs[peerID]
	if !ok || len(win) == 0 || nowMs <= last {
		return SWIMPeerHealth{PeerID: peerID, Status: "ALIVE", Incarnation: inc, Phi: 0}
	}
	mean := 0.0
	for _, v := range win {
		mean += v
	}
	mean /= float64(len(win))
	variance := 0.0
	for _, v := range win {
		d := v - mean
		variance += d * d
	}
	stdDev := math.Sqrt(variance / float64(len(win)))
	if stdDev < 10.0 {
		stdDev = 10.0
	}
	z := (float64(nowMs-last) - mean) / (stdDev * math.Sqrt2)
	pLater := 0.5 * math.Erfc(z)
	phi := 100.0
	if pLater > 1e-100 {
		phi = -math.Log10(pLater)
	}
	status := "ALIVE"
	if phi >= m.phiDead {
		status = "DEAD"
	} else if phi >= m.phiSuspect {
		status = "SUSPECT"
	}
	return SWIMPeerHealth{
		PeerID:      peerID,
		Status:      status,
		Incarnation: inc,
		Phi:         phi,
	}
}

// SetMetadata updates a mesh metadata key and returns the new SHA-256 anti-entropy Merkle digest.
func (m *MeshGossipMonitor) SetMetadata(key, value string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.kvState[key] = value
	keys := make([]string, 0, len(m.kvState))
	for k := range m.kvState {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k + "=" + m.kvState[k] + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}
