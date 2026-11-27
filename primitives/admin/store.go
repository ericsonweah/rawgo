package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var sqlIdentPattern = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// ListQuery specifies search, discrete filters, sorting, pagination, and tenant scoping for DataStore.List.
type ListQuery struct {
	TenantID         string
	Search           string
	SearchableFields []string
	Filters          map[string]string
	SortField        string
	SortDesc         bool
	Page             int
	PerPage          int
}

// ListResult contains a paginated slice of Records and total matching count.
type ListResult struct {
	Items      []Record `json:"items"`
	Total      int      `json:"total"`
	Page       int      `json:"page"`
	PerPage    int      `json:"per_page"`
	TotalPages int      `json:"total_pages"`
}

// DataStore abstracts persistence for Back-Office ResourceSpec collections.
type DataStore interface {
	List(ctx context.Context, table string, q ListQuery) (ListResult, error)
	Get(ctx context.Context, table string, tenantID string, id string) (Record, error)
	Create(ctx context.Context, table string, tenantID string, data Record) (Record, error)
	Update(ctx context.Context, table string, tenantID string, id string, patch Record) (Record, error)
	Delete(ctx context.Context, table string, tenantID string, id string) error
	Count(ctx context.Context, table string, tenantID string) (int, error)
}

// MemoryDataStore is a concurrent-safe in-memory DataStore suitable for tests, demos, and embedded panels.
type MemoryDataStore struct {
	mu      sync.RWMutex
	tables  map[string]map[string]Record
	onMutFn func(snapshot map[string]map[string]Record) error
}

// NewMemoryDataStore constructs an empty MemoryDataStore.
func NewMemoryDataStore() *MemoryDataStore {
	return &MemoryDataStore{
		tables: make(map[string]map[string]Record),
	}
}

func (s *MemoryDataStore) List(_ context.Context, table string, q ListQuery) (ListResult, error) {
	page := max(q.Page, 1)
	perPage := q.PerPage
	if perPage <= 0 {
		perPage = 25
	}
	if perPage > 500 {
		perPage = 500
	}
	needle := strings.ToLower(strings.TrimSpace(q.Search))

	s.mu.RLock()
	coll := s.tables[table]
	matched := make([]Record, 0, len(coll))
	for _, rec := range coll {
		if q.TenantID != "" && fmt.Sprint(rec["_tenant_id"]) != q.TenantID {
			continue
		}
		if !matchesFilters(rec, q.Filters) {
			continue
		}
		if needle != "" && !matchesSearch(rec, needle, q.SearchableFields) {
			continue
		}
		matched = append(matched, cloneRecord(rec))
	}
	s.mu.RUnlock()

	sortField := strings.TrimSpace(q.SortField)
	if sortField == "" {
		sortField = "id"
	}
	sort.Slice(matched, func(i, j int) bool {
		cmp := compareRecordValues(matched[i][sortField], matched[j][sortField])
		if cmp == 0 {
			cmp = strings.Compare(fmt.Sprint(matched[i]["id"]), fmt.Sprint(matched[j]["id"]))
		}
		if q.SortDesc {
			return cmp > 0
		}
		return cmp < 0
	})

	total := len(matched)
	totalPages := max(1, (total+perPage-1)/perPage)
	start := (page - 1) * perPage
	var pageItems []Record
	if start < total {
		end := min(start+perPage, total)
		pageItems = matched[start:end]
	} else {
		pageItems = []Record{}
	}
	return ListResult{
		Items:      pageItems,
		Total:      total,
		Page:       page,
		PerPage:    perPage,
		TotalPages: totalPages,
	}, nil
}

func (s *MemoryDataStore) Get(_ context.Context, table string, tenantID string, id string) (Record, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	coll := s.tables[table]
	if coll == nil {
		return nil, ErrNotFound
	}
	rec, ok := coll[id]
	if !ok {
		return nil, ErrNotFound
	}
	if tenantID != "" && fmt.Sprint(rec["_tenant_id"]) != tenantID {
		return nil, ErrNotFound
	}
	return cloneRecord(rec), nil
}

