package rawsql_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/sql/mysql"
)

// ============================================================================
// Live Relational Domain Models (MySQL 8.4 & MariaDB 12.3 Verification)
// ============================================================================

type liveCustomer struct {
	ID        int64                  `db:"id,pk,auto"`
	TenantID  int64                  `db:"tenant_id,tenant"`
	Name      string                 `db:"name,fillable"`
	Email     string                 `db:"email,fillable"`
	Tier      string                 `db:"tier,fillable"`
	IsVIP     bool                   `db:"is_vip,fillable"`
	Orders    []liveOrder            `rawgo:"relation:has_many,fk:customer_id,ref:id,order:id asc"`
	LatestOrd *liveOrder             `rawgo:"relation:has_one,fk:customer_id,ref:id,order:id desc"`
	CreatedAt time.Time              `db:"created_at,created_at"`
	UpdatedAt time.Time              `db:"updated_at,updated_at"`
	DeletedAt rawsql.Null[time.Time] `db:"deleted_at,soft_delete"`
}

func (liveCustomer) TableName() string { return "orm_customers" }

type liveOrderMeta struct {
	Source  string `json:"source"`
	Channel string `json:"channel"`
}

type liveOrder struct {
	ID              int64                            `db:"id,pk,auto"`
	TenantID        int64                            `db:"tenant_id,tenant"`
	CustomerID      int64                            `db:"customer_id,fillable"`
	OrderNumber     string                           `db:"order_number,fillable"`
	Status          string                           `db:"status,fillable"`
	DiscountCents   int64                            `db:"discount_cents,fillable"`
	TaxExempt       bool                             `db:"tax_exempt,fillable"`
	Notes           string                           `db:"notes,fillable"`
	FulfillmentNote string                           `db:"fulfillment_note,fillable"`
	CouponCode      rawsql.Null[string]              `db:"coupon_code,fillable"`
	Total           rawsql.Decimal                   `db:"total,fillable"`
	Meta            rawsql.JSONColumn[liveOrderMeta] `db:"meta,fillable"`
	InternalFlag    string                           `db:"internal_flag,guarded"`
	Version         int64                            `db:"version,version"`
	ItemsCount      int64                            `db:"items_count" rawgo:"count_of:Items"`
	Customer        *liveCustomer                    `rawgo:"relation:belongs_to,fk:customer_id,ref:id"`
	Items           []liveOrderItem                  `rawgo:"relation:has_many,fk:order_id,ref:id,order:id asc"`
	Tags            []liveTag                        `rawgo:"relation:many_to_many,pivot:orm_order_tags,fk:order_id,rfk:tag_id,ref:id,rref:id,order:id asc"`
	CreatedAt       time.Time                        `db:"created_at,created_at"`
	UpdatedAt       time.Time                        `db:"updated_at,updated_at"`
	DeletedAt       rawsql.Null[time.Time]           `db:"deleted_at,soft_delete"`

	hookEvents []string `db:"-"`
}

func (liveOrder) TableName() string { return "orm_orders" }

func (o *liveOrder) BeforeCreate(_ context.Context, exec rawsql.Executor) error {
	_, inTx := exec.(*rawsql.Tx)
	o.hookEvents = append(o.hookEvents, fmt.Sprintf("BeforeCreate(tx=%v)", inTx))
	if o.Version == 0 {
		o.Version = 1
	}
	return nil
}

func (o *liveOrder) AfterCreate(_ context.Context, exec rawsql.Executor) error {
	_, inTx := exec.(*rawsql.Tx)
	o.hookEvents = append(o.hookEvents, fmt.Sprintf("AfterCreate(tx=%v)", inTx))
	return nil
}

type liveOrderItem struct {
	ID        int64          `db:"id,pk,auto"`
	OrderID   int64          `db:"order_id"`
	SKU       string         `db:"sku"`
	Quantity  int64          `db:"quantity"`
	UnitPrice rawsql.Decimal `db:"unit_price"`
}

func (liveOrderItem) TableName() string { return "orm_order_items" }

type liveTag struct {
	ID       int64  `db:"id,pk,auto"`
	TenantID int64  `db:"tenant_id,tenant"`
	Name     string `db:"name"`
}

func (liveTag) TableName() string { return "orm_tags" }

type liveOrderSummaryDTO struct {
	ID          int64          `db:"id"`
	CustomerID  int64          `db:"customer_id"`
	OrderNumber string         `db:"order_number"`
	Status      string         `db:"status"`
	Total       rawsql.Decimal `db:"total"`
}

