package rawsql_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
)

// ============================================================================
// Domain Models for ORM Verification (Ordinary Go Structs)
// ============================================================================

type ormCustomer struct {
	ID        int64             `db:"id,pk,auto"`
	TenantID  int64             `db:"tenant_id,tenant"`
	Name      string            `db:"name,fillable"`
	Email     string            `db:"email,fillable"`
	Tier      string            `db:"tier,fillable"`
	IsVIP     bool              `db:"is_vip,fillable"`
	Orders    []ormOrder        `rawgo:"relation:has_many,fk:customer_id,ref:id"`
	LatestOrd *ormOrder         `rawgo:"relation:has_one,fk:customer_id,ref:id,order:id desc"`
	CreatedAt time.Time         `db:"created_at,created_at"`
	UpdatedAt time.Time         `db:"updated_at,updated_at"`
	DeletedAt rawsql.Null[time.Time] `db:"deleted_at,soft_delete"`
}

func (ormCustomer) TableName() string { return "customers" }

type ormOrder struct {
	ID            int64                  `db:"id,pk,auto"`
	TenantID      int64                  `db:"tenant_id,tenant"`
	CustomerID    int64                  `db:"customer_id,fillable"`
	OrderNumber   string                 `db:"order_number,fillable"`
	Status        string                 `db:"status,fillable"`
	DiscountCents int64                  `db:"discount_cents,fillable"`
	TaxExempt     bool                   `db:"tax_exempt,fillable"`
	Notes         string                 `db:"notes,fillable"`
	CouponCode    rawsql.Null[string]    `db:"coupon_code,fillable"`
	Total         rawsql.Decimal         `db:"total,fillable"`
	InternalFlag  string                 `db:"internal_flag,guarded"`
	Version       int64                  `db:"version,version"`
	ItemsCount    int64                  `db:"items_count" rawgo:"count_of:Items"`
	Customer      *ormCustomer           `rawgo:"relation:belongs_to,fk:customer_id,ref:id"`
	Items         []ormOrderItem         `rawgo:"relation:has_many,fk:order_id,ref:id,order:id asc"`
	Tags          []ormTag               `rawgo:"relation:many_to_many,pivot:order_tags,fk:order_id,rfk:tag_id,ref:id,rref:id"`
	CreatedAt     time.Time              `db:"created_at,created_at"`
	UpdatedAt     time.Time              `db:"updated_at,updated_at"`
	DeletedAt     rawsql.Null[time.Time] `db:"deleted_at,soft_delete"`

	hookLog []string `db:"-"`
}

func (ormOrder) TableName() string { return "orders" }

func (o *ormOrder) BeforeSave(_ context.Context, exec rawsql.Executor) error {
	_, inTx := exec.(*rawsql.Tx)
	o.hookLog = append(o.hookLog, fmt.Sprintf("BeforeSave(tx=%v)", inTx))
	return nil
}

func (o *ormOrder) BeforeCreate(_ context.Context, exec rawsql.Executor) error {
	_, inTx := exec.(*rawsql.Tx)
	o.hookLog = append(o.hookLog, fmt.Sprintf("BeforeCreate(tx=%v)", inTx))
	return nil
}

func (o *ormOrder) AfterCreate(_ context.Context, exec rawsql.Executor) error {
	_, inTx := exec.(*rawsql.Tx)
	o.hookLog = append(o.hookLog, fmt.Sprintf("AfterCreate(tx=%v)", inTx))
	return nil
}

func (o *ormOrder) BeforeUpdate(_ context.Context, exec rawsql.Executor) error {
	_, inTx := exec.(*rawsql.Tx)
	o.hookLog = append(o.hookLog, fmt.Sprintf("BeforeUpdate(tx=%v)", inTx))
	return nil
}

func (o *ormOrder) AfterUpdate(_ context.Context, exec rawsql.Executor) error {
	_, inTx := exec.(*rawsql.Tx)
	o.hookLog = append(o.hookLog, fmt.Sprintf("AfterUpdate(tx=%v)", inTx))
	return nil
}

func (o *ormOrder) AfterSave(_ context.Context, exec rawsql.Executor) error {
	_, inTx := exec.(*rawsql.Tx)
	o.hookLog = append(o.hookLog, fmt.Sprintf("AfterSave(tx=%v)", inTx))
	return nil
}

func (o *ormOrder) AfterFind(_ context.Context, _ rawsql.Executor) error {
	o.hookLog = append(o.hookLog, "AfterFind")
	return nil
}

type ormOrderItem struct {
	ID        int64          `db:"id,pk,auto"`
	OrderID   int64          `db:"order_id"`
	SKU       string         `db:"sku"`
	Quantity  int64          `db:"quantity"`
	UnitPrice rawsql.Decimal `db:"unit_price"`
}

func (ormOrderItem) TableName() string { return "order_items" }

type ormTag struct {
	ID       int64  `db:"id,pk,auto"`
	TenantID int64  `db:"tenant_id,tenant"`
	Name     string `db:"name"`
}

func (ormTag) TableName() string { return "tags" }

// Typed projection structs (SelectInto / FirstInto)
type ormOrderSummaryDTO struct {
	ID          int64        `db:"id"`
	CustomerID  int64        `db:"customer_id"`
	OrderNumber string       `db:"order_number"`
	Total       rawsql.Decimal `db:"total"`
	Customer    *ormCustomer `rawgo:"relation:belongs_to,fk:customer_id,ref:id"`
}

type ormOrderMissingKeyDTO struct {
	ID          int64        `db:"id"`
	OrderNumber string       `db:"order_number"`
	Customer    *ormCustomer `rawgo:"relation:belongs_to,fk:customer_id,ref:id"`
}

// ============================================================================
// Programmable Recording Connector for ORM Offline Tests
// ============================================================================

type ormRecordedQuery struct {
	SQL  string
	Args []driver.Value
	InTx bool
}