func (s *MemoryDataStore) Create(_ context.Context, table string, tenantID string, data Record) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tables[table] == nil {
		s.tables[table] = make(map[string]Record)
	}
	rec := cloneRecord(data)
	if rec == nil {
		rec = make(Record)
	}
	id := strings.TrimSpace(fmt.Sprint(rec["id"]))
	if rec["id"] == nil || id == "" {
		id = newRandomID("rec")
	}
	if _, exists := s.tables[table][id]; exists {
		return nil, ErrConflict
	}
	now := time.Now().UTC().Format(time.RFC3339)
	rec["id"] = id
	if tenantID != "" {
		rec["_tenant_id"] = tenantID
	}
	rec["_version"] = int64(1)
	rec["_created_at"] = now
	rec["_updated_at"] = now
	s.tables[table][id] = rec
	if s.onMutFn != nil {
		if err := s.onMutFn(s.tables); err != nil {
			delete(s.tables[table], id)
			return nil, err
		}
	}
	return cloneRecord(rec), nil
}

func (s *MemoryDataStore) Update(_ context.Context, table string, tenantID string, id string, patch Record) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	coll := s.tables[table]
	if coll == nil {
		return nil, ErrNotFound
	}
	existing, ok := coll[id]
	if !ok {
		return nil, ErrNotFound
	}
	if tenantID != "" && fmt.Sprint(existing["_tenant_id"]) != tenantID {
		return nil, ErrNotFound
	}
	prev := cloneRecord(existing)
	next := cloneRecord(existing)
	for k, v := range patch {
		if k == "id" || k == "_tenant_id" || k == "_created_at" || k == "_version" {
			continue
		}
		next[k] = v
	}
	var curVer int64 = 1
	switch tv := existing["_version"].(type) {
	case int64:
		curVer = tv
	case float64:
		curVer = int64(tv)
	case int:
		curVer = int64(tv)
	}
	next["_version"] = curVer + 1
	next["_updated_at"] = time.Now().UTC().Format(time.RFC3339)
	coll[id] = next
	if s.onMutFn != nil {
		if err := s.onMutFn(s.tables); err != nil {
			coll[id] = prev
			return nil, err
		}
	}
	return cloneRecord(next), nil
}

func (s *MemoryDataStore) Delete(_ context.Context, table string, tenantID string, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	coll := s.tables[table]
	if coll == nil {
		return ErrNotFound
	}
	existing, ok := coll[id]
	if !ok {
		return ErrNotFound
	}
	if tenantID != "" && fmt.Sprint(existing["_tenant_id"]) != tenantID {
		return ErrNotFound
	}
	delete(coll, id)
	if s.onMutFn != nil {
		if err := s.onMutFn(s.tables); err != nil {
			coll[id] = existing
			return err
		}
	}
	return nil
}

func (s *MemoryDataStore) Count(_ context.Context, table string, tenantID string) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	coll := s.tables[table]
	if tenantID == "" {
		return len(coll), nil
	}
	n := 0
	for _, rec := range coll {
		if fmt.Sprint(rec["_tenant_id"]) == tenantID {
			n++
		}
	}
	return n, nil
}

// FileDataStore persists Resource collections atomically via temp-file + fsync + rename.
type FileDataStore struct {
	*MemoryDataStore
	path string
}

// NewFileDataStore opens or creates a durable atomic JSON-backed DataStore at path.
func NewFileDataStore(path string) (*FileDataStore, error) {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		return nil, errors.New("admin: invalid FileDataStore path")
	}
	if err := os.MkdirAll(filepath.Dir(clean), 0o700); err != nil {
		return nil, err
	}
	mem := NewMemoryDataStore()
	if raw, err := os.ReadFile(clean); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &mem.tables); err != nil {
			return nil, fmt.Errorf("admin: corrupt FileDataStore %q: %w", clean, err)
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	fs := &FileDataStore{MemoryDataStore: mem, path: clean}
	mem.onMutFn = fs.persistLocked
	return fs, nil
}

