package rawmongo

import (
	"context"
	"fmt"
	"testing"
	"time"
)

type benchMongoCustomer struct {
	ID        ObjectID   `bson:"_id,omitempty" mongo:"primary"`
	TenantID  string     `bson:"tenant_id" mongo:"required,index"`
	Name      string     `bson:"name" mongo:"required"`
	DeletedAt *time.Time `bson:"deleted_at,omitempty" mongo:"soft_delete"`
}

func (benchMongoCustomer) CollectionName() string { return "bench_customers" }

type benchMongoOrderItem struct {
	ID        ObjectID   `bson:"_id,omitempty" mongo:"primary"`
	OrderID   ObjectID   `bson:"order_id" mongo:"index"`
	SKU       string     `bson:"sku" mongo:"required"`
	Qty       int        `bson:"qty"`
	DeletedAt *time.Time `bson:"deleted_at,omitempty" mongo:"soft_delete"`
}

func (benchMongoOrderItem) CollectionName() string { return "bench_order_items" }

type benchMongoOrder struct {
	ID          ObjectID              `bson:"_id,omitempty" mongo:"primary"`
	TenantID    string                `bson:"tenant_id" mongo:"required,index"`
	CustomerID  ObjectID              `bson:"customer_id" mongo:"index"`
	Code        string                `bson:"code" mongo:"required,unique,fillable"`
	Status      string                `bson:"status" mongo:"index,fillable"`
	AmountCents int64                 `bson:"amount_cents" mongo:"fillable"`
	Note        string                `bson:"note" mongo:"fillable"`
	Customer    *benchMongoCustomer   `bson:"customer,omitempty" mongo:"belongs_to=bench_customers,foreign_key=customer_id,local_key=_id"`
	Items       []benchMongoOrderItem `bson:"items,omitempty" mongo:"has_many=bench_order_items,foreign_key=order_id,local_key=_id"`
	CreatedAt   time.Time             `bson:"created_at" mongo:"auto_now_add"`
	UpdatedAt   time.Time             `bson:"updated_at" mongo:"auto_now"`
	DeletedAt   *time.Time            `bson:"deleted_at,omitempty" mongo:"soft_delete"`
}

func (benchMongoOrder) CollectionName() string { return "bench_orders" }

type benchMongoOrderProjection struct {
	ID          ObjectID `bson:"_id"`
	TenantID    string   `bson:"tenant_id"`
	CustomerID  ObjectID `bson:"customer_id"`
	Code        string   `bson:"code"`
	AmountCents int64    `bson:"amount_cents"`
}

func setupUpgrade6RawMongoBench(b *testing.B, seedRelations bool) (*Database, *Collection) {
	b.Helper()
	srv, err := StartMiniMongo()
	if err != nil {
		b.Fatalf("StartMiniMongo: %v", err)
	}
	ctx := context.Background()
	client, err := Connect(ctx, srv.URI())
	if err != nil {
		_ = srv.Close()
		b.Fatalf("Connect: %v", err)
	}
	b.Cleanup(func() {
		_ = client.Close(context.Background())
		_ = srv.Close()
	})

	db := client.Database("upgrade6_bench_db")
	if _, err := AutoMigrate[benchMongoOrder](ctx, db); err != nil {
		b.Fatalf("AutoMigrate benchMongoOrder: %v", err)
	}
	coll := db.Collection("bench_orders")
	if _, err := coll.Indexes().CreateOne(ctx, NewIndexModel(
		E{Key: "tenant_id", Value: int32(1)},
		E{Key: "status", Value: int32(1)},
		E{Key: "code", Value: int32(1)},
	)); err != nil {
		b.Fatalf("CreateOne composite index: %v", err)
	}

	customers := make([]*benchMongoCustomer, 10)
	if seedRelations {
		if _, err := AutoMigrate[benchMongoCustomer](ctx, db); err != nil {
			b.Fatalf("AutoMigrate benchMongoCustomer: %v", err)
		}
		if _, err := AutoMigrate[benchMongoOrderItem](ctx, db); err != nil {
			b.Fatalf("AutoMigrate benchMongoOrderItem: %v", err)
		}
		for c := 0; c < 10; c++ {
			customers[c] = &benchMongoCustomer{
				ID:       NewObjectID(),
				TenantID: fmt.Sprintf("tenant-%02d", c),
				Name:     fmt.Sprintf("Enterprise Customer %02d", c),
			}
		}
		if _, err := Model[benchMongoCustomer](db).CreateMany(ctx, customers); err != nil {
			b.Fatalf("CreateMany customers: %v", err)
		}
	} else {
		for c := 0; c < 10; c++ {
			customers[c] = &benchMongoCustomer{ID: NewObjectID()}
		}
	}

	orders := make([]*benchMongoOrder, 500)
	var items []*benchMongoOrderItem
	if seedRelations {
		items = make([]*benchMongoOrderItem, 0, 500)
	}
	for i := 0; i < 500; i++ {
		oid := NewObjectID()
		tIdx := i % 10
		status := "archived"
		if (i/10)%2 == 0 {
			status = "open"
		}
		orders[i] = &benchMongoOrder{
			ID:          oid,
			TenantID:    fmt.Sprintf("tenant-%02d", tIdx),
			CustomerID:  customers[tIdx].ID,
			Code:        fmt.Sprintf("ORD-%04d", i+1),
			Status:      status,
			AmountCents: int64((i + 1) * 125),
			Note:        fmt.Sprintf("Order ledger entry #%04d", i+1),
		}
		if seedRelations {
			items = append(items, &benchMongoOrderItem{
				ID:      NewObjectID(),
				OrderID: oid,
				SKU:     fmt.Sprintf("SKU-%02d", (i%20)+1),
				Qty:     (i % 5) + 1,
			})
		}
	}
	if _, err := Model[benchMongoOrder](db).CreateMany(ctx, orders); err != nil {
		b.Fatalf("CreateMany orders: %v", err)
	}
	if seedRelations {
		if _, err := Model[benchMongoOrderItem](db).CreateMany(ctx, items); err != nil {
			b.Fatalf("CreateMany items: %v", err)
		}
	}
	return db, coll
}