type ormMockConnector struct {
	mu          sync.Mutex
	recorded    []ormRecordedQuery
	queryFn     func(query string, args []driver.Value, inTx bool) ([]string, [][]driver.Value, error)
	execFn      func(query string, args []driver.Value, inTx bool) (int64, int64, error)
	commitErr   error
	openRows    atomic.Int32
	closedRows  atomic.Int32
	commits     atomic.Int32
	rollbacks   atomic.Int32
}

func (c *ormMockConnector) Connect(_ context.Context) (driver.Conn, error) {
	return &ormMockConn{parent: c}, nil
}

func (c *ormMockConnector) Driver() driver.Driver {
	return ormMockDriver{c: c}
}

func (c *ormMockConnector) recordedQueries() []ormRecordedQuery {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.recorded)
}

func (c *ormMockConnector) resetRecorded() {
	c.mu.Lock()
	c.recorded = nil
	c.mu.Unlock()
}

type ormMockDriver struct{ c *ormMockConnector }

func (d ormMockDriver) Open(_ string) (driver.Conn, error) {
	return &ormMockConn{parent: d.c}, nil
}

type ormMockConn struct {
	parent *ormMockConnector
	inTx   bool
}

func (c *ormMockConn) Prepare(query string) (driver.Stmt, error) {
	return &ormMockStmt{conn: c, query: query}, nil
}

func (c *ormMockConn) Close() error { return nil }

func (c *ormMockConn) Begin() (driver.Tx, error) {
	c.inTx = true
	return &ormMockTx{conn: c}, nil
}

func (c *ormMockConn) BeginTx(_ context.Context, _ driver.TxOptions) (driver.Tx, error) {
	c.inTx = true
	return &ormMockTx{conn: c}, nil
}

type ormMockTx struct{ conn *ormMockConn }

func (tx *ormMockTx) Commit() error {
	tx.conn.inTx = false
	tx.conn.parent.commits.Add(1)
	tx.conn.parent.mu.Lock()
	err := tx.conn.parent.commitErr
	tx.conn.parent.mu.Unlock()
	return err
}

func (tx *ormMockTx) Rollback() error {
	tx.conn.inTx = false
	tx.conn.parent.rollbacks.Add(1)
	return nil
}

type ormMockStmt struct {
	conn  *ormMockConn
	query string
}

func (s *ormMockStmt) Close() error  { return nil }
func (s *ormMockStmt) NumInput() int { return -1 }

func (s *ormMockStmt) Exec(args []driver.Value) (driver.Result, error) {
	s.conn.parent.mu.Lock()
	s.conn.parent.recorded = append(s.conn.parent.recorded, ormRecordedQuery{
		SQL:  s.query,
		Args: slices.Clone(args),
		InTx: s.conn.inTx,
	})
	fn := s.conn.parent.execFn
	s.conn.parent.mu.Unlock()

	if fn != nil {
		lastID, affected, err := fn(s.query, args, s.conn.inTx)
		if err != nil {
			return nil, err
		}
		return ormMockResult{lastID: lastID, affected: affected}, nil
	}
	return ormMockResult{lastID: 1, affected: 1}, nil
}

func (s *ormMockStmt) Query(args []driver.Value) (driver.Rows, error) {
	s.conn.parent.mu.Lock()
	s.conn.parent.recorded = append(s.conn.parent.recorded, ormRecordedQuery{
		SQL:  s.query,
		Args: slices.Clone(args),
		InTx: s.conn.inTx,
	})
	fn := s.conn.parent.queryFn
	s.conn.parent.mu.Unlock()

	if fn != nil {
		cols, rows, err := fn(s.query, args, s.conn.inTx)
		if err != nil {
			return nil, err
		}
		s.conn.parent.openRows.Add(1)
		return &ormMockRows{parent: s.conn.parent, cols: cols, rows: rows}, nil
	}
	s.conn.parent.openRows.Add(1)
	return &ormMockRows{parent: s.conn.parent, cols: []string{"id"}, rows: nil}, nil
}

type ormMockResult struct {
	lastID   int64
	affected int64
}

func (r ormMockResult) LastInsertId() (int64, error) { return r.lastID, nil }
func (r ormMockResult) RowsAffected() (int64, error) { return r.affected, nil }

type ormMockRows struct {
	parent *ormMockConnector
	cols   []string
	rows   [][]driver.Value
	idx    int
	closed bool
}

func (r *ormMockRows) Columns() []string { return r.cols }
func (r *ormMockRows) Close() error {
	if !r.closed {
		r.closed = true
		r.parent.closedRows.Add(1)
	}
	return nil
}

