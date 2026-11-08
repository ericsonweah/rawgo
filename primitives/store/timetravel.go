package store

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ErrHistoricalSnapshotNotFound indicates that the requested historical TxID or timestamp
// is not available in the retained MVCC history.
var ErrHistoricalSnapshotNotFound = errors.New("store: historical MVCC snapshot not found for requested TxID or timestamp")

// ErrTimeTravelReadOnly indicates that a write operation (Create, Save, Update, Delete, Upsert, etc.)
// was attempted on a time-travel historical query (`AsOfTx` / `AsOfTime`).
var ErrTimeTravelReadOnly = errors.New("store: write operation not permitted on a time-travel historical query")

// ColumnDiff records the before and after values of a single modified column in a RecordDiff.
type ColumnDiff struct {
	Old any `json:"old"`
	New any `json:"new"`
}

// RecordDiff describes a single row-level change ("created", "updated", "deleted", "restored")
// between two database states or within a committed transaction.
type RecordDiff struct {
	Table        string                `json:"table"`
	RecordID     string                `json:"record_id"`
	ChangeType   string                `json:"change_type"` // "created", "updated", "deleted", "restored"
	Before       Record                `json:"before,omitempty"`
	After        Record                `json:"after,omitempty"`
	DirtyColumns []string              `json:"dirty_columns,omitempty"`
	ColumnDiffs  map[string]ColumnDiff `json:"column_diffs,omitempty"`
}

// TxAuditEntry captures the complete MVCC point-in-time snapshot and record-level diffs
// for a single committed transaction (TxID).
type TxAuditEntry struct {
	TxID         uint64                          `json:"tx_id"`
	CommittedAt  time.Time                       `json:"committed_at"`
	NodeID       string                          `json:"node_id,omitempty"`
	Term         uint64                          `json:"term,omitempty"`
	FencingToken uint64                          `json:"fencing_token,omitempty"`
	DirtyTables  []string                        `json:"dirty_tables"`
	Diffs        []RecordDiff                    `json:"diffs,omitempty"`
	Tables       map[string]*ReplicatedTableData `json:"tables,omitempty"`
	Checksum     string                          `json:"checksum"`
}

// ModelVersion represents a single historical version of a typed Eloquent model T
// captured at a specific committed transaction (TxID).
type ModelVersion[T any] struct {
	TxID         uint64                `json:"tx_id"`
	CommittedAt  time.Time             `json:"committed_at"`
	NodeID       string                `json:"node_id,omitempty"`
	ChangeType   string                `json:"change_type"` // "created", "updated", "deleted", "restored"
	Model        *T                    `json:"model,omitempty"`
	DirtyColumns []string              `json:"dirty_columns,omitempty"`
	ColumnDiffs  map[string]ColumnDiff `json:"column_diffs,omitempty"`
}

