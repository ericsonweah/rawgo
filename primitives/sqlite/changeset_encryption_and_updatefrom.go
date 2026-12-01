package sqlite

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strings"
	"sync"
)

// ============================================================================
// Capability 1: Binary Session Changeset / Patchset Replication (RGC1 / RGP1)
// ============================================================================

var (
	changesetMagic = [4]byte{'R', 'G', 'C', '1'}
	patchsetMagic  = [4]byte{'R', 'G', 'P', '1'}

	// ErrChangesetFormat indicates malformed or incompatible changeset/patchset wire bytes.
	ErrChangesetFormat = errors.New("sqlite: invalid changeset or patchset format")

	// ErrChangesetAborted indicates ApplyChangeset was aborted by ConflictAbort and rolled back atomically.
	ErrChangesetAborted = errors.New("sqlite: changeset application aborted on conflict")
)

const changesetWireVersion byte = 1

// ChangesetOp identifies the row-level mutation operation recorded in a changeset or patchset.
type ChangesetOp uint8

const (
	OpInsert ChangesetOp = 1
	OpUpdate ChangesetOp = 2
	OpDelete ChangesetOp = 3
)

func (op ChangesetOp) String() string {
	switch op {
	case OpInsert:
		return "INSERT"
	case OpUpdate:
		return "UPDATE"
	case OpDelete:
		return "DELETE"
	default:
		return fmt.Sprintf("UNKNOWN(%d)", uint8(op))
	}
}

// ConflictType classifies a conflict encountered while applying a changeset or patchset.
type ConflictType uint8

const (
	// ConflictData fires on DELETE or UPDATE when the target PK exists but one or more non-PK columns differ from OldValues.
	ConflictData ConflictType = iota + 1
	// ConflictNotFound fires on DELETE or UPDATE when no row with the target PK exists.
	ConflictNotFound
	// ConflictConflict fires on INSERT when a row with the target PK already exists.
	ConflictConflict
	// ConflictConstraint fires when a secondary UNIQUE, NOT NULL, or CHECK constraint fails.
	ConflictConstraint
	// ConflictForeignKey fires at the end of ApplyChangeset when foreign_keys = ON and net FK violations remain.
	ConflictForeignKey
)

func (ct ConflictType) String() string {
	switch ct {
	case ConflictData:
		return "DATA"
	case ConflictNotFound:
		return "NOTFOUND"
	case ConflictConflict:
		return "CONFLICT"
	case ConflictConstraint:
		return "CONSTRAINT"
	case ConflictForeignKey:
		return "FOREIGN_KEY"
	default:
		return fmt.Sprintf("UNKNOWN(%d)", uint8(ct))
	}
}

// ConflictInfo describes a specific conflict passed to the onConflict callback of ApplyChangeset.
type ConflictInfo struct {
	Type                 ConflictType
	Table                string
	Op                   ChangesetOp
	PKColumns            []int
	OldValues            []Value
	NewValues            []Value
	ExistingValues       []Value
	ConstraintMessage    string
	ForeignKeyViolations int
}

// ChangesetApplyStats reports deterministic execution counts from ApplyChangeset.
type ChangesetApplyStats struct {
	IsPatchset    bool
	TablesTouched int
	Applied       int
	Inserted      int
	Updated       int
	Deleted       int
	Conflicts     int
	Omitted       int
	Replaced      int
}

// ChangesetEntry represents a decoded per-PK mutation entry from InspectChangeset.
type ChangesetEntry struct {
	IsPatchset  bool
	Table       string
	Op          ChangesetOp
	ColumnCount int
	PKMask      []bool
	PKColumns   []int
	OldValues   []Value
	NewValues   []Value
}

type sessionRowBaseline struct {
	existed bool
	pkVals  []Value // PK values in ts.PKColIndices order (logical column values)
	oldRow  []Value // Session-column values (ts.WritableColIndices) before first touch in session
}

type sessionTableState struct {
	tableName string
	colCount  int
	pkMask    []bool // length == colCount (over writable non-generated columns)
	pkCols    []int  // indices in 0..colCount-1 in PK order
	baselines map[string]*sessionRowBaseline
}

// Session tracks net row-level DML changes on an *Engine with automatic transaction and SAVEPOINT rollback exactness.
type Session struct {
	mu       sync.Mutex
	eng      *Engine
	trackAll bool
	allowed  map[string]bool // lowercase table names when !trackAll
	tables   map[string]*sessionTableState
	closed   bool
	frozen   []ChangesetEntry
}

func isSessionExcludedSystemOrShadowTable(cat *catalog, tblLow string) bool {
	if strings.HasPrefix(tblLow, "sqlite_") {
		return true
	}
	if cat == nil {
		return false
	}
	for vtLow, vt := range cat.vtabs {
		if vt == nil {
			continue
		}
		for _, sfx := range []string{"_data", "_idx", "_content", "_docsize", "_config", "_node", "_rowid", "_parent"} {
			if tblLow == vtLow+sfx {
				return true
			}
		}
	}
	return false
}

func sessionTableColumnMeta(ts *tableSchema) (wCols []int, pkMask []bool, pkCols []int) {
	wCols = ts.writableCols()
	logicalToSession := make(map[int]int, len(wCols))
	for si, li := range wCols {
		logicalToSession[li] = si
	}
	pkMask = make([]bool, len(wCols))
	pkCols = make([]int, 0, len(ts.PKColIndices))
	for _, li := range ts.PKColIndices {
		if si, ok := logicalToSession[li]; ok {
			pkMask[si] = true
			pkCols = append(pkCols, si)
		}
	}
	return wCols, pkMask, pkCols
}

func extractSessionRowValues(ts *tableSchema, logicalVals []Value) []Value {
	wCols := ts.writableCols()
	out := make([]Value, len(wCols))
	for si, li := range wCols {
		if li < len(logicalVals) {
			out[si] = cloneValue(logicalVals[li])
		} else {
			out[si] = NullValue()
		}
	}
	return out
}

func cloneValue(v Value) Value {
	if v.IsUndefined() {
		return UndefinedValue()
	}
	if v.Kind() == KindBlob {
		cp := make([]byte, len(v.blob))
		copy(cp, v.blob)
		return Value{kind: KindBlob, blob: cp, isJSON: v.isJSON}
	}
	return v
}

func cloneValueSlice(in []Value) []Value {
	if in == nil {
		return nil
	}
	out := make([]Value, len(in))
	for i, v := range in {
		out[i] = cloneValue(v)
	}
	return out
}

func canonicalPKKey(pkVals []Value) string {
	var buf []byte
	for _, v := range pkVals {
		buf = appendEncodedChangesetValue(buf, v)
	}
	return string(buf)
}

func valuesExactEqual(a, b Value) bool {
	if a.IsUndefined() != b.IsUndefined() {
		return false
	}
	if a.IsUndefined() {
		return true
	}
	if a.Kind() != b.Kind() {
		return false
	}
	switch a.Kind() {
	case KindNull:
		return true
	case KindInt64:
		return a.i64 == b.i64
	case KindFloat64:
		return math.Float64bits(a.f64) == math.Float64bits(b.f64) || a.f64 == b.f64
	case KindText:
		return a.str == b.str
	case KindBlob:
		return bytes.Equal(a.blob, b.blob)
	default:
		return false
	}
}

// StartSession attaches a new change-tracking Session to e.
// When tables is empty, all non-system user tables (sqlite_* excluded) are tracked.
// When tables is non-empty, the specified tables are matched case-insensitively.
// Tracked tables must declare an explicit PRIMARY KEY.
func (e *Engine) StartSession(tables ...string) (*Session, error) {
	if e == nil || e.isClosed() {
		return nil, errors.New("sqlite: database is closed")
	}
	alreadyOwned, err := e.acquireForCaller(context.Background(), directCallerID)
	if err != nil {
		return nil, err
	}
	if !alreadyOwned {
		defer e.finishForCaller(directCallerID)
	}

	sess := &Session{
		eng:      e,
		trackAll: len(tables) == 0,
		tables:   make(map[string]*sessionTableState),
	}
	if len(tables) > 0 {
		sess.allowed = make(map[string]bool, len(tables))
		for _, raw := range tables {
			trimmed := strings.TrimSpace(raw)
			low := strings.ToLower(trimmed)
			if low == "" || isSessionExcludedSystemOrShadowTable(e.catalog, low) {
				return nil, fmt.Errorf("%w: cannot track system table %q", ErrConstraint, raw)
			}
			ts := e.catalog.tables[low]
			if ts == nil {
				return nil, fmt.Errorf("%w: %s", ErrNoSuchTable, raw)
			}
			if len(ts.PKColIndices) == 0 {
				return nil, fmt.Errorf("%w: session requires explicit PRIMARY KEY on table %q", ErrConstraint, ts.Name)
			}
			sess.allowed[low] = true
			sess.ensureTableStateLocked(ts)
		}
	} else {
		for low, ts := range e.catalog.tables {
			if isSessionExcludedSystemOrShadowTable(e.catalog, low) {
				continue
			}
			if len(ts.PKColIndices) == 0 {
				return nil, fmt.Errorf("%w: session requires explicit PRIMARY KEY on table %q", ErrConstraint, ts.Name)
			}
			sess.ensureTableStateLocked(ts)
		}
	}

	e.shared.sessionsMu.Lock()
	e.shared.sessions = append(e.shared.sessions, sess)
	e.shared.activeSessionCount.Add(1)
	e.shared.sessionsMu.Unlock()
	return sess, nil
}

func (s *Session) ensureTableStateLocked(ts *tableSchema) *sessionTableState {
	low := strings.ToLower(ts.Name)
	if st, ok := s.tables[low]; ok {
		return st
	}
	wCols, pkMask, pkCols := sessionTableColumnMeta(ts)
	st := &sessionTableState{
		tableName: ts.Name,
		colCount:  len(wCols),
		pkMask:    pkMask,
		pkCols:    pkCols,
		baselines: make(map[string]*sessionRowBaseline),
	}
	s.tables[low] = st
	return st
}

func (s *Session) tracksTableLocked(cat *catalog, ts *tableSchema) bool {
	if s.closed || ts == nil || len(ts.PKColIndices) == 0 {
		return false
	}
	low := strings.ToLower(ts.Name)
	if isSessionExcludedSystemOrShadowTable(cat, low) {
		return false
	}
	if !s.trackAll {
		return s.allowed[low]
	}
	return true
}

func (e *Engine) recordSessionBaselineInsert(ts *tableSchema, newLogicalVals []Value) {
	e.captureIVMRowInsert(ts, newLogicalVals)
	if e == nil || e.shared == nil || e.shared.activeSessionCount.Load() == 0 || ts == nil || len(ts.PKColIndices) == 0 {
		return
	}
	pkVals := extractPKValues(ts, newLogicalVals)
	pkKey := canonicalPKKey(pkVals)

	e.shared.sessionsMu.Lock()
	sessions := append([]*Session(nil), e.shared.sessions...)
	e.shared.sessionsMu.Unlock()

	for _, s := range sessions {
		s.mu.Lock()
		if s.tracksTableLocked(e.catalog, ts) {
			st := s.ensureTableStateLocked(ts)
			if _, seen := st.baselines[pkKey]; !seen {
				st.baselines[pkKey] = &sessionRowBaseline{
					existed: false,
					pkVals:  cloneValueSlice(pkVals),
				}
			}
		}
		s.mu.Unlock()
	}
}

func (e *Engine) recordSessionBaselineDelete(ts *tableSchema, oldLogicalVals []Value) {
	e.captureIVMRowDelete(ts, oldLogicalVals)
	if e == nil || e.shared == nil || e.shared.activeSessionCount.Load() == 0 || ts == nil || len(ts.PKColIndices) == 0 {
		return
	}
	pkVals := extractPKValues(ts, oldLogicalVals)
	pkKey := canonicalPKKey(pkVals)
	oldRow := extractSessionRowValues(ts, oldLogicalVals)

	e.shared.sessionsMu.Lock()
	sessions := append([]*Session(nil), e.shared.sessions...)
	e.shared.sessionsMu.Unlock()

	for _, s := range sessions {
		s.mu.Lock()
		if s.tracksTableLocked(e.catalog, ts) {
			st := s.ensureTableStateLocked(ts)
			if _, seen := st.baselines[pkKey]; !seen {
				st.baselines[pkKey] = &sessionRowBaseline{
					existed: true,
					pkVals:  cloneValueSlice(pkVals),
					oldRow:  cloneValueSlice(oldRow),
				}
			}
		}
		s.mu.Unlock()
	}
}

func (e *Engine) recordSessionBaselineUpdate(ts *tableSchema, oldLogicalVals []Value, newLogicalVals []Value) {
	e.captureIVMRowUpdate(ts, oldLogicalVals, newLogicalVals)
	if e == nil || e.shared == nil || e.shared.activeSessionCount.Load() == 0 || ts == nil || len(ts.PKColIndices) == 0 {
		return
	}
	oldPK := extractPKValues(ts, oldLogicalVals)
	oldKey := canonicalPKKey(oldPK)
	oldRow := extractSessionRowValues(ts, oldLogicalVals)

	newPK := extractPKValues(ts, newLogicalVals)
	newKey := canonicalPKKey(newPK)
	pkChanged := oldKey != newKey

	e.shared.sessionsMu.Lock()
	sessions := append([]*Session(nil), e.shared.sessions...)
	e.shared.sessionsMu.Unlock()

	for _, s := range sessions {
		s.mu.Lock()
		if s.tracksTableLocked(e.catalog, ts) {
			st := s.ensureTableStateLocked(ts)
			if _, seen := st.baselines[oldKey]; !seen {
				st.baselines[oldKey] = &sessionRowBaseline{
					existed: true,
					pkVals:  cloneValueSlice(oldPK),
					oldRow:  cloneValueSlice(oldRow),
				}
			}
			if pkChanged {
				if _, seen := st.baselines[newKey]; !seen {
					st.baselines[newKey] = &sessionRowBaseline{
						existed: false,
						pkVals:  cloneValueSlice(newPK),
					}
				}
			}
		}
		s.mu.Unlock()
	}
}

func (e *Engine) lookupLogicalRowByPK(ts *tableSchema, pkVals []Value) (rowid int64, logicalVals []Value, found bool, err error) {
	if ts == nil || len(pkVals) != len(ts.PKColIndices) {
		return 0, nil, false, nil
	}
	if ts.WithoutRowID {
		vals, ok, err := e.pager.clusteredGet(ts.RootPage, ts, pkVals)
		if err != nil || !ok {
			return 0, nil, false, err
		}
		if err := e.computeAllGeneratedColumns(context.Background(), ts, 0, false, vals); err != nil {
			return 0, nil, false, err
		}
		return 0, vals, true, nil
	}
	if ts.RowIDColIdx >= 0 && len(pkVals) == 1 && pkVals[0].Kind() == KindInt64 {
		rid := pkVals[0].Int64()
		raw, ok, err := e.pager.tableGet(ts.RootPage, rid)
		if err != nil || !ok {
			return 0, nil, false, err
		}
		vals, err := decodeTableRow(ts, rid, raw)
		if err != nil {
			return 0, nil, false, err
		}
		if err := e.computeAllGeneratedColumns(context.Background(), ts, rid, true, vals); err != nil {
			return 0, nil, false, err
		}
		return rid, vals, true, nil
	}

	// Non-rowid explicit PRIMARY KEY: locate matching autoindex/unique index on PKColIndices.
	pkHasNull := false
	for _, v := range pkVals {
		if v.IsNull() {
			pkHasNull = true
			break
		}
	}
	if !pkHasNull {
		for _, idx := range ts.Indexes {
			if !idx.Unique || idx.IsPartial || idx.HasExprs || len(idx.ColIndices) != len(ts.PKColIndices) {
				continue
			}
			same := true
			for i, ci := range idx.ColIndices {
				if ci != ts.PKColIndices[i] {
					same = false
					break
				}
			}
			if !same {
				continue
			}
			var rid int64
			var foundRID bool
			err := e.pager.indexLookupEqual(idx.RootPage, pkVals, idx.Desc, func(_ []Value, rowid int64) (bool, error) {
				rid = rowid
				foundRID = true
				return false, nil
			})
			if err != nil {
				return 0, nil, false, err
			}
			if !foundRID {
				return 0, nil, false, nil
			}
			raw, ok, err := e.pager.tableGet(ts.RootPage, rid)
			if err != nil || !ok {
				return 0, nil, false, err
			}
			vals, err := decodeTableRow(ts, rid, raw)
			if err != nil {
				return 0, nil, false, err
			}
			if err := e.computeAllGeneratedColumns(context.Background(), ts, rid, true, vals); err != nil {
				return 0, nil, false, err
			}
			return rid, vals, true, nil
		}
	}

	// Fallback full table scan if PK contains NULL or custom index layout.
	var matchedRID int64
	var matchedVals []Value
	err = e.pager.tableScan(ts.RootPage, func(rid int64, payload []byte) (bool, error) {
		vals, derr := decodeTableRow(ts, rid, payload)
		if derr != nil {
			return false, derr
		}
		curPK := extractPKValues(ts, vals)
		eq := true
		for i := range pkVals {
			if CompareValues(curPK[i], pkVals[i]) != 0 {
				eq = false
				break
			}
		}
		if eq {
			matchedRID = rid
			matchedVals = vals
			return false, nil
		}
		return true, nil
	})
	if err != nil || matchedVals == nil {
		return 0, nil, false, err
	}
	if err := e.computeAllGeneratedColumns(context.Background(), ts, matchedRID, true, matchedVals); err != nil {
		return 0, nil, false, err
	}
	return matchedRID, matchedVals, true, nil
}

