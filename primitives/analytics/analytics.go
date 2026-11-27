package analytics

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrTableNotFound is returned when a query targets an unknown columnar table.
	ErrTableNotFound = errors.New("analytics: columnar table not found")
	// ErrRollupNotFound is returned when querying an unregistered materialized rollup.
	ErrRollupNotFound = errors.New("analytics: materialized rollup not found")
	// ErrInvalidQuery is returned when a query or rollup specification is invalid.
	ErrInvalidQuery = errors.New("analytics: invalid query specification")
	// ErrChecksumMismatch is returned when an on-disk columnar snapshot fails SHA-256 verification.
	ErrChecksumMismatch = errors.New("analytics: columnar snapshot checksum mismatch")
	// ErrClosed is returned when operating on a closed analytics Engine.
	ErrClosed = errors.New("analytics: engine is closed")
)

// SegmentSize is the number of rows per vectorized zone-map segment (1024 rows).
const SegmentSize = 1024

// ColumnType identifies the physical storage layout of a vectorized column.
type ColumnType string

const (
	TypeString    ColumnType = "string"    // Dictionary-encoded uint32 codes
	TypeInt64     ColumnType = "int64"     // Contiguous []int64 + segment ZoneMap
	TypeFloat64   ColumnType = "float64"   // Contiguous []float64 + segment ZoneMap
	TypeBool      ColumnType = "bool"      // Contiguous []uint8 (0 or 1)
	TypeTimestamp ColumnType = "timestamp" // Contiguous []int64 UTC Unix nanoseconds + segment ZoneMap
)

// ZoneMap stores the min/max bounds and null/non-null presence for a 1024-row segment.
type ZoneMap struct {
	MinInt    int64   `json:"min_int,omitempty"`
	MaxInt    int64   `json:"max_int,omitempty"`
	MinFloat  float64 `json:"min_float,omitempty"`
	MaxFloat  float64 `json:"max_float,omitempty"`
	HasValues bool    `json:"has_values"`
	HasNulls  bool    `json:"has_nulls"`
}

// Column represents a single vectorized column in a columnar Table.
type Column struct {
	Name      string            `json:"name"`
	Type      ColumnType        `json:"type"`
	Dict      []string          `json:"dict,omitempty"`
	dictIndex map[string]uint32 `json:"-"`
	Codes     []uint32          `json:"codes,omitempty"`
	IntVals   []int64           `json:"int_vals,omitempty"`
	FloatVals []float64         `json:"float_vals,omitempty"`
	BoolVals  []uint8           `json:"bool_vals,omitempty"`
	Nulls     []uint64          `json:"nulls,omitempty"`
	Zones     []ZoneMap         `json:"zones,omitempty"`
}

func newColumn(name string, colType ColumnType) *Column {
	c := &Column{
		Name: name,
		Type: colType,
	}
	if colType == TypeString {
		c.Dict = []string{""}
		c.dictIndex = map[string]uint32{"": 0}
	}
	return c
}

func (c *Column) rebuildDictIndex() {
	if c.Type != TypeString {
		return
	}
	if len(c.Dict) == 0 {
		c.Dict = []string{""}
	}
	c.dictIndex = make(map[string]uint32, len(c.Dict))
	for i, s := range c.Dict {
		c.dictIndex[s] = uint32(i)
	}
}

func (c *Column) ensureNullWord(rowIdx int) {
	wordIdx := rowIdx >> 6
	for len(c.Nulls) <= wordIdx {
		c.Nulls = append(c.Nulls, 0)
	}
}

func (c *Column) setNull(rowIdx int) {
	c.ensureNullWord(rowIdx)
	c.Nulls[rowIdx>>6] |= 1 << uint(rowIdx&63)
	segIdx := rowIdx / SegmentSize
	for len(c.Zones) <= segIdx {
		c.Zones = append(c.Zones, ZoneMap{})
	}
	c.Zones[segIdx].HasNulls = true
}

// IsNull reports whether rowIdx is NULL in this column.
func (c *Column) IsNull(rowIdx int) bool {
	wordIdx := rowIdx >> 6
	if wordIdx >= len(c.Nulls) {
		return false
	}
	return (c.Nulls[wordIdx] & (1 << uint(rowIdx&63))) != 0
}