type liveCustomerSpendRow struct {
	CustomerID  int64          `db:"customer_id"`
	Customer    string         `db:"customer_name"`
	OrderCount  int64          `db:"order_count"`
	TotalBooked rawsql.Decimal `db:"total_booked"`
}

func openLiveORMHandle(tb testing.TB, srv *disposableServer) (*sql.DB, *rawsql.DB) {
	tb.Helper()
	cfg := srv.defaultAppConfig("rawgo_test")
	cfg.Network = "unix"
	cfg.Addr = srv.socketPath
	cfg.User = "native_u"
	cfg.Password = "NativePass#2026"
	cfg.TLSMode = mysql.TLSModeDisable

	conn, err := mysql.NewConnector(cfg)
	if err != nil {
		tb.Fatalf("NewConnector: %v", err)
	}
	stdDB := sql.OpenDB(conn)
	stdDB.SetMaxOpenConns(16)
	stdDB.SetMaxIdleConns(16)

	rDB, err := rawsql.FromSQL(stdDB, srv.dialect, rawsql.WithStatementCache(64))
	if err != nil {
		tb.Fatalf("FromSQL: %v", err)
	}
	tb.Cleanup(func() {
		_ = rDB.Close()
		_ = stdDB.Close()
	})
	return stdDB, rDB
}

func migrateLiveORMSchema(tb testing.TB, ctx context.Context, rDB *rawsql.DB) {
	tb.Helper()
	for _, tbl := range []string{"orm_order_tags", "orm_order_items", "orm_orders", "orm_tags", "orm_customers", "rawgo_orm_migrations"} {
		_, _ = rDB.Exec(ctx, "DROP TABLE IF EXISTS "+tbl)
	}

	migrator, err := rawsql.NewMigrator(rDB, rawsql.MigratorOptions{TableName: "rawgo_orm_migrations"})
	if err != nil {
		tb.Fatalf("NewMigrator: %v", err)
	}

	migrations := []rawsql.Migration{
		{
			Version: "0001",
			Name:    "create_order_management_domain",
			UpSQL: `CREATE TABLE orm_customers (
				id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
				tenant_id BIGINT NOT NULL,
				name VARCHAR(128) NOT NULL,
				email VARCHAR(160) NOT NULL,
				tier VARCHAR(32) NOT NULL DEFAULT 'standard',
				is_vip TINYINT(1) NOT NULL DEFAULT 0,
				created_at DATETIME(6) NOT NULL,
				updated_at DATETIME(6) NOT NULL,
				deleted_at DATETIME(6) NULL,
				INDEX idx_customers_tenant (tenant_id, id)
			) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

			CREATE TABLE orm_orders (
				id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
				tenant_id BIGINT NOT NULL,
				customer_id BIGINT NOT NULL,
				order_number VARCHAR(64) NOT NULL,
				status VARCHAR(32) NOT NULL DEFAULT 'pending',
				discount_cents BIGINT NOT NULL DEFAULT 0,
				tax_exempt TINYINT(1) NOT NULL DEFAULT 0,
				notes VARCHAR(255) NOT NULL DEFAULT '',
				coupon_code VARCHAR(64) NULL,
				total DECIMAL(14, 2) NOT NULL,
				meta JSON NULL,
				internal_flag VARCHAR(64) NOT NULL DEFAULT 'normal',
				version BIGINT NOT NULL DEFAULT 1,
				created_at DATETIME(6) NOT NULL,
				updated_at DATETIME(6) NOT NULL,
				deleted_at DATETIME(6) NULL,
				INDEX idx_orders_tenant_status (tenant_id, status, id),
				INDEX idx_orders_customer (customer_id, id),
				CONSTRAINT fk_orm_orders_customer FOREIGN KEY (customer_id) REFERENCES orm_customers(id)
			) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

			CREATE TABLE orm_order_items (
				id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
				order_id BIGINT NOT NULL,
				sku VARCHAR(64) NOT NULL,
				quantity BIGINT NOT NULL,
				unit_price DECIMAL(14, 2) NOT NULL,
				INDEX idx_items_order (order_id, id),
				CONSTRAINT fk_orm_items_order FOREIGN KEY (order_id) REFERENCES orm_orders(id) ON DELETE CASCADE
			) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

			CREATE TABLE orm_tags (
				id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
				tenant_id BIGINT NOT NULL,
				name VARCHAR(64) NOT NULL,
				INDEX idx_tags_tenant (tenant_id, id)
			) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

			CREATE TABLE orm_order_tags (
				order_id BIGINT NOT NULL,
				tag_id BIGINT NOT NULL,
				PRIMARY KEY (order_id, tag_id),
				INDEX idx_order_tags_tag (tag_id)
			) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;`,
			DownSQL: `DROP TABLE IF EXISTS orm_order_tags;
			DROP TABLE IF EXISTS orm_order_items;
			DROP TABLE IF EXISTS orm_orders;
			DROP TABLE IF EXISTS orm_tags;
			DROP TABLE IF EXISTS orm_customers;`,
		},
		{
			Version: "0002",
			Name:    "add_fulfillment_note_column_to_orders",
			UpSQL:   `ALTER TABLE orm_orders ADD COLUMN fulfillment_note VARCHAR(255) NOT NULL DEFAULT '' AFTER notes;`,
			DownSQL: `ALTER TABLE orm_orders DROP COLUMN fulfillment_note;`,
		},
	}

	if err := migrator.Register(migrations...); err != nil {
		tb.Fatalf("migrator.Register: %v", err)
	}
	applied, err := migrator.Up(ctx)
	if err != nil {
		tb.Fatalf("migrator.Up: %v", err)
	}
	if len(applied) != 2 {
		tb.Fatalf("expected 2 applied migrations, got %d", len(applied))
	}
}