// SetMVCCRetention configures the maximum number of historical MVCC transaction snapshots
// retained by db (default 256).
func (db *DB) SetMVCCRetention(maxVersions int) {
	if db == nil || maxVersions <= 0 {
		return
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	db.mvccRetention = maxVersions
	if len(db.mvccHistory) > db.mvccRetention {
		db.mvccHistory = append([]TxAuditEntry(nil), db.mvccHistory[len(db.mvccHistory)-db.mvccRetention:]...)
	}
}

// MVCCRetention returns the maximum number of historical MVCC transaction snapshots retained by db.
func (db *DB) MVCCRetention() int {
	if db == nil {
		return 0
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	if db.mvccRetention <= 0 {
		return 256
	}
	return db.mvccRetention
}

func (db *DB) effectiveMVCCRetentionLocked() int {
	if db.mvccRetention <= 0 {
		return 256
	}
	return db.mvccRetention
}

func redactRecordForAudit(table string, rec Record) Record {
	if rec == nil {
		return nil
	}
	out := rec.Clone()
	if meta := lookupTableMeta(table); meta != nil {
		for _, fm := range meta.Fields {
			if fm.Hidden {
				delete(out, fm.Column)
			}
		}
	}
	return out
}

func (db *DB) computeTransactionRecordDiffsLocked(prevTables, nextTables map[string]*tableData, candidateTables []string) []RecordDiff {
	tableSet := make(map[string]bool)
	if len(candidateTables) > 0 {
		for _, t := range candidateTables {
			if clean := strings.TrimSpace(t); clean != "" {
				tableSet[clean] = true
			}
		}
	} else {
		for t := range prevTables {
			tableSet[t] = true
		}
		for t := range nextTables {
			tableSet[t] = true
		}
	}

	sortedTables := make([]string, 0, len(tableSet))
	for t := range tableSet {
		sortedTables = append(sortedTables, t)
	}
	sort.Strings(sortedTables)

	var out []RecordDiff
	for _, tName := range sortedTables {
		var oldRecs, newRecs map[string]Record
		if prevTables != nil && prevTables[tName] != nil {
			oldRecs = prevTables[tName].Records
		}
		if nextTables != nil && nextTables[tName] != nil {
			newRecs = nextTables[tName].Records
		}

		meta := lookupTableMeta(tName)
		hiddenCols := make(map[string]bool)
		softDeleteCol := ""
		if meta != nil {
			for _, fm := range meta.Fields {
				if fm.Hidden {
					hiddenCols[fm.Column] = true
				}
			}
			if meta.SoftDeleteField != nil {
				softDeleteCol = meta.SoftDeleteField.Column
			}
		}

		idSet := make(map[string]bool, len(oldRecs)+len(newRecs))
		for id := range oldRecs {
			idSet[id] = true
		}
		for id := range newRecs {
			idSet[id] = true
		}
		ids := make([]string, 0, len(idSet))
		for id := range idSet {
			ids = append(ids, id)
		}
		sort.Strings(ids)

		for _, id := range ids {
			oldRec, hadOld := oldRecs[id]
			newRec, hasNew := newRecs[id]
			switch {
			case !hadOld && hasNew:
				out = append(out, RecordDiff{
					Table:      tName,
					RecordID:   id,
					ChangeType: "created",
					After:      redactRecordForAudit(tName, newRec),
				})
			case hadOld && !hasNew:
				out = append(out, RecordDiff{
					Table:      tName,
					RecordID:   id,
					ChangeType: "deleted",
					Before:     redactRecordForAudit(tName, oldRec),
				})
			case hadOld && hasNew:
				colSet := make(map[string]bool, len(oldRec)+len(newRec))
				for k := range oldRec {
					colSet[k] = true
				}
				for k := range newRec {
					colSet[k] = true
				}
				var dirtyCols []string
				colDiffs := make(map[string]ColumnDiff)
				for col := range colSet {
					ov := oldRec[col]
					nv := newRec[col]
					if fmt.Sprint(ov) != fmt.Sprint(nv) {
						dirtyCols = append(dirtyCols, col)
						if hiddenCols[col] {
							colDiffs[col] = ColumnDiff{Old: "[REDACTED]", New: "[REDACTED]"}
						} else {
							colDiffs[col] = ColumnDiff{Old: ov, New: nv}
						}
					}
				}
				if len(dirtyCols) == 0 {
					continue
				}
				sort.Strings(dirtyCols)
				changeType := "updated"
				if softDeleteCol != "" {
					oldDel := strings.TrimSpace(oldRec.String(softDeleteCol))
					newDel := strings.TrimSpace(newRec.String(softDeleteCol))
					if oldDel == "" && newDel != "" {
						changeType = "deleted"
					} else if oldDel != "" && newDel == "" {
						changeType = "restored"
					}
				}
				out = append(out, RecordDiff{
					Table:        tName,
					RecordID:     id,
					ChangeType:   changeType,
					Before:       redactRecordForAudit(tName, oldRec),
					After:        redactRecordForAudit(tName, newRec),
					DirtyColumns: dirtyCols,
					ColumnDiffs:  colDiffs,
				})
			}
		}
	}
	return out
}

func (db *DB) recordMVCCCommitLocked(txID uint64, committedAt time.Time, prevTables, nextTables map[string]*tableData, dirtyNames []string) {
	if committedAt.IsZero() {
		committedAt = time.Now().UTC()
	}
	diffs := db.computeTransactionRecordDiffsLocked(prevTables, nextTables, dirtyNames)
	repTables := make(map[string]*ReplicatedTableData, len(nextTables))
	for tName, td := range nextTables {
		if td != nil {
			repTables[tName] = tableDataToReplicated(td)
		}
	}
	if len(dirtyNames) == 0 && len(diffs) > 0 {
		seen := make(map[string]bool)
		for _, d := range diffs {
			if !seen[d.Table] {
				seen[d.Table] = true
				dirtyNames = append(dirtyNames, d.Table)
			}
		}
		sort.Strings(dirtyNames)
	}
	sum, _ := ComputeSnapshotChecksum(txID, repTables)
	entry := TxAuditEntry{
		TxID:         txID,
		CommittedAt:  committedAt,
		NodeID:       db.nodeID,
		Term:         db.replicationTerm,
		FencingToken: db.fencingToken,
		DirtyTables:  append([]string(nil), dirtyNames...),
		Diffs:        diffs,
		Tables:       repTables,
		Checksum:     sum,
	}

	retention := db.effectiveMVCCRetentionLocked()
	replaced := false
	for i := len(db.mvccHistory) - 1; i >= 0; i-- {
		if db.mvccHistory[i].TxID == txID {
			db.mvccHistory[i] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		db.mvccHistory = append(db.mvccHistory, entry)
		sort.Slice(db.mvccHistory, func(i, j int) bool {
			return db.mvccHistory[i].TxID < db.mvccHistory[j].TxID
		})
	}
	if len(db.mvccHistory) > retention {
		db.mvccHistory = append([]TxAuditEntry(nil), db.mvccHistory[len(db.mvccHistory)-retention:]...)
	}

	if db.mvccFile != nil {
		if line, err := json.Marshal(entry); err == nil {
			line = append(line, '\n')
			_, _ = db.mvccFile.Write(line)
			_ = db.mvccFile.Sync()
		}
	}
}

func (db *DB) recoverMVCCHistoryLocked() error {
	mvccPath := filepath.Join(db.dir, "mvcc.log")
	f, err := os.Open(mvccPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if db.lastTxID > 0 && len(db.tables) > 0 {
				repTables := make(map[string]*ReplicatedTableData, len(db.tables))
				var dirty []string
				for tName, td := range db.tables {
					if td != nil {
						repTables[tName] = tableDataToReplicated(td)
						dirty = append(dirty, tName)
					}
				}
				sort.Strings(dirty)
				sum, _ := ComputeSnapshotChecksum(db.lastTxID, repTables)
				db.mvccHistory = []TxAuditEntry{{
					TxID:        db.lastTxID,
					CommittedAt: time.Now().UTC(),
					DirtyTables: dirty,
					Tables:      repTables,
					Checksum:    sum,
				}}
			}
			return nil
		}
		return fmt.Errorf("store: read mvcc.log: %w", err)
	}
	defer f.Close()

	retention := db.effectiveMVCCRetentionLocked()
	byTx := make(map[uint64]TxAuditEntry)
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 32*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var entry TxAuditEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			break
		}
		if entry.Checksum != "" && len(entry.Tables) > 0 {
			if expected, cErr := ComputeSnapshotChecksum(entry.TxID, entry.Tables); cErr != nil || expected != entry.Checksum {
				break
			}
		}
		byTx[entry.TxID] = entry
	}
	entries := make([]TxAuditEntry, 0, len(byTx))
	for _, e := range byTx {
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].TxID < entries[j].TxID
	})
	if len(entries) > retention {
		entries = entries[len(entries)-retention:]
	}
	db.mvccHistory = entries
	return nil
}