func (c *Column) updateIntZone(rowIdx int, v int64) {
	segIdx := rowIdx / SegmentSize
	for len(c.Zones) <= segIdx {
		c.Zones = append(c.Zones, ZoneMap{})
	}
	zm := &c.Zones[segIdx]
	if !zm.HasValues {
		zm.MinInt = v
		zm.MaxInt = v
		zm.HasValues = true
		return
	}
	if v < zm.MinInt {
		zm.MinInt = v
	}
	if v > zm.MaxInt {
		zm.MaxInt = v
	}
}

func (c *Column) updateFloatZone(rowIdx int, v float64) {
	segIdx := rowIdx / SegmentSize
	for len(c.Zones) <= segIdx {
		c.Zones = append(c.Zones, ZoneMap{})
	}
	zm := &c.Zones[segIdx]
	if !zm.HasValues {
		zm.MinFloat = v
		zm.MaxFloat = v
		zm.HasValues = true
		return
	}
	if v < zm.MinFloat {
		zm.MinFloat = v
	}
	if v > zm.MaxFloat {
		zm.MaxFloat = v
	}
}

func (c *Column) appendNull(rowIdx int) {
	c.setNull(rowIdx)
	switch c.Type {
	case TypeString:
		c.Codes = append(c.Codes, 0)
	case TypeInt64, TypeTimestamp:
		c.IntVals = append(c.IntVals, 0)
	case TypeFloat64:
		c.FloatVals = append(c.FloatVals, 0)
	case TypeBool:
		c.BoolVals = append(c.BoolVals, 0)
	}
}

func (c *Column) appendValue(rowIdx int, raw any) {
	c.ensureNullWord(rowIdx)
	if raw == nil {
		c.appendNull(rowIdx)
		return
	}
	switch c.Type {
	case TypeString:
		s := coerceToString(raw)
		if c.dictIndex == nil {
			c.rebuildDictIndex()
		}
		code, ok := c.dictIndex[s]
		if !ok {
			code = uint32(len(c.Dict))
			c.Dict = append(c.Dict, s)
			c.dictIndex[s] = code
		}
		c.Codes = append(c.Codes, code)
	case TypeInt64:
		iv, ok := coerceToInt64(raw)
		if !ok {
			c.appendNull(rowIdx)
			return
		}
		c.IntVals = append(c.IntVals, iv)
		c.updateIntZone(rowIdx, iv)
	case TypeTimestamp:
		ns, ok := coerceToTimestampNano(raw)
		if !ok {
			c.appendNull(rowIdx)
			return
		}
		c.IntVals = append(c.IntVals, ns)
		c.updateIntZone(rowIdx, ns)
	case TypeFloat64:
		fv, ok := coerceToFloat64(raw)
		if !ok {
			c.appendNull(rowIdx)
			return
		}
		c.FloatVals = append(c.FloatVals, fv)
		c.updateFloatZone(rowIdx, fv)
	case TypeBool:
		bv, ok := coerceToBool(raw)
		if !ok {
			c.appendNull(rowIdx)
			return
		}
		var u uint8
		if bv {
			u = 1
		}
		c.BoolVals = append(c.BoolVals, u)
	}
}

func (c *Column) valueAt(rowIdx int) any {
	if c.IsNull(rowIdx) {
		return nil
	}
	switch c.Type {
	case TypeString:
		if rowIdx < len(c.Codes) {
			code := c.Codes[rowIdx]
			if int(code) < len(c.Dict) {
				return c.Dict[code]
			}
		}
		return ""
	case TypeInt64:
		if rowIdx < len(c.IntVals) {
			return c.IntVals[rowIdx]
		}
		return int64(0)
	case TypeTimestamp:
		if rowIdx < len(c.IntVals) {
			return time.Unix(0, c.IntVals[rowIdx]).UTC().Format(time.RFC3339Nano)
		}
		return ""
	case TypeFloat64:
		if rowIdx < len(c.FloatVals) {
			return c.FloatVals[rowIdx]
		}
		return float64(0)
	case TypeBool:
		if rowIdx < len(c.BoolVals) {
			return c.BoolVals[rowIdx] != 0
		}
		return false
	default:
		return nil
	}
}