func TestLiveMySQL84AndMariaDB12_ORMFullWorkflow(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping live MySQL/MariaDB ORM workflow in -short mode")
	}

	t.Run("MySQL84", func(t *testing.T) {
		srv := startDisposableMySQL84(t)
		t.Logf("Running full ORM workflow against Oracle MySQL %s", srv.version)
		verifyLiveORMWorkflow(t, srv)
	})

	t.Run("MariaDB12", func(t *testing.T) {
		srv := startDisposableMariaDB12(t)
		t.Logf("Running full ORM workflow against MariaDB %s", srv.version)
		verifyLiveORMWorkflow(t, srv)
	})
}

func verifyLiveORMWorkflow(t *testing.T, srv *disposableServer) {
	ctx := context.Background()
	_, rDB := openLiveORMHandle(t, srv)
	migrateLiveORMSchema(t, ctx, rDB)

	const tenantA = int64(100)
	const tenantB = int64(200)

	// =========================================================================
	// SCENARIO 1: Create an order with line items & tags inside a transaction,
	// with lifecycle hooks and OnAfterCommit notification.
	// =========================================================================
	var afterCommitOrderID int64
	var rolledBackSavepointHookFired bool

	alice := liveCustomer{
		TenantID: tenantA,
		Name:     "Alice Vance",
		Email:    "alice@example.org",
		Tier:     "enterprise",
		IsVIP:    true,
	}
	bob := liveCustomer{
		TenantID: tenantA,
		Name:     "Bob Mercer",
		Email:    "bob@example.org",
		Tier:     "standard",
		IsVIP:    false,
	}
	otherTenantCust := liveCustomer{
		TenantID: tenantB,
		Name:     "Tenant B Corp",
		Email:    "tb@example.org",
		Tier:     "enterprise",
		IsVIP:    true,
	}
	for _, c := range []*liveCustomer{&alice, &bob, &otherTenantCust} {
		if err := rawsql.Model[liveCustomer](rDB).ForTenant(c.TenantID).Create(ctx, c); err != nil {
			t.Fatalf("Create customer %s failed: %v", c.Name, err)
		}
	}

	tagPriority := liveTag{TenantID: tenantA, Name: "Priority"}
	tagFragile := liveTag{TenantID: tenantA, Name: "Fragile"}
	tagExport := liveTag{TenantID: tenantA, Name: "Export"}
	for _, tg := range []*liveTag{&tagPriority, &tagFragile, &tagExport} {
		if err := rawsql.Model[liveTag](rDB).ForTenant(tg.TenantID).Create(ctx, tg); err != nil {
			t.Fatalf("Create tag %s failed: %v", tg.Name, err)
		}
	}

	var order1 liveOrder
	err := rawsql.WithTx(ctx, rDB, rawsql.TxOptions{}, func(tx *rawsql.Tx) error {
		order1 = liveOrder{
			TenantID:        tenantA,
			CustomerID:      alice.ID,
			OrderNumber:     "ORD-2026-001",
			Status:          "paid",
			DiscountCents:   500,
			TaxExempt:       true,
			Notes:           "Deliver to loading dock B",
			FulfillmentNote: "Packed in crate #4",
			CouponCode:      rawsql.Some("VIP500"),
			Total:           rawsql.MustParseDecimal("250.00"),
			Meta:            rawsql.NewJSONColumn(liveOrderMeta{Source: "web", Channel: "b2b"}),
		}
		if err := rawsql.Model[liveOrder](tx).ForTenant(tenantA).Create(ctx, &order1); err != nil {
			return err
		}

		items := []liveOrderItem{
			{OrderID: order1.ID, SKU: "SRV-BLADE-01", Quantity: 2, UnitPrice: rawsql.MustParseDecimal("100.00")},
			{OrderID: order1.ID, SKU: "CBL-SFP-10G", Quantity: 5, UnitPrice: rawsql.MustParseDecimal("10.00")},
			{OrderID: order1.ID, SKU: "BRK-RACK-1U", Quantity: 1, UnitPrice: rawsql.MustParseDecimal("0.00")},
		}
		if _, err := rawsql.Model[liveOrderItem](tx).CreateMany(ctx, items, 10); err != nil {
			return err
		}

		if err := rawsql.Model[liveOrder](tx).ForTenant(tenantA).AttachManyToMany(ctx, order1.ID, "Tags", []any{tagPriority.ID, tagFragile.ID}); err != nil {
			return err
		}

		// Nested savepoint that rolls back: its OnAfterCommit callback MUST be discarded!
		_ = tx.WithSavepoint(ctx, "sp_abort_test", func(sp *rawsql.Tx) error {
			sp.OnAfterCommit(func(_ context.Context) error {
				rolledBackSavepointHookFired = true
				return nil
			})
			return errors.New("abort savepoint")
		})

		tx.OnAfterCommit(func(_ context.Context) error {
			afterCommitOrderID = order1.ID
			return nil
		})
		return nil
	})
	if err != nil {
		t.Fatalf("Scenario 1 transaction failed: %v", err)
	}
	if afterCommitOrderID != order1.ID || rolledBackSavepointHookFired {
		t.Fatalf("OnAfterCommit state invalid: afterCommitOrderID=%d (want %d), rolledBackSavepointHookFired=%v",
			afterCommitOrderID, order1.ID, rolledBackSavepointHookFired)
	}
	if len(order1.hookEvents) != 2 || order1.hookEvents[0] != "BeforeCreate(tx=true)" || order1.hookEvents[1] != "AfterCreate(tx=true)" {
		t.Fatalf("unexpected hookEvents: %v", order1.hookEvents)
	}

	// Seed 2 more orders for Tenant A and 1 order for Tenant B to test pagination, keyset tie-breaking & tenant boundaries
	order2 := liveOrder{
		TenantID:      tenantA,
		CustomerID:    alice.ID,
		OrderNumber:   "ORD-2026-002",
		Status:        "paid",
		DiscountCents: 0,
		TaxExempt:     false,
		Notes:         "Second order with identical total for keyset tie-breaker",
		Total:         rawsql.MustParseDecimal("250.00"),
		Meta:          rawsql.NewJSONColumn(liveOrderMeta{Source: "api", Channel: "b2b"}),
	}
	if err := rawsql.Model[liveOrder](rDB).ForTenant(tenantA).Create(ctx, &order2); err != nil {
		t.Fatalf("Create order2: %v", err)
	}
	_, err = rawsql.Model[liveOrderItem](rDB).CreateMany(ctx, []liveOrderItem{
		{OrderID: order2.ID, SKU: "SSD-NVME-4TB", Quantity: 1, UnitPrice: rawsql.MustParseDecimal("200.00")},
		{OrderID: order2.ID, SKU: "CBL-SFP-10G", Quantity: 5, UnitPrice: rawsql.MustParseDecimal("10.00")},
	}, 10)
	if err != nil {
		t.Fatalf("CreateMany order2 items: %v", err)
	}
	if err := rawsql.Model[liveOrder](rDB).ForTenant(tenantA).SyncManyToMany(ctx, order2.ID, "Tags", []any{tagPriority.ID, tagExport.ID}); err != nil {
		t.Fatalf("SyncManyToMany order2: %v", err)
	}

	order3 := liveOrder{
		TenantID:    tenantA,
		CustomerID:  bob.ID,
		OrderNumber: "ORD-2026-003",
		Status:      "paid",
		Total:       rawsql.MustParseDecimal("75.00"),
		Meta:        rawsql.NewJSONColumn(liveOrderMeta{Source: "web", Channel: "retail"}),
	}
	if err := rawsql.Model[liveOrder](rDB).ForTenant(tenantA).Create(ctx, &order3); err != nil {
		t.Fatalf("Create order3: %v", err)
	}
	if err := rawsql.Model[liveOrderItem](rDB).Create(ctx, &liveOrderItem{
		OrderID: order3.ID, SKU: "PSU-750W", Quantity: 1, UnitPrice: rawsql.MustParseDecimal("75.00"),
	}); err != nil {
		t.Fatalf("Create order3 item: %v", err)
	}

	tenantBOrder := liveOrder{
		TenantID:    tenantB,
		CustomerID:  otherTenantCust.ID,
		OrderNumber: "ORD-TENANT-B",
		Status:      "paid",
		Total:       rawsql.MustParseDecimal("999.00"),
	}
	if err := rawsql.Model[liveOrder](rDB).ForTenant(tenantB).Create(ctx, &tenantBOrder); err != nil {
		t.Fatalf("Create tenantBOrder: %v", err)
	}

	// =========================================================================
	// SCENARIO 2: List a paginated order view with customer, line items, tags,
	// per-parent limits, WhereHas, WithCount, CursorPaginate & Query Budget!
	// =========================================================================
	bctx, tracker := rawsql.WithQueryBudget(ctx, 5) // 1 COUNT + 1 SELECT orders + 1 Customer + 1 Items + 1 Tags = 5 queries

	page, err := rawsql.Model[liveOrder](rDB).
		ForTenant(tenantA).
		WhereEq("status", "paid").
		WithCount("Items").
		With("Customer", "Tags").
		WithConstrained("Items", func(rq *rawsql.RelationQuery) *rawsql.RelationQuery {
			return rq.PerParentLimit(2) // Top 2 items per order via ROW_NUMBER() OVER (PARTITION BY order_id ...)
		}).
		OrderBy("id", rawsql.Asc).
		Paginate(bctx, 1, 10)
	if err != nil {
		t.Fatalf("Scenario 2 Paginate with preloads failed: %v", err)
	}
	if tracker.QueryCount() != 5 {
		t.Fatalf("expected exactly 5 queries for paginated preload, got %d:\n%+v", tracker.QueryCount(), tracker.Queries())
	}
	if page.Total != 3 || len(page.Items) != 3 {
		t.Fatalf("expected 3 Tenant A orders (Tenant B isolated), got total=%d items=%d", page.Total, len(page.Items))
	}

	got1 := page.Items[0]
	if got1.Customer == nil || got1.Customer.Name != "Alice Vance" {
		t.Fatalf("Order 1 Customer preload failed: %+v", got1.Customer)
	}
	if got1.ItemsCount != 3 {
		t.Fatalf("Order 1 WithCount('Items') = %d, want 3 (total items in DB)", got1.ItemsCount)
	}
	if len(got1.Items) != 2 {
		t.Fatalf("Order 1 PerParentLimit(2) returned %d items, want 2", len(got1.Items))
	}
	if len(got1.Tags) != 2 || got1.Tags[0].Name != "Priority" || got1.Tags[1].Name != "Fragile" {
		t.Fatalf("Order 1 Tags preload mismatch: %+v", got1.Tags)
	}
	if got1.Meta.V.Source != "web" || got1.FulfillmentNote != "Packed in crate #4" {
		t.Fatalf("Order 1 JSONColumn/migrated column mismatch: meta=%+v note=%q", got1.Meta.V, got1.FulfillmentNote)
	}

	// Verify WhereHas (single SQL EXISTS subquery)
	sfpOrders, err := rawsql.Model[liveOrder](rDB).
		ForTenant(tenantA).
		WhereHas("Items", func(rq *rawsql.RelationQuery) *rawsql.RelationQuery {
			return rq.WhereEq("sku", "CBL-SFP-10G")
		}).
		OrderBy("id", rawsql.Asc).
		Get(ctx)
	if err != nil || len(sfpOrders) != 2 {
		t.Fatalf("WhereHas SKU=CBL-SFP-10G returned %d orders (%v), want 2", len(sfpOrders), err)
	}

	// Verify deterministic composite keyset CursorPaginate across duplicate `total = 250.00`
	cPage1, err := rawsql.Model[liveOrder](rDB).
		ForTenant(tenantA).
		OrderBy("total", rawsql.Desc).
		CursorPaginate(ctx, 1, "")
	if err != nil || len(cPage1.Items) != 1 || !cPage1.HasMore {
		t.Fatalf("CursorPaginate page 1 failed: %+v (%v)", cPage1, err)
	}
	cPage2, err := rawsql.Model[liveOrder](rDB).
		ForTenant(tenantA).
		OrderBy("total", rawsql.Desc).
		CursorPaginate(ctx, 1, cPage1.NextCursor)
	if err != nil || len(cPage2.Items) != 1 || cPage2.Items[0].ID == cPage1.Items[0].ID {
		t.Fatalf("CursorPaginate page 2 tie-breaker failed: p1=%d p2=%+v (%v)", cPage1.Items[0].ID, cPage2, err)
	}

	// =========================================================================
	// SCENARIO 3: Partial update preserving omitted fields while setting
	// explicit 0, false, "", and SQL NULL; optimistic lock; partial model guard.
	// =========================================================================
	patch := rawsql.NewChangeset[liveOrder]().
		Set("discount_cents", int64(0)).  // explicit int 0
		Set("tax_exempt", false).         // explicit bool false
		Set("notes", "").                 // explicit empty string ""
		SetNull("coupon_code").           // explicit SQL NULL
		Set("status", "shipped")

	if err := rawsql.Model[liveOrder](rDB).ForTenant(tenantA).PatchModel(ctx, &order1, patch); err != nil {
		t.Fatalf("Scenario 3 PatchModel failed: %v", err)
	}
	if order1.Version != 2 {
		t.Fatalf("expected optimistic lock version=2 after PatchModel, got %d", order1.Version)
	}

	reloaded1, err := rawsql.Model[liveOrder](rDB).ForTenant(tenantA).Find(ctx, order1.ID)
	if err != nil {
		t.Fatalf("Reload order1 failed: %v", err)
	}
	if reloaded1.DiscountCents != 0 || reloaded1.TaxExempt != false || reloaded1.Notes != "" || reloaded1.CouponCode.Valid {
		t.Fatalf("Explicit zero/NULL values were lost!\ngot: discount=%d taxExempt=%v notes=%q coupon=%+v",
			reloaded1.DiscountCents, reloaded1.TaxExempt, reloaded1.Notes, reloaded1.CouponCode)
	}
	// Verify omitted columns (`order_number`, `fulfillment_note`, `total`) were preserved intact!
	if reloaded1.OrderNumber != "ORD-2026-001" || reloaded1.FulfillmentNote != "Packed in crate #4" || reloaded1.Total.String() != "250.00" {
		t.Fatalf("Omitted columns were clobbered during PatchModel: %+v", reloaded1)
	}

	// Stale version update must fail with ErrOptimisticLockFailed
	staleOrder := reloaded1
	staleOrder.Version = 1 // stale!
	err = rawsql.Model[liveOrder](rDB).ForTenant(tenantA).PatchModel(ctx, &staleOrder, rawsql.NewChangeset[liveOrder]().Set("status", "delivered"))
	if !errors.Is(err, rawsql.ErrOptimisticLockFailed) {
		t.Fatalf("expected ErrOptimisticLockFailed on stale version write, got %v", err)
	}

	// Partial projection `.Select("id", "status")` must refuse ReplaceModel with ErrPartialModelWrite
	partialOrder, err := rawsql.Model[liveOrder](rDB).
		ForTenant(tenantA).
		Select("id", "status").
		Find(ctx, order1.ID)
	if err != nil {
		t.Fatalf("Partial Select Find failed: %v", err)
	}
	if err := rawsql.Model[liveOrder](rDB).ForTenant(tenantA).ReplaceModel(ctx, &partialOrder); !errors.Is(err, rawsql.ErrPartialModelWrite) {
		t.Fatalf("expected ErrPartialModelWrite when calling ReplaceModel on partial projection, got %v", err)
	}

	// Soft-delete order3 and verify default exclusion + RestoreModel
	if err := rawsql.Model[liveOrder](rDB).ForTenant(tenantA).DeleteModel(ctx, &order3); err != nil {
		t.Fatalf("DeleteModel (soft delete) order3 failed: %v", err)
	}
	activeCount, err := rawsql.Model[liveOrder](rDB).ForTenant(tenantA).Count(ctx)
	if err != nil || activeCount != 2 {
		t.Fatalf("expected 2 active orders after soft delete, got %d (%v)", activeCount, err)
	}
	trashedCount, err := rawsql.Model[liveOrder](rDB).ForTenant(tenantA).OnlyTrashed().Count(ctx)
	if err != nil || trashedCount != 1 {
		t.Fatalf("expected 1 trashed order, got %d (%v)", trashedCount, err)
	}
	if err := rawsql.Model[liveOrder](rDB).ForTenant(tenantA).RestoreModel(ctx, &order3); err != nil {
		t.Fatalf("RestoreModel order3 failed: %v", err)
	}

	// =========================================================================
	// SCENARIO 4: Combine ORM operations and handwritten parameterized SQL
	// inside one transaction (`*rawsql.Tx`).
	// =========================================================================
	var spendReport []liveCustomerSpendRow
	err = rawsql.WithTx(ctx, rDB, rawsql.TxOptions{}, func(tx *rawsql.Tx) error {
		// 1. ORM write bound to tx
		if err := rawsql.Model[liveOrder](tx).ForTenant(tenantA).PatchModel(ctx, &reloaded1,
			rawsql.NewChangeset[liveOrder]().Set("fulfillment_note", "Delivered & signed"),
		); err != nil {
			return err
		}

		// 2. Handwritten parameterized SQL query bound to the exact same tx (sees uncommitted ORM changes!)
		const reportSQL = `
			SELECT c.id AS customer_id,
			       c.name AS customer_name,
			       COUNT(o.id) AS order_count,
			       CAST(COALESCE(SUM(o.total), 0.00) AS DECIMAL(14,2)) AS total_booked
			FROM orm_customers c
			INNER JOIN orm_orders o ON o.customer_id = c.id AND o.deleted_at IS NULL
			WHERE c.tenant_id = ? AND o.tenant_id = ?
			GROUP BY c.id, c.name
			ORDER BY total_booked DESC, c.id ASC`

		var qErr error
		spendReport, qErr = rawsql.SelectAll[liveCustomerSpendRow](ctx, tx, reportSQL, tenantA, tenantA)
		return qErr
	})
	if err != nil {
		t.Fatalf("Scenario 4 mixed ORM + handwritten SQL transaction failed: %v", err)
	}
	if len(spendReport) != 2 || spendReport[0].Customer != "Alice Vance" || spendReport[0].OrderCount != 2 || spendReport[0].TotalBooked.String() != "500.00" {
		t.Fatalf("unexpected spendReport: %+v", spendReport)
	}
}