func comparePKTuples(a, b []Value) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		if c := CompareValues(a[i], b[i]); c != 0 {
			return c
		}
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}

func (s *Session) computeNetEntriesWithEngineLocked(eng *Engine) ([]ChangesetEntry, error) {
	if s.closed {
		out := make([]ChangesetEntry, len(s.frozen))
		for i, e := range s.frozen {
			out[i] = cloneChangesetEntry(e)
		}
		return out, nil
	}
	if eng == nil {
		return nil, nil
	}

	var tableKeys []string
	for k, st := range s.tables {
		if len(st.baselines) > 0 {
			tableKeys = append(tableKeys, k)
		}
	}
	sort.Strings(tableKeys)

	var entries []ChangesetEntry
	for _, tblLow := range tableKeys {
		st := s.tables[tblLow]
		ts := eng.catalog.tables[tblLow]

		type resolvedItem struct {
			pkVals []Value
			entry  ChangesetEntry
		}
		var items []resolvedItem

		for _, base := range st.baselines {
			var (
				curRow []Value
				exists bool
			)
			if ts != nil {
				_, logicalVals, found, err := eng.lookupLogicalRowByPK(ts, base.pkVals)
				if err != nil {
					return nil, err
				}
				if found {
					exists = true
					curRow = extractSessionRowValues(ts, logicalVals)
				}
			}

			switch {
			case !base.existed && !exists:
				// Inserted and later deleted (or rolled back): net no-op!
				continue

			case !base.existed && exists:
				items = append(items, resolvedItem{
					pkVals: base.pkVals,
					entry: ChangesetEntry{
						Table:       st.tableName,
						Op:          OpInsert,
						ColumnCount: st.colCount,
						PKMask:      append([]bool(nil), st.pkMask...),
						PKColumns:   append([]int(nil), st.pkCols...),
						NewValues:   cloneValueSlice(curRow),
					},
				})

			case base.existed && !exists:
				items = append(items, resolvedItem{
					pkVals: base.pkVals,
					entry: ChangesetEntry{
						Table:       st.tableName,
						Op:          OpDelete,
						ColumnCount: st.colCount,
						PKMask:      append([]bool(nil), st.pkMask...),
						PKColumns:   append([]int(nil), st.pkCols...),
						OldValues:   cloneValueSlice(base.oldRow),
					},
				})

			case base.existed && exists:
				if len(curRow) != st.colCount || len(base.oldRow) != st.colCount {
					continue
				}
				anyDiff := false
				oldOut := make([]Value, st.colCount)
				newOut := make([]Value, st.colCount)
				for i := 0; i < st.colCount; i++ {
					if st.pkMask[i] {
						oldOut[i] = cloneValue(base.oldRow[i])
						newOut[i] = UndefinedValue()
						continue
					}
					if !valuesExactEqual(base.oldRow[i], curRow[i]) {
						anyDiff = true
						oldOut[i] = cloneValue(base.oldRow[i])
						newOut[i] = cloneValue(curRow[i])
					} else {
						oldOut[i] = UndefinedValue()
						newOut[i] = UndefinedValue()
					}
				}
				if !anyDiff {
					continue
				}
				items = append(items, resolvedItem{
					pkVals: base.pkVals,
					entry: ChangesetEntry{
						Table:       st.tableName,
						Op:          OpUpdate,
						ColumnCount: st.colCount,
						PKMask:      append([]bool(nil), st.pkMask...),
						PKColumns:   append([]int(nil), st.pkCols...),
						OldValues:   oldOut,
						NewValues:   newOut,
					},
				})
			}
		}

		sort.Slice(items, func(i, j int) bool {
			return comparePKTuples(items[i].pkVals, items[j].pkVals) < 0
		})
		for _, it := range items {
			entries = append(entries, it.entry)
		}
	}
	return entries, nil
}

func cloneChangesetEntry(e ChangesetEntry) ChangesetEntry {
	return ChangesetEntry{
		IsPatchset:  e.IsPatchset,
		Table:       e.Table,
		Op:          e.Op,
		ColumnCount: e.ColumnCount,
		PKMask:      append([]bool(nil), e.PKMask...),
		PKColumns:   append([]int(nil), e.PKColumns...),
		OldValues:   cloneValueSlice(e.OldValues),
		NewValues:   cloneValueSlice(e.NewValues),
	}
}

func (s *Session) snapshotEntries() ([]ChangesetEntry, error) {
	s.mu.Lock()
	eng := s.eng
	closed := s.closed
	s.mu.Unlock()

	if closed || eng == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.computeNetEntriesWithEngineLocked(nil)
	}

	alreadyOwned, err := eng.acquireForCaller(context.Background(), directCallerID)
	if err != nil {
		return nil, err
	}
	if !alreadyOwned {
		defer eng.finishForCaller(directCallerID)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	return s.computeNetEntriesWithEngineLocked(eng)
}

// Changeset encodes all net committed/unrolled-back mutations tracked by s into deterministic RGC1 binary wire format.
func (s *Session) Changeset() ([]byte, error) {
	entries, err := s.snapshotEntries()
	if err != nil {
		return nil, err
	}
	return encodeChangesetEntries(entries, false)
}

// Patchset encodes all net mutations tracked by s into compact RGP1 binary wire format (omitting non-PK old values).
func (s *Session) Patchset() ([]byte, error) {
	entries, err := s.snapshotEntries()
	if err != nil {
		return nil, err
	}
	return encodeChangesetEntries(entries, true)
}

// IsEmpty reports whether the session currently has zero net row changes.
func (s *Session) IsEmpty() bool {
	entries, err := s.snapshotEntries()
	if err != nil {
		return true
	}
	return len(entries) == 0
}

// Close freezes the session's net changes and detaches its live hooks from Engine.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	eng := s.eng
	s.mu.Unlock()

	if eng != nil && !eng.isClosed() {
		alreadyOwned, err := eng.acquireForCaller(context.Background(), directCallerID)
		if err == nil {
			s.mu.Lock()
			if !s.closed {
				frozen, ferr := s.computeNetEntriesWithEngineLocked(eng)
				if ferr == nil {
					s.frozen = frozen
				}
				s.closed = true
				s.eng = nil
				s.tables = nil
			}
			s.mu.Unlock()
			if !alreadyOwned {
				eng.finishForCaller(directCallerID)
			}
		} else {
			s.mu.Lock()
			s.closed = true
			s.eng = nil
			s.tables = nil
			s.mu.Unlock()
		}
	} else {
		s.mu.Lock()
		s.closed = true
		s.eng = nil
		s.tables = nil
		s.mu.Unlock()
	}

	if eng != nil && eng.shared != nil {
		eng.shared.sessionsMu.Lock()
		for i, cur := range eng.shared.sessions {
			if cur == s {
				eng.shared.sessions = append(eng.shared.sessions[:i], eng.shared.sessions[i+1:]...)
				eng.shared.activeSessionCount.Add(-1)
				break
			}
		}
		eng.shared.sessionsMu.Unlock()
	}
	return nil
}

func (e *Engine) detachAllSessionsOnClose() {
	if e == nil || e.shared == nil {
		return
	}
	e.shared.sessionsMu.Lock()
	sessions := e.shared.sessions
	e.shared.sessions = nil
	e.shared.activeSessionCount.Store(0)
	e.shared.sessionsMu.Unlock()

	for _, s := range sessions {
		s.mu.Lock()
		if !s.closed {
			if frozen, err := s.computeNetEntriesWithEngineLocked(e); err == nil {
				s.frozen = frozen
			}
			s.closed = true
			s.eng = nil
			s.tables = nil
		}
		s.mu.Unlock()
	}
}

// Wire value tags in RGC1 / RGP1:
// 0x00 = Undefined (unchanged/omitted)
// 0x01 = NULL
// 0x02 = Int64 (8B big-endian)
// 0x03 = Float64 (8B IEEE-754 big-endian)
// 0x04 = Text (uvarint len + UTF-8 bytes)
// 0x05 = Blob (uvarint len + raw bytes)
const (
	csValUndefined byte = 0x00
	csValNull      byte = 0x01
	csValInt64     byte = 0x02
	csValFloat64   byte = 0x03
	csValText      byte = 0x04
	csValBlob      byte = 0x05
)

func appendUvarint(dst []byte, v uint64) []byte {
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(tmp[:], v)
	return append(dst, tmp[:n]...)
}

func readUvarintFromSlice(b []byte, pos int) (uint64, int, error) {
	if pos >= len(b) {
		return 0, pos, fmt.Errorf("%w: unexpected EOF reading varint", ErrChangesetFormat)
	}
	v, n := binary.Uvarint(b[pos:])
	if n <= 0 {
		return 0, pos, fmt.Errorf("%w: malformed varint at offset %d", ErrChangesetFormat, pos)
	}
	return v, pos + n, nil
}

func appendEncodedChangesetValue(dst []byte, v Value) []byte {
	if v.IsUndefined() {
		return append(dst, csValUndefined)
	}
	switch v.Kind() {
	case KindNull:
		return append(dst, csValNull)
	case KindInt64:
		var tmp [9]byte
		tmp[0] = csValInt64
		binary.BigEndian.PutUint64(tmp[1:9], uint64(v.i64))
		return append(dst, tmp[:]...)
	case KindFloat64:
		var tmp [9]byte
		tmp[0] = csValFloat64
		binary.BigEndian.PutUint64(tmp[1:9], math.Float64bits(v.f64))
		return append(dst, tmp[:]...)
	case KindText:
		dst = append(dst, csValText)
		dst = appendUvarint(dst, uint64(len(v.str)))
		return append(dst, v.str...)
	case KindBlob:
		dst = append(dst, csValBlob)
		dst = appendUvarint(dst, uint64(len(v.blob)))
		return append(dst, v.blob...)
	default:
		return append(dst, csValNull)
	}
}

func readEncodedChangesetValue(b []byte, pos int) (Value, int, error) {
	if pos >= len(b) {
		return Value{}, pos, fmt.Errorf("%w: unexpected EOF reading value", ErrChangesetFormat)
	}
	tag := b[pos]
	pos++
	switch tag {
	case csValUndefined:
		return UndefinedValue(), pos, nil
	case csValNull:
		return NullValue(), pos, nil
	case csValInt64:
		if pos+8 > len(b) {
			return Value{}, pos, fmt.Errorf("%w: truncated int64 value", ErrChangesetFormat)
		}
		v := int64(binary.BigEndian.Uint64(b[pos : pos+8]))
		return IntValue(v), pos + 8, nil
	case csValFloat64:
		if pos+8 > len(b) {
			return Value{}, pos, fmt.Errorf("%w: truncated float64 value", ErrChangesetFormat)
		}
		v := math.Float64frombits(binary.BigEndian.Uint64(b[pos : pos+8]))
		return FloatValue(v), pos + 8, nil
	case csValText:
		n, nextPos, err := readUvarintFromSlice(b, pos)
		if err != nil {
			return Value{}, pos, err
		}
		if n > uint64(len(b)-nextPos) {
			return Value{}, pos, fmt.Errorf("%w: truncated text value", ErrChangesetFormat)
		}
		end := nextPos + int(n)
		return TextValue(string(b[nextPos:end])), end, nil
	case csValBlob:
		n, nextPos, err := readUvarintFromSlice(b, pos)
		if err != nil {
			return Value{}, pos, err
		}
		if n > uint64(len(b)-nextPos) {
			return Value{}, pos, fmt.Errorf("%w: truncated blob value", ErrChangesetFormat)
		}
		end := nextPos + int(n)
		return BlobValue(b[nextPos:end]), end, nil
	default:
		return Value{}, pos, fmt.Errorf("%w: unknown value tag 0x%02x", ErrChangesetFormat, tag)
	}
}

func entryPKTuple(e ChangesetEntry) []Value {
	pk := make([]Value, len(e.PKColumns))
	for i, colIdx := range e.PKColumns {
		if e.Op == OpInsert {
			if colIdx < len(e.NewValues) {
				pk[i] = e.NewValues[colIdx]
			}
		} else {
			if colIdx < len(e.OldValues) && !e.OldValues[colIdx].IsUndefined() {
				pk[i] = e.OldValues[colIdx]
			} else if colIdx < len(e.NewValues) {
				pk[i] = e.NewValues[colIdx]
			}
		}
	}
	return pk
}

func encodeChangesetEntries(entries []ChangesetEntry, isPatchset bool) ([]byte, error) {
	type tableGroup struct {
		name      string
		colCount  int
		pkMask    []bool
		pkCols    []int
		GroupRows []ChangesetEntry
	}
	groupsByLow := make(map[string]*tableGroup)
	var groupKeys []string
	for _, e := range entries {
		low := strings.ToLower(e.Table)
		g, ok := groupsByLow[low]
		if !ok {
			g = &tableGroup{
				name:     e.Table,
				colCount: e.ColumnCount,
				pkMask:   append([]bool(nil), e.PKMask...),
				pkCols:   append([]int(nil), e.PKColumns...),
			}
			groupsByLow[low] = g
			groupKeys = append(groupKeys, low)
		}
		g.GroupRows = append(g.GroupRows, e)
	}
	sort.Strings(groupKeys)

	var out []byte
	if isPatchset {
		out = append(out, patchsetMagic[:]...)
	} else {
		out = append(out, changesetMagic[:]...)
	}
	out = append(out, changesetWireVersion)
	out = appendUvarint(out, uint64(len(groupKeys)))

	for _, low := range groupKeys {
		g := groupsByLow[low]
		sort.Slice(g.GroupRows, func(i, j int) bool {
			return comparePKTuples(entryPKTuple(g.GroupRows[i]), entryPKTuple(g.GroupRows[j])) < 0
		})

		out = appendUvarint(out, uint64(len(g.name)))
		out = append(out, g.name...)
		out = appendUvarint(out, uint64(g.colCount))
		// Write PK Columns in exact PK tuple order (length + each column index), which encodes both PK mask and composite PK order!
		out = appendUvarint(out, uint64(len(g.pkCols)))
		for _, pkColIdx := range g.pkCols {
			out = appendUvarint(out, uint64(pkColIdx))
		}
		out = appendUvarint(out, uint64(len(g.GroupRows)))

		for _, r := range g.GroupRows {
			out = append(out, byte(r.Op))
			switch r.Op {
			case OpInsert:
				if len(r.NewValues) != g.colCount {
					return nil, fmt.Errorf("%w: INSERT entry column count mismatch", ErrChangesetFormat)
				}
				for i := 0; i < g.colCount; i++ {
					out = appendEncodedChangesetValue(out, r.NewValues[i])
				}

			case OpDelete:
				if len(r.OldValues) != g.colCount {
					return nil, fmt.Errorf("%w: DELETE entry column count mismatch", ErrChangesetFormat)
				}
				if isPatchset {
					// Patchset writes ONLY PK column values on DELETE (compact wire representation!).
					for _, pkIdx := range g.pkCols {
						out = appendEncodedChangesetValue(out, r.OldValues[pkIdx])
					}
				} else {
					for i := 0; i < g.colCount; i++ {
						out = appendEncodedChangesetValue(out, r.OldValues[i])
					}
				}

			case OpUpdate:
				if len(r.NewValues) != g.colCount {
					return nil, fmt.Errorf("%w: UPDATE entry column count mismatch", ErrChangesetFormat)
				}
				if isPatchset {
					// Patchset omits old values on UPDATE: write PK values + new column vector (Undefined for unchanged).
					for i := 0; i < g.colCount; i++ {
						if g.pkMask[i] {
							pkVal := UndefinedValue()
							if i < len(r.OldValues) && !r.OldValues[i].IsUndefined() {
								pkVal = r.OldValues[i]
							} else if !r.NewValues[i].IsUndefined() {
								pkVal = r.NewValues[i]
							}
							out = appendEncodedChangesetValue(out, pkVal)
						} else {
							out = appendEncodedChangesetValue(out, r.NewValues[i])
						}
					}
				} else {
					if len(r.OldValues) != g.colCount {
						return nil, fmt.Errorf("%w: UPDATE changeset missing old values", ErrChangesetFormat)
					}
					for i := 0; i < g.colCount; i++ {
						out = appendEncodedChangesetValue(out, r.OldValues[i])
					}
					for i := 0; i < g.colCount; i++ {
						out = appendEncodedChangesetValue(out, r.NewValues[i])
					}
				}

			default:
				return nil, fmt.Errorf("%w: unsupported changeset op %d", ErrChangesetFormat, r.Op)
			}
		}
	}
	return out, nil
}

