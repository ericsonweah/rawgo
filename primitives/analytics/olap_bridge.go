package analytics

import (
	"sort"
	"strings"
)

// TableNames returns a sorted slice of all table names registered in the analytics Engine.
func (e *Engine) TableNames() []string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	names := make([]string, 0, len(e.tables))
	for k := range e.tables {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// ExportActiveRows extracts all non-deleted rows of tableName as []map[string]any for OLAP query planning & execution.
func (e *Engine) ExportActiveRows(tableName string) ([]map[string]any, error) {
	tbl, ok := e.Table(strings.TrimSpace(tableName))
	if !ok {
		return nil, ErrTableNotFound
	}
	tbl.mu.RLock()
	defer tbl.mu.RUnlock()

	out := make([]map[string]any, 0, tbl.ActiveCount)
	for r := 0; r < tbl.TotalCount; r++ {
		if tbl.isDeletedLocked(r) {
			continue
		}
		row := make(map[string]any, len(tbl.Columns))
		for colName, col := range tbl.Columns {
			row[colName] = col.valueAt(r)
		}
		out = append(out, row)
	}
	return out, nil
}