// ============================================================================
// Live ORM Benchmarks vs Handwritten database/sql & CompiledSelectPlan
// ============================================================================

func setupORMBenchmarkDomain(b *testing.B, srv *disposableServer) (*sql.DB, *rawsql.DB) {
	b.Helper()
	ctx := context.Background()
	stdDB, rDB := openLiveORMHandle(b, srv)
	migrateLiveORMSchema(b, ctx, rDB)

	cust := liveCustomer{
		TenantID: 1,
		Name:     "Benchmark Customer",
		Email:    "bench@example.org",
		Tier:     "enterprise",
		IsVIP:    true,
	}
	if err := rawsql.Model[liveCustomer](rDB).ForTenant(int64(1)).Create(ctx, &cust); err != nil {
		b.Fatalf("Create benchmark customer: %v", err)
	}
	tag1 := liveTag{TenantID: 1, Name: "Urgent"}
	tag2 := liveTag{TenantID: 1, Name: "Insured"}
	_ = rawsql.Model[liveTag](rDB).ForTenant(int64(1)).Create(ctx, &tag1)
	_ = rawsql.Model[liveTag](rDB).ForTenant(int64(1)).Create(ctx, &tag2)

	for i := 1; i <= 40; i++ {
		ord := liveOrder{
			TenantID:    1,
			CustomerID:  cust.ID,
			OrderNumber: fmt.Sprintf("BENCH-ORD-%03d", i),
			Status:      "paid",
			Total:       rawsql.MustParseDecimal("199.95"),
			Meta:        rawsql.NewJSONColumn(liveOrderMeta{Source: "bench", Channel: "direct"}),
		}
		if err := rawsql.Model[liveOrder](rDB).ForTenant(int64(1)).Create(ctx, &ord); err != nil {
			b.Fatalf("Create bench order %d: %v", i, err)
		}
		_, err := rawsql.Model[liveOrderItem](rDB).CreateMany(ctx, []liveOrderItem{
			{OrderID: ord.ID, SKU: "SKU-A", Quantity: 1, UnitPrice: rawsql.MustParseDecimal("100.00")},
			{OrderID: ord.ID, SKU: "SKU-B", Quantity: 1, UnitPrice: rawsql.MustParseDecimal("99.95")},
		}, 10)
		if err != nil {
			b.Fatalf("CreateMany bench items: %v", err)
		}
		if err := rawsql.Model[liveOrder](rDB).ForTenant(int64(1)).AttachManyToMany(ctx, ord.ID, "Tags", []any{tag1.ID, tag2.ID}); err != nil {
			b.Fatalf("AttachManyToMany bench tags: %v", err)
		}
	}
	return stdDB, rDB
}