func decodeChangesetData(data []byte) (isPatchset bool, entries []ChangesetEntry, err error) {
	if len(data) < 6 {
		return false, nil, fmt.Errorf("%w: input too short (%d bytes)", ErrChangesetFormat, len(data))
	}
	var magic [4]byte
	copy(magic[:], data[0:4])
	switch magic {
	case changesetMagic:
		isPatchset = false
	case patchsetMagic:
		isPatchset = true
	default:
		return false, nil, fmt.Errorf("%w: unrecognized magic %q", ErrChangesetFormat, string(data[0:4]))
	}
	if data[4] != changesetWireVersion {
		return false, nil, fmt.Errorf("%w: unsupported wire version %d", ErrChangesetFormat, data[4])
	}

	pos := 5
	tableCount, pos, err := readUvarintFromSlice(data, pos)
	if err != nil {
		return false, nil, err
	}

	for t := uint64(0); t < tableCount; t++ {
		nameLen, nextPos, err := readUvarintFromSlice(data, pos)
		if err != nil {
			return false, nil, err
		}
		pos = nextPos
		if nameLen == 0 || nameLen > uint64(len(data)-pos) {
			return false, nil, fmt.Errorf("%w: invalid table name length", ErrChangesetFormat)
		}
		tblName := string(data[pos : pos+int(nameLen)])
		pos += int(nameLen)

		colCountU, nextPos, err := readUvarintFromSlice(data, pos)
		if err != nil {
			return false, nil, err
		}
		pos = nextPos
		if colCountU == 0 || colCountU > 4096 {
			return false, nil, fmt.Errorf("%w: invalid column count %d", ErrChangesetFormat, colCountU)
		}
		colCount := int(colCountU)

		pkLenU, nextPos, err := readUvarintFromSlice(data, pos)
		if err != nil {
			return false, nil, err
		}
		pos = nextPos
		if pkLenU == 0 || pkLenU > colCountU {
			return false, nil, fmt.Errorf("%w: invalid PK column count %d", ErrChangesetFormat, pkLenU)
		}
		pkMask := make([]bool, colCount)
		pkCols := make([]int, int(pkLenU))
		for i := 0; i < int(pkLenU); i++ {
			idxU, np, err := readUvarintFromSlice(data, pos)
			if err != nil {
				return false, nil, err
			}
			pos = np
			if idxU >= colCountU || pkMask[int(idxU)] {
				return false, nil, fmt.Errorf("%w: invalid PK column index %d", ErrChangesetFormat, idxU)
			}
			pkMask[int(idxU)] = true
			pkCols[i] = int(idxU)
		}

		rowCount, nextPos, err := readUvarintFromSlice(data, pos)
		if err != nil {
			return false, nil, err
		}
		pos = nextPos

		for r := uint64(0); r < rowCount; r++ {
			if pos >= len(data) {
				return false, nil, fmt.Errorf("%w: unexpected EOF reading entry op", ErrChangesetFormat)
			}
			op := ChangesetOp(data[pos])
			pos++

			entry := ChangesetEntry{
				IsPatchset:  isPatchset,
				Table:       tblName,
				Op:          op,
				ColumnCount: colCount,
				PKMask:      append([]bool(nil), pkMask...),
				PKColumns:   append([]int(nil), pkCols...),
			}

			switch op {
			case OpInsert:
				newVals := make([]Value, colCount)
				for i := 0; i < colCount; i++ {
					v, np, err := readEncodedChangesetValue(data, pos)
					if err != nil {
						return false, nil, err
					}
					if v.IsUndefined() {
						return false, nil, fmt.Errorf("%w: INSERT entry cannot contain Undefined value", ErrChangesetFormat)
					}
					newVals[i] = v
					pos = np
				}
				entry.NewValues = newVals

			case OpDelete:
				oldVals := make([]Value, colCount)
				if isPatchset {
					for i := 0; i < colCount; i++ {
						oldVals[i] = UndefinedValue()
					}
					for _, pkIdx := range pkCols {
						v, np, err := readEncodedChangesetValue(data, pos)
						if err != nil {
							return false, nil, err
						}
						if v.IsUndefined() {
							return false, nil, fmt.Errorf("%w: DELETE patchset missing PK value", ErrChangesetFormat)
						}
						oldVals[pkIdx] = v
						pos = np
					}
				} else {
					for i := 0; i < colCount; i++ {
						v, np, err := readEncodedChangesetValue(data, pos)
						if err != nil {
							return false, nil, err
						}
						if v.IsUndefined() {
							return false, nil, fmt.Errorf("%w: DELETE changeset cannot contain Undefined value", ErrChangesetFormat)
						}
						oldVals[i] = v
						pos = np
					}
				}
				entry.OldValues = oldVals

			case OpUpdate:
				oldVals := make([]Value, colCount)
				newVals := make([]Value, colCount)
				if isPatchset {
					for i := 0; i < colCount; i++ {
						v, np, err := readEncodedChangesetValue(data, pos)
						if err != nil {
							return false, nil, err
						}
						pos = np
						if pkMask[i] {
							if v.IsUndefined() {
								return false, nil, fmt.Errorf("%w: UPDATE patchset missing PK value", ErrChangesetFormat)
							}
							oldVals[i] = v
							newVals[i] = UndefinedValue()
						} else {
							oldVals[i] = UndefinedValue()
							newVals[i] = v
						}
					}
				} else {
					for i := 0; i < colCount; i++ {
						v, np, err := readEncodedChangesetValue(data, pos)
						if err != nil {
							return false, nil, err
						}
						oldVals[i] = v
						pos = np
					}
					for i := 0; i < colCount; i++ {
						v, np, err := readEncodedChangesetValue(data, pos)
						if err != nil {
							return false, nil, err
						}
						newVals[i] = v
						pos = np
					}
				}
				entry.OldValues = oldVals
				entry.NewValues = newVals

			default:
				return false, nil, fmt.Errorf("%w: unknown changeset op %d", ErrChangesetFormat, op)
			}
			entries = append(entries, entry)
		}
	}
	if pos != len(data) {
		return false, nil, fmt.Errorf("%w: trailing %d bytes after changeset payload", ErrChangesetFormat, len(data)-pos)
	}
	return isPatchset, entries, nil
}

// InspectChangeset decodes a binary changeset (RGC1) or patchset (RGP1) for diagnostics and CLI inspection.
func InspectChangeset(data []byte) ([]ChangesetEntry, error) {
	_, entries, err := decodeChangesetData(data)
	if err != nil {
		return nil, err
	}
	return entries, nil
}

// InvertChangeset produces the algebraic inverse of a binary changeset (INSERT <-> DELETE, UPDATE(old->new) -> UPDATE(new->old)).
// Returns an error wrapping ErrChangesetFormat if given a patchset since patchsets omit old column values.
func InvertChangeset(changeset []byte) ([]byte, error) {
	isPatchset, entries, err := decodeChangesetData(changeset)
	if err != nil {
		return nil, err
	}
	if isPatchset {
		return nil, fmt.Errorf("%w: cannot invert a patchset (RGP1) because old column values are omitted", ErrChangesetFormat)
	}

	inverted := make([]ChangesetEntry, len(entries))
	for i, e := range entries {
		inv := ChangesetEntry{
			Table:       e.Table,
			ColumnCount: e.ColumnCount,
			PKMask:      append([]bool(nil), e.PKMask...),
			PKColumns:   append([]int(nil), e.PKColumns...),
		}
		switch e.Op {
		case OpInsert:
			inv.Op = OpDelete
			inv.OldValues = cloneValueSlice(e.NewValues)
		case OpDelete:
			inv.Op = OpInsert
			inv.NewValues = cloneValueSlice(e.OldValues)
		case OpUpdate:
			inv.Op = OpUpdate
			inv.OldValues = make([]Value, e.ColumnCount)
			inv.NewValues = make([]Value, e.ColumnCount)
			for c := 0; c < e.ColumnCount; c++ {
				if e.PKMask[c] {
					inv.OldValues[c] = cloneValue(e.OldValues[c])
					inv.NewValues[c] = UndefinedValue()
				} else {
					inv.OldValues[c] = cloneValue(e.NewValues[c])
					inv.NewValues[c] = cloneValue(e.OldValues[c])
				}
			}
		}
		inverted[i] = inv
	}
	return encodeChangesetEntries(inverted, false)
}

// ConcatChangesets coalesces two sequential binary changesets (a followed by b) per table and PK tuple:
//   - INSERT + UPDATE -> INSERT
//   - INSERT + DELETE -> no-op
//   - UPDATE + UPDATE -> UPDATE (or no-op if all columns reverted to original values)
//   - UPDATE + DELETE -> DELETE (preserving pre-a OldValues)
//   - DELETE + INSERT -> UPDATE (or no-op if re-inserted values equal pre-a OldValues)
func ConcatChangesets(a, b []byte) ([]byte, error) {
	isPatchA, entriesA, err := decodeChangesetData(a)
	if err != nil {
		return nil, err
	}
	isPatchB, entriesB, err := decodeChangesetData(b)
	if err != nil {
		return nil, err
	}
	if isPatchA || isPatchB {
		return nil, fmt.Errorf("%w: ConcatChangesets requires full changesets (RGC1), got patchset (RGP1)", ErrChangesetFormat)
	}

	type tableAccum struct {
		name     string
		colCount int
		pkMask   []bool
		pkCols   []int
		byPK     map[string]ChangesetEntry
	}
	tables := make(map[string]*tableAccum)

	getOrInit := func(e ChangesetEntry) (*tableAccum, error) {
		low := strings.ToLower(e.Table)
		acc, ok := tables[low]
		if !ok {
			acc = &tableAccum{
				name:     e.Table,
				colCount: e.ColumnCount,
				pkMask:   append([]bool(nil), e.PKMask...),
				pkCols:   append([]int(nil), e.PKColumns...),
				byPK:     make(map[string]ChangesetEntry),
			}
			tables[low] = acc
			return acc, nil
		}
		if acc.colCount != e.ColumnCount || len(acc.pkCols) != len(e.PKColumns) {
			return nil, fmt.Errorf("%w: incompatible schema metadata for table %q in ConcatChangesets", ErrChangesetFormat, e.Table)
		}
		for i, pkIdx := range acc.pkCols {
			if pkIdx != e.PKColumns[i] {
				return nil, fmt.Errorf("%w: incompatible PK layout for table %q in ConcatChangesets", ErrChangesetFormat, e.Table)
			}
		}
		return acc, nil
	}

	for _, e := range entriesA {
		acc, err := getOrInit(e)
		if err != nil {
			return nil, err
		}
		pkKey := canonicalPKKey(entryPKTuple(e))
		acc.byPK[pkKey] = cloneChangesetEntry(e)
	}

	for _, eb := range entriesB {
		acc, err := getOrInit(eb)
		if err != nil {
			return nil, err
		}
		pkKey := canonicalPKKey(entryPKTuple(eb))
		ea, exists := acc.byPK[pkKey]
		if !exists {
			acc.byPK[pkKey] = cloneChangesetEntry(eb)
			continue
		}

		switch {
		case ea.Op == OpInsert && eb.Op == OpUpdate:
			mergedNew := cloneValueSlice(ea.NewValues)
			for i := 0; i < acc.colCount; i++ {
				if !acc.pkMask[i] && !eb.NewValues[i].IsUndefined() {
					mergedNew[i] = cloneValue(eb.NewValues[i])
				}
			}
			ea.NewValues = mergedNew
			acc.byPK[pkKey] = ea

		case ea.Op == OpInsert && eb.Op == OpDelete:
			delete(acc.byPK, pkKey)

		case ea.Op == OpUpdate && eb.Op == OpUpdate:
			outOld := make([]Value, acc.colCount)
			outNew := make([]Value, acc.colCount)
			anyDiff := false
			for i := 0; i < acc.colCount; i++ {
				if acc.pkMask[i] {
					outOld[i] = cloneValue(ea.OldValues[i])
					outNew[i] = UndefinedValue()
					continue
				}
				origOld := ea.OldValues[i]
				if origOld.IsUndefined() {
					origOld = eb.OldValues[i]
				}
				finalNew := eb.NewValues[i]
				if finalNew.IsUndefined() {
					finalNew = ea.NewValues[i]
				}
				if !origOld.IsUndefined() && !finalNew.IsUndefined() {
					if valuesExactEqual(origOld, finalNew) {
						outOld[i] = UndefinedValue()
						outNew[i] = UndefinedValue()
					} else {
						anyDiff = true
						outOld[i] = cloneValue(origOld)
						outNew[i] = cloneValue(finalNew)
					}
				} else {
					outOld[i] = UndefinedValue()
					outNew[i] = UndefinedValue()
				}
			}
			if !anyDiff {
				delete(acc.byPK, pkKey)
			} else {
				ea.OldValues = outOld
				ea.NewValues = outNew
				acc.byPK[pkKey] = ea
			}

		case ea.Op == OpUpdate && eb.Op == OpDelete:
			mergedOld := cloneValueSlice(eb.OldValues)
			for i := 0; i < acc.colCount; i++ {
				if !ea.OldValues[i].IsUndefined() {
					mergedOld[i] = cloneValue(ea.OldValues[i])
				}
			}
			acc.byPK[pkKey] = ChangesetEntry{
				Table:       acc.name,
				Op:          OpDelete,
				ColumnCount: acc.colCount,
				PKMask:      append([]bool(nil), acc.pkMask...),
				PKColumns:   append([]int(nil), acc.pkCols...),
				OldValues:   mergedOld,
			}

		case ea.Op == OpDelete && eb.Op == OpInsert:
			outOld := make([]Value, acc.colCount)
			outNew := make([]Value, acc.colCount)
			anyDiff := false
			for i := 0; i < acc.colCount; i++ {
				if acc.pkMask[i] {
					outOld[i] = cloneValue(ea.OldValues[i])
					outNew[i] = UndefinedValue()
					continue
				}
				if !valuesExactEqual(ea.OldValues[i], eb.NewValues[i]) {
					anyDiff = true
					outOld[i] = cloneValue(ea.OldValues[i])
					outNew[i] = cloneValue(eb.NewValues[i])
				} else {
					outOld[i] = UndefinedValue()
					outNew[i] = UndefinedValue()
				}
			}
			if !anyDiff {
				delete(acc.byPK, pkKey)
			} else {
				acc.byPK[pkKey] = ChangesetEntry{
					Table:       acc.name,
					Op:          OpUpdate,
					ColumnCount: acc.colCount,
					PKMask:      append([]bool(nil), acc.pkMask...),
					PKColumns:   append([]int(nil), acc.pkCols...),
					OldValues:   outOld,
					NewValues:   outNew,
				}
			}

		default:
			return nil, fmt.Errorf("%w: invalid sequential transition %s -> %s on table %q", ErrChangesetFormat, ea.Op, eb.Op, acc.name)
		}
	}

	var combined []ChangesetEntry
	for _, acc := range tables {
		for _, e := range acc.byPK {
			combined = append(combined, e)
		}
	}
	return encodeChangesetEntries(combined, false)
}

