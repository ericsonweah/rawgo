package analytics

import (
	"fmt"
	"strings"
	"time"
)

const (
	// DefaultCEPWindowTable is the default columnar table for materialized streaming windows.
	DefaultCEPWindowTable = "_cep_window_rollups"
	// DefaultCEPPatternTable is the default columnar table for materialized CEP sequence pattern matches.
	DefaultCEPPatternTable = "_cep_pattern_matches"
	// DefaultCEPJoinTable is the default columnar table for materialized stateful stream joins.
	DefaultCEPJoinTable = "_cep_stream_joins"
)

// StreamWindowRecord represents a materialized tumbling, sliding, or session window emission
// for ingestion into the columnar analytics engine.
type StreamWindowRecord struct {
	ID               string         `json:"id"`
	TargetTable      string         `json:"target_table,omitempty"`
	PipelineName     string         `json:"pipeline_name"`
	WindowType       string         `json:"window_type"`
	Key              string         `json:"key"`
	TenantID         string         `json:"tenant_id,omitempty"`
	WindowStart      time.Time      `json:"window_start"`
	WindowEnd        time.Time      `json:"window_end"`
	Watermark        time.Time      `json:"watermark"`
	EventCount       int            `json:"event_count"`
	Revision         int            `json:"revision"`
	IsLateRefinement bool           `json:"is_late_refinement"`
	Aggregates       map[string]any `json:"aggregates,omitempty"`
	EmittedAt        time.Time      `json:"emitted_at"`
}

// CEPPatternRecord represents a materialized CEP temporal sequence pattern match (FOLLOWED BY / WITHIN).
type CEPPatternRecord struct {
	ID             string         `json:"id"`
	TargetTable    string         `json:"target_table,omitempty"`
	PatternName    string         `json:"pattern_name"`
	Key            string         `json:"key"`
	TenantID       string         `json:"tenant_id,omitempty"`
	EventCount     int            `json:"event_count"`
	FirstEventTime time.Time      `json:"first_event_time"`
	LastEventTime  time.Time      `json:"last_event_time"`
	SpanMs         float64        `json:"span_ms"`
	StageSummary   string         `json:"stage_summary,omitempty"`
	Attributes     map[string]any `json:"attributes,omitempty"`
	MatchedAt      time.Time      `json:"matched_at"`
}

// StreamJoinRecord represents a materialized stateful two-stream join output.
type StreamJoinRecord struct {
	ID            string         `json:"id"`
	TargetTable   string         `json:"target_table,omitempty"`
	JoinName      string         `json:"join_name"`
	JoinType      string         `json:"join_type"`
	Key           string         `json:"key"`
	TenantID      string         `json:"tenant_id,omitempty"`
	LeftEventID   string         `json:"left_event_id"`
	RightEventID  string         `json:"right_event_id,omitempty"`
	UnmatchedLeft bool           `json:"unmatched_left"`
	EventTime     time.Time      `json:"event_time"`
	TimeDeltaMs   float64        `json:"time_delta_ms"`
	Projected     map[string]any `json:"projected,omitempty"`
	EmittedAt     time.Time      `json:"emitted_at"`
}

// MaterializeStreamWindow upserts a streaming window emission into the columnar analytics engine.
// Because the primary key is deterministic per (pipeline_name, tenant_id, key, window_start),
// any out-of-order late-arrival refinement (IsLateRefinement=true, Revision > 1) automatically
// replaces the previous revision in place and retracts/re-accumulates any bound MaterializedRollups.
func (e *Engine) MaterializeStreamWindow(rec StreamWindowRecord) error {
	if e == nil {
		return ErrClosed
	}
	pipeline := strings.TrimSpace(rec.PipelineName)
	if pipeline == "" {
		return ErrInvalidQuery
	}
	winStart := rec.WindowStart.UTC()
	winEnd := rec.WindowEnd.UTC()
	emittedAt := rec.EmittedAt.UTC()
	if emittedAt.IsZero() {
		emittedAt = time.Now().UTC()
	}
	pk := strings.TrimSpace(rec.ID)
	if pk == "" {
		pk = fmt.Sprintf("%s|%s|%s|%d", pipeline, strings.TrimSpace(rec.TenantID), strings.TrimSpace(rec.Key), winStart.UnixNano())
	}

	row := make(map[string]any, len(rec.Aggregates)+12)
	for k, v := range rec.Aggregates {
		row[k] = v
	}
	row["id"] = pk
	row["pipeline_name"] = pipeline
	row["window_type"] = strings.TrimSpace(rec.WindowType)
	row["key"] = strings.TrimSpace(rec.Key)
	row["tenant_id"] = strings.TrimSpace(rec.TenantID)
	row["window_start"] = winStart
	row["window_end"] = winEnd
	row["watermark"] = rec.Watermark.UTC()
	row["event_count"] = int64(rec.EventCount)
	row["revision"] = int64(rec.Revision)
	row["is_late_refinement"] = rec.IsLateRefinement
	row["emitted_at"] = emittedAt

	if err := e.ApplyCDC(CDCEvent{
		Table:      DefaultCEPWindowTable,
		Operation:  "upsert",
		PrimaryKey: pk,
		TenantID:   rec.TenantID,
		Row:        row,
		OccurredAt: emittedAt,
	}); err != nil {
		return err
	}

	if customTbl := strings.TrimSpace(rec.TargetTable); customTbl != "" && customTbl != DefaultCEPWindowTable {
		if err := e.ApplyCDC(CDCEvent{
			Table:      customTbl,
			Operation:  "upsert",
			PrimaryKey: pk,
			TenantID:   rec.TenantID,
			Row:        row,
			OccurredAt: emittedAt,
		}); err != nil {
			return err
		}
	}
	return nil
}

