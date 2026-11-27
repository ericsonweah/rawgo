package rawsql

import (
	"errors"
	"fmt"
	"strings"
	"sync"
)

// ErrSQLResidencyViolation is returned when a query targets a sovereignty zone that violates a table's pinned residency.
var ErrSQLResidencyViolation = errors.New("sql: query violates table data-residency sovereignty policy")

// GeoResidencyQueryGuard enforces data-residency zone pinning (e.g. EU-ONLY, US-ONLY) and causal LSN fencing at SQL compilation time.
type GeoResidencyQueryGuard struct {
	mu          sync.RWMutex
	tableZones  map[string]string
}

// NewGeoResidencyQueryGuard creates a new SQL residency compiler guard.
func NewGeoResidencyQueryGuard() *GeoResidencyQueryGuard {
	return &GeoResidencyQueryGuard{
		tableZones: make(map[string]string),
	}
}

// PinTableZone pins a SQL table to a mandatory sovereignty zone (e.g. "EU-ONLY", "US-ONLY").
func (g *GeoResidencyQueryGuard) PinTableZone(table, requiredZone string) {
	g.mu.Lock()
	g.tableZones[strings.ToLower(strings.TrimSpace(table))] = strings.ToUpper(strings.TrimSpace(requiredZone))
	g.mu.Unlock()
}

// CompileSovereignSQL validates that targetZone satisfies table's pinned sovereignty policy and annotates the SQL with causal LSN fencing.
func (g *GeoResidencyQueryGuard) CompileSovereignSQL(table, targetZone string, minLSN uint64, rawSQL string) (string, error) {
	tKey := strings.ToLower(strings.TrimSpace(table))
	reqZone := strings.ToUpper(strings.TrimSpace(targetZone))

	g.mu.RLock()
	pinnedZone, hasPin := g.tableZones[tKey]
	g.mu.RUnlock()

	if hasPin && pinnedZone != "" && pinnedZone != "GLOBAL" {
		if reqZone != "" && reqZone != pinnedZone {
			return "", fmt.Errorf("%w: table %q is pinned to %s, cannot compile for %s",
				ErrSQLResidencyViolation, table, pinnedZone, reqZone)
		}
		reqZone = pinnedZone
	}
	if reqZone == "" {
		reqZone = "GLOBAL"
	}
	return fmt.Sprintf("/* rawgo_sql_sovereignty: table=%s zone=%s min_lsn=%d */ %s",
		tKey, reqZone, minLSN, strings.TrimSpace(rawSQL)), nil
}
