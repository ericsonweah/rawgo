package mvc_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/mvc/testkit"
	"github.com/ericsonweah/rawgo/primitives/bson"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/rawmongo"
	"github.com/ericsonweah/rawgo/primitives/security"
)

type mvcMongoOrder struct {
	ID         rawmongo.ObjectID `bson:"_id,omitempty" mongo:"primary"`
	OrderNo    string            `bson:"order_no" mongo:"required,unique,trim,uppercase"`
	Customer   string            `bson:"customer" mongo:"required,trim"`
	TotalCents int64             `bson:"total_cents" mongo:"min=0"`
	Status     string            `bson:"status" mongo:"default=pending,in=pending|paid|cancelled"`
	CreatedAt  time.Time         `bson:"created_at" mongo:"auto_now_add,index"`
	UpdatedAt  time.Time         `bson:"updated_at" mongo:"auto_now"`
	DeletedAt  *time.Time        `bson:"deleted_at,omitempty" mongo:"soft_delete"`
}

func (mvcMongoOrder) CollectionName() string { return "mvc_orders" }

func TestMVCRawMongoCompositionReusableOperationsTransactionsAndTelemetry(t *testing.T) {
	ctx := context.Background()

	mini, err := rawmongo.StartMiniMongo()
	if err != nil {
		t.Fatalf("StartMiniMongo: %v", err)
	}
	defer func() { _ = mini.Close() }()
	mini.AddUser("mvc_user", "mvc_secret_pass_2026")

	mongoURI := "mongodb://mvc_user:mvc_secret_pass_2026@" + mini.Addr() + "/mvc_commerce?authMechanism=SCRAM-SHA-256&replicaSet=rs0"

	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":      "MVCMongoApp",
		"APP_SECRET":    "mvc-mongo-integration-secret-key-32b",
		"DATA_DIR":      t.TempDir(),
		"MONGO_URI":     mongoURI,
		"MONGO_DB":      "mvc_commerce",
		"QUEUE_WORKERS": "0",
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	app, err := mvc.New(mvc.Options{
		Config: cfg,
		PrincipalResolver: func(_ context.Context, userID string) (*security.Principal, error) {
			return &security.Principal{ID: userID, Username: "ops", Roles: []string{"admin"}}, nil
		},
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// Verify MONGO_URI is automatically redacted in config snapshots after schema validation
	if snap := app.Config.RedactedSnapshot(); snap["MONGO_URI"] != "[REDACTED]" {
		t.Fatalf("expected MONGO_URI to be [REDACTED], got %q", snap["MONGO_URI"])
	}

	var mongoCmdSucceeded atomic.Int64
	var outboxEvents []string
	app.Events.Subscribe("mongo.command.succeeded", func(_ context.Context, _ event.Event) error {
		mongoCmdSucceeded.Add(1)
		return nil
	})
	app.Events.Subscribe("order.*", func(_ context.Context, ev event.Event) error {
		outboxEvents = append(outboxEvents, ev.Name)
		return nil
	})

	// 1. Register a versioned MongoDB migration to run automatically on app.Start(ctx)
	if err := app.RegisterMongoMigrations(rawmongo.Migration{
		Version: "20261103_01_init_orders",
		Name:    "auto_migrate_mvc_orders",
		Up: func(mCtx context.Context, _ *rawmongo.Database) error {
			_, err := mvc.AutoMigrateMongo[mvcMongoOrder](mCtx, app, rawmongo.AutoMigrateOptions{
				ApplyValidator: true,
			})
			return err
		},
		Down: func(mCtx context.Context, db *rawmongo.Database) error {
			return db.Collection("mvc_orders").Drop(mCtx)
		},
	}); err != nil {
		t.Fatalf("RegisterMongoMigrations: %v", err)
	}

	// 2. Register a reusable domain operation using mvc.MongoRepository and mvc.WithMongoTransactionEvents
	repo := mvc.MongoRepository[mvcMongoOrder](app)
	app.RegisterOperation("order.place", func(opCtx context.Context, a *mvc.App, input map[string]any) (any, error) {
		orderNo, _ := input["order_no"].(string)
		customer, _ := input["customer"].(string)
		totalCents, _ := input["total_cents"].(int64)
		return mvc.WithMongoTransactionEvents(opCtx, a, func(sc rawmongo.SessionContext, publishAfterCommit func(event.Event)) (any, error) {
			ord := &mvcMongoOrder{
				OrderNo:    orderNo,
				Customer:   customer,
				TotalCents: totalCents,
				Status:     "paid",
			}
			if err := repo.Create(sc, ord); err != nil {
				return nil, err
			}
			publishAfterCommit(event.Event{
				Name:    "order.placed",
				Payload: map[string]any{"order_no": ord.OrderNo, "id": ord.ID.Hex()},
			})
			return ord, nil
		})
	})

	app.Queue.Register("job.place_order", func(jCtx context.Context, job queue.Job) error {
		_, err := app.ExecuteOperation(jCtx, "order.place", map[string]any{
			"order_no":    job.Payload["order_no"],
			"customer":    job.Payload["customer"],
			"total_cents": int64(4900),
		})
		return err
	})

	app.Router.Get("/csrf", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<form><input type="hidden" name="_csrf" value="` + security.CSRFTokenFromContext(r.Context()) + `"></form>`))
	})
	app.Router.Post("/orders", func(w http.ResponseWriter, r *http.Request) {
		_, err := app.ExecuteOperation(r.Context(), "order.place", map[string]any{
			"order_no":    r.FormValue("order_no"),
			"customer":    r.FormValue("customer"),
			"total_cents": int64(2500),
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusCreated)
	})

	// 3. Start the MVC app (connects MongoClient and runs registered MongoDB migrations)
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}

	// 4. Verify /healthz includes the "mongo" check and passes
	client := testkit.NewClient(t, app)
	healthRes := client.Get("/healthz")
	if healthRes.Code != http.StatusOK || !strings.Contains(healthRes.Body, `"mongo"`) {
		t.Fatalf("GET /healthz code=%d body=%s", healthRes.Code, healthRes.Body)
	}

	// 5. Execute the reusable operation across HTTP, CLI, and Queue
	client.Get("/csrf")
	postRes := client.PostForm("/orders", url.Values{
		"order_no": {"ord-http-1"},
		"customer": {"Alice HTTP"},
	}, true)
	if postRes.Code != http.StatusCreated {
		t.Fatalf("POST /orders code=%d body=%s", postRes.Code, postRes.Body)
	}

	if _, err := app.ExecuteOperation(ctx, "order.place", map[string]any{
		"order_no":    "ord-cli-2",
		"customer":    "Bob CLI",
		"total_cents": int64(9900),
	}); err != nil {
		t.Fatalf("ExecuteOperation CLI: %v", err)
	}

	if _, err := app.Queue.Enqueue(ctx, queue.Job{
		Type: "job.place_order",
		Payload: map[string]string{
			"order_no": "ord-job-3",
			"customer": "Charlie Queue",
		},
	}); err != nil {
		t.Fatalf("Queue.Enqueue: %v", err)
	}
	if _, err := app.Queue.ProcessNext(ctx); err != nil {
		t.Fatalf("Queue.ProcessNext: %v", err)
	}

	// 6. Verify all 3 orders exist via mvc.MongoModel[mvcMongoOrder](app) with uppercase transform applied
	orders, err := mvc.MongoModel[mvcMongoOrder](app).OrderByAsc("order_no").Get(ctx)
	if err != nil {
		t.Fatalf("MongoModel.Get: %v", err)
	}
	if len(orders) != 3 {
		t.Fatalf("orders count = %d, want 3", len(orders))
	}
	if orders[0].OrderNo != "ORD-CLI-2" || orders[1].OrderNo != "ORD-HTTP-1" || orders[2].OrderNo != "ORD-JOB-3" {
		t.Fatalf("unexpected order numbers: %+v", orders)
	}

	// 7. Verify rolled-back MongoDB transaction discards outbox events and rolls back document writes
	_, err = mvc.WithMongoTransactionEvents(ctx, app, func(sc rawmongo.SessionContext, publishAfterCommit func(event.Event)) (any, error) {
		_ = repo.Create(sc, &mvcMongoOrder{
			OrderNo:    "ord-abort-99",
			Customer:   "Rollback User",
			TotalCents: 1000,
		})
		publishAfterCommit(event.Event{Name: "order.aborted"})
		return nil, errors.New("simulated transaction failure")
	})
	if err == nil {
		t.Fatal("expected aborted transaction to return an error")
	}
	for _, evName := range outboxEvents {
		if evName == "order.aborted" {
			t.Fatal("order.aborted must not be published when MongoDB transaction rolls back")
		}
	}
	if count, err := mvc.MongoModel[mvcMongoOrder](app).Count(ctx); err != nil || count != 3 {
		t.Fatalf("expected 3 committed orders after rollback, got count=%d err=%v", count, err)
	}

	// 8. Verify telemetry counters and events were recorded
	if mongoCmdSucceeded.Load() == 0 {
		t.Fatal("expected mongo.command.succeeded events on app.Events")
	}
	if app.Metrics.Counter("rawgo_mongo_commands_succeeded_total").Value() == 0 {
		t.Fatal("expected rawgo_mongo_commands_succeeded_total > 0")
	}
	if app.Metrics.Counter("rawgo_mongo_pool_events_total").Value() == 0 {
		t.Fatal("expected rawgo_mongo_pool_events_total > 0")
	}

	// 9. Verify zero-copy interoperability between rawgo-bson (primitives/bson) and rawgo-rawmongo (primitives/rawmongo)
	bsonDoc := bson.D{
		{Key: "order_no", Value: "ORD-BSON-BRIDGE-4"},
		{Key: "customer", Value: "Diana BSON"},
		{Key: "total_cents", Value: int64(15000)},
		{Key: "status", Value: "paid"},
	}
	mongoRaw, err := mvc.MarshalBSONForMongo(bsonDoc)
	if err != nil {
		t.Fatalf("MarshalBSONForMongo: %v", err)
	}
	if _, err := app.MongoDB.Collection("mvc_orders").InsertOne(ctx, mongoRaw); err != nil {
		t.Fatalf("InsertOne(mongoRaw): %v", err)
	}
	sr := app.MongoDB.Collection("mvc_orders").FindOne(ctx, mvc.BSONToMongoRaw(bson.Raw(mustMarshalBSON(t, bson.D{{Key: "order_no", Value: "ORD-BSON-BRIDGE-4"}}))))
	rawReply, err := sr.Raw()
	if err != nil {
		t.Fatalf("FindOne.Raw: %v", err)
	}
	var decodedViaBSON struct {
		OrderNo    string `bson:"order_no"`
		Customer   string `bson:"customer"`
		TotalCents int64  `bson:"total_cents"`
	}
	if err := mvc.UnmarshalMongoRawWithBSON(rawReply, &decodedViaBSON); err != nil {
		t.Fatalf("UnmarshalMongoRawWithBSON: %v", err)
	}
	if decodedViaBSON.Customer != "Diana BSON" || decodedViaBSON.TotalCents != 15000 {
		t.Fatalf("unexpected decodedViaBSON: %+v", decodedViaBSON)
	}
}

func mustMarshalBSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := bson.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