func (c *Column) stringAt(rowIdx int) string {
	if c.IsNull(rowIdx) {
		return ""
	}
	switch c.Type {
	case TypeString:
		if rowIdx < len(c.Codes) {
			code := c.Codes[rowIdx]
			if int(code) < len(c.Dict) {
				return c.Dict[code]
			}
		}
		return ""
	case TypeInt64:
		if rowIdx < len(c.IntVals) {
			return strconv.FormatInt(c.IntVals[rowIdx], 10)
		}
		return "0"
	case TypeTimestamp:
		if rowIdx < len(c.IntVals) {
			return time.Unix(0, c.IntVals[rowIdx]).UTC().Format(time.RFC3339)
		}
		return ""
	case TypeFloat64:
		if rowIdx < len(c.FloatVals) {
			return strconv.FormatFloat(c.FloatVals[rowIdx], 'f', -1, 64)
		}
		return "0"
	case TypeBool:
		if rowIdx < len(c.BoolVals) && c.BoolVals[rowIdx] != 0 {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func (c *Column) floatAt(rowIdx int) (float64, bool) {
	if c.IsNull(rowIdx) {
		return 0, false
	}
	switch c.Type {
	case TypeFloat64:
		if rowIdx < len(c.FloatVals) {
			return c.FloatVals[rowIdx], true
		}
	case TypeInt64, TypeTimestamp:
		if rowIdx < len(c.IntVals) {
			return float64(c.IntVals[rowIdx]), true
		}
	case TypeBool:
		if rowIdx < len(c.BoolVals) {
			return float64(c.BoolVals[rowIdx]), true
		}
	case TypeString:
		s := c.stringAt(rowIdx)
		if fv, err := strconv.ParseFloat(s, 64); err == nil {
			return fv, true
		}
	}
	return 0, false
}

func (c *Column) timestampNanoAt(rowIdx int) (int64, bool) {
	if c.IsNull(rowIdx) {
		return 0, false
	}
	switch c.Type {
	case TypeTimestamp, TypeInt64:
		if rowIdx < len(c.IntVals) {
			return c.IntVals[rowIdx], true
		}
	case TypeString:
		return coerceToTimestampNano(c.stringAt(rowIdx))
	}
	return 0, false
}

// ColumnSchema defines the name and physical type of a column when creating a Table.
type ColumnSchema struct {
	Name string     `json:"name"`
	Type ColumnType `json:"type"`
}

// TableStats reports storage and compression metrics for a columnar Table.
type TableStats struct {
	Name           string            `json:"name"`
	PrimaryKey     string            `json:"primary_key"`
	TotalRows      int               `json:"total_rows"`
	ActiveRows     int               `json:"active_rows"`
	DeletedRows    int               `json:"deleted_rows"`
	Segments       int               `json:"segments"`
	Columns        map[string]string `json:"columns"`
	DictSizes      map[string]int    `json:"dict_sizes,omitempty"`
	LastUpdatedUTC time.Time         `json:"last_updated_utc"`
}

// Table is a vectorized columnar table with MVCC deletion bitmaps and 1024-row zone maps.
type Table struct {
	mu          sync.RWMutex
	Name        string             `json:"name"`
	PrimaryKey  string             `json:"primary_key"`
	ColumnOrder []string           `json:"column_order"`
	Columns     map[string]*Column `json:"columns"`
	TotalCount  int                `json:"total_count"`
	ActiveCount int                `json:"active_count"`
	Deleted     []uint64           `json:"deleted,omitempty"`
	pkToRow     map[string]int     `json:"-"`
	UpdatedAt   time.Time          `json:"updated_at"`
}

// NewTable constructs a new vectorized columnar Table.
func NewTable(name, primaryKey string, schema ...ColumnSchema) *Table {
	pk := strings.TrimSpace(primaryKey)
	if pk == "" {
		pk = "id"
	}
	t := &Table{
		Name:       strings.TrimSpace(name),
		PrimaryKey: pk,
		Columns:    make(map[string]*Column, len(schema)+1),
		pkToRow:    make(map[string]int),
		UpdatedAt:  time.Now().UTC(),
	}
	for _, col := range schema {
		cName := strings.TrimSpace(col.Name)
		if cName == "" {
			continue
		}
		t.ColumnOrder = append(t.ColumnOrder, cName)
		t.Columns[cName] = newColumn(cName, col.Type)
	}
	return t
}

func (t *Table) rebuildIndexesLocked() {
	if t.Columns == nil {
		t.Columns = make(map[string]*Column)
	}
	for _, col := range t.Columns {
		col.rebuildDictIndex()
	}
	t.pkToRow = make(map[string]int, t.ActiveCount)
	pkCol := t.Columns[t.PrimaryKey]
	if pkCol == nil {
		return
	}
	for r := 0; r < t.TotalCount; r++ {
		if t.isDeletedLocked(r) {
			continue
		}
		pkVal := pkCol.stringAt(r)
		if pkVal != "" {
			t.pkToRow[pkVal] = r
		}
	}
}

func (t *Table) isDeletedLocked(rowIdx int) bool {
	wordIdx := rowIdx >> 6
	if wordIdx >= len(t.Deleted) {
		return false
	}
	return (t.Deleted[wordIdx] & (1 << uint(rowIdx&63))) != 0
}

func (t *Table) markDeletedLocked(rowIdx int) {
	if t.isDeletedLocked(rowIdx) {
		return
	}
	wordIdx := rowIdx >> 6
	for len(t.Deleted) <= wordIdx {
		t.Deleted = append(t.Deleted, 0)
	}
	t.Deleted[wordIdx] |= 1 << uint(rowIdx&63)
	if t.ActiveCount > 0 {
		t.ActiveCount--
	}
}

func inferColumnType(colName string, val any) ColumnType {
	lower := strings.ToLower(strings.TrimSpace(colName))
	if lower == "id" || strings.HasSuffix(lower, "_id") || lower == "status" || lower == "type" || lower == "category" || lower == "region" || lower == "currency" {
		return TypeString
	}
	if strings.HasSuffix(lower, "_at") || strings.HasSuffix(lower, "_time") || lower == "timestamp" || lower == "ts" {
		if _, ok := coerceToTimestampNano(val); ok {
			return TypeTimestamp
		}
	}
	switch tv := val.(type) {
	case time.Time, *time.Time:
		return TypeTimestamp
	case bool:
		return TypeBool
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return TypeInt64
	case float32, float64:
		return TypeFloat64
	case json.Number:
		if _, err := tv.Int64(); err == nil {
			return TypeInt64
		}
		return TypeFloat64
	case string:
		if strings.HasSuffix(lower, "_at") || strings.HasSuffix(lower, "_time") || lower == "timestamp" {
			if _, ok := coerceToTimestampNano(tv); ok {
				return TypeTimestamp
			}
		}
		return TypeString
	default:
		return TypeString
	}
}

func (t *Table) ensureColumnLocked(colName string, sampleVal any) *Column {
	if col, exists := t.Columns[colName]; exists {
		return col
	}
	colType := inferColumnType(colName, sampleVal)
	col := newColumn(colName, colType)
	for r := 0; r < t.TotalCount; r++ {
		col.appendNull(r)
	}
	t.ColumnOrder = append(t.ColumnOrder, colName)
	t.Columns[colName] = col
	return col
}

func (t *Table) extractRowLocked(rowIdx int) map[string]any {
	row := make(map[string]any, len(t.ColumnOrder))
	for _, colName := range t.ColumnOrder {
		col := t.Columns[colName]
		if col == nil || col.IsNull(rowIdx) {
			continue
		}
		row[colName] = col.valueAt(rowIdx)
	}
	return row
}

// UpsertRow inserts or replaces a row in the columnar Table, returning the previous active row (if any) for CDC rollup retraction.
func (t *Table) UpsertRow(row map[string]any) (prevRow map[string]any, hadPrev bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.upsertRowLocked(row)
}

func (t *Table) upsertRowLocked(row map[string]any) (map[string]any, bool) {
	if len(row) == 0 {
		return nil, false
	}
	var pkVal string
	if rawPK, ok := row[t.PrimaryKey]; ok && rawPK != nil {
		pkVal = strings.TrimSpace(coerceToString(rawPK))
	}
	var prev map[string]any
	var hadPrev bool
	if pkVal != "" {
		if oldIdx, exists := t.pkToRow[pkVal]; exists && !t.isDeletedLocked(oldIdx) {
			prev = t.extractRowLocked(oldIdx)
			hadPrev = true
			t.markDeletedLocked(oldIdx)
			delete(t.pkToRow, pkVal)
		}
	}

	for k, v := range row {
		if v == nil {
			continue
		}
		t.ensureColumnLocked(k, v)
	}
	newRowIdx := t.TotalCount
	for _, colName := range t.ColumnOrder {
		col := t.Columns[colName]
		val, exists := row[colName]
		if !exists || val == nil {
			col.appendNull(newRowIdx)
		} else {
			col.appendValue(newRowIdx, val)
		}
	}
	t.TotalCount++
	t.ActiveCount++
	if pkVal != "" {
		t.pkToRow[pkVal] = newRowIdx
	}
	t.UpdatedAt = time.Now().UTC()
	return prev, hadPrev
}

// InsertBatch appends a batch of rows into the columnar Table.
func (t *Table) InsertBatch(rows []map[string]any) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	count := 0
	for _, r := range rows {
		if len(r) == 0 {
			continue
		}
		t.upsertRowLocked(r)
		count++
	}
	return count
}

// DeleteRow marks the row with primaryKey as deleted in the MVCC deletion vector and returns its values for rollup retraction.
func (t *Table) DeleteRow(primaryKey string) (deletedRow map[string]any, deleted bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	cleanPK := strings.TrimSpace(primaryKey)
	if cleanPK == "" {
		return nil, false
	}
	rowIdx, exists := t.pkToRow[cleanPK]
	if !exists || t.isDeletedLocked(rowIdx) {
		return nil, false
	}
	prev := t.extractRowLocked(rowIdx)
	t.markDeletedLocked(rowIdx)
	delete(t.pkToRow, cleanPK)
	t.UpdatedAt = time.Now().UTC()
	return prev, true
}

// Compact physically removes tombstoned rows from all column arrays and rebuilds zone maps.
func (t *Table) Compact() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	removed := t.TotalCount - t.ActiveCount
	if removed <= 0 {
		return 0
	}
	activeRows := make([]map[string]any, 0, t.ActiveCount)
	for r := 0; r < t.TotalCount; r++ {
		if !t.isDeletedLocked(r) {
			activeRows = append(activeRows, t.extractRowLocked(r))
		}
	}
	newCols := make(map[string]*Column, len(t.ColumnOrder))
	for _, colName := range t.ColumnOrder {
		oldCol := t.Columns[colName]
		newCols[colName] = newColumn(colName, oldCol.Type)
	}
	t.Columns = newCols
	t.TotalCount = 0
	t.ActiveCount = 0
	t.Deleted = nil
	t.pkToRow = make(map[string]int, len(activeRows))
	for _, r := range activeRows {
		t.upsertRowLocked(r)
	}
	return removed
}

// Stats returns a snapshot of the Table's row counts, segment count, and dictionary sizes.
func (t *Table) Stats() TableStats {
	t.mu.RLock()
	defer t.mu.RUnlock()
	cols := make(map[string]string, len(t.ColumnOrder))
	dictSizes := make(map[string]int)
	for _, name := range t.ColumnOrder {
		col := t.Columns[name]
		if col == nil {
			continue
		}
		cols[name] = string(col.Type)
		if col.Type == TypeString {
			dictSizes[name] = len(col.Dict)
		}
	}
	segments := (t.TotalCount + SegmentSize - 1) / SegmentSize
	return TableStats{
		Name:           t.Name,
		PrimaryKey:     t.PrimaryKey,
		TotalRows:      t.TotalCount,
		ActiveRows:     t.ActiveCount,
		DeletedRows:    t.TotalCount - t.ActiveCount,
		Segments:       segments,
		Columns:        cols,
		DictSizes:      dictSizes,
		LastUpdatedUTC: t.UpdatedAt,
	}
}

// CDCEvent represents a real-time Change Data Capture mutation from an OLTP/Eloquent source.
type CDCEvent struct {
	Table      string         `json:"table"`
	Operation  string         `json:"operation"` // "insert", "upsert", "update", "delete"
	PrimaryKey string         `json:"primary_key,omitempty"`
	TenantID   string         `json:"tenant_id,omitempty"`
	Row        map[string]any `json:"row,omitempty"`
	Before     map[string]any `json:"before,omitempty"`
	TxID       uint64         `json:"tx_id,omitempty"`
	OccurredAt time.Time      `json:"occurred_at,omitempty"`
}

// EngineStats summarizes the state of an analytics Engine across all tables and materialized rollups.
type EngineStats struct {
	Persistent    bool                   `json:"persistent"`
	DataDir       string                 `json:"data_dir,omitempty"`
	TableCount    int                    `json:"table_count"`
	RollupCount   int                    `json:"rollup_count"`
	CDCEvents     uint64                 `json:"cdc_events_processed"`
	QueriesRun    uint64                 `json:"queries_executed"`
	Tables        map[string]TableStats  `json:"tables"`
	Rollups       map[string]RollupStats `json:"rollups"`
}

// Engine is the top-level vectorized columnar analytics & OLAP rollup coordinator.
type Engine struct {
	mu         sync.RWMutex
	dir        string
	closed     bool
	tables     map[string]*Table
	rollups    map[string]*MaterializedRollup
	cdcCount   atomic.Uint64
	queryCount atomic.Uint64
}

// NewEngine creates an in-memory vectorized columnar analytics Engine.
func NewEngine() *Engine {
	return &Engine{
		tables:  make(map[string]*Table),
		rollups: make(map[string]*MaterializedRollup),
	}
}

// Open opens or initializes an on-disk persistent columnar analytics Engine rooted at dir.
func Open(dir string) (*Engine, error) {
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		return NewEngine(), nil
	}
	if err := os.MkdirAll(cleanDir, 0o755); err != nil {
		return nil, err
	}
	eng := &Engine{
		dir:     cleanDir,
		tables:  make(map[string]*Table),
		rollups: make(map[string]*MaterializedRollup),
	}
	if err := eng.Reload(); err != nil {
		return nil, err
	}
	return eng, nil
}