// MaterializeCEPPattern persists a CEP temporal sequence pattern match into the columnar analytics engine.
func (e *Engine) MaterializeCEPPattern(rec CEPPatternRecord) error {
	if e == nil {
		return ErrClosed
	}
	patName := strings.TrimSpace(rec.PatternName)
	if patName == "" {
		return ErrInvalidQuery
	}
	matchedAt := rec.MatchedAt.UTC()
	if matchedAt.IsZero() {
		matchedAt = time.Now().UTC()
	}
	pk := strings.TrimSpace(rec.ID)
	if pk == "" {
		pk = fmt.Sprintf("pat|%s|%s|%s|%d", patName, strings.TrimSpace(rec.TenantID), strings.TrimSpace(rec.Key), rec.LastEventTime.UTC().UnixNano())
	}

	row := make(map[string]any, len(rec.Attributes)+11)
	for k, v := range rec.Attributes {
		row[k] = v
	}
	row["id"] = pk
	row["pattern_name"] = patName
	row["key"] = strings.TrimSpace(rec.Key)
	row["tenant_id"] = strings.TrimSpace(rec.TenantID)
	row["event_count"] = int64(rec.EventCount)
	row["first_event_time"] = rec.FirstEventTime.UTC()
	row["last_event_time"] = rec.LastEventTime.UTC()
	row["span_ms"] = rec.SpanMs
	row["stage_summary"] = rec.StageSummary
	row["matched_at"] = matchedAt

	if err := e.ApplyCDC(CDCEvent{
		Table:      DefaultCEPPatternTable,
		Operation:  "upsert",
		PrimaryKey: pk,
		TenantID:   rec.TenantID,
		Row:        row,
		OccurredAt: matchedAt,
	}); err != nil {
		return err
	}

	if customTbl := strings.TrimSpace(rec.TargetTable); customTbl != "" && customTbl != DefaultCEPPatternTable {
		if err := e.ApplyCDC(CDCEvent{
			Table:      customTbl,
			Operation:  "upsert",
			PrimaryKey: pk,
			TenantID:   rec.TenantID,
			Row:        row,
			OccurredAt: matchedAt,
		}); err != nil {
			return err
		}
	}
	return nil
}

// MaterializeStreamJoin persists a stateful two-stream join output into the columnar analytics engine.
func (e *Engine) MaterializeStreamJoin(rec StreamJoinRecord) error {
	if e == nil {
		return ErrClosed
	}
	joinName := strings.TrimSpace(rec.JoinName)
	if joinName == "" {
		return ErrInvalidQuery
	}
	emittedAt := rec.EmittedAt.UTC()
	if emittedAt.IsZero() {
		emittedAt = time.Now().UTC()
	}
	pk := strings.TrimSpace(rec.ID)
	if pk == "" {
		pk = fmt.Sprintf("join|%s|%s|%s|%s|%s", joinName, strings.TrimSpace(rec.TenantID), strings.TrimSpace(rec.Key), rec.LeftEventID, rec.RightEventID)
	}

	row := make(map[string]any, len(rec.Projected)+12)
	for k, v := range rec.Projected {
		row[k] = v
	}
	row["id"] = pk
	row["join_name"] = joinName
	row["join_type"] = strings.TrimSpace(rec.JoinType)
	row["key"] = strings.TrimSpace(rec.Key)
	row["tenant_id"] = strings.TrimSpace(rec.TenantID)
	row["left_event_id"] = strings.TrimSpace(rec.LeftEventID)
	row["right_event_id"] = strings.TrimSpace(rec.RightEventID)
	row["unmatched_left"] = rec.UnmatchedLeft
	row["event_time"] = rec.EventTime.UTC()
	row["time_delta_ms"] = rec.TimeDeltaMs
	row["emitted_at"] = emittedAt

	if err := e.ApplyCDC(CDCEvent{
		Table:      DefaultCEPJoinTable,
		Operation:  "upsert",
		PrimaryKey: pk,
		TenantID:   rec.TenantID,
		Row:        row,
		OccurredAt: emittedAt,
	}); err != nil {
		return err
	}

	if customTbl := strings.TrimSpace(rec.TargetTable); customTbl != "" && customTbl != DefaultCEPJoinTable {
		if err := e.ApplyCDC(CDCEvent{
			Table:      customTbl,
			Operation:  "upsert",
			PrimaryKey: pk,
			TenantID:   rec.TenantID,
			Row:        row,
			OccurredAt: emittedAt,
		}); err != nil {
			return err
		}
	}
	return nil
}