func sessionRowToLogicalVals(ctx context.Context, e *Engine, ts *tableSchema, sessionRow []Value) (rowid int64, logicalVals []Value, err error) {
	wCols := ts.writableCols()
	if len(sessionRow) != len(wCols) {
		return 0, nil, fmt.Errorf("%w: table %q expects %d writable columns, changeset has %d", ErrChangesetFormat, ts.Name, len(wCols), len(sessionRow))
	}
	logicalVals = make([]Value, len(ts.Columns))
	for si, li := range wCols {
		logicalVals[li] = ApplyAffinity(cloneValue(sessionRow[si]), ts.Columns[li].Affinity)
	}
	hasRowID := !ts.WithoutRowID
	if hasRowID {
		if ts.RowIDColIdx >= 0 {
			rv := logicalVals[ts.RowIDColIdx]
			if rv.Kind() != KindInt64 {
				return 0, nil, fmt.Errorf("%w: INTEGER PRIMARY KEY on table %q must be integer", ErrTypeMismatch, ts.Name)
			}
			rowid = rv.Int64()
		} else {
			maxID, ok, merr := e.pager.tableMaxRowID(ts.RootPage)
			if merr != nil {
				return 0, nil, merr
			}
			if !ok {
				rowid = 1
			} else {
				rowid = maxID + 1
			}
		}
	}
	if err := e.computeAllGeneratedColumns(ctx, ts, rowid, hasRowID, logicalVals); err != nil {
		return 0, nil, err
	}
	return rowid, logicalVals, nil
}

func (e *Engine) applyInsertDirectNoFK(ctx context.Context, ts *tableSchema, rowid int64, logicalVals []Value, deleteSecondaryConflicts bool) error {
	if ts.WithoutRowID {
		if err := validateWithoutRowIDPKNotNull(ts, logicalVals); err != nil {
			return err
		}
		conflict, err := e.findWithoutRowIDUniquenessConflict(ts, logicalVals, nil)
		if err != nil {
			return err
		}
		for conflict != nil {
			if !deleteSecondaryConflicts {
				return fmt.Errorf("%w: UNIQUE constraint failed: %s", ErrConstraint, conflict.summary)
			}
			oldVals, ok, err := e.pager.clusteredGet(ts.RootPage, ts, conflict.pkVals)
			if err != nil {
				return err
			}
			if ok {
				if err := e.deleteWithoutRowIDDirectNoFK(ts, conflict.pkVals, oldVals); err != nil {
					return err
				}
			}
			conflict, err = e.findWithoutRowIDUniquenessConflict(ts, logicalVals, nil)
			if err != nil {
				return err
			}
		}
		if err := e.validateRowConstraints(ctx, ts, 0, logicalVals, nil); err != nil {
			return err
		}
		e.recordSessionBaselineInsert(ts, logicalVals)
		if err := e.pager.insertIndexKeyCount(ts.RootPage, encodeClusteredRow(ts, logicalVals), len(ts.PKColIndices), ts.PKDesc); err != nil {
			return err
		}
		for _, idx := range ts.Indexes {
			if err := withoutRowIDSecondaryInsert(e.pager, ts, idx, logicalVals); err != nil {
				return err
			}
		}
		return nil
	}

	conflict, err := e.findUniquenessConflict(ts, rowid, true, logicalVals, -1<<63)
	if err != nil {
		return err
	}
	for conflict != nil {
		if !deleteSecondaryConflicts {
			return fmt.Errorf("%w: UNIQUE constraint failed: %s", ErrConstraint, conflict.summary)
		}
		rawOld, ok, err := e.pager.tableGet(ts.RootPage, conflict.rowid)
		if err != nil {
			return err
		}
		if ok {
			oldVals, err := decodeTableRow(ts, conflict.rowid, rawOld)
			if err != nil {
				return err
			}
			if err := e.deleteRowIDDirectNoFK(ts, conflict.rowid, oldVals); err != nil {
				return err
			}
		}
		conflict, err = e.findUniquenessConflict(ts, rowid, true, logicalVals, -1<<63)
		if err != nil {
			return err
		}
	}
	if err := e.validateRowConstraints(ctx, ts, rowid, logicalVals, nil); err != nil {
		return err
	}
	e.recordSessionBaselineInsert(ts, logicalVals)
	if _, err := e.pager.tableInsert(ts.RootPage, rowid, encodeTableRow(ts, logicalVals), false); err != nil {
		return err
	}
	for _, idx := range ts.Indexes {
		matched, err := indexRowMatchesWhere(ts, idx, rowid, true, logicalVals)
		if err != nil {
			return err
		}
		if !matched {
			continue
		}
		keys, err := evalIndexKeyCols(ts, idx, rowid, true, logicalVals)
		if err != nil {
			return err
		}
		if err := e.pager.indexInsert(idx.RootPage, keys, rowid, idx.Unique, idx.Desc, idx.Name); err != nil {
			return err
		}
	}
	if ts.AutoIncrement {
		if err := e.updateSqliteSequence(ts.Name, rowid); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) deleteRowIDDirectNoFK(ts *tableSchema, rowid int64, oldVals []Value) error {
	e.recordSessionBaselineDelete(ts, oldVals)
	for _, idx := range ts.Indexes {
		oldMatched, err := indexRowMatchesWhere(ts, idx, rowid, true, oldVals)
		if err != nil {
			return err
		}
		if !oldMatched {
			continue
		}
		oldKeys, err := evalIndexKeyCols(ts, idx, rowid, true, oldVals)
		if err != nil {
			return err
		}
		if _, err := e.pager.indexDelete(idx.RootPage, oldKeys, rowid, idx.Desc); err != nil {
			return err
		}
	}
	_, err := e.pager.tableDelete(ts.RootPage, rowid)
	return err
}

func (e *Engine) deleteWithoutRowIDDirectNoFK(ts *tableSchema, oldPK []Value, oldVals []Value) error {
	e.recordSessionBaselineDelete(ts, oldVals)
	for _, idx := range ts.Indexes {
		if err := withoutRowIDSecondaryDelete(e.pager, ts, idx, oldVals); err != nil {
			return err
		}
	}
	_, err := e.pager.deleteIndexKeyCount(ts.RootPage, oldPK, len(ts.PKColIndices), ts.PKDesc)
	return err
}

func (e *Engine) updateDirectNoFK(ctx context.Context, ts *tableSchema, oldRowID int64, oldVals []Value, newRowID int64, newVals []Value, deleteSecondaryConflicts bool) error {
	if ts.WithoutRowID {
		oldPK := extractPKValues(ts, oldVals)
		if err := validateWithoutRowIDPKNotNull(ts, newVals); err != nil {
			return err
		}
		conflict, err := e.findWithoutRowIDUniquenessConflict(ts, newVals, oldPK)
		if err != nil {
			return err
		}
		for conflict != nil {
			if !deleteSecondaryConflicts {
				return fmt.Errorf("%w: UNIQUE constraint failed: %s", ErrConstraint, conflict.summary)
			}
			cVals, ok, err := e.pager.clusteredGet(ts.RootPage, ts, conflict.pkVals)
			if err != nil {
				return err
			}
			if ok {
				if err := e.deleteWithoutRowIDDirectNoFK(ts, conflict.pkVals, cVals); err != nil {
					return err
				}
			}
			conflict, err = e.findWithoutRowIDUniquenessConflict(ts, newVals, oldPK)
			if err != nil {
				return err
			}
		}
		if err := e.validateRowConstraints(ctx, ts, 0, newVals, nil); err != nil {
			return err
		}
		e.recordSessionBaselineUpdate(ts, oldVals, newVals)
		for _, idx := range ts.Indexes {
			if err := withoutRowIDSecondaryDelete(e.pager, ts, idx, oldVals); err != nil {
				return err
			}
		}
		newPK := extractPKValues(ts, newVals)
		if !equalPKTuples(oldPK, newPK) {
			if _, err := e.pager.deleteIndexKeyCount(ts.RootPage, oldPK, len(ts.PKColIndices), ts.PKDesc); err != nil {
				return err
			}
		}
		if err := e.pager.insertIndexKeyCount(ts.RootPage, encodeClusteredRow(ts, newVals), len(ts.PKColIndices), ts.PKDesc); err != nil {
			return err
		}
		for _, idx := range ts.Indexes {
			if err := withoutRowIDSecondaryInsert(e.pager, ts, idx, newVals); err != nil {
				return err
			}
		}
		return nil
	}

	conflict, err := e.findUniquenessConflict(ts, newRowID, true, newVals, oldRowID)
	if err != nil {
		return err
	}
	for conflict != nil {
		if !deleteSecondaryConflicts {
			return fmt.Errorf("%w: UNIQUE constraint failed: %s", ErrConstraint, conflict.summary)
		}
		rawConflict, ok, err := e.pager.tableGet(ts.RootPage, conflict.rowid)
		if err != nil {
			return err
		}
		if ok {
			cVals, err := decodeTableRow(ts, conflict.rowid, rawConflict)
			if err != nil {
				return err
			}
			if err := e.deleteRowIDDirectNoFK(ts, conflict.rowid, cVals); err != nil {
				return err
			}
		}
		conflict, err = e.findUniquenessConflict(ts, newRowID, true, newVals, oldRowID)
		if err != nil {
			return err
		}
	}
	if err := e.validateRowConstraints(ctx, ts, newRowID, newVals, nil); err != nil {
		return err
	}
	e.recordSessionBaselineUpdate(ts, oldVals, newVals)
	for _, idx := range ts.Indexes {
		oldMatched, err := indexRowMatchesWhere(ts, idx, oldRowID, true, oldVals)
		if err != nil {
			return err
		}
		if !oldMatched {
			continue
		}
		oldKeys, err := evalIndexKeyCols(ts, idx, oldRowID, true, oldVals)
		if err != nil {
			return err
		}
		if _, err := e.pager.indexDelete(idx.RootPage, oldKeys, oldRowID, idx.Desc); err != nil {
			return err
		}
	}
	if oldRowID != newRowID {
		if _, err := e.pager.tableDelete(ts.RootPage, oldRowID); err != nil {
			return err
		}
		if _, err := e.pager.tableInsert(ts.RootPage, newRowID, encodeTableRow(ts, newVals), false); err != nil {
			return err
		}
	} else {
		if _, err := e.pager.tableInsert(ts.RootPage, newRowID, encodeTableRow(ts, newVals), true); err != nil {
			return err
		}
	}
	for _, idx := range ts.Indexes {
		newMatched, err := indexRowMatchesWhere(ts, idx, newRowID, true, newVals)
		if err != nil {
			return err
		}
		if !newMatched {
			continue
		}
		newKeys, err := evalIndexKeyCols(ts, idx, newRowID, true, newVals)
		if err != nil {
			return err
		}
		if err := e.pager.indexInsert(idx.RootPage, keysOrNil(newKeys), newRowID, idx.Unique, idx.Desc, idx.Name); err != nil {
			return err
		}
	}
	if ts.AutoIncrement && newRowID > oldRowID {
		if err := e.updateSqliteSequence(ts.Name, newRowID); err != nil {
			return err
		}
	}
	return nil
}

func keysOrNil(in []Value) []Value { return in }

// ApplyChangeset applies a binary changeset (RGC1) or patchset (RGP1) atomically to e.
// When onConflict is nil, any conflict defaults to ConflictAbort.
// Returning ConflictAbort rolls back the entire ApplyChangeset operation cleanly.
func (e *Engine) ApplyChangeset(
	ctx context.Context,
	data []byte,
	onConflict func(ConflictInfo) ConflictAction,
) (ChangesetApplyStats, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ChangesetApplyStats{}, err
	}
	isPatchset, entries, err := decodeChangesetData(data)
	if err != nil {
		return ChangesetApplyStats{}, err
	}
	stats := ChangesetApplyStats{IsPatchset: isPatchset}
	if len(entries) == 0 {
		return stats, nil
	}

	resolveConflict := func(info ConflictInfo) ConflictAction {
		stats.Conflicts++
		if onConflict == nil {
			return ConflictAbort
		}
		act := onConflict(info)
		switch act {
		case ConflictOmit, ConflictReplace, ConflictAbort:
			return act
		default:
			return ConflictAbort
		}
	}

	alreadyOwned, err := e.acquireForCaller(ctx, directCallerID)
	if err != nil {
		return ChangesetApplyStats{}, err
	}
	if !alreadyOwned {
		defer e.finishForCaller(directCallerID)
	}

	_, applyErr := e.runMutatingOp(func() (*QueryResult, error) {
		touchedTables := make(map[string]bool)
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			low := strings.ToLower(entry.Table)
			ts := e.catalog.tables[low]
			if ts == nil {
				return nil, fmt.Errorf("%w: %s", ErrNoSuchTable, entry.Table)
			}
			wCols, _, pkCols := sessionTableColumnMeta(ts)
			if len(wCols) != entry.ColumnCount || len(pkCols) != len(entry.PKColumns) {
				return nil, fmt.Errorf("%w: schema mismatch applying changeset to table %q", ErrChangesetFormat, ts.Name)
			}
			for i, pkIdx := range pkCols {
				if pkIdx != entry.PKColumns[i] {
					return nil, fmt.Errorf("%w: primary key column mismatch on table %q", ErrChangesetFormat, ts.Name)
				}
			}
			touchedTables[low] = true

			// Build target PK values in ts.PKColIndices logical affinity.
			rawPK := entryPKTuple(entry)
			coercedPK := make([]Value, len(ts.PKColIndices))
			for i, li := range ts.PKColIndices {
				coercedPK[i] = ApplyAffinity(rawPK[i], ts.Columns[li].Affinity)
			}

			switch entry.Op {
			case OpInsert:
				existingRID, existingLogical, exists, err := e.lookupLogicalRowByPK(ts, coercedPK)
				if err != nil {
					return nil, err
				}
				newRID, newLogical, err := sessionRowToLogicalVals(ctx, e, ts, entry.NewValues)
				if err != nil {
					return nil, err
				}

				if exists {
					existingSessionRow := extractSessionRowValues(ts, existingLogical)
					act := resolveConflict(ConflictInfo{
						Type:           ConflictConflict,
						Table:          ts.Name,
						Op:             OpInsert,
						PKColumns:      append([]int(nil), entry.PKColumns...),
						NewValues:      cloneValueSlice(entry.NewValues),
						ExistingValues: existingSessionRow,
					})
					switch act {
					case ConflictOmit:
						stats.Omitted++
						continue
					case ConflictAbort:
						return nil, ErrChangesetAborted
					case ConflictReplace:
						if !ts.WithoutRowID && ts.RowIDColIdx < 0 {
							newRID = existingRID
						}
						if uerr := e.updateDirectNoFK(ctx, ts, existingRID, existingLogical, newRID, newLogical, true); uerr != nil {
							return nil, fmt.Errorf("%w: %v", ErrChangesetAborted, uerr)
						}
						stats.Replaced++
						stats.Inserted++
						stats.Applied++
						continue
					}
				}

				if ierr := e.applyInsertDirectNoFK(ctx, ts, newRID, newLogical, false); ierr != nil {
					act := resolveConflict(ConflictInfo{
						Type:              ConflictConstraint,
						Table:             ts.Name,
						Op:                OpInsert,
						PKColumns:         append([]int(nil), entry.PKColumns...),
						NewValues:         cloneValueSlice(entry.NewValues),
						ConstraintMessage: ierr.Error(),
					})
					switch act {
					case ConflictOmit:
						stats.Omitted++
						continue
					case ConflictAbort:
						return nil, ErrChangesetAborted
					case ConflictReplace:
						if rerr := e.applyInsertDirectNoFK(ctx, ts, newRID, newLogical, true); rerr != nil {
							return nil, fmt.Errorf("%w: %v", ErrChangesetAborted, rerr)
						}
						stats.Replaced++
						stats.Inserted++
						stats.Applied++
						continue
					}
				}
				stats.Inserted++
				stats.Applied++

			case OpDelete:
				existingRID, existingLogical, exists, err := e.lookupLogicalRowByPK(ts, coercedPK)
				if err != nil {
					return nil, err
				}
				if !exists {
					act := resolveConflict(ConflictInfo{
						Type:      ConflictNotFound,
						Table:     ts.Name,
						Op:        OpDelete,
						PKColumns: append([]int(nil), entry.PKColumns...),
						OldValues: cloneValueSlice(entry.OldValues),
					})
					if act == ConflictOmit {
						stats.Omitted++
						continue
					}
					return nil, ErrChangesetAborted
				}

				existingSessionRow := extractSessionRowValues(ts, existingLogical)
				if !isPatchset {
					mismatch := false
					for i := 0; i < entry.ColumnCount; i++ {
						if !entry.OldValues[i].IsUndefined() && !valuesExactEqual(ApplyAffinity(entry.OldValues[i], ts.Columns[wCols[i]].Affinity), existingSessionRow[i]) {
							mismatch = true
							break
						}
					}
					if mismatch {
						act := resolveConflict(ConflictInfo{
							Type:           ConflictData,
							Table:          ts.Name,
							Op:             OpDelete,
							PKColumns:      append([]int(nil), entry.PKColumns...),
							OldValues:      cloneValueSlice(entry.OldValues),
							ExistingValues: existingSessionRow,
						})
						switch act {
						case ConflictOmit:
							stats.Omitted++
							continue
						case ConflictAbort:
							return nil, ErrChangesetAborted
						case ConflictReplace:
							stats.Replaced++
						}
					}
				}

				if ts.WithoutRowID {
					if err := e.deleteWithoutRowIDDirectNoFK(ts, coercedPK, existingLogical); err != nil {
						return nil, err
					}
				} else {
					if err := e.deleteRowIDDirectNoFK(ts, existingRID, existingLogical); err != nil {
						return nil, err
					}
				}
				stats.Deleted++
				stats.Applied++

			case OpUpdate:
				existingRID, existingLogical, exists, err := e.lookupLogicalRowByPK(ts, coercedPK)
				if err != nil {
					return nil, err
				}
				if !exists {
					act := resolveConflict(ConflictInfo{
						Type:      ConflictNotFound,
						Table:     ts.Name,
						Op:        OpUpdate,
						PKColumns: append([]int(nil), entry.PKColumns...),
						OldValues: cloneValueSlice(entry.OldValues),
						NewValues: cloneValueSlice(entry.NewValues),
					})
					if act == ConflictOmit {
						stats.Omitted++
						continue
					}
					if act == ConflictReplace {
						// Allow inserting if every non-PK column in NewValues is defined.
						fullRow := make([]Value, entry.ColumnCount)
						allDefined := true
						for i := 0; i < entry.ColumnCount; i++ {
							if entry.PKMask[i] {
								if !entry.NewValues[i].IsUndefined() {
									fullRow[i] = entry.NewValues[i]
								} else {
									fullRow[i] = entry.OldValues[i]
								}
							} else if !entry.NewValues[i].IsUndefined() {
								fullRow[i] = entry.NewValues[i]
							} else {
								allDefined = false
								break
							}
						}
						if allDefined {
							insRID, insLogical, cerr := sessionRowToLogicalVals(ctx, e, ts, fullRow)
							if cerr == nil {
								if ierr := e.applyInsertDirectNoFK(ctx, ts, insRID, insLogical, true); ierr == nil {
									stats.Replaced++
									stats.Updated++
									stats.Applied++
									continue
								}
							}
						}
					}
					return nil, ErrChangesetAborted
				}

				existingSessionRow := extractSessionRowValues(ts, existingLogical)
				replacedData := false
				if !isPatchset {
					mismatch := false
					for i := 0; i < entry.ColumnCount; i++ {
						if !entry.OldValues[i].IsUndefined() && !valuesExactEqual(ApplyAffinity(entry.OldValues[i], ts.Columns[wCols[i]].Affinity), existingSessionRow[i]) {
							mismatch = true
							break
						}
					}
					if mismatch {
						act := resolveConflict(ConflictInfo{
							Type:           ConflictData,
							Table:          ts.Name,
							Op:             OpUpdate,
							PKColumns:      append([]int(nil), entry.PKColumns...),
							OldValues:      cloneValueSlice(entry.OldValues),
							NewValues:      cloneValueSlice(entry.NewValues),
							ExistingValues: existingSessionRow,
						})
						switch act {
						case ConflictOmit:
							stats.Omitted++
							continue
						case ConflictAbort:
							return nil, ErrChangesetAborted
						case ConflictReplace:
							replacedData = true
						}
					}
				}

				mergedSessionRow := cloneValueSlice(existingSessionRow)
				for i := 0; i < entry.ColumnCount; i++ {
					if !entry.NewValues[i].IsUndefined() {
						mergedSessionRow[i] = cloneValue(entry.NewValues[i])
					}
				}
				newRID, newLogical, err := sessionRowToLogicalVals(ctx, e, ts, mergedSessionRow)
				if err != nil {
					return nil, err
				}
				if !ts.WithoutRowID && ts.RowIDColIdx < 0 {
					newRID = existingRID
				}

				if uerr := e.updateDirectNoFK(ctx, ts, existingRID, existingLogical, newRID, newLogical, false); uerr != nil {
					act := resolveConflict(ConflictInfo{
						Type:              ConflictConstraint,
						Table:             ts.Name,
						Op:                OpUpdate,
						PKColumns:         append([]int(nil), entry.PKColumns...),
						OldValues:         cloneValueSlice(entry.OldValues),
						NewValues:         cloneValueSlice(entry.NewValues),
						ExistingValues:    existingSessionRow,
						ConstraintMessage: uerr.Error(),
					})
					switch act {
					case ConflictOmit:
						stats.Omitted++
						continue
					case ConflictAbort:
						return nil, ErrChangesetAborted
					case ConflictReplace:
						if rerr := e.updateDirectNoFK(ctx, ts, existingRID, existingLogical, newRID, newLogical, true); rerr != nil {
							return nil, fmt.Errorf("%w: %v", ErrChangesetAborted, rerr)
						}
						replacedData = true
					}
				}
				if replacedData {
					stats.Replaced++
				}
				stats.Updated++
				stats.Applied++
			}
		}

		// Deferred database-wide foreign key verification when PRAGMA foreign_keys = ON.
		if e.foreignKeysEnabled() {
			fkQR, fkErr := e.execForeignKeyCheck(ctx, "")
			if fkErr != nil {
				return nil, fkErr
			}
			if len(fkQR.Rows) > 0 {
				act := resolveConflict(ConflictInfo{
					Type:                 ConflictForeignKey,
					ForeignKeyViolations: len(fkQR.Rows),
				})
				if act != ConflictOmit {
					return nil, fmt.Errorf("%w: %d foreign key violation(s)", ErrChangesetAborted, len(fkQR.Rows))
				}
			}
		}

		stats.TablesTouched = len(touchedTables)
		return &QueryResult{Affected: int64(stats.Applied)}, nil
	})
	if applyErr != nil {
		return ChangesetApplyStats{}, applyErr
	}
	return stats, nil
}