// EnsureTable returns the existing Table for name or creates one with primaryKey and optional schema.
func (e *Engine) EnsureTable(name, primaryKey string, schema ...ColumnSchema) *Table {
	e.mu.Lock()
	defer e.mu.Unlock()
	clean := strings.TrimSpace(name)
	if tbl, ok := e.tables[clean]; ok {
		return tbl
	}
	tbl := NewTable(clean, primaryKey, schema...)
	e.tables[clean] = tbl
	return tbl
}

// Table returns the Table for name if it exists.
func (e *Engine) Table(name string) (*Table, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	tbl, ok := e.tables[strings.TrimSpace(name)]
	return tbl, ok
}

// Upsert inserts or updates a row in tableName and incrementally updates all matching MaterializedRollups.
func (e *Engine) Upsert(tableName string, row map[string]any) error {
	return e.ApplyCDC(CDCEvent{
		Table:     tableName,
		Operation: "upsert",
		Row:       row,
	})
}

// InsertBatch inserts or updates a batch of rows in tableName and updates all matching MaterializedRollups.
func (e *Engine) InsertBatch(tableName string, rows []map[string]any) (int, error) {
	count := 0
	for _, r := range rows {
		if len(r) == 0 {
			continue
		}
		if err := e.Upsert(tableName, r); err != nil {
			return count, err
		}
		count++
	}
	if e.dir != "" && count > 0 {
		_ = e.Flush()
	}
	return count, nil
}

