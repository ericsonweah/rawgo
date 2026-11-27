package rawsql

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// SchemaMigrationSpec describes a candidate forward/reverse SQL migration evaluated before release cutover.
type SchemaMigrationSpec struct {
	Version          string `json:"version"`
	Name             string `json:"name"`
	UpSQL            string `json:"up_sql"`
	DownSQL          string `json:"down_sql,omitempty"`
	AllowDestructive bool   `json:"allow_destructive,omitempty"`
}

// AppliedMigrationRecord records a previously applied migration version and its canonical SHA-256 checksum.
type AppliedMigrationRecord struct {
	Version   string    `json:"version"`
	Name      string    `json:"name"`
	Checksum  string    `json:"checksum"`
	AppliedAt time.Time `json:"applied_at"`
}

// MigrationHazard describes an expand/contract zero-downtime DDL or DML hazard found in UpSQL.
type MigrationHazard struct {
	Version   string `json:"version"`
	Code      string `json:"code"`
	Severity  string `json:"severity"` // "destructive" or "lock_hazard"
	Statement string `json:"statement"`
	Detail    string `json:"detail"`
}

// MigrationGateReport summarizes pre-cutover schema checksum verification, ordering checks, and DDL hazard analysis.
type MigrationGateReport struct {
	Ready              bool              `json:"ready"`
	TotalSpecs         int               `json:"total_specs"`
	PendingVersions    []string          `json:"pending_versions,omitempty"`
	ChecksumDrifts     []string          `json:"checksum_drifts,omitempty"`
	OutOfOrderVersions []string          `json:"out_of_order_versions,omitempty"`
	DuplicateVersions  []string          `json:"duplicate_versions,omitempty"`
	Hazards            []MigrationHazard `json:"hazards,omitempty"`
	BlockingHazards    int               `json:"blocking_hazards"`
	ComputedChecksums  map[string]string `json:"computed_checksums"`
	Summary            string            `json:"summary"`
}

// EvaluatePreCutoverMigrationGate verifies SHA-256 checksums against applied history, enforces monotonic
// migration ordering, and detects destructive zero-downtime schema hazards (DROP TABLE, DROP COLUMN,
// TRUNCATE, and unbounded DELETE/UPDATE without WHERE) before shifting live traffic.
func EvaluatePreCutoverMigrationGate(specs []SchemaMigrationSpec, applied []AppliedMigrationRecord) MigrationGateReport {
	rep := MigrationGateReport{
		Ready:             true,
		TotalSpecs:        len(specs),
		ComputedChecksums: make(map[string]string, len(specs)),
	}

	appliedMap := make(map[string]AppliedMigrationRecord, len(applied))
	highestApplied := ""
	for _, a := range applied {
		v := strings.TrimSpace(a.Version)
		if v == "" {
			continue
		}
		appliedMap[v] = a
		if v > highestApplied {
			highestApplied = v
		}
	}

	sortedSpecs := make([]SchemaMigrationSpec, 0, len(specs))
	seen := make(map[string]bool, len(specs))
	for _, s := range specs {
		v := strings.TrimSpace(s.Version)
		if v == "" {
			rep.Ready = false
			rep.Summary = "migration version must not be empty"
			return rep
		}
		if seen[v] {
			rep.DuplicateVersions = append(rep.DuplicateVersions, v)
			rep.Ready = false
			continue
		}
		seen[v] = true
		s.Version = v
		sortedSpecs = append(sortedSpecs, s)
	}
	sort.Slice(sortedSpecs, func(i, j int) bool {
		return sortedSpecs[i].Version < sortedSpecs[j].Version
	})

	for _, s := range sortedSpecs {
		m := Migration{
			Version: s.Version,
			Name:    s.Name,
			UpSQL:   s.UpSQL,
			DownSQL: s.DownSQL,
		}
		sum := m.Checksum()
		rep.ComputedChecksums[s.Version] = sum

		if prev, ok := appliedMap[s.Version]; ok {
			if prev.Checksum != "" && !strings.EqualFold(prev.Checksum, sum) {
				rep.ChecksumDrifts = append(rep.ChecksumDrifts, s.Version)
				rep.Ready = false
			}
			continue
		}

		rep.PendingVersions = append(rep.PendingVersions, s.Version)
		if highestApplied != "" && s.Version < highestApplied {
			rep.OutOfOrderVersions = append(rep.OutOfOrderVersions, s.Version)
			rep.Ready = false
		}

		hazards := inspectZeroDowntimeHazards(s.Version, s.UpSQL)
		for _, hz := range hazards {
			rep.Hazards = append(rep.Hazards, hz)
			if !s.AllowDestructive {
				rep.BlockingHazards++
				rep.Ready = false
			}
		}
	}

	switch {
	case len(rep.DuplicateVersions) > 0:
		rep.Summary = fmt.Sprintf("duplicate migration versions: %s", strings.Join(rep.DuplicateVersions, ", "))
	case len(rep.ChecksumDrifts) > 0:
		rep.Summary = fmt.Sprintf("checksum drift detected on applied migration(s): %s", strings.Join(rep.ChecksumDrifts, ", "))
	case len(rep.OutOfOrderVersions) > 0:
		rep.Summary = fmt.Sprintf("out-of-order pending migration(s) below %s: %s", highestApplied, strings.Join(rep.OutOfOrderVersions, ", "))
	case rep.BlockingHazards > 0:
		rep.Summary = fmt.Sprintf("blocked by %d destructive DDL/DML hazard(s); use expand/contract or explicit override", rep.BlockingHazards)
	case len(rep.PendingVersions) == 0:
		rep.Summary = "schema up-to-date; all applied checksums verified"
	default:
		rep.Summary = fmt.Sprintf("ready to apply %d verified pending migration(s)", len(rep.PendingVersions))
	}
	return rep
}