// ============================================================================
// Capability 2: Authenticated At-Rest Page Encryption (AES-256-GCM + HKDF-SHA-256)
// ============================================================================

const (
	// CipherKeySize is the 256-bit (32-byte) master key size required by OpenEncrypted / PRAGMA hexkey / PRAGMA rekey.
	CipherKeySize = 32
	// CipherSaltSize is the 128-bit (16-byte) random per-database salt stored in the authenticated file envelope.
	CipherSaltSize = 16
	// CipherName identifies RawGo's authenticated page encryption suite in PRAGMA cipher_status.
	CipherName = "aes-256-gcm-hkdf-sha256"

	// CipherEnvelopeMagicLen is the 8-byte magic prefix identifying an encrypted RawGo SQLite file.
	CipherEnvelopeMagicLen = 8
	// CipherEnvelopeSize is the 64-byte authenticated envelope header preceding encrypted page slots in .db files.
	CipherEnvelopeSize = 64
	// CipherNonceSize is the 96-bit (12-byte) AES-256-GCM nonce per page/frame write.
	CipherNonceSize = 12
	// CipherTagSize is the 128-bit (16-byte) AES-256-GCM authentication tag.
	CipherTagSize = 16
	// CipherPageOverhead is 12B nonce + 16B GCM tag = 28 bytes per encrypted main DB page slot.
	CipherPageOverhead = CipherNonceSize + CipherTagSize
	// CipherWALPayloadOverhead is 12B nonce + 16B GCM tag + 4B alignment pad = 32 bytes per encrypted WAL frame payload.
	CipherWALPayloadOverhead = CipherNonceSize + CipherTagSize + 4

	cipherEnvelopeVersion uint32 = 1

	cipherRoleDBPage   byte = 0x01
	cipherRoleWALFrame byte = 0x02
	cipherRoleJournal  byte = 0x03
)

var (
	cipherEnvelopeMagic = [CipherEnvelopeMagicLen]byte{'R', 'G', 'E', 'N', 'C', '0', '1', 0x00}
	cipherJournalMagic  = [8]byte{'R', 'G', 'J', 'R', 'N', '0', '1', 0x00}

	// ErrInvalidCipherKey is returned when opening an encrypted database with a missing, malformed, or wrong key.
	ErrInvalidCipherKey = errors.New("sqlite: invalid or missing cipher key")

	// ErrEncryptedPageTampered is returned when AES-256-GCM authentication fails on any DB page, WAL frame, or swapped page.
	ErrEncryptedPageTampered = errors.New("sqlite: encrypted database page or WAL frame authentication failed")
)

type pageCipher struct {
	masterKey  [CipherKeySize]byte
	salt       [CipherSaltSize]byte
	pageSize   uint32
	hdrAEAD    cipher.AEAD
	pageAEAD   cipher.AEAD
	walAEAD    cipher.AEAD
	journAEAD  cipher.AEAD
	hdrNonce   [CipherNonceSize]byte
	hdrAuthTag [CipherTagSize]byte
}

func isEncryptedEnvelopeMagic(b []byte) bool {
	if len(b) < CipherEnvelopeMagicLen {
		return false
	}
	var m [CipherEnvelopeMagicLen]byte
	copy(m[:], b[:CipherEnvelopeMagicLen])
	return m == cipherEnvelopeMagic
}

// hkdfExtract implements RFC 5869 Section 2.2 HKDF-Extract(salt, IKM) using HMAC-SHA-256.
func hkdfExtract(salt, ikm []byte) [32]byte {
	if len(salt) == 0 {
		salt = make([]byte, sha256.Size)
	}
	mac := hmac.New(sha256.New, salt)
	_, _ = mac.Write(ikm)
	var prk [32]byte
	copy(prk[:], mac.Sum(nil))
	return prk
}

// hkdfExpand implements RFC 5869 Section 2.3 HKDF-Expand(PRK, info, L) using HMAC-SHA-256.
func hkdfExpand(prk [32]byte, info []byte, length int) []byte {
	out := make([]byte, 0, length)
	var prev []byte
	counter := byte(1)
	for len(out) < length {
		mac := hmac.New(sha256.New, prk[:])
		_, _ = mac.Write(prev)
		_, _ = mac.Write(info)
		_, _ = mac.Write([]byte{counter})
		prev = mac.Sum(nil)
		take := length - len(out)
		if take > len(prev) {
			take = len(prev)
		}
		out = append(out, prev[:take]...)
		counter++
	}
	return out
}

func newAES256GCM(subkey []byte) (cipher.AEAD, error) {
	blk, err := aes.NewCipher(subkey)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

func derivePageCipher(rawKey []byte, salt [CipherSaltSize]byte, pageSize uint32) (*pageCipher, error) {
	if len(rawKey) != CipherKeySize {
		return nil, fmt.Errorf("%w: expected %d-byte key, got %d bytes", ErrInvalidCipherKey, CipherKeySize, len(rawKey))
	}
	if pageSize < 512 || pageSize > 65536 || (pageSize&(pageSize-1)) != 0 {
		return nil, fmt.Errorf("%w: invalid encrypted page size %d", ErrInvalidHeader, pageSize)
	}
	prk := hkdfExtract(salt[:], rawKey)
	hdrKey := hkdfExpand(prk, []byte("rawgo-sqlite-v0100-envelope-header"), 32)
	pageKey := hkdfExpand(prk, []byte("rawgo-sqlite-v0100-db-page"), 32)
	walKey := hkdfExpand(prk, []byte("rawgo-sqlite-v0100-wal-frame"), 32)
	journKey := hkdfExpand(prk, []byte("rawgo-sqlite-v0100-journal"), 32)

	hdrAEAD, err := newAES256GCM(hdrKey)
	if err != nil {
		return nil, err
	}
	pageAEAD, err := newAES256GCM(pageKey)
	if err != nil {
		return nil, err
	}
	walAEAD, err := newAES256GCM(walKey)
	if err != nil {
		return nil, err
	}
	journAEAD, err := newAES256GCM(journKey)
	if err != nil {
		return nil, err
	}

	pc := &pageCipher{
		salt:      salt,
		pageSize:  pageSize,
		hdrAEAD:   hdrAEAD,
		pageAEAD:  pageAEAD,
		walAEAD:   walAEAD,
		journAEAD: journAEAD,
	}
	copy(pc.masterKey[:], rawKey)
	return pc, nil
}

func newPageCipherWithRandomSalt(rawKey []byte, pageSize uint32) (*pageCipher, error) {
	if len(rawKey) != CipherKeySize {
		return nil, fmt.Errorf("%w: expected %d-byte key, got %d bytes", ErrInvalidCipherKey, CipherKeySize, len(rawKey))
	}
	var salt [CipherSaltSize]byte
	if _, err := io.ReadFull(rand.Reader, salt[:]); err != nil {
		return nil, err
	}
	pc, err := derivePageCipher(rawKey, salt, pageSize)
	if err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(rand.Reader, pc.hdrNonce[:]); err != nil {
		return nil, err
	}
	envHdr := pc.marshalEnvelopeHeader()
	copy(pc.hdrAuthTag[:], envHdr[44:60])
	return pc, nil
}

func samePageCipherKey(a, b *pageCipher) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return hmac.Equal(a.masterKey[:], b.masterKey[:])
}

func decodeHexKeyString(hexStr string) ([]byte, error) {
	s := strings.TrimSpace(hexStr)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "0x"), "0X")
	if len(s) != CipherKeySize*2 {
		return nil, fmt.Errorf("%w: hexkey must be %d hex characters (%d bytes)", ErrInvalidCipherKey, CipherKeySize*2, CipherKeySize)
	}
	raw, err := hex.DecodeString(s)
	if err != nil || len(raw) != CipherKeySize {
		return nil, fmt.Errorf("%w: malformed hexkey", ErrInvalidCipherKey)
	}
	return raw, nil
}