func cloneTxAuditEntry(in TxAuditEntry, includeTables bool) TxAuditEntry {
	out := TxAuditEntry{
		TxID:         in.TxID,
		CommittedAt:  in.CommittedAt,
		NodeID:       in.NodeID,
		Term:         in.Term,
		FencingToken: in.FencingToken,
		DirtyTables:  append([]string(nil), in.DirtyTables...),
		Checksum:     in.Checksum,
	}
	if len(in.Diffs) > 0 {
		out.Diffs = make([]RecordDiff, len(in.Diffs))
		for i, d := range in.Diffs {
			cd := RecordDiff{
				Table:        d.Table,
				RecordID:     d.RecordID,
				ChangeType:   d.ChangeType,
				Before:       d.Before.Clone(),
				After:        d.After.Clone(),
				DirtyColumns: append([]string(nil), d.DirtyColumns...),
			}
			if len(d.ColumnDiffs) > 0 {
				cd.ColumnDiffs = make(map[string]ColumnDiff, len(d.ColumnDiffs))
				for k, v := range d.ColumnDiffs {
					cd.ColumnDiffs[k] = v
				}
			}
			out.Diffs[i] = cd
		}
	}
	if includeTables && len(in.Tables) > 0 {
		out.Tables = make(map[string]*ReplicatedTableData, len(in.Tables))
		for tName, rtd := range in.Tables {
			if rtd != nil {
				out.Tables[tName] = tableDataToReplicated(rtd.toTableData())
			}
		}
	}
	return out
}