// HasTable reports whether tableName exists in the columnar analytics engine.
func (e *Engine) HasTable(tableName string) bool {
	if e == nil {
		return false
	}
	_, ok := e.Table(tableName)
	return ok
}

// QueryStreamWindows queries materialized streaming windows from _cep_window_rollups.
func (e *Engine) QueryStreamWindows(pipelineName, tenantID, key string, limit int) (QueryResult, error) {
	if !e.HasTable(DefaultCEPWindowTable) {
		return QueryResult{Table: DefaultCEPWindowTable, Rows: []map[string]any{}}, nil
	}
	var filters []Filter
	if p := strings.TrimSpace(pipelineName); p != "" {
		filters = append(filters, Filter{Column: "pipeline_name", Operator: "=", Value: p})
	}
	if t := strings.TrimSpace(tenantID); t != "" {
		filters = append(filters, Filter{Column: "tenant_id", Operator: "=", Value: t})
	}
	if k := strings.TrimSpace(key); k != "" {
		filters = append(filters, Filter{Column: "key", Operator: "=", Value: k})
	}
	return e.Query(QueryRequest{
		Table:   DefaultCEPWindowTable,
		Where:   filters,
		OrderBy: []OrderSpec{{Column: "window_start", Desc: false}},
		Limit:   limit,
	})
}

// QueryCEPPatterns queries materialized CEP pattern matches from _cep_pattern_matches.
func (e *Engine) QueryCEPPatterns(patternName, tenantID, key string, limit int) (QueryResult, error) {
	if !e.HasTable(DefaultCEPPatternTable) {
		return QueryResult{Table: DefaultCEPPatternTable, Rows: []map[string]any{}}, nil
	}
	var filters []Filter
	if p := strings.TrimSpace(patternName); p != "" {
		filters = append(filters, Filter{Column: "pattern_name", Operator: "=", Value: p})
	}
	if t := strings.TrimSpace(tenantID); t != "" {
		filters = append(filters, Filter{Column: "tenant_id", Operator: "=", Value: t})
	}
	if k := strings.TrimSpace(key); k != "" {
		filters = append(filters, Filter{Column: "key", Operator: "=", Value: k})
	}
	return e.Query(QueryRequest{
		Table:   DefaultCEPPatternTable,
		Where:   filters,
		OrderBy: []OrderSpec{{Column: "last_event_time", Desc: false}},
		Limit:   limit,
	})
}

// QueryStreamJoins queries materialized stateful stream joins from _cep_stream_joins.
func (e *Engine) QueryStreamJoins(joinName, tenantID, key string, limit int) (QueryResult, error) {
	if !e.HasTable(DefaultCEPJoinTable) {
		return QueryResult{Table: DefaultCEPJoinTable, Rows: []map[string]any{}}, nil
	}
	var filters []Filter
	if j := strings.TrimSpace(joinName); j != "" {
		filters = append(filters, Filter{Column: "join_name", Operator: "=", Value: j})
	}
	if t := strings.TrimSpace(tenantID); t != "" {
		filters = append(filters, Filter{Column: "tenant_id", Operator: "=", Value: t})
	}
	if k := strings.TrimSpace(key); k != "" {
		filters = append(filters, Filter{Column: "key", Operator: "=", Value: k})
	}
	return e.Query(QueryRequest{
		Table:   DefaultCEPJoinTable,
		Where:   filters,
		OrderBy: []OrderSpec{{Column: "event_time", Desc: false}},
		Limit:   limit,
	})
}