// OpenEncrypted opens or creates an AES-256-GCM + HKDF-SHA-256 encrypted SQLite database at path using a 32-byte raw key.
func OpenEncrypted(path string, key []byte) (*Engine, error) {
	if len(key) != CipherKeySize {
		return nil, fmt.Errorf("%w: expected %d-byte key, got %d bytes", ErrInvalidCipherKey, CipherKeySize, len(key))
	}
	cfg := parseDSN(path)
	keyCopy := make([]byte, CipherKeySize)
	copy(keyCopy, key)
	return openEngineWithConfig(cfg, keyCopy)
}

// marshalEnvelopeHeader encodes the 64-byte authenticated file envelope:
//   [0:8]   "RGENC01\x00"
//   [8:12]  Envelope version (uint32 BE = 1)
//   [12:16] PageSize (uint32 BE, e.g. 4096)
//   [16:32] 16-byte random per-DB HKDF salt
//   [32:44] 12-byte HeaderNonce
//   [44:60] 16-byte AES-256-GCM key-verification tag over empty plaintext with AAD = [0:32]
//   [60:64] Reserved (0)
func (pc *pageCipher) marshalEnvelopeHeader() [CipherEnvelopeSize]byte {
	var hdr [CipherEnvelopeSize]byte
	copy(hdr[0:8], cipherEnvelopeMagic[:])
	binary.BigEndian.PutUint32(hdr[8:12], cipherEnvelopeVersion)
	binary.BigEndian.PutUint32(hdr[12:16], pc.pageSize)
	copy(hdr[16:32], pc.salt[:])
	copy(hdr[32:44], pc.hdrNonce[:])
	tag := pc.hdrAEAD.Seal(nil, pc.hdrNonce[:], nil, hdr[0:32])
	copy(hdr[44:60], tag[:CipherTagSize])
	return hdr
}

func parseAndVerifyEnvelopeHeader(buf []byte, rawKey []byte) (*pageCipher, error) {
	if len(rawKey) != CipherKeySize {
		return nil, ErrInvalidCipherKey
	}
	if len(buf) < CipherEnvelopeSize || !isEncryptedEnvelopeMagic(buf) {
		return nil, ErrEncryptedPageTampered
	}
	ver := binary.BigEndian.Uint32(buf[8:12])
	if ver != cipherEnvelopeVersion {
		return nil, fmt.Errorf("%w: unsupported encrypted envelope version %d", ErrEncryptedPageTampered, ver)
	}
	pageSize := binary.BigEndian.Uint32(buf[12:16])
	var salt [CipherSaltSize]byte
	copy(salt[:], buf[16:32])

	pc, err := derivePageCipher(rawKey, salt, pageSize)
	if err != nil {
		return nil, err
	}
	copy(pc.hdrNonce[:], buf[32:44])
	copy(pc.hdrAuthTag[:], buf[44:60])

	if _, err := pc.hdrAEAD.Open(nil, pc.hdrNonce[:], pc.hdrAuthTag[:], buf[0:32]); err != nil {
		return nil, ErrInvalidCipherKey
	}
	return pc, nil
}

// pageAAD binds (salt || uint32(pageNo) || roleByte) so swapping two valid encrypted pages on disk fails GCM authentication.
func (pc *pageCipher) pageAAD(pageNo uint32, role byte) [21]byte {
	var aad [21]byte
	copy(aad[0:16], pc.salt[:])
	binary.BigEndian.PutUint32(aad[16:20], pageNo)
	aad[20] = role
	return aad
}

// walFrameAAD binds (salt || uint32(pageNo) || roleByte || uint32(frameNo)) for WAL frame authentication.
func (pc *pageCipher) walFrameAAD(frameNo uint32, pageNo uint32) [25]byte {
	var aad [25]byte
	copy(aad[0:16], pc.salt[:])
	binary.BigEndian.PutUint32(aad[16:20], pageNo)
	aad[20] = cipherRoleWALFrame
	binary.BigEndian.PutUint32(aad[21:25], frameNo)
	return aad
}

// EncryptedPageOffset returns the byte offset of 1-based pageNo in an encrypted .db file.
func EncryptedPageOffset(pageNo uint32, pageSize uint32) int64 {
	slotSize := int64(pageSize) + CipherPageOverhead
	return int64(CipherEnvelopeSize) + int64(pageNo-1)*slotSize
}

func (pc *pageCipher) encryptedFileSize(pageCount uint32, pageSize uint32) int64 {
	return int64(CipherEnvelopeSize) + int64(pageCount)*(int64(pageSize)+CipherPageOverhead)
}

func (pc *pageCipher) encryptDBPage(pageNo uint32, plain []byte) ([]byte, error) {
	if uint32(len(plain)) != pc.pageSize {
		return nil, fmt.Errorf("sqlite: invalid plaintext page size %d (want %d)", len(plain), pc.pageSize)
	}
	out := make([]byte, CipherNonceSize, int(pc.pageSize)+CipherPageOverhead)
	if _, err := io.ReadFull(rand.Reader, out[:CipherNonceSize]); err != nil {
		return nil, err
	}
	aad := pc.pageAAD(pageNo, cipherRoleDBPage)
	out = pc.pageAEAD.Seal(out, out[:CipherNonceSize], plain, aad[:])
	return out, nil
}

func (pc *pageCipher) decryptDBPage(pageNo uint32, slot []byte) ([]byte, error) {
	want := int(pc.pageSize) + CipherPageOverhead
	if len(slot) != want {
		return nil, ErrEncryptedPageTampered
	}
	nonce := slot[:CipherNonceSize]
	ctAndTag := slot[CipherNonceSize:]
	aad := pc.pageAAD(pageNo, cipherRoleDBPage)
	plain, err := pc.pageAEAD.Open(make([]byte, 0, int(pc.pageSize)), nonce, ctAndTag, aad[:])
	if err != nil {
		return nil, ErrEncryptedPageTampered
	}
	return plain, nil
}

func (pc *pageCipher) writeEncryptedPage(f *os.File, pageNo uint32, plain []byte) error {
	slot, err := pc.encryptDBPage(pageNo, plain)
	if err != nil {
		return err
	}
	_, err = f.WriteAt(slot, EncryptedPageOffset(pageNo, pc.pageSize))
	return err
}

func (pc *pageCipher) readEncryptedPage(f *os.File, pageNo uint32, pageSize int, allowWALEOF bool) ([]byte, error) {
	slot := make([]byte, pageSize+CipherPageOverhead)
	_, err := f.ReadAt(slot, EncryptedPageOffset(pageNo, uint32(pageSize)))
	if err != nil {
		if errors.Is(err, io.EOF) && allowWALEOF {
			return make([]byte, pageSize), nil
		}
		return nil, err
	}
	return pc.decryptDBPage(pageNo, slot)
}

func (pc *pageCipher) encryptWALPage(frameNo uint32, pageNo uint32, plain []byte) ([]byte, error) {
	if uint32(len(plain)) != pc.pageSize {
		return nil, fmt.Errorf("sqlite: invalid WAL plaintext page size %d (want %d)", len(plain), pc.pageSize)
	}
	totalLen := int(pc.pageSize) + CipherWALPayloadOverhead
	out := make([]byte, CipherNonceSize, totalLen)
	if _, err := io.ReadFull(rand.Reader, out[:CipherNonceSize]); err != nil {
		return nil, err
	}
	aad := pc.walFrameAAD(frameNo, pageNo)
	out = pc.walAEAD.Seal(out, out[:CipherNonceSize], plain, aad[:])
	// Append 4 zero padding bytes so WAL payload length is an exact multiple of 8 bytes.
	out = append(out, 0, 0, 0, 0)
	return out, nil
}

func (pc *pageCipher) decryptWALPage(frameNo uint32, pageNo uint32, encPayload []byte) ([]byte, error) {
	want := int(pc.pageSize) + CipherWALPayloadOverhead
	if len(encPayload) != want {
		return nil, ErrEncryptedPageTampered
	}
	nonce := encPayload[:CipherNonceSize]
	ctAndTag := encPayload[CipherNonceSize : want-4]
	if encPayload[want-4] != 0 || encPayload[want-3] != 0 || encPayload[want-2] != 0 || encPayload[want-1] != 0 {
		return nil, ErrEncryptedPageTampered
	}
	aad := pc.walFrameAAD(frameNo, pageNo)
	plain, err := pc.walAEAD.Open(make([]byte, 0, int(pc.pageSize)), nonce, ctAndTag, aad[:])
	if err != nil {
		return nil, ErrEncryptedPageTampered
	}
	return plain, nil
}

func encodeEncryptedWALFrame(
	c *pageCipher,
	walHdr WALHeader,
	prevS0, prevS1 uint32,
	frameNo uint32,
	pageNo uint32,
	dbSizeAfterCommit uint32,
	plainPage []byte,
) ([]byte, uint32, uint32, error) {
	if pageNo == 0 {
		return nil, 0, 0, fmt.Errorf("%w: frame page number 0", ErrCorruptWAL)
	}
	encPayload, err := c.encryptWALPage(frameNo, pageNo, plainPage)
	if err != nil {
		return nil, 0, 0, err
	}
	out := make([]byte, WALFrameHeaderSize+len(encPayload))
	binary.BigEndian.PutUint32(out[0:4], pageNo)
	binary.BigEndian.PutUint32(out[4:8], dbSizeAfterCommit)
	binary.BigEndian.PutUint32(out[8:12], walHdr.Salt1)
	binary.BigEndian.PutUint32(out[12:16], walHdr.Salt2)

	be := walHdr.Magic == WALMagicBE
	s0, s1 := WALChecksumBytes(be, out[0:8], prevS0, prevS1)
	s0, s1 = WALChecksumBytes(be, encPayload, s0, s1)
	binary.BigEndian.PutUint32(out[16:20], s0)
	binary.BigEndian.PutUint32(out[20:24], s1)
	copy(out[WALFrameHeaderSize:], encPayload)
	return out, s0, s1, nil
}

func decodeEncryptedWALFrame(
	c *pageCipher,
	walHdr WALHeader,
	prevS0, prevS1 uint32,
	frameNo uint32,
	rawFrame []byte,
) (fh WALFrameHeader, plainPage []byte, saltMatched bool, err error) {
	wantLen := WALFrameHeaderSize + int(walHdr.PageSize) + CipherWALPayloadOverhead
	if len(rawFrame) < wantLen {
		return WALFrameHeader{}, nil, false, fmt.Errorf("%w: truncated encrypted WAL frame", ErrCorruptWAL)
	}
	fh, err = ParseWALFrameHeader(rawFrame[:WALFrameHeaderSize])
	if err != nil {
		return WALFrameHeader{}, nil, false, err
	}
	if fh.Salt1 != walHdr.Salt1 || fh.Salt2 != walHdr.Salt2 {
		return fh, nil, false, ErrCorruptWAL
	}
	if fh.PageNumber == 0 {
		return fh, nil, true, ErrEncryptedPageTampered
	}
	encPayload := rawFrame[WALFrameHeaderSize:wantLen]
	be := walHdr.Magic == WALMagicBE
	s0, s1 := WALChecksumBytes(be, rawFrame[0:8], prevS0, prevS1)
	s0, s1 = WALChecksumBytes(be, encPayload, s0, s1)
	if s0 != fh.Checksum0 || s1 != fh.Checksum1 {
		return fh, nil, true, ErrEncryptedPageTampered
	}
	plainPage, err = c.decryptWALPage(frameNo, fh.PageNumber, encPayload)
	if err != nil {
		return fh, nil, true, ErrEncryptedPageTampered
	}
	return fh, plainPage, true, nil
}

func (w *walManager) scanEncryptedDiskWALLocked(baseHdr Header, mainFilePages uint32) error {
	w.pageFrames = make(map[uint32][]uint32)
	w.framePageNos = nil
	w.maxCommittedFrame = 0
	w.stagedMaxFrame = 0
	w.checkpointedFrame = 0
	w.uncommittedFrames = 0
	w.committedDBPages = mainFilePages
	w.committedDBHeader = baseHdr
	w.stagedDBPages = mainFilePages
	w.stagedDBHeader = baseHdr
	w.mainFilePages = mainFilePages
	w.stagedCommits = nil

	if w.file == nil {
		return nil
	}
	st, err := w.file.Stat()
	if err != nil {
		return err
	}
	w.lastScannedFileLen = st.Size()
	if st.Size() < WALHeaderSize {
		w.hasHeader = false
		return nil
	}

	var hdrBuf [WALHeaderSize]byte
	if _, err := w.file.ReadAt(hdrBuf[:], 0); err != nil {
		w.hasHeader = false
		return nil
	}
	walHdr, err := ParseWALHeader(hdrBuf[:])
	if err != nil || walHdr.PageSize != baseHdr.PageSize {
		w.hasHeader = false
		return nil
	}

	w.hasHeader = true
	w.hdr = walHdr
	w.committedCksum0 = walHdr.Checksum0
	w.committedCksum1 = walHdr.Checksum1
	w.stagedCksum0 = walHdr.Checksum0
	w.stagedCksum1 = walHdr.Checksum1
	w.writeCksum0 = walHdr.Checksum0
	w.writeCksum1 = walHdr.Checksum1

	frameSize := WALFrameHeaderSize + int(walHdr.PageSize) + CipherWALPayloadOverhead
	rawFrame := make([]byte, frameSize)

	// Pre-scan frame headers to determine the last committed frame index of the active WAL salt generation.
	lastCommitFrameInGen := uint32(0)
	var fhBuf [WALFrameHeaderSize]byte
	for fno, off := uint32(1), int64(WALHeaderSize); off+int64(frameSize) <= st.Size(); fno, off = fno+1, off+int64(frameSize) {
		if _, err := w.file.ReadAt(fhBuf[:], off); err != nil {
			break
		}
		fh, perr := ParseWALFrameHeader(fhBuf[:])
		if perr != nil || fh.Salt1 != walHdr.Salt1 || fh.Salt2 != walHdr.Salt2 {
			break
		}
		if fh.DBSizeAfterCommit > 0 {
			lastCommitFrameInGen = fno
		}
	}

	type stagedFrame struct {
		frameNo uint32
		pageNo  uint32
		page1   []byte
	}
	var staged []stagedFrame
	var latestPage1 []byte

	curS0, curS1 := walHdr.Checksum0, walHdr.Checksum1
	off := int64(WALHeaderSize)
	for frameNo := uint32(1); off+int64(frameSize) <= st.Size(); frameNo++ {
		if _, err := io.ReadFull(io.NewSectionReader(w.file, off, int64(frameSize)), rawFrame); err != nil {
			if frameNo <= lastCommitFrameInGen {
				return ErrEncryptedPageTampered
			}
			break
		}
		fh, pageBytes, saltMatched, err := decodeEncryptedWALFrame(w.cipher, walHdr, curS0, curS1, frameNo, rawFrame)
		if err != nil {
			if !saltMatched {
				break
			}
			if frameNo <= lastCommitFrameInGen || fh.DBSizeAfterCommit > 0 {
				return ErrEncryptedPageTampered
			}
			break
		}
		curS0, curS1 = fh.Checksum0, fh.Checksum1
		sf := stagedFrame{frameNo: frameNo, pageNo: fh.PageNumber}
		if fh.PageNumber == 1 {
			sf.page1 = pageBytes
		}
		staged = append(staged, sf)

		if fh.DBSizeAfterCommit > 0 {
			for _, s := range staged {
				w.pageFrames[s.pageNo] = append(w.pageFrames[s.pageNo], s.frameNo)
				w.framePageNos = append(w.framePageNos, s.pageNo)
				if s.pageNo == 1 && s.page1 != nil {
					latestPage1 = s.page1
				}
			}
			staged = staged[:0]
			w.maxCommittedFrame = frameNo
			w.stagedMaxFrame = frameNo
			w.committedDBPages = fh.DBSizeAfterCommit
			w.stagedDBPages = fh.DBSizeAfterCommit
			w.committedCksum0 = curS0
			w.committedCksum1 = curS1
			w.stagedCksum0 = curS0
			w.stagedCksum1 = curS1
			w.writeCksum0 = curS0
			w.writeCksum1 = curS1
		}
		off += int64(frameSize)
	}

	w.uncommittedFrames = uint32(len(staged))
	if latestPage1 != nil {
		if parsedHdr, err := ParseHeader(latestPage1); err == nil {
			parsedHdr.DatabaseSizePages = w.committedDBPages
			w.committedDBHeader = parsedHdr
		}
	} else if w.maxCommittedFrame > 0 {
		w.committedDBHeader.DatabaseSizePages = w.committedDBPages
	}
	w.stagedDBHeader = w.committedDBHeader
	return nil
}