func (s *FileDataStore) persistLocked(tables map[string]map[string]Record) error {
	raw, err := json.MarshalIndent(tables, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(s.path, raw, 0o600)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	tmp := fmt.Sprintf("%s.tmp.%d", path, time.Now().UnixNano())
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// SQLDialect controls bind parameter syntax (`?` for SQLite/MySQL vs `$1` for PostgreSQL).
type SQLDialect string

const (
	SQLDialectQuestion SQLDialect = "question" // ? (SQLite, MySQL/MariaDB)
	SQLDialectDollar   SQLDialect = "dollar"   // $1, $2 (PostgreSQL)
)

// SQLDataStore adapts standard-library *sql.DB into an injection-safe typed DataStore.
// Every table and column identifier is strictly validated against ^[a-zA-Z_][a-zA-Z0-9_]*$.
type SQLDataStore struct {
	db      *sql.DB
	dialect SQLDialect
	mu      sync.RWMutex
	schemas map[string][]FieldSpec
}

// NewSQLDataStore wraps db with strict identifier validation and parameterized queries.
func NewSQLDataStore(db *sql.DB, dialect SQLDialect) (*SQLDataStore, error) {
	if db == nil {
		return nil, errors.New("admin: nil *sql.DB")
	}
	if dialect == "" {
		dialect = SQLDialectQuestion
	}
	return &SQLDataStore{
		db:      db,
		dialect: dialect,
		schemas: make(map[string][]FieldSpec),
	}, nil
}

func validateSQLIdent(ident string) error {
	if !sqlIdentPattern.MatchString(ident) {
		return fmt.Errorf("admin: unsafe SQL identifier %q", ident)
	}
	return nil
}

func (s *SQLDataStore) bind(idx int) string {
	if s.dialect == SQLDialectDollar {
		return "$" + strconv.Itoa(idx)
	}
	return "?"
}

// EnsureResourceTable creates a typed SQL table for spec if it does not already exist.
func (s *SQLDataStore) EnsureResourceTable(ctx context.Context, spec ResourceSpec) error {
	table := spec.Table
	if table == "" {
		table = spec.Slug
	}
	if err := validateSQLIdent(table); err != nil {
		return err
	}
	cols := []string{
		"id TEXT PRIMARY KEY",
		"_tenant_id TEXT NOT NULL DEFAULT ''",
		"_version INTEGER NOT NULL DEFAULT 1",
		"_created_at TEXT NOT NULL DEFAULT ''",
		"_updated_at TEXT NOT NULL DEFAULT ''",
	}
	for _, f := range spec.Fields {
		if err := validateSQLIdent(f.Name); err != nil {
			return err
		}
		sqlType := "TEXT NOT NULL DEFAULT ''"
		switch f.Type {
		case FieldNumber:
			sqlType = "REAL NOT NULL DEFAULT 0"
		case FieldBoolean:
			sqlType = "INTEGER NOT NULL DEFAULT 0"
		}
		cols = append(cols, f.Name+" "+sqlType)
	}
	ddl := fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (%s)", table, strings.Join(cols, ", "))
	if _, err := s.db.ExecContext(ctx, ddl); err != nil {
		return err
	}
	s.mu.Lock()
	s.schemas[table] = slices.Clone(spec.Fields)
	s.mu.Unlock()
	return nil
}

func (s *SQLDataStore) knownColumns(table string) ([]string, map[string]FieldType) {
	s.mu.RLock()
	fields := s.schemas[table]
	s.mu.RUnlock()
	cols := []string{"id", "_tenant_id", "_version", "_created_at", "_updated_at"}
	types := make(map[string]FieldType, len(fields))
	for _, f := range fields {
		if sqlIdentPattern.MatchString(f.Name) {
			cols = append(cols, f.Name)
			types[f.Name] = f.Type
		}
	}
	return cols, types
}

func (s *SQLDataStore) List(ctx context.Context, table string, q ListQuery) (ListResult, error) {
	if err := validateSQLIdent(table); err != nil {
		return ListResult{}, err
	}
	cols, colTypes := s.knownColumns(table)
	allowedCols := make(map[string]bool, len(cols))
	for _, c := range cols {
		allowedCols[c] = true
	}

	page := max(q.Page, 1)
	perPage := q.PerPage
	if perPage <= 0 {
		perPage = 25
	}
	if perPage > 500 {
		perPage = 500
	}

	var where []string
	var args []any
	addArg := func(v any) string {
		args = append(args, v)
		return s.bind(len(args))
	}

	if q.TenantID != "" {
		where = append(where, "_tenant_id = "+addArg(q.TenantID))
	}
	filterKeys := make([]string, 0, len(q.Filters))
	for k := range q.Filters {
		filterKeys = append(filterKeys, k)
	}
	slices.Sort(filterKeys)
	for _, k := range filterKeys {
		v := strings.TrimSpace(q.Filters[k])
		if v == "" || !allowedCols[k] {
			continue
		}
		if colTypes[k] == FieldBoolean {
			if v == "true" || v == "1" {
				where = append(where, k+" = "+addArg(1))
			} else {
				where = append(where, k+" = "+addArg(0))
			}
		} else {
			where = append(where, k+" = "+addArg(v))
		}
	}
	if needle := strings.TrimSpace(q.Search); needle != "" && len(q.SearchableFields) > 0 {
		var orParts []string
		pat := "%" + strings.ToLower(needle) + "%"
		for _, sf := range q.SearchableFields {
			if allowedCols[sf] {
				orParts = append(orParts, "LOWER(CAST("+sf+" AS TEXT)) LIKE "+addArg(pat))
			}
		}
		if len(orParts) > 0 {
			where = append(where, "("+strings.Join(orParts, " OR ")+")")
		}
	}

	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}

	var total int
	countSQL := "SELECT COUNT(*) FROM " + table + whereSQL
	if err := s.db.QueryRowContext(ctx, countSQL, args...).Scan(&total); err != nil {
		return ListResult{}, err
	}

	sortCol := "id"
	if allowedCols[q.SortField] {
		sortCol = q.SortField
	}
	dir := "ASC"
	if q.SortDesc {
		dir = "DESC"
	}
	offset := (page - 1) * perPage
	listArgs := append(slices.Clone(args), perPage, offset)
	limitPh := s.bind(len(args) + 1)
	offsetPh := s.bind(len(args) + 2)

	querySQL := fmt.Sprintf(
		"SELECT %s FROM %s%s ORDER BY %s %s, id ASC LIMIT %s OFFSET %s",
		strings.Join(cols, ", "),
		table,
		whereSQL,
		sortCol,
		dir,
		limitPh,
		offsetPh,
	)
	rows, err := s.db.QueryContext(ctx, querySQL, listArgs...)
	if err != nil {
		return ListResult{}, err
	}
	defer rows.Close()

	var items []Record
	for rows.Next() {
		rec, err := scanSQLRecord(rows, cols, colTypes)
		if err != nil {
			return ListResult{}, err
		}
		items = append(items, rec)
	}
	if err := rows.Err(); err != nil {
		return ListResult{}, err
	}
	if items == nil {
		items = []Record{}
	}
	return ListResult{
		Items:      items,
		Total:      total,
		Page:       page,
		PerPage:    perPage,
		TotalPages: max(1, (total+perPage-1)/perPage),
	}, nil
}

func (s *SQLDataStore) Get(ctx context.Context, table string, tenantID string, id string) (Record, error) {
	if err := validateSQLIdent(table); err != nil {
		return nil, err
	}
	cols, colTypes := s.knownColumns(table)
	args := []any{id}
	where := "id = " + s.bind(1)
	if tenantID != "" {
		args = append(args, tenantID)
		where += " AND _tenant_id = " + s.bind(2)
	}
	q := fmt.Sprintf("SELECT %s FROM %s WHERE %s LIMIT 1", strings.Join(cols, ", "), table, where)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, ErrNotFound
	}
	return scanSQLRecord(rows, cols, colTypes)
}