func (db *DB) resolveHistoricalTablesLocked(asOfTx *uint64, asOfTime *time.Time) (map[string]*tableData, uint64, time.Time, error) {
	if asOfTx != nil {
		targetTx := *asOfTx
		if targetTx == 0 {
			return make(map[string]*tableData), 0, time.Time{}, nil
		}
		if targetTx > db.lastTxID {
			return nil, 0, time.Time{}, fmt.Errorf("%w: requested tx_id=%d > current last_tx_id=%d", ErrHistoricalSnapshotNotFound, targetTx, db.lastTxID)
		}
		for i := len(db.mvccHistory) - 1; i >= 0; i-- {
			e := db.mvccHistory[i]
			if e.TxID == targetTx {
				tables := make(map[string]*tableData, len(e.Tables))
				for tName, rtd := range e.Tables {
					if rtd != nil {
						tables[tName] = rtd.toTableData()
					}
				}
				return tables, e.TxID, e.CommittedAt, nil
			}
		}
		if targetTx == db.lastTxID {
			tables := make(map[string]*tableData, len(db.tables))
			for tName, td := range db.tables {
				if td != nil {
					tables[tName] = td.clone()
				}
			}
			return tables, db.lastTxID, time.Now().UTC(), nil
		}
		return nil, 0, time.Time{}, fmt.Errorf("%w: tx_id=%d not in retained MVCC history", ErrHistoricalSnapshotNotFound, targetTx)
	}

	if asOfTime != nil {
		targetTS := asOfTime.UTC()
		if len(db.mvccHistory) == 0 {
			if db.lastTxID == 0 {
				return make(map[string]*tableData), 0, targetTS, nil
			}
			return nil, 0, time.Time{}, fmt.Errorf("%w: no MVCC history available for timestamp %s", ErrHistoricalSnapshotNotFound, targetTS.Format(time.RFC3339Nano))
		}
		var matched *TxAuditEntry
		for i := len(db.mvccHistory) - 1; i >= 0; i-- {
			if !db.mvccHistory[i].CommittedAt.After(targetTS) {
				matched = &db.mvccHistory[i]
				break
			}
		}
		if matched == nil {
			// If targetTS precedes the very first transaction (TxID 1), the database state was empty (TxID 0).
			if db.mvccHistory[0].TxID <= 1 {
				return make(map[string]*tableData), 0, targetTS, nil
			}
			return nil, 0, time.Time{}, fmt.Errorf("%w: timestamp %s predates earliest retained MVCC snapshot (tx_id=%d at %s)",
				ErrHistoricalSnapshotNotFound, targetTS.Format(time.RFC3339Nano), db.mvccHistory[0].TxID, db.mvccHistory[0].CommittedAt.Format(time.RFC3339Nano))
		}
		tables := make(map[string]*tableData, len(matched.Tables))
		for tName, rtd := range matched.Tables {
			if rtd != nil {
				tables[tName] = rtd.toTableData()
			}
		}
		return tables, matched.TxID, matched.CommittedAt, nil
	}

	tables := make(map[string]*tableData, len(db.tables))
	for tName, td := range db.tables {
		if td != nil {
			tables[tName] = td.clone()
		}
	}
	return tables, db.lastTxID, time.Now().UTC(), nil
}

