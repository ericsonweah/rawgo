package mvc_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/mvc/testkit"
	"github.com/ericsonweah/rawgo/primitives/bson"
	"github.com/ericsonweah/rawgo/primitives/cache"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/store"
)

type CachedAccount struct {
	ID      bson.ObjectID   `bson:"_id"`
	Owner   string          `bson:"owner"`
	Balance bson.Decimal128 `bson:"balance"`
}

func TestMVCComposesStandaloneBSONPrimitive(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_SECRET", "rawgo-mvc-bson-integration-secret-2026")
	cfg.Set("DATA_DIR", filepath.Join(tmpDir, "data"))

	fileBackend, err := cache.NewFileBackend(cache.FileBackendOptions{Path: filepath.Join(tmpDir, "cache-l2.db")})
	if err != nil {
		t.Fatalf("NewFileBackend failed: %v", err)
	}
	defer fileBackend.Close()

	app, err := mvc.New(mvc.Options{
		Config: cfg,
		CacheOptions: &cache.Options{
			MaxCapacity: 256,
			Codec:       mvc.BSONCacheCodec{},
		},
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	defer app.Shutdown(context.Background())
	app.Cache.WithDistributedBackend(fileBackend)

	// 1. Verify BSONCacheCodec round-trips typed structs with ObjectID + Decimal128 through L2 FileBackend!
	ctx := context.Background()
	acct := CachedAccount{
		ID:      bson.NewObjectID(),
		Owner:   "RawGo Treasury",
		Balance: bson.MustParseDecimal128("999999999999999999.99"),
	}
	if err := app.Cache.Set(ctx, "acct:treasury", acct, time.Minute); err != nil {
		t.Fatalf("Cache.Set with BSONCacheCodec failed: %v", err)
	}
	// Clear L1 by instantiating a fresh L1 attached to the same persistent BSON L2 FileBackend!
	l2Reader, err := cache.NewChecked(cache.Options{
		MaxCapacity: 64,
		Codec:       mvc.BSONCacheCodec{},
	})
	if err != nil {
		t.Fatalf("NewChecked failed: %v", err)
	}
	defer l2Reader.Close()
	l2Reader.WithDistributedBackend(fileBackend)

	loaded, hit, err := cache.GetTyped[CachedAccount](ctx, l2Reader, "acct:treasury")
	if err != nil || !hit {
		t.Fatalf("L2 GetTyped with BSONCacheCodec hit=%v err=%v", hit, err)
	}
	if loaded.ID != acct.ID || loaded.Owner != acct.Owner || loaded.Balance.String() != acct.Balance.String() {
		t.Fatalf("L2 BSONCacheCodec mismatch: got %+v, want %+v", loaded, acct)
	}

	// Verify scalar slice caching via BSONCacheCodec envelope.
	if err := app.Cache.Set(ctx, "acct:tags", []string{"tier1", "verified"}, time.Minute); err != nil {
		t.Fatalf("Cache.Set slice failed: %v", err)
	}
	loadedTags, hit, err := cache.GetTyped[[]string](ctx, l2Reader, "acct:tags")
	if err != nil || !hit || len(loadedTags) != 2 {
		t.Fatalf("L2 scalar/slice envelope failed: hit=%v tags=%v err=%v", hit, loadedTags, err)
	}

	// 2. Verify HTTP BSON & Extended JSON content negotiation and BindBSON!
	app.Router.Post("/api/accounts", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in CachedAccount
		if err := mvc.BindBSON(r, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_ = mvc.NegotiateBSON(w, r, http.StatusCreated, in)
	}))

	client := testkit.NewClient(t, app)
	client.Get("/healthz")
	csrfTok := client.LastCSRFToken()

	wireReq, _ := bson.Marshal(acct)
	req := httptest.NewRequest(http.MethodPost, "/api/accounts", bytes.NewReader(wireReq))
	req.Header.Set("Content-Type", mvc.MIMEApplicationBSON)
	req.Header.Set("Accept", mvc.MIMEApplicationBSON)
	req.Header.Set("X-CSRF-Token", csrfTok)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	res := client.Do(req)
	if res.Code != http.StatusCreated || res.Headers.Get("Content-Type") != mvc.MIMEApplicationBSON {
		t.Fatalf("POST /api/accounts status=%d ct=%q body=%s", res.Code, res.Headers.Get("Content-Type"), res.Body)
	}
	var httpOut CachedAccount
	if err := bson.Unmarshal([]byte(res.Body), &httpOut); err != nil || httpOut.ID != acct.ID {
		t.Fatalf("HTTP BSON response decode failed: %+v, err=%v", httpOut, err)
	}

	// Test Canonical Extended JSON negotiation via Accept header.
	reqExt := httptest.NewRequest(http.MethodPost, "/api/accounts", bytes.NewReader(wireReq))
	reqExt.Header.Set("Content-Type", mvc.MIMEApplicationBSON)
	reqExt.Header.Set("Accept", mvc.MIMEApplicationExtJSON)
	reqExt.Header.Set("X-CSRF-Token", csrfTok)
	reqExt.Header.Set("Sec-Fetch-Site", "same-origin")
	resExt := client.Do(reqExt)
	if resExt.Code != http.StatusCreated || !strings.Contains(resExt.Body, `"$numberDecimal":"999999999999999999.99"`) {
		t.Fatalf("ExtJSON negotiation failed: code=%d body=%s", resExt.Code, resExt.Body)
	}

	// 3. Verify ExportTableBSON & ImportTableBSON ACID store stream persistence!
	if err := app.DB.WithTx(ctx, func(tx *store.Tx) error {
		if err := tx.CreateTableIfNotExists(store.TableSchema{Name: "ledgers"}); err != nil {
			return err
		}
		_, err := tx.Insert("ledgers", store.Record{"id": "ldg-1", "title": "Q4 Settlement", "entries": int64(18)})
		return err
	}); err != nil {
		t.Fatalf("seed store failed: %v", err)
	}

	var bsonArchive bytes.Buffer
	exportedCount, err := app.ExportTableBSON(ctx, "ledgers", &bsonArchive)
	if err != nil || exportedCount != 1 {
		t.Fatalf("ExportTableBSON count=%d err=%v", exportedCount, err)
	}
	// Delete row then restore via ImportTableBSON!
	_ = app.DB.WithTx(ctx, func(tx *store.Tx) error { return tx.Delete("ledgers", "ldg-1") })
	importedCount, err := app.ImportTableBSON(ctx, "ledgers", bytes.NewReader(bsonArchive.Bytes()))
	if err != nil || importedCount != 1 {
		t.Fatalf("ImportTableBSON count=%d err=%v", importedCount, err)
	}
	_ = app.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		r, err := tx.Get("ledgers", "ldg-1")
		if err != nil || r.String("title") != "Q4 Settlement" {
			t.Fatalf("restored record mismatch: %+v err=%v", r, err)
		}
		return nil
	})
}
