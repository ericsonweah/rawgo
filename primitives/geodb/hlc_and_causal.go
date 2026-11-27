package geodb

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

var (
	// ErrInvalidCausalToken indicates a malformed causal consistency token string.
	ErrInvalidCausalToken = errors.New("geodb: invalid causal consistency token")
	// ErrDataSovereigntyViolation indicates a query or replica placement violates EU-ONLY / US-ONLY residency rules.
	ErrDataSovereigntyViolation = errors.New("geodb: query violates data-residency sovereignty policy")
	// ErrNoEligibleNode indicates no healthy primary or replica exists in the required sovereignty zone.
	ErrNoEligibleNode = errors.New("geodb: no healthy database node available in required sovereignty zone")
)

// SovereigntyZone defines strict geographic data residency boundaries.
type SovereigntyZone string

const (
	ZoneEUOnly   SovereigntyZone = "EU-ONLY"
	ZoneUSOnly   SovereigntyZone = "US-ONLY"
	ZoneAPACOnly SovereigntyZone = "APAC-ONLY"
	ZoneGlobal   SovereigntyZone = "GLOBAL"
)

// HLCTimestamp represents a Hybrid Logical Clock timestamp combining physical wall-clock milliseconds and a logical counter.
type HLCTimestamp struct {
	WallTimeMs int64  `json:"wall_time_ms"`
	Logical    uint32 `json:"logical"`
	NodeID     string `json:"node_id"`
}

// CompareHLC returns -1 if a < b, 0 if a == b, and +1 if a > b.
func CompareHLC(a, b HLCTimestamp) int {
	if a.WallTimeMs != b.WallTimeMs {
		if a.WallTimeMs < b.WallTimeMs {
			return -1
		}
		return 1
	}
	if a.Logical != b.Logical {
		if a.Logical < b.Logical {
			return -1
		}
		return 1
	}
	if a.NodeID != b.NodeID {
		if a.NodeID < b.NodeID {
			return -1
		}
		return 1
	}
	return 0
}

// HLCClock maintains a monotonic Hybrid Logical Clock for a database node or coordinator.
type HLCClock struct {
	mu     sync.Mutex
	nodeID string
	last   HLCTimestamp
}

// NewHLCClock creates a new Hybrid Logical Clock for nodeID.
func NewHLCClock(nodeID string) *HLCClock {
	return &HLCClock{
		nodeID: strings.TrimSpace(nodeID),
		last:   HLCTimestamp{NodeID: strings.TrimSpace(nodeID)},
	}
}

// Now generates a strictly monotonic HLCTimestamp given current physical wall time in milliseconds.
func (c *HLCClock) Now(physicalMs int64) HLCTimestamp {
	c.mu.Lock()
	defer c.mu.Unlock()
	if physicalMs > c.last.WallTimeMs {
		c.last.WallTimeMs = physicalMs
		c.last.Logical = 0
	} else {
		c.last.Logical++
	}
	c.last.NodeID = c.nodeID
	return c.last
}

// Update advances the Hybrid Logical Clock upon receiving a remote HLCTimestamp.
func (c *HLCClock) Update(remote HLCTimestamp, physicalMs int64) HLCTimestamp {
	c.mu.Lock()
	defer c.mu.Unlock()
	maxWall := physicalMs
	if c.last.WallTimeMs > maxWall {
		maxWall = c.last.WallTimeMs
	}
	if remote.WallTimeMs > maxWall {
		maxWall = remote.WallTimeMs
	}

	switch {
	case maxWall == c.last.WallTimeMs && maxWall == remote.WallTimeMs:
		if remote.Logical > c.last.Logical {
			c.last.Logical = remote.Logical + 1
		} else {
			c.last.Logical++
		}
	case maxWall == c.last.WallTimeMs:
		c.last.Logical++
	case maxWall == remote.WallTimeMs:
		c.last.WallTimeMs = maxWall
		c.last.Logical = remote.Logical + 1
	default:
		c.last.WallTimeMs = maxWall
		c.last.Logical = 0
	}
	c.last.NodeID = c.nodeID
	return c.last
}

// CausalToken carries Read-Your-Own-Writes LSN and HLC fencing metadata across client requests.
type CausalToken struct {
	Zone         SovereigntyZone `json:"zone"`
	PartitionKey string          `json:"partition_key"`
	MinLSN       uint64          `json:"min_lsn"`
	MinHLC       HLCTimestamp    `json:"min_hlc"`
}

// Encode serializes the CausalToken into a compact wire string ("rgc1|<zone>|<partition>|<lsn>|<wall>|<logical>|<node>").
func (t CausalToken) Encode() string {
	return fmt.Sprintf("rgc1|%s|%s|%d|%d|%d|%s",
		t.Zone, t.PartitionKey, t.MinLSN, t.MinHLC.WallTimeMs, t.MinHLC.Logical, t.MinHLC.NodeID)
}

// ParseCausalToken parses a serialized CausalToken string.
func ParseCausalToken(raw string) (CausalToken, error) {
	parts := strings.Split(strings.TrimSpace(raw), "|")
	if len(parts) != 7 || parts[0] != "rgc1" {
		return CausalToken{}, ErrInvalidCausalToken
	}
	lsn, err := strconv.ParseUint(parts[3], 10, 64)
	if err != nil {
		return CausalToken{}, ErrInvalidCausalToken
	}
	wall, err := strconv.ParseInt(parts[4], 10, 64)
	if err != nil {
		return CausalToken{}, ErrInvalidCausalToken
	}
	logical, err := strconv.ParseUint(parts[5], 10, 32)
	if err != nil {
		return CausalToken{}, ErrInvalidCausalToken
	}
	return CausalToken{
		Zone:         SovereigntyZone(parts[1]),
		PartitionKey: parts[2],
		MinLSN:       lsn,
		MinHLC: HLCTimestamp{
			WallTimeMs: wall,
			Logical:    uint32(logical),
			NodeID:     parts[6],
		},
	}, nil
}

// SatisfiesCausalToken reports whether a replica with (replicaLSN, replicaHLC) has caught up to tok.
func SatisfiesCausalToken(replicaLSN uint64, replicaHLC HLCTimestamp, tok CausalToken) bool {
	if replicaLSN < tok.MinLSN {
		return false
	}
	if tok.MinHLC.WallTimeMs > 0 {
		if CompareHLC(replicaHLC, tok.MinHLC) < 0 {
			return false
		}
	}
	return true
}