// WithHistoricalReadTx executes fn against an isolated read-only historical MVCC snapshot resolved by asOfTx or asOfTime.
func (db *DB) WithHistoricalReadTx(ctx context.Context, asOfTx *uint64, asOfTime *time.Time, fn func(tx *Tx) error) error {
	if db == nil {
		return ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	db.mu.RLock()
	if db.closed {
		db.mu.RUnlock()
		return ErrClosed
	}
	tables, _, _, err := db.resolveHistoricalTablesLocked(asOfTx, asOfTime)
	db.mu.RUnlock()
	if err != nil {
		return err
	}
	tx := &Tx{
		ctx:      ctx,
		db:       db,
		readOnly: true,
		tables:   tables,
	}
	return fn(tx)
}

// WithAsOfTx executes fn within an isolated read-only snapshot transaction as of historical transaction ID txID.
func (db *DB) WithAsOfTx(ctx context.Context, txID uint64, fn func(tx *Tx) error) error {
	return db.WithHistoricalReadTx(ctx, &txID, nil, fn)
}

// WithAsOfTime executes fn within an isolated read-only snapshot transaction as of timestamp ts.
func (db *DB) WithAsOfTime(ctx context.Context, ts time.Time, fn func(tx *Tx) error) error {
	utc := ts.UTC()
	return db.WithHistoricalReadTx(ctx, nil, &utc, fn)
}

// ResolveTxAtTime returns the highest committed TxID at or before ts (or 0 if ts precedes TxID 1).
func (db *DB) ResolveTxAtTime(ts time.Time) (uint64, error) {
	if db == nil {
		return 0, ErrClosed
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	if db.closed {
		return 0, ErrClosed
	}
	utc := ts.UTC()
	_, txID, _, err := db.resolveHistoricalTablesLocked(nil, &utc)
	return txID, err
}

// TxHistory returns committed transaction audit entries with TxID > sinceTxID in ascending TxID order.
func (db *DB) TxHistory(sinceTxID uint64, limit int) []TxAuditEntry {
	if db == nil {
		return nil
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	var out []TxAuditEntry
	for _, e := range db.mvccHistory {
		if e.TxID > sinceTxID {
			out = append(out, cloneTxAuditEntry(e, false))
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out
}

// InspectTxDiff returns the transaction audit entry and record-level diffs for a specific committed txID.
func (db *DB) InspectTxDiff(txID uint64) (TxAuditEntry, error) {
	if db == nil {
		return TxAuditEntry{}, ErrClosed
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	if db.closed {
		return TxAuditEntry{}, ErrClosed
	}
	for i := len(db.mvccHistory) - 1; i >= 0; i-- {
		if db.mvccHistory[i].TxID == txID {
			return cloneTxAuditEntry(db.mvccHistory[i], false), nil
		}
	}
	return TxAuditEntry{}, fmt.Errorf("%w: tx_id=%d", ErrHistoricalSnapshotNotFound, txID)
}

// DiffBetweenTx computes the net record-level and column-level diffs across all tables between fromTxID and toTxID.
func (db *DB) DiffBetweenTx(fromTxID, toTxID uint64) ([]RecordDiff, error) {
	if db == nil {
		return nil, ErrClosed
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	if db.closed {
		return nil, ErrClosed
	}
	fromTables, _, _, err := db.resolveHistoricalTablesLocked(&fromTxID, nil)
	if err != nil {
		return nil, err
	}
	toTables, _, _, err := db.resolveHistoricalTablesLocked(&toTxID, nil)
	if err != nil {
		return nil, err
	}
	return db.computeTransactionRecordDiffsLocked(fromTables, toTables, nil), nil
}

// ReplayAuditLog streams committed TxAuditEntry records in chronological TxID order within [fromTxID, toTxID]
// (when toTxID == 0, replays through LastTxID) into fn.
func (db *DB) ReplayAuditLog(ctx context.Context, fromTxID, toTxID uint64, fn func(entry TxAuditEntry) error) (int, error) {
	if db == nil {
		return 0, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	db.mu.RLock()
	if db.closed {
		db.mu.RUnlock()
		return 0, ErrClosed
	}
	if toTxID == 0 {
		toTxID = db.lastTxID
	}
	var matching []TxAuditEntry
	for _, e := range db.mvccHistory {
		if e.TxID >= fromTxID && e.TxID <= toTxID {
			matching = append(matching, cloneTxAuditEntry(e, true))
		}
	}
	db.mu.RUnlock()

	count := 0
	for _, entry := range matching {
		if err := ctx.Err(); err != nil {
			return count, err
		}
		if fn != nil {
			if err := fn(entry); err != nil {
				return count, err
			}
		}
		count++
	}
	return count, nil
}

// RecoverToTx performs an atomic Point-in-Time Recovery (PITR) restoring all database tables
// to their exact state at targetTxID as a new durable ACID transaction, emitting ModelEvents
// and WAL replication frames so live queries, search/vector RAG indexes, and cluster replicas converge.
func (db *DB) RecoverToTx(ctx context.Context, targetTxID uint64) (uint64, error) {
	return db.recoverToHistoricalState(ctx, &targetTxID, nil)
}

// RecoverToTime performs an atomic Point-in-Time Recovery (PITR) restoring all database tables
// to their exact state as of targetTime as a new durable ACID transaction.
func (db *DB) RecoverToTime(ctx context.Context, targetTime time.Time) (uint64, error) {
	utc := targetTime.UTC()
	return db.recoverToHistoricalState(ctx, nil, &utc)
}

func (db *DB) recoverToHistoricalState(ctx context.Context, asOfTx *uint64, asOfTime *time.Time) (uint64, error) {
	if db == nil {
		return 0, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	var newTxID uint64
	var derivedEvents []ModelEvent
	var repFrame *WALReplicationFrame

	err := func() error {
		db.mu.Lock()
		defer db.mu.Unlock()
		if db.closed {
			return ErrClosed
		}
		if db.readOnlyReplica {
			return ErrReadOnlyReplica
		}

		targetTables, resolvedTxID, _, rErr := db.resolveHistoricalTablesLocked(asOfTx, asOfTime)
		if rErr != nil {
			return rErr
		}

		allTableNames := make(map[string]bool, len(db.tables)+len(targetTables))
		for tName := range db.tables {
			allTableNames[tName] = true
		}
		for tName := range targetTables {
			allTableNames[tName] = true
		}
		var dirtyNames []string
		for tName := range allTableNames {
			dirtyNames = append(dirtyNames, tName)
		}
		sort.Strings(dirtyNames)

		nextTxID := db.lastTxID + 1
		now := time.Now().UTC()

		// Preserve empty table schemas when recovering to TxID 0 so registered tables remain queryable.
		restoredTables := make(map[string]*tableData, len(allTableNames))
		changedTables := make(map[string]*tableData, len(allTableNames))
		for _, tName := range dirtyNames {
			oldTD := db.tables[tName]
			newTD := targetTables[tName]
			if newTD == nil && oldTD != nil {
				emptyCols := make([]ColumnDef, len(oldTD.Schema.Columns))
				copy(emptyCols, oldTD.Schema.Columns)
				newTD = &tableData{
					Schema:  TableSchema{Name: oldTD.Schema.Name, Columns: emptyCols},
					Records: make(map[string]Record),
				}
				newTD.rebuildIndexes()
			} else if newTD != nil {
				newTD = newTD.clone()
			}
			if newTD != nil {
				restoredTables[tName] = newTD
				changedTables[tName] = newTD
			}
			evs := db.diffTableRecordsToModelEventsLocked(tName, oldTD, newTD, db.nodeID, nextTxID, now)
			derivedEvents = append(derivedEvents, evs...)
		}

		checksum, cErr := computeFrameChecksum(nextTxID, changedTables)
		if cErr != nil {
			return cErr
		}
		frame := walFrame{
			TxID:        nextTxID,
			CommittedAt: now,
			Tables:      changedTables,
			Checksum:    checksum,
		}
		candidateRepFrame := db.buildWALReplicationFrameLocked(frame)
		concern := db.writeConcern
		quorumFn := db.quorumCommitter
		if (concern == WriteConcernMajority || concern == WriteConcernAll) && quorumFn != nil {
			db.mu.Unlock()
			qErr := quorumFn(ctx, *candidateRepFrame, concern)
			db.mu.Lock()
			if qErr != nil {
				return qErr
			}
			if db.closed {
				return ErrClosed
			}
			if db.readOnlyReplica {
				return ErrReadOnlyReplica
			}
		}

		if db.walFile != nil {
			line, mErr := json.Marshal(frame)
			if mErr != nil {
				return mErr
			}
			line = append(line, '\n')
			if _, wErr := db.walFile.Write(line); wErr != nil {
				return fmt.Errorf("store: write wal on PITR: %w", wErr)
			}
			if sErr := db.walFile.Sync(); sErr != nil {
				return fmt.Errorf("store: sync wal on PITR: %w", sErr)
			}
		}

		db.recordMVCCCommitLocked(nextTxID, now, db.tables, restoredTables, dirtyNames)
		db.lastTxID = nextTxID
		db.tables = restoredTables
		newTxID = nextTxID
		repFrame = candidateRepFrame
		_ = resolvedTxID

		return db.writeCheckpointLocked()
	}()
	if err != nil {
		return 0, err
	}

	if repFrame != nil {
		db.WALReplication().PublishLocal(ctx, *repFrame)
	}
	for _, ev := range derivedEvents {
		ev.Committed = true
		ev.Replicated = false
		db.ModelEvents().Publish(ctx, ev)
	}
	db.emitEvent(ctx, "store.pitr.recovered", map[string]any{
		"new_tx_id": newTxID,
	})
	return newTxID, nil
}

// History returns the chronological MVCC version history of the model with primary key id,
// hydrating each historical version of T at its committed transaction state.
func (mq *ModelQuery[T]) History(ctx context.Context, id string) ([]ModelVersion[T], error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	db := mq.effectiveDB()
	if db == nil {
		return nil, ErrClosed
	}
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return nil, nil
	}

	db.mu.RLock()
	if db.closed {
		db.mu.RUnlock()
		return nil, ErrClosed
	}
	entries := make([]TxAuditEntry, len(db.mvccHistory))
	for i, e := range db.mvccHistory {
		entries[i] = cloneTxAuditEntry(e, true)
	}
	db.mu.RUnlock()

	var versions []ModelVersion[T]
	for _, entry := range entries {
		for _, diff := range entry.Diffs {
			if diff.Table != mq.table || diff.RecordID != cleanID {
				continue
			}
			ver := ModelVersion[T]{
				TxID:         entry.TxID,
				CommittedAt:  entry.CommittedAt,
				NodeID:       entry.NodeID,
				ChangeType:   diff.ChangeType,
				DirtyColumns: append([]string(nil), diff.DirtyColumns...),
				ColumnDiffs:  diff.ColumnDiffs,
			}
			var rawRec Record
			if rtd, ok := entry.Tables[mq.table]; ok && rtd != nil {
				if r, exists := rtd.Records[cleanID]; exists {
					rawRec = r
				}
			}
			if rawRec == nil && len(diff.After) > 0 {
				rawRec = diff.After
			}
			if rawRec != nil && mq.meta != nil {
				hydrated := recordToStructValueWithDB(rawRec, mq.meta, db).Interface().(T)
				ver.Model = &hydrated
			}
			versions = append(versions, ver)
		}
	}
	return versions, nil
}