func (p *pager) writeEncryptedFreshFile(hdr Header, page1 []byte) error {
	env := p.cipher.marshalEnvelopeHeader()
	if _, err := p.file.WriteAt(env[:], 0); err != nil {
		return err
	}
	if err := p.cipher.writeEncryptedPage(p.file, 1, page1); err != nil {
		return err
	}
	if err := p.file.Sync(); err != nil {
		return err
	}
	p.header = hdr
	p.pageCount = 1
	p.baseStore.put(1, page1)
	return nil
}

func (p *pager) writeEncryptedCommitPages(pageSize uint32) error {
	for pgno := uint32(1); pgno <= p.txPageCount; pgno++ {
		data, ok := p.txDirty[pgno]
		if !ok {
			continue
		}
		if err := p.cipher.writeEncryptedPage(p.file, pgno, data); err != nil {
			return err
		}
	}
	if p.txPageCount < p.pageCount {
		if err := p.file.Truncate(p.cipher.encryptedFileSize(p.txPageCount, pageSize)); err != nil {
			return err
		}
	}
	return p.file.Sync()
}

func openEncryptedExistingPager(p *pager, f *os.File, fileSize int64, rawKey []byte, readOnly bool) (*pager, error) {
	if len(rawKey) == 0 {
		_ = f.Close()
		return nil, fmt.Errorf("%w: database is encrypted; provide key via OpenEncrypted or _hexkey", ErrInvalidCipherKey)
	}
	if fileSize < CipherEnvelopeSize {
		_ = f.Close()
		return nil, ErrEncryptedPageTampered
	}
	var envBuf [CipherEnvelopeSize]byte
	if _, err := f.ReadAt(envBuf[:], 0); err != nil {
		_ = f.Close()
		return nil, err
	}
	pc, err := parseAndVerifyEnvelopeHeader(envBuf[:], rawKey)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	slotSize := int64(pc.pageSize) + CipherPageOverhead
	rem := fileSize - CipherEnvelopeSize
	if rem <= 0 || rem%slotSize != 0 {
		_ = f.Close()
		return nil, fmt.Errorf("%w: encrypted database file size %d is misaligned", ErrEncryptedPageTampered, fileSize)
	}
	filePages := uint32(rem / slotSize)

	pg1, err := pc.readEncryptedPage(f, 1, int(pc.pageSize), false)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	hdr, err := ParseHeader(pg1)
	if err != nil {
		_ = f.Close()
		return nil, ErrEncryptedPageTampered
	}
	if hdr.DatabaseSizePages == 0 || hdr.VersionValidFor != hdr.FileChangeCounter {
		hdr.DatabaseSizePages = filePages
	}

	p.cipher = pc
	p.header = hdr
	p.pageCount = filePages
	p.baseStore.put(1, pg1)

	hasWALFile := false
	if walInfo, werr := os.Stat(p.path + "-wal"); werr == nil && walInfo.Size() >= WALHeaderSize {
		hasWALFile = true
	}
	if hdr.WriteVersion == 2 || hdr.ReadVersion == 2 || hasWALFile {
		wal, err := acquireSharedWALWithCipher(p.path, readOnly, hdr, filePages, pc)
		if err != nil {
			_ = f.Close()
			return nil, err
		}
		wal.baseStore.put(1, pg1)
		p.wal = wal
		p.baseStore = wal.baseStore
		p.journalMode = "wal"
		maxF, _, _, dbPages, dbHdr := wal.currentCommittedState()
		p.header = dbHdr
		p.pageCount = dbPages
		if readOnly {
			p.isSnapshot = true
			p.snapWALFrame = maxF
		}
	}
	return p, nil
}

func (p *pager) refreshEncryptedFromDiskIfChanged() error {
	info, err := p.file.Stat()
	if err != nil {
		return err
	}
	slotSize := int64(p.cipher.pageSize) + CipherPageOverhead
	if info.Size() < CipherEnvelopeSize+slotSize {
		return nil
	}
	rem := info.Size() - CipherEnvelopeSize
	if rem%slotSize != 0 {
		return ErrEncryptedPageTampered
	}
	filePages := uint32(rem / slotSize)
	pg1, err := p.cipher.readEncryptedPage(p.file, 1, int(p.cipher.pageSize), false)
	if err != nil {
		return err
	}
	diskHdr, err := ParseHeader(pg1)
	if err != nil {
		return ErrEncryptedPageTampered
	}
	if diskHdr.DatabaseSizePages == 0 || diskHdr.VersionValidFor != diskHdr.FileChangeCounter {
		diskHdr.DatabaseSizePages = filePages
	}

	if p.wal != nil {
		walChanged, werr := p.wal.refreshFromDiskIfExternal(diskHdr, filePages)
		if werr != nil {
			return werr
		}
		_, _, _, dbPages, dbHdr := p.wal.currentCommittedState()
		if walChanged || dbHdr.FileChangeCounter != p.header.FileChangeCounter || dbPages != p.pageCount || dbHdr.SchemaCookie != p.header.SchemaCookie {
			p.header = dbHdr
			p.pageCount = dbPages
			if walChanged {
				p.baseStore.clear()
			}
		}
		return nil
	}

	if diskHdr.FileChangeCounter != p.header.FileChangeCounter || filePages != p.pageCount || diskHdr.SchemaCookie != p.header.SchemaCookie {
		diskHdr.DatabaseSizePages = filePages
		p.header = diskHdr
		p.pageCount = filePages
		p.baseStore.clear()
		p.baseStore.put(1, pg1)
	}
	return nil
}

func (p *pager) writeAndSyncEncryptedJournal(jPath string) error {
	var preExisting []uint32
	for pgno := uint32(1); pgno <= p.pageCount; pgno++ {
		if _, dirty := p.txDirty[pgno]; dirty {
			preExisting = append(preExisting, pgno)
		}
	}

	jf, err := os.OpenFile(jPath, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}

	var jhdr [journalSectorSize]byte
	copy(jhdr[0:8], cipherJournalMagic[:])
	binary.BigEndian.PutUint32(jhdr[8:12], uint32(len(preExisting)))
	binary.BigEndian.PutUint32(jhdr[16:20], p.pageCount)
	binary.BigEndian.PutUint32(jhdr[20:24], journalSectorSize)
	binary.BigEndian.PutUint32(jhdr[24:28], p.header.PageSize)
	copy(jhdr[32:48], p.cipher.salt[:])

	if _, err := jf.Write(jhdr[:]); err != nil {
		_ = jf.Close()
		return err
	}

	ps := int(p.header.PageSize)
	rec := make([]byte, 4+ps+CipherPageOverhead)
	for _, pgno := range preExisting {
		orig, err := p.getBasePage(pgno)
		if err != nil {
			_ = jf.Close()
			return err
		}
		binary.BigEndian.PutUint32(rec[0:4], pgno)
		nonce := rec[4 : 4+CipherNonceSize]
		if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
			_ = jf.Close()
			return err
		}
		aad := p.cipher.pageAAD(pgno, cipherRoleJournal)
		sealed := p.cipher.journAEAD.Seal(rec[4+CipherNonceSize:4+CipherNonceSize], nonce, orig, aad[:])
		if len(sealed) != ps+CipherTagSize {
			_ = jf.Close()
			return errors.New("sqlite: unexpected journal AEAD seal length")
		}
		if _, err := jf.Write(rec); err != nil {
			_ = jf.Close()
			return err
		}
	}

	if err := jf.Sync(); err != nil {
		_ = jf.Close()
		return err
	}
	return jf.Close()
}