func (r *ormMockRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

// ============================================================================
// Reproducer 1: Relationship Loading, N+1 Elimination, Batching & Budgets
// ============================================================================

func TestORMReproducer1_RelationsAndQueryBudgets(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)

	conn := &ormMockConnector{
		queryFn: func(q string, args []driver.Value, _ bool) ([]string, [][]driver.Value, error) {
			switch {
			case strings.Contains(q, "FROM `orders`"):
				return []string{"id", "tenant_id", "customer_id", "order_number", "status", "total", "created_at", "updated_at"},
					[][]driver.Value{
						{int64(101), int64(1), int64(10), "ORD-101", "paid", []byte("150.00"), now, now},
						{int64(102), int64(1), int64(10), "ORD-102", "paid", []byte("75.50"), now, now},
						{int64(103), int64(1), int64(20), "ORD-103", "shipped", []byte("300.25"), now, now},
					}, nil

			case strings.Contains(q, "FROM `customers`"):
				return []string{"id", "tenant_id", "name", "email", "tier", "is_vip"},
					[][]driver.Value{
						{int64(10), int64(1), "Ada Lovelace", "ada@example.com", "enterprise", true},
						{int64(20), int64(1), "Grace Hopper", "grace@example.com", "pro", false},
					}, nil

			case strings.Contains(q, "FROM `order_items`"):
				return []string{"id", "order_id", "sku", "quantity", "unit_price"},
					[][]driver.Value{
						{int64(1), int64(101), "SKU-A", int64(2), []byte("50.00")},
						{int64(2), int64(101), "SKU-B", int64(1), []byte("50.00")},
						{int64(3), int64(103), "SKU-C", int64(1), []byte("300.25")},
						// Note: Order 102 has 0 items -> must hydrate as empty non-nil slice []ormOrderItem{}!
					}, nil

			case strings.Contains(q, "FROM `tags`"):
				return []string{"id", "tenant_id", "name", "_rawgo_pivot_fk"},
					[][]driver.Value{
						{int64(501), int64(1), "priority", int64(101)},
						{int64(502), int64(1), "fragile", int64(101)},
						{int64(501), int64(1), "priority", int64(103)},
					}, nil

			default:
				return nil, nil, fmt.Errorf("unexpected query: %s", q)
			}
		},
	}

	db, err := rawsql.Open(rawsql.Config{Dialect: rawsql.MySQL, Connector: conn})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer db.Close()

	// 1. Eager load BelongsTo ("Customer"), HasMany ("Items"), and ManyToMany ("Tags")
	// with QueryTracker & QueryBudget attached!
	trackedCtx, tracker := rawsql.WithQueryBudget(ctx, 4)

	orders, err := rawsql.Model[ormOrder](db).
		ForTenant(int64(1)).
		With("Customer", "Items", "Tags").
		OrderBy("id", rawsql.Asc).
		Get(trackedCtx)
	if err != nil {
		t.Fatalf("Get with preloads failed: %v", err)
	}

	// Verify exact query count: 1 parent query + 3 relation batch queries = 4 queries total!
	if tracker.QueryCount() != 4 {
		t.Fatalf("QueryCount = %d, want 4 (1 parent + 3 batch preloads)", tracker.QueryCount())
	}
	if tracker.PreloadCount() != 3 {
		t.Fatalf("PreloadCount = %d, want 3", tracker.PreloadCount())
	}

	if len(orders) != 3 {
		t.Fatalf("len(orders) = %d, want 3", len(orders))
	}

	// Verify deduplicated BelongsTo: Orders 101 and 102 share Customer 10 (queried with 2 unique keys: 10, 20)
	if orders[0].Customer == nil || orders[0].Customer.Name != "Ada Lovelace" {
		t.Fatalf("orders[0].Customer = %+v, want Ada Lovelace", orders[0].Customer)
	}
	if orders[1].Customer == nil || orders[1].Customer.Name != "Ada Lovelace" {
		t.Fatalf("orders[1].Customer = %+v, want Ada Lovelace", orders[1].Customer)
	}
	if orders[2].Customer == nil || orders[2].Customer.Name != "Grace Hopper" {
		t.Fatalf("orders[2].Customer = %+v, want Grace Hopper", orders[2].Customer)
	}

	// Verify HasMany: Order 101 has 2 items; Order 102 has 0 items (must be non-nil empty slice!); Order 103 has 1 item
	if len(orders[0].Items) != 2 {
		t.Fatalf("len(orders[0].Items) = %d, want 2", len(orders[0].Items))
	}
	if orders[1].Items == nil || len(orders[1].Items) != 0 {
		t.Fatalf("orders[1].Items must be non-nil empty slice when eager-loaded with 0 matches; got nil=%v len=%d", orders[1].Items == nil, len(orders[1].Items))
	}
	if len(orders[2].Items) != 1 || orders[2].Items[0].SKU != "SKU-C" {
		t.Fatalf("orders[2].Items = %+v, want [SKU-C]", orders[2].Items)
	}

	// Verify ManyToMany: Order 101 has 2 tags, Order 102 has 0 tags (non-nil empty slice), Order 103 has 1 tag
	if len(orders[0].Tags) != 2 || orders[0].Tags[0].Name != "priority" || orders[0].Tags[1].Name != "fragile" {
		t.Fatalf("orders[0].Tags = %+v, want [priority, fragile]", orders[0].Tags)
	}
	if orders[1].Tags == nil || len(orders[1].Tags) != 0 {
		t.Fatalf("orders[1].Tags must be non-nil empty slice; got nil=%v", orders[1].Tags == nil)
	}
	if len(orders[2].Tags) != 1 || orders[2].Tags[0].Name != "priority" {
		t.Fatalf("orders[2].Tags = %+v, want [priority]", orders[2].Tags)
	}

	// 2. Verify QueryBudget catches N+1 / over-budget queries deterministically!
	tightCtx, _ := rawsql.WithQueryBudget(ctx, 2)
	_, err = rawsql.Model[ormOrder](db).With("Customer", "Items", "Tags").Get(tightCtx)
	if !errors.Is(err, rawsql.ErrQueryBudgetExceeded) {
		t.Fatalf("expected ErrQueryBudgetExceeded with budget=2 for 4-query workflow, got %v", err)
	}

	// 3. Verify PreloadBudget catches excessive preload queries deterministically!
	tightPreloadCtx, _ := rawsql.WithPreloadBudget(ctx, 10, 1)
	_, err = rawsql.Model[ormOrder](db).With("Customer", "Items").Get(tightPreloadCtx)
	if !errors.Is(err, rawsql.ErrQueryBudgetExceeded) {
		t.Fatalf("expected ErrQueryBudgetExceeded with preloadBudget=1 for 2-preload workflow, got %v", err)
	}

	// 4. Verify ambiguous .Limit(n) on preload fails closed with ErrAmbiguousRelationLimit,
	// while .PerParentLimit(n) generates a ROW_NUMBER() OVER (PARTITION BY ...) window query!
	_, err = rawsql.Model[ormOrder](db).
		WithConstrained("Items", func(rq *rawsql.RelationQuery) *rawsql.RelationQuery {
			return rq.Limit(2)
		}).
		InspectPlan()
	if !errors.Is(err, rawsql.ErrAmbiguousRelationLimit) {
		t.Fatalf("expected ErrAmbiguousRelationLimit on preload Limit(2), got %v", err)
	}

	winPlan, err := rawsql.Model[ormOrder](db).
		WithConstrained("Items", func(rq *rawsql.RelationQuery) *rawsql.RelationQuery {
			return rq.OrderBy("unit_price", rawsql.Desc).PerParentLimit(2)
		}).
		InspectPlan()
	if err != nil {
		t.Fatalf("InspectPlan with PerParentLimit(2) failed: %v", err)
	}
	if len(winPlan.PlannedPreload) != 1 || winPlan.PlannedPreload[0].Strategy != "window_per_parent" ||
		!strings.Contains(winPlan.PlannedPreload[0].TemplateSQL, "ROW_NUMBER() OVER (PARTITION BY `order_id`") {
		t.Fatalf("unexpected PerParentLimit preload plan: %+v", winPlan.PlannedPreload)
	}

	// 5. Verify SelectInto projection with preload succeeds when foreign key is present,
	// and fails closed with ErrMissingRelationKey when the projection omits the foreign key!
	summaries, err := rawsql.SelectInto[ormOrder, ormOrderSummaryDTO](ctx,
		rawsql.Model[ormOrder](db).With("Customer"),
	)
	if err != nil {
		t.Fatalf("SelectInto with Customer preload failed: %v", err)
	}
	if len(summaries) != 3 || summaries[0].Customer == nil || summaries[0].Customer.Name != "Ada Lovelace" {
		t.Fatalf("SelectInto summaries unexpected: %+v", summaries)
	}

	_, err = rawsql.SelectInto[ormOrder, ormOrderMissingKeyDTO](ctx,
		rawsql.Model[ormOrder](db).With("Customer"),
	)
	if !errors.Is(err, rawsql.ErrMissingRelationKey) {
		t.Fatalf("expected ErrMissingRelationKey when projection omits customer_id, got %v", err)
	}

	// 6. Verify WhereHas (EXISTS), WhereDoesntHave (NOT EXISTS), and WithCount (scalar subquery) compile into a SINGLE SQL query!
	richQuery := rawsql.Model[ormOrder](db).
		ForTenant(int64(7)).
		WithCount("Items", func(rq *rawsql.RelationQuery) *rawsql.RelationQuery {
			return rq.WhereOp("quantity", ">=", 2)
		}).
		WhereHas("Items", func(rq *rawsql.RelationQuery) *rawsql.RelationQuery {
			return rq.WhereEq("sku", "SKU-PRO")
		}).
		WhereDoesntHave("Tags", func(rq *rawsql.RelationQuery) *rawsql.RelationQuery {
			return rq.WhereEq("name", "cancelled")
		})

	sqlStr, sqlArgs, err := richQuery.ToSQL()
	if err != nil {
		t.Fatalf("richQuery.ToSQL failed: %v", err)
	}
	if !strings.Contains(sqlStr, "AS `items_count`") ||
		!strings.Contains(sqlStr, "EXISTS (SELECT 1 FROM `order_items`") ||
		!strings.Contains(sqlStr, "NOT EXISTS (SELECT 1 FROM `tags`") {
		t.Fatalf("unexpected WhereHas/WithCount SQL: %s", sqlStr)
	}
	// Expected args:
	// 1. WithCount subquery: quantity >= 2 (1 arg)
	// 2. Outer tenant: tenant_id = 7 (1 arg)
	// 3. WhereHas Items: sku = "SKU-PRO" (1 arg)
	// 4. WhereDoesntHave Tags: tenant_id = 7 (1 arg, because ormTag is tenant-scoped!) + name = "cancelled" (1 arg)
	if len(sqlArgs) != 5 {
		t.Fatalf("len(sqlArgs) = %d (%v), want 5", len(sqlArgs), sqlArgs)
	}
}