// Delete removes primaryKey from tableName and retracts its contribution from all matching MaterializedRollups.
func (e *Engine) Delete(tableName, primaryKey string) error {
	return e.ApplyCDC(CDCEvent{
		Table:      tableName,
		Operation:  "delete",
		PrimaryKey: primaryKey,
	})
}

// ApplyCDC applies a real-time Change Data Capture mutation to the target columnar Table
// and incrementally updates (adds/retracts) all MaterializedRollups bound to that table.
func (e *Engine) ApplyCDC(ev CDCEvent) error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return ErrClosed
	}
	tblName := strings.TrimSpace(ev.Table)
	if tblName == "" {
		e.mu.Unlock()
		return ErrInvalidQuery
	}
	tbl, ok := e.tables[tblName]
	if !ok {
		tbl = NewTable(tblName, "id")
		e.tables[tblName] = tbl
	}
	var matchingRollups []*MaterializedRollup
	for _, r := range e.rollups {
		if r.Def.Table == tblName {
			matchingRollups = append(matchingRollups, r)
		}
	}
	e.mu.Unlock()

	op := strings.ToLower(strings.TrimSpace(ev.Operation))
	switch op {
	case "delete", "deleted", "force_deleted":
		pk := strings.TrimSpace(ev.PrimaryKey)
		if pk == "" && ev.Row != nil {
			pk = strings.TrimSpace(coerceToString(ev.Row[tbl.PrimaryKey]))
		}
		if prev, deleted := tbl.DeleteRow(pk); deleted {
			for _, ru := range matchingRollups {
				ru.retractRow(prev)
			}
		} else if len(ev.Before) > 0 {
			for _, ru := range matchingRollups {
				ru.retractRow(ev.Before)
			}
		}
	default: // "insert", "upsert", "update", "created", "updated", "restored"
		row := make(map[string]any, len(ev.Row)+2)
		for k, v := range ev.Row {
			row[k] = v
		}
		if strings.TrimSpace(ev.PrimaryKey) != "" && row[tbl.PrimaryKey] == nil {
			row[tbl.PrimaryKey] = strings.TrimSpace(ev.PrimaryKey)
		}
		if strings.TrimSpace(ev.TenantID) != "" && row["tenant_id"] == nil {
			row["tenant_id"] = strings.TrimSpace(ev.TenantID)
		}
		prev, hadPrev := tbl.UpsertRow(row)
		for _, ru := range matchingRollups {
			if hadPrev {
				ru.retractRow(prev)
			}
			ru.addRow(row)
		}
	}
	e.cdcCount.Add(1)
	return nil
}