// BenchmarkRawMongoDriverFindRawBSONPage20 measures MinimongoServer loopback wire-protocol
// Collection.Find + raw BSON field lookup (zero struct reflection) on the 500-row dataset.
func BenchmarkRawMongoDriverFindRawBSONPage20(b *testing.B) {
	ctx := context.Background()
	_, coll := setupUpgrade6RawMongoBench(b, false)

	filter := D{
		{Key: "tenant_id", Value: "tenant-03"},
		{Key: "status", Value: "open"},
		{Key: "deleted_at", Value: D{{Key: "$exists", Value: false}}},
	}
	opts := FindOptions{
		Projection: D{
			{Key: "_id", Value: int32(1)},
			{Key: "tenant_id", Value: int32(1)},
			{Key: "customer_id", Value: int32(1)},
			{Key: "code", Value: int32(1)},
			{Key: "amount_cents", Value: int32(1)},
		},
		Sort:  D{{Key: "code", Value: int32(1)}},
		Limit: 20,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cur, err := coll.Find(ctx, filter, opts)
		if err != nil {
			b.Fatal(err)
		}
		count := 0
		for cur.Next(ctx) {
			raw := cur.Current()
			codeVal, err := raw.Lookup("code")
			codeStr, sErr := codeVal.StringValue()
			if err != nil || sErr != nil || codeStr == "" {
				_ = cur.Close(ctx)
				b.Fatalf("missing code field in raw BSON: %v / %v", err, sErr)
			}
			count++
		}
		if err := cur.Err(); err != nil {
			_ = cur.Close(ctx)
			b.Fatal(err)
		}
		_ = cur.Close(ctx)
		if count != 20 {
			b.Fatalf("expected 20 raw BSON documents, got %d", count)
		}
	}
}

// BenchmarkRawMongoDriverFindStructDecodePage20 measures MinimongoServer loopback
// Collection.Find + Cursor.All typed struct BSON decoding without ORM query/scope layers.
func BenchmarkRawMongoDriverFindStructDecodePage20(b *testing.B) {
	ctx := context.Background()
	_, coll := setupUpgrade6RawMongoBench(b, false)

	filter := D{
		{Key: "tenant_id", Value: "tenant-03"},
		{Key: "status", Value: "open"},
		{Key: "deleted_at", Value: D{{Key: "$exists", Value: false}}},
	}
	opts := FindOptions{
		Projection: D{
			{Key: "_id", Value: int32(1)},
			{Key: "tenant_id", Value: int32(1)},
			{Key: "customer_id", Value: int32(1)},
			{Key: "code", Value: int32(1)},
			{Key: "amount_cents", Value: int32(1)},
		},
		Sort:  D{{Key: "code", Value: int32(1)}},
		Limit: 20,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cur, err := coll.Find(ctx, filter, opts)
		if err != nil {
			b.Fatal(err)
		}
		var out []benchMongoOrderProjection
		if err := cur.All(ctx, &out); err != nil {
			b.Fatal(err)
		}
		if len(out) != 20 {
			b.Fatalf("expected 20 decoded structs, got %d", len(out))
		}
	}
}

// BenchmarkRawMongoORMModelQueryPage20 measures typed rawmongo ORM Model[T] query building,
// automatic soft-delete scoping, partial-projection write-guard tracking, and struct hydration
// on the matched 500-row dataset and 20-row page projection.
func BenchmarkRawMongoORMModelQueryPage20(b *testing.B) {
	ctx := context.Background()
	db, _ := setupUpgrade6RawMongoBench(b, false)

	base := Model[benchMongoOrder](db).
		WhereEq("tenant_id", "tenant-03").
		WhereEq("status", "open")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, err := base.
			Select("tenant_id", "customer_id", "code", "amount_cents").
			OrderByAsc("code").
			Limit(20).
			Get(ctx)
		if err != nil {
			b.Fatal(err)
		}
		if len(got) != 20 {
			b.Fatalf("expected 20 ORM models, got %d", len(got))
		}
	}
}

// BenchmarkRawMongoORMModelQueryWithEagerRelationsPage20 measures typed ORM Model[T] query
// execution with batched belongs_to ("Customer") + has_many ("Items") eager loading across 20 rows.
func BenchmarkRawMongoORMModelQueryWithEagerRelationsPage20(b *testing.B) {
	ctx := context.Background()
	db, _ := setupUpgrade6RawMongoBench(b, true)

	base := Model[benchMongoOrder](db).
		WhereEq("tenant_id", "tenant-03").
		WhereEq("status", "open")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, err := base.
			With("Customer", "Items").
			OrderByAsc("code").
			Limit(20).
			Get(ctx)
		if err != nil {
			b.Fatal(err)
		}
		if len(got) != 20 || got[0].Customer == nil || len(got[0].Items) != 1 {
			b.Fatalf("expected 20 hydrated models with Customer+Items, got len=%d cust=%v items=%d",
				len(got), got[0].Customer, len(got[0].Items))
		}
	}
}