// ============================================================================
// Reproducer 2: Query Reuse & Concurrent Branch Isolation
// ============================================================================

func TestORMReproducer2_ImmutableQueryReuseAndRaceSafety(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	conn := &ormMockConnector{
		queryFn: func(q string, _ []driver.Value, _ bool) ([]string, [][]driver.Value, error) {
			if strings.Contains(q, "COUNT(*)") {
				return []string{"_rawgo_cnt"}, [][]driver.Value{{int64(42)}}, nil
			}
			return []string{"id", "tenant_id", "customer_id", "order_number", "status", "total"},
				[][]driver.Value{
					{int64(1), int64(9), int64(10), "ORD-1", "paid", []byte("10.00")},
				}, nil
		},
	}
	db, err := rawsql.Open(rawsql.Config{Dialect: rawsql.Postgres, Connector: conn})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer db.Close()

	// Reusable base query with a scope
	paidScope := func(q *rawsql.ModelQuery[ormOrder]) *rawsql.ModelQuery[ormOrder] {
		return q.WhereEq("status", "paid")
	}
	base := rawsql.Model[ormOrder](db).ForTenant(int64(9)).Scopes(paidScope)

	baseSQLBefore, baseArgsBefore, err := base.ToSQL()
	if err != nil {
		t.Fatalf("base.ToSQL failed: %v", err)
	}

	// Branch 1: First() adds LIMIT 1 on a clone — must NOT mutate base!
	if _, err := base.First(ctx); err != nil {
		t.Fatalf("base.First failed: %v", err)
	}
	// Branch 2: Paginate(2, 15) adds LIMIT 15 OFFSET 15 on a clone — must NOT mutate base!
	if _, err := base.Paginate(ctx, 2, 15); err != nil {
		t.Fatalf("base.Paginate failed: %v", err)
	}
	// Branch 3: Specialized WhereIn + OrderBy + Limit
	branch3 := base.WhereIn("customer_id", 10, 20, 30).OrderBy("id", rawsql.Desc).Limit(5)
	b3SQL, b3Args, err := branch3.ToSQL()
	if err != nil {
		t.Fatalf("branch3.ToSQL failed: %v", err)
	}
	if !strings.Contains(b3SQL, `"customer_id" IN ($3, $4, $5)`) || !strings.Contains(b3SQL, "LIMIT $6") || len(b3Args) != 6 {
		t.Fatalf("unexpected branch3 Postgres SQL: %s args=%v", b3SQL, b3Args)
	}

	// Assert base SQL and args are 100% identical to before!
	baseSQLAfter, baseArgsAfter, err := base.ToSQL()
	if err != nil {
		t.Fatalf("base.ToSQL after failed: %v", err)
	}
	if baseSQLBefore != baseSQLAfter || !slices.Equal(baseArgsBefore, baseArgsAfter) {
		t.Fatalf("base query was mutated by branches!\nbefore: %s (%v)\nafter:  %s (%v)", baseSQLBefore, baseArgsBefore, baseSQLAfter, baseArgsAfter)
	}

	// Concurrent branching under -race across 16 goroutines
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for iter := 0; iter < 20; iter++ {
				q := base.
					WhereEq("customer_id", worker).
					WhereGroup(func(pg *rawsql.PredicateGroup) {
						pg.WhereEq("tax_exempt", worker%2 == 0).
							OrWhereOp("discount_cents", ">", iter)
					}).
					OrderByAllowed("created_at", "DESC", "created_at", "id").
					Page(iter+1, 10)
				s, a, err := q.ToSQL()
				if err != nil {
					t.Errorf("worker %d ToSQL error: %v", worker, err)
					return
				}
				if len(a) != 7 || !strings.Contains(s, "LIMIT $6 OFFSET $7") {
					t.Errorf("worker %d unexpected SQL/args: %s (%v)", worker, s, a)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

// ============================================================================
// Reproducer 3: Unambiguous Writes (0, false, "", NULL, DEFAULT, Omitted),
// Mass-Assignment Protection & Partial Projection Write Guard
// ============================================================================

func TestORMReproducer3_UnambiguousWritesAndGuards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	conn := &ormMockConnector{}
	db, err := rawsql.Open(rawsql.Config{Dialect: rawsql.MySQL, Connector: conn})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer db.Close()

	// 1. Explicit zero values (0, false, "") vs SQL NULL vs SQL DEFAULT vs raw expression vs omitted!
	ord := ormOrder{
		ID:            55,
		TenantID:      3,
		CustomerID:    10,
		OrderNumber:   "ORD-55",
		Status:        "pending",
		DiscountCents: 500,
		TaxExempt:     true,
		Notes:         "Initial note",
		CouponCode:    rawsql.Some("SAVE10"),
		Total:         rawsql.MustParseDecimal("99.95"),
		Version:       2,
	}

	patch := rawsql.NewPatch[ormOrder]().
		Set("discount_cents", int64(0)). // Explicit integer 0!
		Set("tax_exempt", false).        // Explicit boolean false!
		Set("notes", "").                // Explicit empty string ""!
		SetNull("coupon_code").          // Explicit SQL NULL!
		SetDefault("status")             // Explicit SQL DEFAULT!

	conn.resetRecorded()
	if err := rawsql.Model[ormOrder](db).ForTenant(int64(3)).WithoutTimestamps().PatchModel(ctx, &ord, patch); err != nil {
		t.Fatalf("PatchModel failed: %v", err)
	}

	qs := conn.recordedQueries()
	if len(qs) != 1 {
		t.Fatalf("expected 1 UPDATE query, got %d", len(qs))
	}
	uSQL := qs[0].SQL
	uArgs := qs[0].Args

	// Verify exact SQL:
	// - discount_cents = ? (bound to 0)
	// - tax_exempt = ? (bound to false)
	// - notes = ? (bound to "")
	// - coupon_code = NULL
	// - status = DEFAULT
	// - version = ? (bound to 3, bumped from 2!)
	// - order_number and total are OMITTED (not overwritten!)
	wantSubstrings := []string{
		"`discount_cents` = ?",
		"`tax_exempt` = ?",
		"`notes` = ?",
		"`coupon_code` = NULL",
		"`status` = DEFAULT",
		"`version` = ?",
		"WHERE `id` = ? AND `version` = ? AND `tenant_id` = ? AND `deleted_at` IS NULL",
	}
	for _, sub := range wantSubstrings {
		if !strings.Contains(uSQL, sub) {
			t.Fatalf("PatchModel SQL missing %q:\nSQL: %s", sub, uSQL)
		}
	}
	if strings.Contains(uSQL, "order_number") || strings.Contains(uSQL, "total") {
		t.Fatalf("PatchModel touched omitted columns in SQL: %s", uSQL)
	}
	if uArgs[0] != int64(0) || uArgs[1] != false || uArgs[2] != "" || uArgs[3] != int64(3) {
		t.Fatalf("PatchModel bound wrong args: %#v", uArgs)
	}
	if ord.Version != 3 || ord.DiscountCents != 0 || ord.TaxExempt != false || ord.Notes != "" || ord.CouponCode.Valid {
		t.Fatalf("PatchModel did not sync struct state: %+v", ord)
	}

	// 2. Mass-assignment protection on FromMap:
	// Rejects guarded field ("internal_flag"), primary key ("id"), tenant key ("tenant_id"), or unallowed keys!
	badPatch1 := rawsql.NewChangeset[ormOrder]().FromMap(map[string]any{
		"notes":         "safe",
		"internal_flag": "hacked",
	})
	if !errors.Is(badPatch1.Err(), rawsql.ErrMassAssignmentBlocked) {
		t.Fatalf("expected ErrMassAssignmentBlocked for guarded column internal_flag, got %v", badPatch1.Err())
	}

	badPatch2 := rawsql.NewChangeset[ormOrder]().FromMap(map[string]any{
		"status":    "paid",
		"tenant_id": int64(999),
	}, "status")
	if !errors.Is(badPatch2.Err(), rawsql.ErrMassAssignmentBlocked) {
		t.Fatalf("expected ErrMassAssignmentBlocked for unallowed key tenant_id, got %v", badPatch2.Err())
	}

	// 3. Partial projection write guard on ReplaceModel:
	// Hydrate an ormOrder using .Select("id", "tenant_id", "status") (omitting "total", "order_number", etc.)
	conn.queryFn = func(_ string, _ []driver.Value, _ bool) ([]string, [][]driver.Value, error) {
		return []string{"id", "tenant_id", "status"},
			[][]driver.Value{{int64(88), int64(3), "processing"}}, nil
	}
	partialOrd, err := rawsql.Model[ormOrder](db).
		ForTenant(int64(3)).
		Select("id", "tenant_id", "status").
		First(ctx)
	if err != nil {
		t.Fatalf("partial First failed: %v", err)
	}

	// Calling ReplaceModel on partialOrd MUST fail with ErrPartialModelWrite so omitted columns are not wiped out!
	err = rawsql.Model[ormOrder](db).ForTenant(int64(3)).ReplaceModel(ctx, &partialOrd)
	if !errors.Is(err, rawsql.ErrPartialModelWrite) {
		t.Fatalf("expected ErrPartialModelWrite on ReplaceModel of partially selected struct, got %v", err)
	}

	// Calling UpdateColumns or PatchModel on partialOrd succeeds cleanly!
	partialOrd.Status = "shipped"
	if err := rawsql.Model[ormOrder](db).ForTenant(int64(3)).UpdateColumns(ctx, &partialOrd, "status"); err != nil {
		t.Fatalf("UpdateColumns on partialOrd failed: %v", err)
	}

	// 4. Unrestricted bulk UpdateWhere / DeleteWhere guard
	_, err = rawsql.Model[ormOrder](db).UpdateWhere(ctx, rawsql.NewPatch[ormOrder]().Set("status", "cancelled"))
	if !errors.Is(err, rawsql.ErrUnsafeUnrestrictedWrite) {
		t.Fatalf("expected ErrUnsafeUnrestrictedWrite on UpdateWhere without WHERE, got %v", err)
	}
	_, err = rawsql.Model[ormOrder](db).DeleteWhere(ctx)
	if !errors.Is(err, rawsql.ErrUnsafeUnrestrictedWrite) {
		t.Fatalf("expected ErrUnsafeUnrestrictedWrite on DeleteWhere without WHERE, got %v", err)
	}

	// 5. Optimistic lock conflict detection when 0 rows match version
	conn.execFn = func(_ string, _ []driver.Value, _ bool) (int64, int64, error) {
		return 0, 0, nil // 0 rows affected -> concurrent modification!
	}
	err = rawsql.Model[ormOrder](db).ForTenant(int64(3)).PatchModel(ctx, &ord, rawsql.NewPatch[ormOrder]().Set("status", "archived"))
	if !errors.Is(err, rawsql.ErrOptimisticLockFailed) {
		t.Fatalf("expected ErrOptimisticLockFailed when RowsAffected == 0, got %v", err)
	}
}

// ============================================================================
// Reproducer 4: Transaction Executor Binding, Hooks, Savepoints & OnAfterCommit
// ============================================================================

func TestORMReproducer4_TransactionBindingHooksAndAfterCommit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	conn := &ormMockConnector{
		execFn: func(_ string, _ []driver.Value, _ bool) (int64, int64, error) {
			return 701, 1, nil
		},
		queryFn: func(_ string, _ []driver.Value, _ bool) ([]string, [][]driver.Value, error) {
			return []string{"id", "tenant_id", "name"},
				[][]driver.Value{{int64(10), int64(5), "Priority"}}, nil
		},
	}
	db, err := rawsql.Open(rawsql.Config{Dialect: rawsql.MySQL, Connector: conn})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer db.Close()

	var afterCommitEvents []string

	err = rawsql.WithTx(ctx, db, rawsql.TxOptions{}, func(tx *rawsql.Tx) error {
		tx.OnAfterCommit(func(_ context.Context) error {
			afterCommitEvents = append(afterCommitEvents, "outer-before-savepoint")
			return nil
		})

		ord := ormOrder{
			TenantID:    5,
			CustomerID:  10,
			OrderNumber: "ORD-701",
			Status:      "created",
			Total:       rawsql.MustParseDecimal("250.00"),
		}
		if err := rawsql.Model[ormOrder](tx).ForTenant(int64(5)).Create(ctx, &ord); err != nil {
			return err
		}
		if ord.ID != 701 {
			t.Fatalf("ord.ID = %d, want 701", ord.ID)
		}

		// Verify hooks ran with tx=true in exact documented order
		wantHooks := []string{
			"BeforeSave(tx=true)",
			"BeforeCreate(tx=true)",
			"AfterCreate(tx=true)",
			"AfterSave(tx=true)",
		}
		if !slices.Equal(ord.hookLog, wantHooks) {
			t.Fatalf("hookLog = %v, want %v", ord.hookLog, wantHooks)
		}

		// Create a related item via CreateRelated on the same tx
		item := ormOrderItem{SKU: "ITEM-1", Quantity: 1, UnitPrice: rawsql.MustParseDecimal("250.00")}
		if err := rawsql.CreateRelated(ctx, rawsql.Model[ormOrder](tx).ForTenant(int64(5)), &ord, "Items", &item); err != nil {
			return err
		}

		// Nested savepoint that rolls back: its OnAfterCommit callback MUST be discarded!
		_ = tx.WithSavepoint(ctx, "sp_optional_bonus", func(spTx *rawsql.Tx) error {
			spTx.OnAfterCommit(func(_ context.Context) error {
				afterCommitEvents = append(afterCommitEvents, "discarded-savepoint-callback")
				return nil
			})
			return errors.New("abort savepoint")
		})

		tx.OnAfterCommit(func(_ context.Context) error {
			afterCommitEvents = append(afterCommitEvents, "outer-after-savepoint")
			return nil
		})

		// Handwritten parameterized SQL on the same tx
		_, err := tx.Exec(ctx, "INSERT INTO audit_log (order_id, action) VALUES (?, ?)", ord.ID, "created")
		return err
	})
	if err != nil {
		t.Fatalf("WithTx failed: %v", err)
	}

	// Verify EVERY recorded query executed inside the transaction (InTx == true)!
	for i, rq := range conn.recordedQueries() {
		if !rq.InTx {
			t.Fatalf("query %d (%s) escaped the active transaction (InTx=false)!", i, rq.SQL)
		}
	}

	// Verify OnAfterCommit ran strictly for committed work and excluded rolled-back savepoint callbacks!
	wantAfterCommit := []string{"outer-before-savepoint", "outer-after-savepoint"}
	if !slices.Equal(afterCommitEvents, wantAfterCommit) {
		t.Fatalf("afterCommitEvents = %v, want %v", afterCommitEvents, wantAfterCommit)
	}

	// Verify OnAfterCommit does NOT run when Commit() fails with ErrUncertainCommit!
	conn.mu.Lock()
	conn.commitErr = io.ErrUnexpectedEOF
	conn.mu.Unlock()

	uncertainFired := false
	err = rawsql.WithTx(ctx, db, rawsql.TxOptions{}, func(tx *rawsql.Tx) error {
		tx.OnAfterCommit(func(_ context.Context) error {
			uncertainFired = true
			return nil
		})
		_, err := tx.Exec(ctx, "UPDATE orders SET status = ? WHERE id = ?", "paid", 701)
		return err
	})
	if !errors.Is(err, rawsql.ErrUncertainCommit) {
		t.Fatalf("expected ErrUncertainCommit, got %v", err)
	}
	if uncertainFired {
		t.Fatal("OnAfterCommit MUST NOT fire when Commit outcome is uncertain!")
	}

	// Verify AfterCommitError reports Committed() == true when commit succeeds but callback fails
	conn.mu.Lock()
	conn.commitErr = nil
	conn.mu.Unlock()

	err = rawsql.WithTx(ctx, db, rawsql.TxOptions{}, func(tx *rawsql.Tx) error {
		tx.OnAfterCommit(func(_ context.Context) error {
			return errors.New("webhook dispatch timeout")
		})
		_, err := tx.Exec(ctx, "UPDATE orders SET status = ? WHERE id = ?", "paid", 701)
		return err
	})
	if !errors.Is(err, rawsql.ErrAfterCommitFailed) {
		t.Fatalf("expected ErrAfterCommitFailed, got %v", err)
	}
	var acErr *rawsql.AfterCommitError
	if !errors.As(err, &acErr) || !acErr.Committed {
		t.Fatalf("expected AfterCommitError with Committed == true, got %T (%v)", err, err)
	}

	// Verify ModelFromSQL works directly over a caller-owned standard *sql.DB
	stdDB := sql.OpenDB(conn)
	defer stdDB.Close()
	stdMQ, err := rawsql.ModelFromSQL[ormTag](stdDB, rawsql.MySQL)
	if err != nil {
		t.Fatalf("ModelFromSQL failed: %v", err)
	}
	tags, err := stdMQ.ForTenant(int64(5)).Get(ctx)
	if err != nil || len(tags) != 1 || tags[0].Name != "Priority" {
		t.Fatalf("ModelFromSQL Get failed: %+v (%v)", tags, err)
	}
}

// ============================================================================
// Reproducer 5: SQL Transparency, Tenant OrWhereGroup Safety, CursorPaginate,
// Stream Cleanup & CompiledSelectPlan
// ============================================================================

func TestORMReproducer5_TransparencyTenantsPaginationAndCompiledPlan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 11, 8, 15, 0, 0, 0, time.UTC)

	conn := &ormMockConnector{
		queryFn: func(q string, _ []driver.Value, _ bool) ([]string, [][]driver.Value, error) {
			if strings.HasPrefix(q, "EXPLAIN ") {
				return []string{"id", "select_type", "table", "type"},
					[][]driver.Value{{int64(1), "SIMPLE", "orders", "ref"}}, nil
			}
			if strings.Contains(q, "`order_number`, `total`") && !strings.Contains(q, "`status`,") {
				return []string{"id", "customer_id", "order_number", "total"},
					[][]driver.Value{
						{int64(10), int64(1), "ORD-10", []byte("50.00")},
						{int64(12), int64(2), "ORD-12", []byte("50.00")},
						{int64(15), int64(3), "ORD-15", []byte("40.00")},
					}, nil
			}
			// Return 3 rows for CursorPaginate(perPage=2) -> 2 kept + 1 extra proving HasMore=true
			return []string{"id", "tenant_id", "customer_id", "order_number", "status", "total", "created_at"},
				[][]driver.Value{
					{int64(10), int64(7), int64(1), "ORD-10", "paid", []byte("50.00"), now},
					{int64(12), int64(7), int64(2), "ORD-12", "paid", []byte("50.00"), now},
					{int64(15), int64(7), int64(3), "ORD-15", "paid", []byte("40.00"), now},
				}, nil
		},
	}

	db, err := rawsql.Open(rawsql.Config{Dialect: rawsql.MySQL, Connector: conn})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer db.Close()

	// 1. Tenant isolation & Soft-Delete parenthesization with OrWhereGroup:
	// Even when the caller chains OrWhereGroup, tenant_id and deleted_at MUST remain outside the OR group!
	q := rawsql.Model[ormOrder](db).
		ForTenant(int64(7)).
		WhereEq("status", "paid").
		OrWhereGroup(func(g *rawsql.PredicateGroup) {
			g.WhereEq("status", "shipped").WhereOp("total", ">=", 100)
		})

	sqlStr, args, err := q.ToSQL()
	if err != nil {
		t.Fatalf("ToSQL failed: %v", err)
	}
	wantWhere := "WHERE `tenant_id` = ? AND `deleted_at` IS NULL AND (`status` = ? OR (`status` = ? AND `total` >= ?))"
	if !strings.Contains(sqlStr, wantWhere) || len(args) != 4 {
		t.Fatalf("OrWhereGroup escaped tenant/soft-delete envelope!\ngot:  %s\nwant: %s", sqlStr, wantWhere)
	}

	// RequireTenant fails with ErrMissingTenantScope when no tenant is supplied
	_, err = rawsql.Model[ormOrder](db).RequireTenant().Get(ctx)
	if !errors.Is(err, rawsql.ErrMissingTenantScope) {
		t.Fatalf("expected ErrMissingTenantScope, got %v", err)
	}

	// Explain(ctx)
	explainRows, err := q.Explain(ctx)
	if err != nil || len(explainRows) != 1 || explainRows[0]["table"] != "orders" {
		t.Fatalf("Explain failed: %+v (%v)", explainRows, err)
	}

	// 2. Keyset CursorPaginate with duplicate sort values (total = 50.00 on IDs 10 and 12)
	page1, err := rawsql.Model[ormOrder](db).
		ForTenant(int64(7)).
		OrderBy("total", rawsql.Desc).
		CursorPaginate(ctx, 2, "")
	if err != nil {
		t.Fatalf("CursorPaginate page1 failed: %v", err)
	}
	if len(page1.Items) != 2 || !page1.HasMore || page1.NextCursor == "" {
		t.Fatalf("unexpected page1: len=%d hasMore=%v cursor=%q", len(page1.Items), page1.HasMore, page1.NextCursor)
	}

	// Feed NextCursor into page 2 and verify tie-breaker seek SQL:
	// `(`total` < ? OR (`total` = ? AND `id` < ?))`
	conn.resetRecorded()
	_, err = rawsql.Model[ormOrder](db).
		ForTenant(int64(7)).
		OrderBy("total", rawsql.Desc).
		CursorPaginate(ctx, 2, page1.NextCursor)
	if err != nil {
		t.Fatalf("CursorPaginate page2 failed: %v", err)
	}
	p2SQL := conn.recordedQueries()[0].SQL
	if !strings.Contains(p2SQL, "(`total` < ? OR (`total` = ? AND `id` < ?))") ||
		!strings.Contains(p2SQL, "ORDER BY `total` DESC, `id` DESC LIMIT ?") {
		t.Fatalf("unexpected keyset seek SQL: %s", p2SQL)
	}

	// Tampered or mismatched sort direction cursor must be rejected with ErrInvalidCursor
	_, err = rawsql.Model[ormOrder](db).
		ForTenant(int64(7)).
		OrderBy("total", rawsql.Asc). // Mismatched direction (Asc vs Desc in cursor)!
		CursorPaginate(ctx, 2, page1.NextCursor)
	if !errors.Is(err, rawsql.ErrInvalidCursor) {
		t.Fatalf("expected ErrInvalidCursor on mismatched cursor direction, got %v", err)
	}

	// 3. Stream early exit via ErrStopChunk closes *Rows cleanly without leaking open cursors!
	openBefore := conn.openRows.Load()
	closedBefore := conn.closedRows.Load()
	streamedCount := 0
	err = rawsql.Model[ormOrder](db).ForTenant(int64(7)).Stream(ctx, func(_ ormOrder) error {
		streamedCount++
		return rawsql.ErrStopChunk // Stop after first row!
	})
	if err != nil || streamedCount != 1 {
		t.Fatalf("Stream early stop = (%v, count=%d), want (nil, 1)", err, streamedCount)
	}
	if conn.openRows.Load()-openBefore != conn.closedRows.Load()-closedBefore {
		t.Fatalf("Stream leaked open rows: opened=%d closed=%d", conn.openRows.Load(), conn.closedRows.Load())
	}

	// 4. CompiledSelectPlan (pre-compiled SQL + field index paths + pooled scan buffer)
	plan, err := rawsql.CompileSelectPlan[ormOrder, ormOrderSummaryDTO](
		rawsql.Model[ormOrder](db).
			ForTenant(int64(7)).
			WhereEq("status", "paid").
			OrderBy("id", rawsql.Asc).
			Limit(10),
	)
	if err != nil {
		t.Fatalf("CompileSelectPlan failed: %v", err)
	}
	if plan.ParamCount() != 3 {
		t.Fatalf("plan.ParamCount() = %d, want 3 (tenant_id, status, limit)", plan.ParamCount())
	}
	compiledItems, err := plan.All(ctx, db, int64(7), "paid", 10)
	if err != nil || len(compiledItems) != 3 || compiledItems[0].OrderNumber != "ORD-10" {
		t.Fatalf("plan.All failed: %+v (%v)", compiledItems, err)
	}
}