type persistedSnapshot struct {
	Version   int                            `json:"version"`
	SavedAt   time.Time                      `json:"saved_at"`
	Tables    map[string]*Table              `json:"tables"`
	Rollups   map[string]*MaterializedRollup `json:"rollups"`
	Checksum  string                         `json:"checksum"`
}

func computeSnapshotHash(tables map[string]*Table, rollups map[string]*MaterializedRollup) string {
	raw, _ := json.Marshal(struct {
		Tables  map[string]*Table              `json:"tables"`
		Rollups map[string]*MaterializedRollup `json:"rollups"`
	}{
		Tables:  tables,
		Rollups: rollups,
	})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Flush atomically persists all columnar tables and materialized rollups to disk if opened with a directory.
func (e *Engine) Flush() error {
	e.mu.RLock()
	if e.closed {
		e.mu.RUnlock()
		return ErrClosed
	}
	if e.dir == "" {
		e.mu.RUnlock()
		return nil
	}
	snap := persistedSnapshot{
		Version:  1,
		SavedAt:  time.Now().UTC(),
		Tables:   e.tables,
		Rollups:  e.rollups,
		Checksum: computeSnapshotHash(e.tables, e.rollups),
	}
	raw, err := json.Marshal(snap)
	e.mu.RUnlock()
	if err != nil {
		return err
	}
	target := filepath.Join(e.dir, "columnar_engine.colsnap")
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

// Reload loads persisted columnar tables and materialized rollups from disk, verifying the SHA-256 checksum.
func (e *Engine) Reload() error {
	if e.dir == "" {
		return nil
	}
	target := filepath.Join(e.dir, "columnar_engine.colsnap")
	raw, err := os.ReadFile(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var snap persistedSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return err
	}
	expected := computeSnapshotHash(snap.Tables, snap.Rollups)
	if snap.Checksum != "" && snap.Checksum != expected {
		return ErrChecksumMismatch
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if snap.Tables != nil {
		for _, tbl := range snap.Tables {
			tbl.rebuildIndexesLocked()
		}
		e.tables = snap.Tables
	}
	if snap.Rollups != nil {
		e.rollups = snap.Rollups
	}
	return nil
}

// Close flushes any on-disk state and marks the Engine closed.
func (e *Engine) Close() error {
	if err := e.Flush(); err != nil && !errors.Is(err, ErrClosed) {
		return err
	}
	e.mu.Lock()
	e.closed = true
	e.mu.Unlock()
	return nil
}

// Stats returns an EngineStats snapshot of all tables, rollups, and counters.
func (e *Engine) Stats() EngineStats {
	e.mu.RLock()
	defer e.mu.RUnlock()
	tStats := make(map[string]TableStats, len(e.tables))
	for k, tbl := range e.tables {
		tStats[k] = tbl.Stats()
	}
	rStats := make(map[string]RollupStats, len(e.rollups))
	for k, ru := range e.rollups {
		rStats[k] = ru.Stats()
	}
	return EngineStats{
		Persistent:  e.dir != "",
		DataDir:     e.dir,
		TableCount:  len(e.tables),
		RollupCount: len(e.rollups),
		CDCEvents:   e.cdcCount.Load(),
		QueriesRun:  e.queryCount.Load(),
		Tables:      tStats,
		Rollups:     rStats,
	}
}

func coerceToString(v any) string {
	if v == nil {
		return ""
	}
	switch tv := v.(type) {
	case string:
		return tv
	case time.Time:
		return tv.UTC().Format(time.RFC3339Nano)
	case *time.Time:
		if tv == nil {
			return ""
		}
		return tv.UTC().Format(time.RFC3339Nano)
	default:
		return fmt.Sprint(v)
	}
}

func coerceToInt64(v any) (int64, bool) {
	switch tv := v.(type) {
	case int:
		return int64(tv), true
	case int8:
		return int64(tv), true
	case int16:
		return int64(tv), true
	case int32:
		return int64(tv), true
	case int64:
		return tv, true
	case uint:
		return int64(tv), true
	case uint8:
		return int64(tv), true
	case uint16:
		return int64(tv), true
	case uint32:
		return int64(tv), true
	case uint64:
		return int64(tv), true
	case float64:
		return int64(tv), true
	case float32:
		return int64(tv), true
	case json.Number:
		if iv, err := tv.Int64(); err == nil {
			return iv, true
		}
		if fv, err := tv.Float64(); err == nil {
			return int64(fv), true
		}
	case string:
		if iv, err := strconv.ParseInt(strings.TrimSpace(tv), 10, 64); err == nil {
			return iv, true
		}
		if fv, err := strconv.ParseFloat(strings.TrimSpace(tv), 64); err == nil {
			return int64(fv), true
		}
	}
	return 0, false
}

func coerceToFloat64(v any) (float64, bool) {
	switch tv := v.(type) {
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return 0, false
		}
		return tv, true
	case float32:
		return float64(tv), true
	case int:
		return float64(tv), true
	case int8:
		return float64(tv), true
	case int16:
		return float64(tv), true
	case int32:
		return float64(tv), true
	case int64:
		return float64(tv), true
	case uint:
		return float64(tv), true
	case uint8:
		return float64(tv), true
	case uint16:
		return float64(tv), true
	case uint32:
		return float64(tv), true
	case uint64:
		return float64(tv), true
	case json.Number:
		if fv, err := tv.Float64(); err == nil {
			return fv, true
		}
	case string:
		if fv, err := strconv.ParseFloat(strings.TrimSpace(tv), 64); err == nil {
			return fv, true
		}
	}
	return 0, false
}

func coerceToBool(v any) (bool, bool) {
	switch tv := v.(type) {
	case bool:
		return tv, true
	case int:
		return tv != 0, true
	case int64:
		return tv != 0, true
	case float64:
		return tv != 0, true
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(tv))
		return b, err == nil
	}
	return false, false
}

var supportedTimeLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02 15:04:05",
	"2006-01-02",
}