func BenchmarkORMMySQL84(b *testing.B) {
	srv := startDisposableMySQL84(b)
	b.Logf("ORM Benchmark Server: Oracle MySQL %s (unix socket)", srv.version)
	runORMBenchmarks(b, srv)
}

func BenchmarkORMMariaDB12(b *testing.B) {
	srv := startDisposableMariaDB12(b)
	b.Logf("ORM Benchmark Server: MariaDB %s (unix socket)", srv.version)
	runORMBenchmarks(b, srv)
}

func runORMBenchmarks(b *testing.B, srv *disposableServer) {
	ctx := context.Background()
	stdDB, rDB := setupORMBenchmarkDomain(b, srv)

	b.Run("SingleRow_HandwrittenStdlibSQL", func(b *testing.B) {
		stmt, err := stdDB.PrepareContext(ctx,
			"SELECT id, customer_id, order_number, status, total FROM orm_orders WHERE tenant_id = ? AND deleted_at IS NULL AND id = ? LIMIT 1")
		if err != nil {
			b.Fatalf("Prepare: %v", err)
		}
		defer stmt.Close()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			var dto liveOrderSummaryDTO
			id := int64((i % 40) + 1)
			if err := stmt.QueryRowContext(ctx, int64(1), id).Scan(&dto.ID, &dto.CustomerID, &dto.OrderNumber, &dto.Status, &dto.Total); err != nil {
				b.Fatalf("Scan: %v", err)
			}
		}
	})

	b.Run("SingleRow_ORM_DynamicModelQuery", func(b *testing.B) {
		base := rawsql.Model[liveOrder](rDB).
			ForTenant(int64(1)).
			Select("id", "customer_id", "order_number", "status", "total")
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			id := int64((i % 40) + 1)
			dto, err := rawsql.FirstInto[liveOrder, liveOrderSummaryDTO](ctx, base.WhereEq("id", id))
			if err != nil || dto.ID != id {
				b.Fatalf("FirstInto: %v", err)
			}
		}
	})

	b.Run("SingleRow_ORM_CompiledSelectPlan", func(b *testing.B) {
		plan, err := rawsql.CompileSelectPlan[liveOrder, liveOrderSummaryDTO](
			rawsql.Model[liveOrder](rDB).
				ForTenant(int64(1)).
				WhereEq("id", int64(1)).
				Limit(1),
		)
		if err != nil {
			b.Fatalf("CompileSelectPlan: %v", err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			id := int64((i % 40) + 1)
			dto, err := plan.First(ctx, rDB, int64(1), id, 1)
			if err != nil || dto.ID != id {
				b.Fatalf("plan.First: %v", err)
			}
		}
	})

	b.Run("Page20_ORM_DynamicModelQuery", func(b *testing.B) {
		q := rawsql.Model[liveOrder](rDB).
			ForTenant(int64(1)).
			WhereEq("status", "paid").
			OrderBy("id", rawsql.Asc).
			Limit(20)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			rows, err := rawsql.SelectInto[liveOrder, liveOrderSummaryDTO](ctx, q)
			if err != nil || len(rows) != 20 {
				b.Fatalf("SelectInto: %v (len=%d)", err, len(rows))
			}
		}
	})

	b.Run("Page20_ORM_CompiledSelectPlan", func(b *testing.B) {
		plan, err := rawsql.CompileSelectPlan[liveOrder, liveOrderSummaryDTO](
			rawsql.Model[liveOrder](rDB).
				ForTenant(int64(1)).
				WhereEq("status", "paid").
				OrderBy("id", rawsql.Asc).
				Limit(20),
		)
		if err != nil {
			b.Fatalf("CompileSelectPlan: %v", err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			rows, err := plan.All(ctx, rDB, int64(1), "paid", 20)
			if err != nil || len(rows) != 20 {
				b.Fatalf("plan.All: %v (len=%d)", err, len(rows))
			}
		}
	})

	b.Run("Page20WithRelations_ORM_BatchPreload_4Queries", func(b *testing.B) {
		q := rawsql.Model[liveOrder](rDB).
			ForTenant(int64(1)).
			WhereEq("status", "paid").
			With("Customer", "Items", "Tags").
			OrderBy("id", rawsql.Asc).
			Limit(20)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			orders, err := q.Get(ctx)
			if err != nil || len(orders) != 20 || len(orders[0].Items) != 2 || len(orders[0].Tags) != 2 {
				b.Fatalf("Preload Get: %v", err)
			}
		}
	})
}