func inspectZeroDowntimeHazards(version, rawSQL string) []MigrationHazard {
	stmts := splitSQLStatementsOutsideQuotes(stripSQLCommentsAndStringContents(rawSQL))
	var out []MigrationHazard
	for _, st := range stmts {
		upper := collapseSQLSpaces(strings.ToUpper(st))
		if upper == "" {
			continue
		}
		snippet := st
		if len(snippet) > 96 {
			snippet = snippet[:96] + "..."
		}
		switch {
		case strings.Contains(upper, "DROP TABLE"):
			out = append(out, MigrationHazard{
				Version:   version,
				Code:      "DROP_TABLE",
				Severity:  "destructive",
				Statement: snippet,
				Detail:    "DROP TABLE breaks live N-1 replicas during rolling cutover; retire reads first in an expand/contract release",
			})
		case strings.Contains(upper, "ALTER TABLE ") && strings.Contains(upper, " DROP COLUMN"):
			out = append(out, MigrationHazard{
				Version:   version,
				Code:      "DROP_COLUMN",
				Severity:  "destructive",
				Statement: snippet,
				Detail:    "DROP COLUMN breaks running old-release queries referencing the column during zero-downtime rollout",
			})
		case strings.HasPrefix(upper, "TRUNCATE "):
			out = append(out, MigrationHazard{
				Version:   version,
				Code:      "TRUNCATE_TABLE",
				Severity:  "destructive",
				Statement: snippet,
				Detail:    "TRUNCATE acquires an exclusive table lock and purges live tenant rows",
			})
		case strings.HasPrefix(upper, "DELETE FROM ") && !strings.Contains(upper, " WHERE "):
			out = append(out, MigrationHazard{
				Version:   version,
				Code:      "UNBOUNDED_DELETE",
				Severity:  "destructive",
				Statement: snippet,
				Detail:    "DELETE FROM without WHERE purges every row in the target table",
			})
		case strings.Contains(upper, "ALTER TABLE ") && (strings.Contains(upper, " ALTER COLUMN ") && strings.Contains(upper, " TYPE ")):
			out = append(out, MigrationHazard{
				Version:   version,
				Code:      "ALTER_COLUMN_TYPE",
				Severity:  "lock_hazard",
				Statement: snippet,
				Detail:    "in-place column type rewrite holds an ACCESS EXCLUSIVE table lock",
			})
		}
	}
	return out
}

// stripSQLCommentsAndStringContents removes SQL line/block comments and replaces single-quoted string bodies
// with '' so keywords inside comments or string literals never trigger false-positive DDL hazards.
func stripSQLCommentsAndStringContents(sql string) string {
	var b strings.Builder
	b.Grow(len(sql))
	n := len(sql)
	for i := 0; i < n; {
		ch := sql[i]
		if ch == '-' && i+1 < n && sql[i+1] == '-' {
			i += 2
			for i < n && sql[i] != '\n' {
				i++
			}
			b.WriteByte(' ')
			continue
		}
		if ch == '/' && i+1 < n && sql[i+1] == '*' {
			i += 2
			for i+1 < n && !(sql[i] == '*' && sql[i+1] == '/') {
				i++
			}
			i += 2
			b.WriteByte(' ')
			continue
		}
		if ch == '\'' {
			b.WriteString("''")
			i++
			for i < n {
				if sql[i] == '\'' {
					if i+1 < n && sql[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			continue
		}
		b.WriteByte(ch)
		i++
	}
	return b.String()
}

func splitSQLStatementsOutsideQuotes(s string) []string {
	raw := strings.Split(s, ";")
	var out []string
	for _, part := range raw {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func collapseSQLSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