func (s *SQLDataStore) Create(ctx context.Context, table string, tenantID string, data Record) (Record, error) {
	if err := validateSQLIdent(table); err != nil {
		return nil, err
	}
	cols, colTypes := s.knownColumns(table)
	id := strings.TrimSpace(fmt.Sprint(data["id"]))
	if data["id"] == nil || id == "" {
		id = newRandomID("rec")
	}
	now := time.Now().UTC().Format(time.RFC3339)

	insertCols := []string{"id", "_tenant_id", "_version", "_created_at", "_updated_at"}
	args := []any{id, tenantID, int64(1), now, now}
	placeholders := []string{s.bind(1), s.bind(2), s.bind(3), s.bind(4), s.bind(5)}

	for _, c := range cols[5:] {
		val, present := data[c]
		if !present {
			continue
		}
		insertCols = append(insertCols, c)
		args = append(args, normalizeSQLValue(val, colTypes[c]))
		placeholders = append(placeholders, s.bind(len(args)))
	}
	stmt := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", table, strings.Join(insertCols, ", "), strings.Join(placeholders, ", "))
	if _, err := s.db.ExecContext(ctx, stmt, args...); err != nil {
		return nil, err
	}
	return s.Get(ctx, table, tenantID, id)
}

func (s *SQLDataStore) Update(ctx context.Context, table string, tenantID string, id string, patch Record) (Record, error) {
	if err := validateSQLIdent(table); err != nil {
		return nil, err
	}
	if _, err := s.Get(ctx, table, tenantID, id); err != nil {
		return nil, err
	}
	cols, colTypes := s.knownColumns(table)
	var setParts []string
	var args []any
	addArg := func(v any) string {
		args = append(args, v)
		return s.bind(len(args))
	}

	for _, c := range cols[5:] {
		val, present := patch[c]
		if !present {
			continue
		}
		setParts = append(setParts, c+" = "+addArg(normalizeSQLValue(val, colTypes[c])))
	}
	now := time.Now().UTC().Format(time.RFC3339)
	setParts = append(setParts, "_version = _version + 1", "_updated_at = "+addArg(now))

	where := "id = " + addArg(id)
	if tenantID != "" {
		where += " AND _tenant_id = " + addArg(tenantID)
	}
	stmt := fmt.Sprintf("UPDATE %s SET %s WHERE %s", table, strings.Join(setParts, ", "), where)
	res, err := s.db.ExecContext(ctx, stmt, args...)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return nil, ErrNotFound
	}
	return s.Get(ctx, table, tenantID, id)
}