// ============================================================================
// Fuzz Test for Dynamic Identifiers, Sort Whitelists, Mass Assignment & Cursors
// ============================================================================

func FuzzORMIdentifiersAndCursors(f *testing.F) {
	f.Add("created_at", "DESC", "dGVzdA")
	f.Add("id; DROP TABLE orders;--", "ASC; --", "{bad-json")
	f.Add("customer_id", "INVALID_DIR", "")
	f.Add("orders.status", "asc", "eyJ0Ijoib3JkZXJzIn0")

	conn := &ormMockConnector{}
	db, err := rawsql.Open(rawsql.Config{Dialect: rawsql.MySQL, Connector: conn})
	if err != nil {
		f.Fatalf("Open failed: %v", err)
	}
	defer db.Close()

	base := rawsql.Model[ormOrder](db)

	f.Fuzz(func(t *testing.T, col, dir, cursor string) {
		// 1. OrderByAllowed must only succeed if col == "id" or "created_at" and dir is ASC/DESC/""
		qAllowed := base.OrderByAllowed(col, dir, "id", "created_at")
		_, _, errAllowed := qAllowed.ToSQL()
		trimmedCol := strings.TrimSpace(col)
		trimmedDir := strings.ToUpper(strings.TrimSpace(dir))
		validAllowed := (trimmedCol == "id" || trimmedCol == "created_at") && (trimmedDir == "" || trimmedDir == "ASC" || trimmedDir == "DESC")
		if validAllowed && errAllowed != nil {
			t.Fatalf("valid OrderByAllowed(%q, %q) failed: %v", col, dir, errAllowed)
		}
		if !validAllowed && !errors.Is(errAllowed, rawsql.ErrDisallowedSort) {
			t.Fatalf("invalid OrderByAllowed(%q, %q) did not return ErrDisallowedSort: %v", col, dir, errAllowed)
		}

		// 2. Arbitrary cursor strings must never panic
		if cursor != "" {
			_, _ = base.OrderBy("id", rawsql.Asc).CursorPaginate(context.Background(), 5, cursor)
		}
	})
}
