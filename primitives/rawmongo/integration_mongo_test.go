package rawmongo

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func findMongodBinary() string {
	if p, err := exec.LookPath("mongod"); err == nil {
		if info, statErr := os.Stat(p); statErr == nil && !info.IsDir() {
			return p
		}
	}
	candidates := []string{
		"/usr/local/Cellar/mongodb-community@7.0/7.0.34/bin/mongod",
		"/opt/homebrew/bin/mongod",
		"/usr/local/bin/mongod",
		"/usr/bin/mongod",
	}
	if matches, _ := filepath.Glob("/usr/local/Cellar/mongodb-community*/*/bin/mongod"); len(matches) > 0 {
		candidates = append(matches, candidates...)
	}
	if matches, _ := filepath.Glob("/opt/homebrew/Cellar/mongodb-community*/*/bin/mongod"); len(matches) > 0 {
		candidates = append(matches, candidates...)
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	return ""
}

func startEphemeralMongodReplicaSet(t *testing.T) (string, func()) {
	t.Helper()
	if envURI := os.Getenv("RAWGO_MONGO_URI"); envURI != "" {
		return envURI, func() {}
	}
	bin := findMongodBinary()
	if bin == "" {
		t.Skip("skipping live MongoDB integration test: mongod binary not found and RAWGO_MONGO_URI not set")
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate ephemeral port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	dbPath := t.TempDir()
	logPath := filepath.Join(dbPath, "mongod.log")
	addr := fmt.Sprintf("127.0.0.1:%d", port)

	cmd := exec.Command(
		bin,
		"--dbpath", dbPath,
		"--bind_ip", "127.0.0.1",
		"--port", strconv.Itoa(port),
		"--replSet", "rs0",
		"--logpath", logPath,
		"--nounixsocket",
		"--quiet",
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start mongod (%s): %v", bin, err)
	}

	cleanup := func() {
		if cmd.Process != nil {
			_ = cmd.Process.Signal(os.Interrupt)
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				_ = cmd.Process.Kill()
				<-done
			}
		}
	}

	uri := fmt.Sprintf("mongodb://%s/live_test?directConnection=true&compressors=zlib", addr)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	// Wait for mongod TCP listener to accept connections
	var client *Client
	for {
		if ctx.Err() != nil {
			cleanup()
			logBytes, _ := os.ReadFile(logPath)
			t.Fatalf("timed out waiting for mongod to start; log:\n%s", string(logBytes))
		}
		c, err := Connect(ctx, uri)
		if err == nil {
			client = c
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	defer func() { _ = client.Close(ctx) }()

	// Initiate single-node replica set rs0
	initCmd := D{
		{Key: "replSetInitiate", Value: D{
			{Key: "_id", Value: "rs0"},
			{Key: "members", Value: A{
				D{{Key: "_id", Value: int32(0)}, {Key: "host", Value: addr}},
			}},
		}},
	}
	_, _ = client.Database("admin").RunCommand(ctx, initCmd).Raw()

	// Wait for node to transition to PRIMARY
	for {
		if ctx.Err() != nil {
			cleanup()
			t.Fatal("timed out waiting for mongod replica set rs0 to elect primary")
		}
		reply, err := client.Database("admin").RunCommand(ctx, D{{Key: "hello", Value: int32(1)}}).Raw()
		if err == nil {
			if wpRV, err := reply.Lookup("isWritablePrimary"); err == nil {
				if wp, ok := wpRV.BooleanOK(); ok && wp {
					break
				}
			}
		}
		time.Sleep(150 * time.Millisecond)
	}

	return uri, cleanup
}

func TestLiveMongoServerIntegration(t *testing.T) {
	uri, cleanup := startEphemeralMongodReplicaSet(t)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	client, err := Connect(ctx, uri)
	if err != nil {
		t.Fatalf("Connect to live mongod: %v", err)
	}
	defer func() { _ = client.Close(ctx) }()

	db := client.Database("rawmongo_live_verification")
	_ = db.Drop(ctx)

	// 1. AutoMigrate with real MongoDB $jsonSchema validation & unique indexes
	report, err := AutoMigrate[AccountUser](ctx, db, AutoMigrateOptions{
		ApplyValidator:   true,
		ValidationLevel:  ValidationLevelStrict,
		ValidationAction: ValidationActionError,
	})
	if err != nil {
		t.Fatalf("AutoMigrate[AccountUser] on live mongod: %v", err)
	}
	if len(report.Created) == 0 {
		t.Fatalf("expected indexes to be created on live mongod, got %+v", report)
	}

	// Verify server-side $jsonSchema validator rejects invalid raw document (code 121 DocumentValidationFailure)
	_, rawErr := db.Collection("account_users").InsertOne(ctx, D{
		{Key: "email", Value: "valid@example.com"},
		{Key: "handle", Value: "x"}, // violates minLength: 3 in $jsonSchema!
	})
	if rawErr == nil {
		t.Fatal("expected live mongod $jsonSchema validator to reject handle with length 1")
	}

	// 2. ORM Create, ChangeTracker, QueryBuilder, and Soft Deletes on live mongod
	repo := NewRepository[AccountUser](db)
	alice := &AccountUser{Email: "  Alice@LiveMongo.io ", Handle: "alice_live", Role: "admin", LoginCount: 10}
	if err := repo.Create(ctx, alice); err != nil {
		t.Fatalf("Create alice on live mongod: %v", err)
	}
	if alice.Email != "alice@livemongo.io" || alice.Handle != "ALICE_LIVE" {
		t.Fatalf("unexpected transformed fields: %+v", alice)
	}

	// Verify unique index enforcement on live mongod (E11000 code 11000)
	dup := &AccountUser{Email: "alice@livemongo.io", Handle: "other_handle", Role: "member"}
	if err := repo.Create(ctx, dup); !errors.Is(err, ErrDuplicateKeyWrite) {
		t.Fatalf("expected ErrDuplicateKeyWrite from live mongod, got %v", err)
	}

	tracker, err := TrackModel(alice)
	if err != nil {
		t.Fatal(err)
	}
	alice.LoginCount = 42
	if _, err := repo.UpdateChanges(ctx, tracker, alice); err != nil {
		t.Fatalf("UpdateChanges on live mongod: %v", err)
	}

	loadedAlice, err := repo.FindByID(ctx, alice.ID)
	if err != nil || loadedAlice.LoginCount != 42 {
		t.Fatalf("FindByID after UpdateChanges: got %+v, err=%v", loadedAlice, err)
	}

	// 3. Relationships (HasOne, HasMany, BelongsTo, ManyToMany, Embedded) + Server-Side $lookup on live mongod
	tGo := &BlogTag{Slug: "golang"}
	tMongo := &BlogTag{Slug: "mongodb"}
	_ = Model[BlogTag](db).Create(ctx, tGo)
	_ = Model[BlogTag](db).Create(ctx, tMongo)

	author := &BlogAuthor{
		Name:    "Grace Hopper",
		Address: GeoAddress{City: "Arlington", Country: "USA"},
	}
	if err := Model[BlogAuthor](db).Create(ctx, author); err != nil {
		t.Fatalf("Create author on live mongod: %v", err)
	}
	_ = Model[AuthorProfile](db).Create(ctx, &AuthorProfile{
		AuthorID: author.ID,
		Bio:      "Compiler Pioneer",
		Website:  "https://grace.example.org",
	})
	_ = Model[BlogArticle](db).Create(ctx, &BlogArticle{
		AuthorID: author.ID,
		Title:    "Flow-Matic and COBOL",
		Views:    5000,
		TagIDs:   []ObjectID{tGo.ID, tMongo.ID},
	})

	// Test both With (batched $in) and WithLookup (server-side $lookup) on live mongod
	withAuthor, err := Model[BlogAuthor](db).WhereEq("_id", author.ID).With("Profile", "Articles.Tags").First(ctx)
	if err != nil {
		t.Fatalf("With on live mongod: %v", err)
	}
	if withAuthor.Profile == nil || len(withAuthor.Articles) != 1 || len(withAuthor.Articles[0].Tags) != 2 {
		t.Fatalf("unexpected With result on live mongod: %+v", withAuthor)
	}

	lookupAuthor, err := Model[BlogAuthor](db).WhereEq("_id", author.ID).WithLookup("Profile", "Articles").First(ctx)
	if err != nil {
		t.Fatalf("WithLookup on live mongod: %v", err)
	}
	if lookupAuthor.Profile == nil || lookupAuthor.Profile.Bio != "Compiler Pioneer" || len(lookupAuthor.Articles) != 1 {
		t.Fatalf("unexpected WithLookup result on live mongod: %+v", lookupAuthor)
	}

	// 4. Multi-Document ACID Transactions (Commit and Rollback) on live mongod replica set rs0
	ledger := db.Collection("ledger_accounts")
	_, err = ledger.InsertMany(ctx, []any{
		D{{Key: "_id", Value: "vault_a"}, {Key: "cents", Value: int64(100_00)}},
		D{{Key: "_id", Value: "vault_b"}, {Key: "cents", Value: int64(50_00)}},
	})
	if err != nil {
		t.Fatalf("seed ledger_accounts: %v", err)
	}

	// 4a. Transaction Rollback on error
	_ = client.UseSession(ctx, func(sc SessionContext) error {
		_, err := sc.Session().WithTransaction(sc, func(txCtx SessionContext) (any, error) {
			if _, err := ledger.UpdateOne(txCtx, D{{Key: "_id", Value: "vault_a"}}, D{{Key: "$inc", Value: D{{Key: "cents", Value: int64(-40_00)}}}}); err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("abort transfer")
		})
		return err
	})
	var vaultA M
	_ = ledger.FindOne(ctx, D{{Key: "_id", Value: "vault_a"}}).Decode(&vaultA)
	if vaultA["cents"] != int64(100_00) {
		t.Fatalf("expected live mongod transaction abort to preserve vault_a=10000, got %v", vaultA["cents"])
	}

	// 4b. Transaction Commit
	err = client.UseSession(ctx, func(sc SessionContext) error {
		_, err := sc.Session().WithTransaction(sc, func(txCtx SessionContext) (any, error) {
			if _, err := ledger.UpdateOne(txCtx, D{{Key: "_id", Value: "vault_a"}}, D{{Key: "$inc", Value: D{{Key: "cents", Value: int64(-30_00)}}}}); err != nil {
				return nil, err
			}
			if _, err := ledger.UpdateOne(txCtx, D{{Key: "_id", Value: "vault_b"}}, D{{Key: "$inc", Value: D{{Key: "cents", Value: int64(30_00)}}}}); err != nil {
				return nil, err
			}
			return nil, nil
		})
		return err
	})
	if err != nil {
		t.Fatalf("live mongod transaction commit failed: %v", err)
	}
	var vaultB M
	_ = ledger.FindOne(ctx, D{{Key: "_id", Value: "vault_a"}}).Decode(&vaultA)
	_ = ledger.FindOne(ctx, D{{Key: "_id", Value: "vault_b"}}).Decode(&vaultB)
	if vaultA["cents"] != int64(70_00) || vaultB["cents"] != int64(80_00) {
		t.Fatalf("unexpected balances after live mongod commit: a=%v b=%v", vaultA["cents"], vaultB["cents"])
	}

	// 5. Live ChangeStream on real MongoDB 7.0 replica set rs0
	type LedgerDoc struct {
		ID    string `bson:"_id"`
		Cents int64  `bson:"cents"`
	}
	cs, err := WatchTyped[LedgerDoc](ctx, ledger, nil, ChangeStreamOptions{
		FullDocument: FullDocumentUpdateLookup,
		MaxAwaitTime: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("WatchTyped on live mongod: %v", err)
	}
	defer func() { _ = cs.Close(ctx) }()

	_, err = ledger.InsertOne(ctx, D{{Key: "_id", Value: "vault_c"}, {Key: "cents", Value: int64(250_00)}})
	if err != nil {
		t.Fatalf("InsertOne vault_c: %v", err)
	}
	if !cs.Next(ctx) {
		t.Fatalf("expected live change stream event from mongod, err=%v", cs.Err())
	}
	evt, err := cs.Decode()
	if err != nil || evt.OperationType != "insert" || evt.FullDocument.ID != "vault_c" || evt.FullDocument.Cents != 250_00 {
		t.Fatalf("unexpected live change stream event: %+v (err=%v)", evt, err)
	}
}