func recoverHotJournalWithKey(dbPath string, rawKey []byte) error {
	jPath := dbPath + "-journal"
	jInfo, err := os.Stat(jPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if jInfo.Size() < journalSectorSize {
		return os.Remove(jPath)
	}

	jf, err := os.Open(jPath)
	if err != nil {
		return err
	}
	var jhdr [journalSectorSize]byte
	if _, err := io.ReadFull(jf, jhdr[:]); err != nil {
		_ = jf.Close()
		return os.Remove(jPath)
	}
	var magic [8]byte
	copy(magic[:], jhdr[0:8])
	_ = jf.Close()

	if magic != cipherJournalMagic {
		return recoverHotJournal(dbPath)
	}
	if len(rawKey) != CipherKeySize {
		return ErrInvalidCipherKey
	}

	recCount := binary.BigEndian.Uint32(jhdr[8:12])
	initialPages := binary.BigEndian.Uint32(jhdr[16:20])
	sectorSize := binary.BigEndian.Uint32(jhdr[20:24])
	pageSize := binary.BigEndian.Uint32(jhdr[24:28])
	if sectorSize < journalSectorSize {
		sectorSize = journalSectorSize
	}

	dbf, err := os.OpenFile(dbPath, os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer dbf.Close()

	var envBuf [CipherEnvelopeSize]byte
	if _, err := dbf.ReadAt(envBuf[:], 0); err != nil {
		return err
	}
	pc, err := parseAndVerifyEnvelopeHeader(envBuf[:], rawKey)
	if err != nil {
		return err
	}

	jf, err = os.Open(jPath)
	if err != nil {
		return err
	}
	defer jf.Close()
	if _, err := jf.Seek(int64(sectorSize), io.SeekStart); err != nil {
		return err
	}

	recBuf := make([]byte, 4+int(pageSize)+CipherPageOverhead)
	for i := uint32(0); i < recCount; i++ {
		if _, err := io.ReadFull(jf, recBuf); err != nil {
			break
		}
		pgno := binary.BigEndian.Uint32(recBuf[0:4])
		if pgno == 0 || (initialPages > 0 && pgno > initialPages) {
			break
		}
		aad := pc.pageAAD(pgno, cipherRoleJournal)
		plain, err := pc.journAEAD.Open(nil, recBuf[4:4+CipherNonceSize], recBuf[4+CipherNonceSize:], aad[:])
		if err != nil {
			break
		}
		if err := pc.writeEncryptedPage(dbf, pgno, plain); err != nil {
			return err
		}
	}
	if initialPages > 0 {
		if err := dbf.Truncate(pc.encryptedFileSize(initialPages, pageSize)); err != nil {
			return err
		}
	}
	if err := dbf.Sync(); err != nil {
		return err
	}
	_ = dbf.Close()
	_ = jf.Close()
	return os.Remove(jPath)
}

func extractPragmaStringArg(ec *evalContext, stmt *PragmaStmt) (string, error) {
	if stmt.HasValue && stmt.Value != nil {
		v, err := evalExpr(ec, stmt.Value)
		if err != nil {
			return "", err
		}
		return v.AsString(), nil
	}
	return stmt.Arg, nil
}

func (e *Engine) execPragmaCipherStatus() *QueryResult {
	c := e.pager.cipher
	ps := int64(e.pager.pageSize())
	if c == nil {
		return &QueryResult{
			Columns: []string{"encrypted", "cipher", "kdf_salt_hex", "page_size"},
			Rows: [][]Value{{
				IntValue(0),
				TextValue("plaintext"),
				TextValue(""),
				IntValue(ps),
			}},
		}
	}
	return &QueryResult{
		Columns: []string{"encrypted", "cipher", "kdf_salt_hex", "page_size"},
		Rows: [][]Value{{
			IntValue(1),
			TextValue(CipherName),
			TextValue(hex.EncodeToString(c.salt[:])),
			IntValue(ps),
		}},
	}
}

func (e *Engine) execPragmaHexKey(ec *evalContext, stmt *PragmaStmt) (*QueryResult, error) {
	if !stmt.HasValue && stmt.Arg == "" {
		return e.execPragmaCipherStatus(), nil
	}
	arg, err := extractPragmaStringArg(ec, stmt)
	if err != nil {
		return nil, err
	}
	rawKey, err := decodeHexKeyString(arg)
	if err != nil {
		return nil, err
	}
	if e.pager.cipher != nil {
		if hmac.Equal(rawKey, e.pager.cipher.masterKey[:]) {
			return &QueryResult{
				Columns: []string{"hexkey"},
				Rows:    [][]Value{{TextValue("ok")}},
			}, nil
		}
		return nil, fmt.Errorf("%w: database already has a different active key; use PRAGMA rekey", ErrInvalidCipherKey)
	}
	// Fresh empty database: initialize encryption cleanly in-place!
	if e.pager.currentPageCount() <= 1 && len(e.catalog.tables) == 0 && len(e.catalog.views) == 0 && len(e.catalog.vtabs) == 0 {
		if err := e.rekeyDatabaseOnline(rawKey); err != nil {
			return nil, err
		}
		return &QueryResult{
			Columns: []string{"hexkey"},
			Rows:    [][]Value{{TextValue("ok")}},
		}, nil
	}
	return nil, fmt.Errorf("%w: database is unencrypted and non-empty; use PRAGMA rekey to encrypt an existing database", ErrInvalidCipherKey)
}

func (e *Engine) execPragmaRekey(ec *evalContext, stmt *PragmaStmt) (*QueryResult, error) {
	if !stmt.HasValue && stmt.Arg == "" {
		return nil, fmt.Errorf("%w: PRAGMA rekey requires a 64-char hex key or '' for plaintext", ErrInvalidCipherKey)
	}
	arg, err := extractPragmaStringArg(ec, stmt)
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(arg)
	var newKey []byte
	if trimmed != "" {
		newKey, err = decodeHexKeyString(trimmed)
		if err != nil {
			return nil, err
		}
	}
	if err := e.rekeyDatabaseOnline(newKey); err != nil {
		return nil, err
	}
	status := "plaintext"
	if len(newKey) > 0 {
		status = CipherName
	}
	return &QueryResult{
		Columns: []string{"rekey"},
		Rows:    [][]Value{{TextValue(status)}},
	}, nil
}

// rekeyDatabaseOnline atomically re-encrypts or decrypts all pages of e (plaintext -> K1, K1 -> K2, or K1 -> plaintext).
func (e *Engine) rekeyDatabaseOnline(newRawKey []byte) error {
	root := e.rootCoordinator()
	if root.explicitTx || len(root.savepoints) > 0 || e.pager.inTx {
		return fmt.Errorf("%w: cannot execute PRAGMA rekey/hexkey within an active transaction", ErrTransactionState)
	}
	if e.pager.readOnly || e.pager.isSnapshot {
		return errors.New("sqlite: cannot rekey a read-only database")
	}

	e.shared.snapMu.Lock()
	defer e.shared.snapMu.Unlock()

	ps := uint32(e.pager.pageSize())
	var newCipher *pageCipher
	if len(newRawKey) > 0 {
		var err error
		newCipher, err = newPageCipherWithRandomSalt(newRawKey, ps)
		if err != nil {
			return err
		}
	}

	if e.pager.inMemory {
		e.pager.cipher = newCipher
		e.shared.cipher = newCipher
		return nil
	}

	wasWAL := e.pager.journalMode == "wal" && e.pager.wal != nil
	prevMode := e.pager.journalMode
	if wasWAL {
		busy, _, _, newHdr, newPages, err := e.pager.wal.checkpoint(WALCheckpointTruncate, e.pager.file)
		if err != nil {
			return err
		}
		if busy != 0 {
			return errors.New("sqlite: database is locked by active WAL snapshot readers during rekey")
		}
		if err := e.pager.wal.closeAndRemoveFiles(); err != nil {
			return err
		}
		e.pager.wal = nil
		e.shared.wal = nil
		e.pager.header = newHdr
		e.pager.pageCount = newPages
		e.pager.baseStore = newBasePageStore()
		e.pager.journalMode = "delete"
	}

	totalPages := e.pager.pageCount
	allPages := make([][]byte, totalPages)
	for pgno := uint32(1); pgno <= totalPages; pgno++ {
		pg, err := e.pager.getBasePage(pgno)
		if err != nil {
			return err
		}
		cp := make([]byte, len(pg))
		copy(cp, pg)
		allPages[pgno-1] = cp
	}

	// Ensure Page 1 header reflects non-WAL mode before writing main DB image; if wasWAL, we re-enter WAL cleanly below.
	hdr := e.pager.header
	hdr.WriteVersion = 1
	hdr.ReadVersion = 1
	hdr.DatabaseSizePages = totalPages
	hdr.FileChangeCounter++
	hdr.VersionValidFor = hdr.FileChangeCounter
	hdr.SQLiteVersion = SQLiteVersionNumber
	hb, err := hdr.MarshalBinary()
	if err != nil {
		return err
	}
	copy(allPages[0][0:HeaderSize], hb[:])

	_ = os.Remove(e.pager.path + "-journal")
	tmpPath := e.pager.path + ".rekey-tmp"
	_ = os.Remove(tmpPath)

	tf, err := os.OpenFile(tmpPath, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	writeErr := func() error {
		if newCipher != nil {
			env := newCipher.marshalEnvelopeHeader()
			if _, err := tf.WriteAt(env[:], 0); err != nil {
				return err
			}
			for pgno := uint32(1); pgno <= totalPages; pgno++ {
				if err := newCipher.writeEncryptedPage(tf, pgno, allPages[pgno-1]); err != nil {
					return err
				}
			}
		} else {
			for pgno := uint32(1); pgno <= totalPages; pgno++ {
				if _, err := tf.WriteAt(allPages[pgno-1], int64(pgno-1)*int64(ps)); err != nil {
					return err
				}
			}
		}
		return tf.Sync()
	}()
	_ = tf.Close()
	if writeErr != nil {
		_ = os.Remove(tmpPath)
		return writeErr
	}

	if e.pager.file != nil {
		_ = e.pager.file.Close()
		e.pager.file = nil
	}
	if err := os.Rename(tmpPath, e.pager.path); err != nil {
		return err
	}
	newFile, err := os.OpenFile(e.pager.path, os.O_RDWR, 0o644)
	if err != nil {
		return err
	}

	newStore := newBasePageStore()
	for pgno := uint32(1); pgno <= totalPages; pgno++ {
		newStore.put(pgno, allPages[pgno-1])
	}

	e.pager.file = newFile
	e.pager.cipher = newCipher
	e.pager.header = hdr
	e.pager.pageCount = totalPages
	e.pager.baseStore = newStore
	e.pager.journalMode = "delete"
	if !wasWAL && prevMode == "truncate" {
		e.pager.journalMode = "truncate"
	} else if !wasWAL && prevMode == "memory" {
		e.pager.journalMode = "memory"
	}

	e.shared.dbFile = newFile
	e.shared.cipher = newCipher
	e.shared.baseStore = newStore
	e.shared.wal = nil

	if wasWAL {
		if _, err := e.pager.setJournalMode("wal"); err != nil {
			return err
		}
		e.shared.wal = e.pager.wal
		e.shared.baseStore = e.pager.baseStore
	}
	return nil
}

// ============================================================================
// Capability 3: PostgreSQL / SQLite 3.33+ UPDATE ... FROM Joins & RETURNING
// ============================================================================

func buildUpdateFromSelectStmt(stmt *UpdateStmt) *SelectStmt {
	targetRef := &TableRef{
		Schema:     stmt.Schema,
		Name:       stmt.Table,
		Alias:      stmt.Alias,
		IndexedBy:  stmt.IndexedBy,
		NotIndexed: stmt.NotIndexed,
	}
	var joins []JoinClause
	if stmt.From != nil {
		joins = make([]JoinClause, 0, 1+len(stmt.Joins))
		joins = append(joins, JoinClause{
			Type:  JoinInner,
			Right: *stmt.From,
		})
		joins = append(joins, stmt.Joins...)
	}
	return &SelectStmt{
		With:  stmt.With,
		Items: []SelectItem{{Star: true, RawLabel: "*"}},
		From:  targetRef,
		Joins: joins,
		Where: stmt.Where,
	}
}

func (e *Engine) explainUpdateFromInto(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	stmt *UpdateStmt,
	params []NamedParam,
	outerCTEs map[string]bool,
) error {
	relEng, _, err := e.resolveRelationEngine(stmt.Schema, stmt.Table)
	if err != nil {
		return err
	}
	low := strings.ToLower(stmt.Table)
	if relEng.catalog.tables[low] == nil && relEng.catalog.views[low] == nil && relEng.catalog.vtabs[low] == nil {
		if stmt.Schema != "" {
			return fmt.Errorf("%w: %s.%s", ErrNoSuchTable, stmt.Schema, stmt.Table)
		}
		return fmt.Errorf("%w: %s", ErrNoSuchTable, stmt.Table)
	}

	synthSel := buildUpdateFromSelectStmt(stmt)
	updNode := b.add(parentID, fmt.Sprintf("UPDATE %s", formatExplainTableLabel(stmt.Table, stmt.Alias)))
	if err := e.explainSelectInto(ctx, b, updNode, synthSel, params, outerCTEs); err != nil {
		return err
	}
	for _, a := range stmt.Assignments {
		if err := e.explainExprSubqueries(ctx, b, updNode, a.Expr, params, outerCTEs); err != nil {
			return err
		}
	}
	return nil
}

func buildUpdateFromReturningHeader(ts *tableSchema, targetAlias string, bindings []tableBinding, items []SelectItem) []string {
	var cols []string
	for _, it := range items {
		if it.Star {
			for _, c := range ts.Columns {
				cols = append(cols, c.Name)
			}
			continue
		}
		if it.TableStar != "" {
			matched := false
			for _, b := range bindings {
				if it.SchemaStar != "" && !strings.EqualFold(it.SchemaStar, b.schemaName) {
					continue
				}
				effName := b.tableName
				if b.alias != "" {
					effName = b.alias
				}
				if strings.EqualFold(it.TableStar, effName) || (b.alias == "" && strings.EqualFold(it.TableStar, b.tableName)) {
					cols = append(cols, b.colNames...)
					matched = true
					break
				}
			}
			if !matched && (strings.EqualFold(it.TableStar, ts.Name) || (targetAlias != "" && strings.EqualFold(it.TableStar, targetAlias))) {
				for _, c := range ts.Columns {
					cols = append(cols, c.Name)
				}
			}
			continue
		}
		if it.Alias != "" {
			cols = append(cols, it.Alias)
		} else {
			cols = append(cols, it.RawLabel)
		}
	}
	return cols
}

func (e *Engine) evalUpdateFromReturningRow(
	ctx context.Context,
	ts *tableSchema,
	targetAlias string,
	bindings []tableBinding,
	joinedRow *evalRow,
	newRowID int64,
	newVals []Value,
	items []SelectItem,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) ([]Value, error) {
	postSlices := make([]rowSlice, len(joinedRow.slices))
	copy(postSlices, joinedRow.slices)
	postSlices[0] = rowSlice{
		rowid:    newRowID,
		hasRowID: !ts.WithoutRowID,
		values:   newVals,
	}
	ec := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: bindings,
		row:      &evalRow{slices: postSlices},
		cteScope: cteScope,
	}

	var out []Value
	for _, it := range items {
		if it.Star {
			out = append(out, cloneValueSlice(newVals)...)
			continue
		}
		if it.TableStar != "" {
			matched := false
			for bi, b := range bindings {
				if it.SchemaStar != "" && !strings.EqualFold(it.SchemaStar, b.schemaName) {
					continue
				}
				effName := b.tableName
				if b.alias != "" {
					effName = b.alias
				}
				if strings.EqualFold(it.TableStar, effName) || (b.alias == "" && strings.EqualFold(it.TableStar, b.tableName)) {
					if postSlices[bi].isNullRow {
						for range b.colNames {
							out = append(out, NullValue())
						}
					} else {
						out = append(out, cloneValueSlice(postSlices[bi].values)...)
					}
					matched = true
					break
				}
			}
			if !matched {
				return nil, fmt.Errorf("%w: no such table: %s", ErrNoSuchTable, it.TableStar)
			}
			continue
		}
		v, err := evalExpr(ec, it.Expr)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (e *Engine) execUpdateFromStmt(ctx context.Context, stmt *UpdateStmt, params []NamedParam) (*QueryResult, error) {
	targetEng, _, err := e.resolveRelationEngine(stmt.Schema, stmt.Table)
	if err != nil {
		return nil, err
	}
	return e.runTargetMutatingOp(targetEng, func() (*QueryResult, error) {
		return e.execUpdateFromInTx(ctx, targetEng, stmt, params)
	})
}

func (e *Engine) execUpdateFromInTx(
	ctx context.Context,
	targetEng *Engine,
	stmt *UpdateStmt,
	params []NamedParam,
) (*QueryResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	tblLow := strings.ToLower(stmt.Table)
	ts := targetEng.catalog.tables[tblLow]
	if ts == nil {
		if vs := targetEng.catalog.views[tblLow]; vs != nil {
			return nil, fmt.Errorf("%w: cannot UPDATE view %s with FROM clause", ErrConstraint, vs.Name)
		}
		return nil, fmt.Errorf("%w: %s", ErrNoSuchTable, stmt.Table)
	}

	// Validate assignment target columns up front before scanning/joining.
	modCols := make(map[string]bool, len(stmt.Assignments))
	for _, a := range stmt.Assignments {
		cLow := strings.ToLower(a.Column)
		if ci, ok := ts.ColIndex[cLow]; ok {
			if ts.Columns[ci].IsGenerated {
				return nil, fmt.Errorf("%w: cannot UPDATE generated column %q", ErrConstraint, ts.Columns[ci].Name)
			}
			modCols[cLow] = true
		} else if !ts.WithoutRowID && isRowIDPseudoCol(cLow) {
			modCols[cLow] = true
			if ts.RowIDColIdx >= 0 {
				modCols[strings.ToLower(ts.Columns[ts.RowIDColIdx].Name)] = true
			}
		} else {
			return nil, fmt.Errorf("%w: %s", ErrNoSuchColumn, a.Column)
		}
	}

	var cteScope map[string]*materializedCTE
	if stmt.With != nil {
		var err error
		cteScope, err = e.materializeWithClause(ctx, stmt.With, params, nil)
		if err != nil {
			return nil, err
		}
	}

	synthSel := buildUpdateFromSelectStmt(stmt)
	bindings, joinedRows, err := e.execSelectFromAndJoins(ctx, synthSel, params, cteScope)
	if err != nil {
		return nil, err
	}

	// Filter remaining WHERE conjuncts (execSelectFromAndJoins pushes down sargable/segment conjuncts,
	// and we verify full stmt.Where satisfaction across the complete joined tuple).
	filterEC := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: bindings,
		cteScope: cteScope,
	}

	type matchedTarget struct {
		rowid     int64
		pkVals    []Value
		oldVals   []Value
		joinedRow *evalRow
	}

	var matched []matchedTarget
	seenTarget := make(map[string]bool, len(joinedRows))
	var rowidKeyBuf [8]byte

	for _, jr := range joinedRows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(jr.slices) == 0 || jr.slices[0].isNullRow {
			continue
		}
		if stmt.Where != nil {
			filterEC.row = jr
			wv, err := evalExpr(filterEC, stmt.Where)
			if err != nil {
				return nil, err
			}
			if !isTruthyWhere(wv) {
				continue
			}
		}

		tSlice := jr.slices[0]
		var dedupKey string
		var pkVals []Value
		if ts.WithoutRowID {
			pkVals = extractPKValues(ts, tSlice.values)
			dedupKey = canonicalPKKey(pkVals)
		} else {
			binary.BigEndian.PutUint64(rowidKeyBuf[:], uint64(tSlice.rowid))
			dedupKey = string(rowidKeyBuf[:])
		}
		// SQLite 3.33+ UPDATE ... FROM deterministic single-update-per-target-row semantics:
		// each matched target row is updated once per statement against the pre-update snapshot.
		if seenTarget[dedupKey] {
			continue
		}
		seenTarget[dedupKey] = true

		matched = append(matched, matchedTarget{
			rowid:     tSlice.rowid,
			pkVals:    pkVals,
			oldVals:   cloneValueSlice(tSlice.values),
			joinedRow: jr,
		})
	}

	// Sort matched targets deterministically by target rowid / WITHOUT ROWID PK tuple.
	sort.Slice(matched, func(i, j int) bool {
		if ts.WithoutRowID {
			return comparePKTuples(matched[i].pkVals, matched[j].pkVals) < 0
		}
		return matched[i].rowid < matched[j].rowid
	})

	var retCols []string
	var retRows [][]Value
	if len(stmt.Returning) > 0 {
		retCols = buildUpdateFromReturningHeader(ts, stmt.Alias, bindings, stmt.Returning)
	}

	assignEC := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: bindings,
		cteScope: cteScope,
	}

	var affected int64
	for _, mt := range matched {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		assignEC.row = mt.joinedRow

		if ts.WithoutRowID {
			newVals, err := targetEng.evalWithoutRowIDAssignments(assignEC, ts, mt.oldVals, stmt.Assignments)
			if err != nil {
				return nil, err
			}
			scope := &triggerRowScope{
				withoutRowID: true,
				hasOld:       true,
				oldCols:      buildTriggerColMap(ts.Columns, mt.oldVals),
				hasNew:       true,
				newCols:      buildTriggerColMap(ts.Columns, newVals),
			}
			skippedBefore, err := targetEng.fireRowTriggers(ctx, ts.Name, TriggerBefore, TriggerUpdate, modCols, scope)
			if err != nil {
				return nil, err
			}
			if skippedBefore {
				continue
			}
			if err := targetEng.updateWithoutRowIDSingleRowWithDepth(ctx, ts, mt.pkVals, mt.oldVals, newVals, params, 0); err != nil {
				return nil, err
			}
			affected++
			if _, err := targetEng.fireRowTriggers(ctx, ts.Name, TriggerAfter, TriggerUpdate, modCols, scope); err != nil {
				return nil, err
			}
			if len(stmt.Returning) > 0 {
				rRow, err := e.evalUpdateFromReturningRow(ctx, ts, stmt.Alias, bindings, mt.joinedRow, 0, newVals, stmt.Returning, params, cteScope)
				if err != nil {
					return nil, err
				}
				retRows = append(retRows, rRow)
			}
			continue
		}

		newRowID, newVals, err := targetEng.evalRowAssignments(assignEC, ts, mt.rowid, mt.oldVals, stmt.Assignments)
		if err != nil {
			return nil, err
		}
		scope := &triggerRowScope{
			hasOld:      true,
			oldRowID:    mt.rowid,
			hasOldRowID: true,
			oldCols:     buildTriggerColMap(ts.Columns, mt.oldVals),
			hasNew:      true,
			newRowID:    newRowID,
			hasNewRowID: true,
			newCols:     buildTriggerColMap(ts.Columns, newVals),
		}
		skippedBefore, err := targetEng.fireRowTriggers(ctx, ts.Name, TriggerBefore, TriggerUpdate, modCols, scope)
		if err != nil {
			return nil, err
		}
		if skippedBefore {
			continue
		}
		if err := targetEng.updateSingleRowWithDepth(ctx, ts, mt.rowid, mt.oldVals, newRowID, newVals, params, 0); err != nil {
			return nil, err
		}
		affected++
		if _, err := targetEng.fireRowTriggers(ctx, ts.Name, TriggerAfter, TriggerUpdate, modCols, scope); err != nil {
			return nil, err
		}
		if len(stmt.Returning) > 0 {
			rRow, err := e.evalUpdateFromReturningRow(ctx, ts, stmt.Alias, bindings, mt.joinedRow, newRowID, newVals, stmt.Returning, params, cteScope)
			if err != nil {
				return nil, err
			}
			retRows = append(retRows, rRow)
		}
	}

	root := e.rootCoordinator()
	targetEng.setLastChanges(affected)
	root.setLastChanges(affected)
	return &QueryResult{
		Columns:  retCols,
		Rows:     retRows,
		LastID:   root.getLastInsertID(),
		Affected: affected,
	}, nil
}