func (s *SQLDataStore) Delete(ctx context.Context, table string, tenantID string, id string) error {
	if err := validateSQLIdent(table); err != nil {
		return err
	}
	args := []any{id}
	where := "id = " + s.bind(1)
	if tenantID != "" {
		args = append(args, tenantID)
		where += " AND _tenant_id = " + s.bind(2)
	}
	res, err := s.db.ExecContext(ctx, fmt.Sprintf("DELETE FROM %s WHERE %s", table, where), args...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLDataStore) Count(ctx context.Context, table string, tenantID string) (int, error) {
	if err := validateSQLIdent(table); err != nil {
		return 0, err
	}
	var n int
	if tenantID != "" {
		err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table+" WHERE _tenant_id = "+s.bind(1), tenantID).Scan(&n)
		return n, err
	}
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&n)
	return n, err
}

func normalizeSQLValue(v any, ft FieldType) any {
	switch ft {
	case FieldBoolean:
		switch tv := v.(type) {
		case bool:
			if tv {
				return 1
			}
			return 0
		default:
			s := strings.ToLower(strings.TrimSpace(fmt.Sprint(v)))
			if s == "true" || s == "1" || s == "on" || s == "yes" {
				return 1
			}
			return 0
		}
	case FieldNumber:
		switch tv := v.(type) {
		case float64:
			return tv
		case int:
			return float64(tv)
		case int64:
			return float64(tv)
		default:
			f, _ := strconv.ParseFloat(fmt.Sprint(v), 64)
			return f
		}
	default:
		if v == nil {
			return ""
		}
		return fmt.Sprint(v)
	}
}

func scanSQLRecord(rows *sql.Rows, cols []string, colTypes map[string]FieldType) (Record, error) {
	rawVals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range rawVals {
		ptrs[i] = &rawVals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return nil, err
	}
	rec := make(Record, len(cols))
	for i, c := range cols {
		v := rawVals[i]
		if b, ok := v.([]byte); ok {
			v = string(b)
		}
		if colTypes[c] == FieldBoolean {
			switch tv := v.(type) {
			case int64:
				rec[c] = tv != 0
			case bool:
				rec[c] = tv
			default:
				rec[c] = fmt.Sprint(v) == "1" || fmt.Sprint(v) == "true"
			}
		} else {
			rec[c] = v
		}
	}
	return rec, nil
}

func matchesFilters(rec Record, filters map[string]string) bool {
	for k, want := range filters {
		want = strings.TrimSpace(want)
		if want == "" {
			continue
		}
		got := strings.TrimSpace(fmt.Sprint(rec[k]))
		if !strings.EqualFold(got, want) {
			return false
		}
	}
	return true
}

func matchesSearch(rec Record, needle string, fields []string) bool {
	if len(fields) == 0 {
		for k, v := range rec {
			if strings.HasPrefix(k, "_") {
				continue
			}
			if strings.Contains(strings.ToLower(fmt.Sprint(v)), needle) {
				return true
			}
		}
		return false
	}
	for _, f := range fields {
		if strings.Contains(strings.ToLower(fmt.Sprint(rec[f])), needle) {
			return true
		}
	}
	return false
}

func compareRecordValues(a, b any) int {
	af, aNum := toFloat(a)
	bf, bNum := toFloat(b)
	if aNum && bNum {
		switch {
		case af < bf:
			return -1
		case af > bf:
			return 1
		default:
			return 0
		}
	}
	return strings.Compare(fmt.Sprint(a), fmt.Sprint(b))
}

func toFloat(v any) (float64, bool) {
	switch tv := v.(type) {
	case float64:
		return tv, true
	case float32:
		return float64(tv), true
	case int:
		return float64(tv), true
	case int64:
		return float64(tv), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(tv), 64)
		if err == nil {
			return f, true
		}
	}
	return 0, false
}