func coerceToTimestampNano(v any) (int64, bool) {
	switch tv := v.(type) {
	case time.Time:
		if tv.IsZero() {
			return 0, false
		}
		return tv.UTC().UnixNano(), true
	case *time.Time:
		if tv == nil || tv.IsZero() {
			return 0, false
		}
		return tv.UTC().UnixNano(), true
	case int64:
		// Distinguish seconds vs milliseconds vs nanoseconds
		if tv > 1e16 {
			return tv, true
		}
		if tv > 1e11 {
			return tv * 1e6, true
		}
		return tv * 1e9, true
	case float64:
		return coerceToTimestampNano(int64(tv))
	case string:
		clean := strings.TrimSpace(tv)
		if clean == "" {
			return 0, false
		}
		for _, layout := range supportedTimeLayouts {
			if parsed, err := time.Parse(layout, clean); err == nil {
				return parsed.UTC().UnixNano(), true
			}
		}
		if iv, err := strconv.ParseInt(clean, 10, 64); err == nil {
			return coerceToTimestampNano(iv)
		}
	}
	return 0, false
}

func roundMetric(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*1e6) / 1e6
}

func computeQuantileSorted(sorted []float64, q float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n == 1 || q <= 0 {
		return sorted[0]
	}
	if q >= 1 {
		return sorted[n-1]
	}
	pos := q * float64(n-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi || hi >= n {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return sorted[lo]*(1-frac) + sorted[hi]*frac
}

func sortFloat64s(vals []float64) []float64 {
	cp := make([]float64, len(vals))
	copy(cp, vals)
	sort.Float64s(cp)
	return cp
}
