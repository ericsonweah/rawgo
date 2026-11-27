package rawsql_test

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/sql/mysql"
)

// customSlug exercises sql.Scanner and driver.Valuer end-to-end against real servers.
type customSlug string

func (s customSlug) Value() (driver.Value, error) {
	return "slug:" + strings.ToLower(strings.TrimSpace(string(s))), nil
}

func (s *customSlug) Scan(src any) error {
	var raw string
	switch v := src.(type) {
	case string:
		raw = v
	case []byte:
		raw = string(v)
	default:
		return fmt.Errorf("unexpected slug source %T", src)
	}
	*s = customSlug(strings.TrimPrefix(raw, "slug:"))
	return nil
}

func TestRealMySQL84EndToEnd(t *testing.T) {
	srv := startDisposableMySQL84(t)
	t.Logf("Verified live disposable Oracle MySQL server version: %s on %s", srv.version, srv.tcpAddr)
	runRealBackendSuite(t, srv)
}

func TestRealMariaDB12EndToEnd(t *testing.T) {
	srv := startDisposableMariaDB12(t)
	t.Logf("Verified live disposable MariaDB server version: %s on %s", srv.version, srv.tcpAddr)
	runRealBackendSuite(t, srv)
}

func runRealBackendSuite(t *testing.T, srv *disposableServer) {
	ctx := context.Background()

	t.Run("Auth_TLS_mTLS_UnixSocket_And_Redaction", func(t *testing.T) {
		// 1. Unix domain socket connection (native_u@localhost)
		unixConn, err := mysql.NewConnector(mysql.Config{
			Network:  "unix",
			Addr:     srv.socketPath,
			User:     "native_u",
			Password: "NativePass#2026",
			Database: "rawgo_test",
			TLSMode:  mysql.TLSModeDisable,
		})
		if err != nil {
			t.Fatalf("unix NewConnector: %v", err)
		}
		uDB, err := rawsql.OpenAndVerify(ctx, rawsql.Config{Dialect: srv.dialect, Connector: unixConn})
		if err != nil {
			t.Fatalf("unix OpenAndVerify failed: %v", err)
		}
		_ = uDB.Close()

		// 2. TCP with TLSModeVerifyCA (valid CA succeeds; wrong CA fails closed!)
		caCfg := srv.defaultAppConfig("rawgo_test")
		caCfg.TLSMode = mysql.TLSModeVerifyCA
		caConn, _ := mysql.NewConnector(caCfg)
		caDB, err := rawsql.OpenAndVerify(ctx, rawsql.Config{Dialect: srv.dialect, Connector: caConn})
		if err != nil {
			t.Fatalf("TLSModeVerifyCA failed: %v", err)
		}
		_ = caDB.Close()

		badCACfg := caCfg
		badCACfg.CAFile = srv.pki.wrongCAFile
		badCAConn, _ := mysql.NewConnector(badCACfg)
		if _, err := rawsql.OpenAndVerify(ctx, rawsql.Config{Dialect: srv.dialect, Connector: badCAConn}); err == nil {
			t.Fatal("TLSModeVerifyCA unexpectedly accepted untrusted CA!")
		}

		// 3. TCP with TLSModeVerifyFull: matching SAN succeeds; wrong ServerName fails closed!
		fullCfg := srv.defaultAppConfig("rawgo_test")
		fullCfg.TLSMode = mysql.TLSModeVerifyFull
		fullCfg.ServerName = "wrong-host.example.internal"
		badHostConn, _ := mysql.NewConnector(fullCfg)
		if _, err := rawsql.OpenAndVerify(ctx, rawsql.Config{Dialect: srv.dialect, Connector: badHostConn}); err == nil {
			t.Fatal("TLSModeVerifyFull unexpectedly accepted mismatched hostname!")
		}

		// 4. Client mTLS (REQUIRE X509 user): fails without client cert; succeeds with client cert + key!
		mtlsNoCert := mysql.Config{
			Network:    "tcp",
			Addr:       srv.tcpAddr,
			User:       "mtls_u",
			Password:   "MtlsSecret!2026",
			Database:   "rawgo_test",
			TLSMode:    mysql.TLSModeVerifyFull,
			CAFile:     srv.pki.caFile,
			ServerName: "localhost",
		}
		noCertConn, _ := mysql.NewConnector(mtlsNoCert)
		if _, err := rawsql.OpenAndVerify(ctx, rawsql.Config{Dialect: srv.dialect, Connector: noCertConn}); err == nil {
			t.Fatal("REQUIRE X509 user unexpectedly succeeded without client certificate!")
		}

		mtlsWithCert := mtlsNoCert
		mtlsWithCert.CertFile = srv.pki.clientCertFile
		mtlsWithCert.KeyFile = srv.pki.clientKeyFile
		withCertConn, err := mysql.NewConnector(mtlsWithCert)
		if err != nil {
			t.Fatalf("mTLS NewConnector: %v", err)
		}
		mtlsDB, err := rawsql.OpenAndVerify(ctx, rawsql.Config{Dialect: srv.dialect, Connector: withCertConn})
		if err != nil {
			t.Fatalf("client mTLS OpenAndVerify failed: %v", err)
		}
		_ = mtlsDB.Close()

		// 5. Wrong password fails with KindAuth and NEVER leaks password in error text!
		wrongPw := srv.defaultAppConfig("rawgo_test")
		wrongPw.Password = "WrongCredential#999"
		wrongConn, _ := mysql.NewConnector(wrongPw)
		_, authErr := rawsql.OpenAndVerify(ctx, rawsql.Config{Dialect: srv.dialect, Connector: wrongConn})
		if authErr == nil || rawsql.ClassifyKind(authErr) != rawsql.KindAuth {
			t.Fatalf("expected KindAuth error, got %v (kind=%s)", authErr, rawsql.ClassifyKind(authErr))
		}
		if strings.Contains(authErr.Error(), "WrongCredential#999") {
			t.Fatalf("auth error leaked password: %v", authErr)
		}

		// 6. mysql_native_password over TCP (triggers AuthSwitchRequest on MySQL 8.4 where default server greeting is caching_sha2_password!)
		natCfg := srv.defaultAppConfig("rawgo_test")
		natCfg.User = "native_u"
		natCfg.Password = "NativePass#2026"
		natConn, _ := mysql.NewConnector(natCfg)
		natDB, err := rawsql.OpenAndVerify(ctx, rawsql.Config{Dialect: srv.dialect, Connector: natConn})
		if err != nil {
			t.Fatalf("mysql_native_password TCP auth failed on %s: %v", srv.kind, err)
		}
		_ = natDB.Close()

		// 7. MySQL 8.4 specific caching_sha2_password non-TLS RSA-OAEP-SHA1 verification!
		if srv.kind == "mysql" {
			// Flush server privileges via root socket so sha2_u's in-memory SHA2 cache is cold!
			flushSHA2Cache := func() {
				rConn, _ := mysql.NewConnector(mysql.Config{Network: "unix", Addr: srv.socketPath, User: "root", TLSMode: mysql.TLSModeDisable})
				rDB := sql.OpenDB(rConn)
				defer rDB.Close()
				_, _ = rDB.ExecContext(ctx, "FLUSH PRIVILEGES")
			}

			// 7a. Cold cache over non-TLS WITHOUT AllowPublicKeyRetrieval or ServerPubKey -> MUST FAIL!
			flushSHA2Cache()
			plainBlocked, _ := mysql.NewConnector(mysql.Config{
				Network:                 "tcp",
				Addr:                    srv.tcpAddr,
				User:                    "sha2_u",
				Password:                "Sha2Secret!2026",
				Database:                "rawgo_test",
				TLSMode:                 mysql.TLSModeDisable,
				AllowPublicKeyRetrieval: false,
			})
			if _, err := rawsql.OpenAndVerify(ctx, rawsql.Config{Dialect: srv.dialect, Connector: plainBlocked}); err == nil {
				t.Fatal("cold caching_sha2_password over plain TCP unexpectedly succeeded without RSA key permission!")
			}

			// 7b. Cold cache over non-TLS WITH pinned ServerPubKeyFile (zero network key retrieval) -> SUCCEEDS!
			flushSHA2Cache()
			pinnedConn, err := mysql.NewConnector(mysql.Config{
				Network:                 "tcp",
				Addr:                    srv.tcpAddr,
				User:                    "sha2_u",
				Password:                "Sha2Secret!2026",
				Database:                "rawgo_test",
				TLSMode:                 mysql.TLSModeDisable,
				ServerPubKeyFile:        srv.serverPubKeyFile,
				AllowPublicKeyRetrieval: false,
			})
			if err != nil {
				t.Fatalf("pinned ServerPubKeyFile NewConnector failed: %v", err)
			}
			pinnedDB, err := rawsql.OpenAndVerify(ctx, rawsql.Config{Dialect: srv.dialect, Connector: pinnedConn})
			if err != nil {
				t.Fatalf("pinned RSA public-key caching_sha2_password auth failed: %v", err)
			}
			_ = pinnedDB.Close()

			// 7c. Warm cache hit over non-TLS (fast-auth 0x03) -> SUCCEEDS even without RSA public key!
			fastDB, err := rawsql.OpenAndVerify(ctx, rawsql.Config{Dialect: srv.dialect, Connector: plainBlocked})
			if err != nil {
				t.Fatalf("warm fast-auth caching_sha2_password failed: %v", err)
			}
			_ = fastDB.Close()

			// 7d. Cold cache over non-TLS WITH AllowPublicKeyRetrieval=true -> SUCCEEDS!
			flushSHA2Cache()
			retrieveConn, _ := mysql.NewConnector(mysql.Config{
				Network:                 "tcp",
				Addr:                    srv.tcpAddr,
				User:                    "sha2_u",
				Password:                "Sha2Secret!2026",
				Database:                "rawgo_test",
				TLSMode:                 mysql.TLSModeDisable,
				AllowPublicKeyRetrieval: true,
			})
			retDB, err := rawsql.OpenAndVerify(ctx, rawsql.Config{Dialect: srv.dialect, Connector: retrieveConn})
			if err != nil {
				t.Fatalf("AllowPublicKeyRetrieval=true caching_sha2_password auth failed: %v", err)
			}
			_ = retDB.Close()
		}
	})

	// Open primary verified rawsql.DB pool for remaining persistence tests
	appCfg := srv.defaultAppConfig("rawgo_test")
	appCfg.MaxPacketBytes = 32 * 1024 * 1024
	appCfg.ResetSessionVarsOnCheckout = true
	appConn, err := mysql.NewConnector(appCfg)
	if err != nil {
		t.Fatalf("appConn NewConnector: %v", err)
	}

	var observedOps atomic.Int64
	db, err := rawsql.OpenAndVerify(ctx, rawsql.Config{
		Dialect:                srv.dialect,
		Connector:              appConn,
		RedactedTarget:         appCfg.Redacted(),
		MaxOpenConns:           10,
		MaxIdleConns:           5,
		AcquireTimeout:         3 * time.Second,
		StatementCacheCapacity: 32,
		Observer: rawsql.ObserverFuncs{
			OperationFunc: func(ev rawsql.OperationEvent) {
				observedOps.Add(1)
				if strings.Contains(ev.RedactedTarget, appCfg.Password) {
					t.Errorf("Observer RedactedTarget leaked password: %s", ev.RedactedTarget)
				}
			},
		},
	})
	if err != nil {
		t.Fatalf("primary OpenAndVerify failed: %v", err)
	}
	defer db.Close()

	t.Run("BinaryBinding_HostileInput_ExactTypes_And_LargeBlob", func(t *testing.T) {
		_, err := db.Exec(ctx, `CREATE TABLE type_vault (
			id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
			big_u BIGINT UNSIGNED NOT NULL,
			exact_amount DECIMAL(38, 18) NOT NULL,
			optional_amount DECIMAL(18, 4) NULL,
			optional_note VARCHAR(512) NULL,
			hostile_text TEXT NOT NULL,
			slug VARCHAR(128) NOT NULL,
			happened_at DATETIME(6) NOT NULL,
			birth_date DATE NOT NULL,
			raw_blob LONGBLOB NOT NULL,
			meta_json JSON NOT NULL
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
		if err != nil {
			t.Fatalf("CREATE TABLE type_vault failed: %v", err)
		}

		type MetaDoc struct {
			Tags  []string `json:"tags"`
			Score int      `json:"score"`
		}
		type VaultRecord struct {
			ID             int64                       `db:"id"`
			BigU           uint64                      `db:"big_u"`
			ExactAmount    rawsql.Decimal              `db:"exact_amount"`
			OptionalAmount rawsql.Null[rawsql.Decimal] `db:"optional_amount"`
			OptionalNote   rawsql.Null[string]         `db:"optional_note"`
			HostileText    string                      `db:"hostile_text"`
			Slug           customSlug                  `db:"slug"`
			HappenedAt     time.Time                   `db:"happened_at"`
			BirthDate      time.Time                   `db:"birth_date"`
			RawBlob        []byte                      `db:"raw_blob"`
			Meta           rawsql.JSONColumn[MetaDoc]  `db:"meta_json"`
		}

		// 2 MiB binary payload containing 0x00, 0xff, quotes, and random-like pattern
		twoMiB := make([]byte, 2*1024*1024)
		for i := range twoMiB {
			twoMiB[i] = byte((i*31 + 7) & 0xff)
		}
		hostile := "Robert'); DROP TABLE type_vault; -- \x00 ' \" \\ 🚀💰 /* comment ? */"
		exactDec := rawsql.MustParseDecimal("12345678901234567890.123456789012345678")
		ts := time.Date(2026, 11, 6, 14, 22, 33, 654321000, time.UTC)
		bdate := time.Date(1995, 5, 19, 0, 0, 0, 0, time.UTC)

		res, err := rawsql.InsertInto("type_vault").
			Columns("big_u", "exact_amount", "optional_amount", "optional_note", "hostile_text", "slug", "happened_at", "birth_date", "raw_blob", "meta_json").
			Values(
				uint64(math.MaxUint64),
				exactDec,
				rawsql.None[rawsql.Decimal](),
				rawsql.None[string](),
				hostile,
				customSlug("  Hello-RawGo  "),
				ts,
				bdate,
				twoMiB,
				rawsql.NewJSONColumn(MetaDoc{Tags: []string{"zero-deps", "wire"}, Score: 100}),
			).
			Exec(ctx, db)
		if err != nil {
			t.Fatalf("INSERT type_vault failed: %v", err)
		}
		insID, err := res.LastInsertId()
		if err != nil || insID != 1 {
			t.Fatalf("LastInsertId = (%d, %v), want (1, nil)", insID, err)
		}

		// Query back via composable SelectQuery + strict struct mapper
		got, err := rawsql.One[VaultRecord](ctx, db, rawsql.Select("*").From("type_vault").WhereEq("id", insID))
		if err != nil {
			t.Fatalf("One[VaultRecord] failed: %v", err)
		}
		if got.BigU != math.MaxUint64 {
			t.Fatalf("BigU = %d, want MaxUint64 (%d)", got.BigU, uint64(math.MaxUint64))
		}
		if got.ExactAmount.String() != exactDec.String() {
			t.Fatalf("ExactAmount = %s, want %s", got.ExactAmount, exactDec)
		}
		if got.OptionalAmount.Valid || got.OptionalNote.Valid {
			t.Fatalf("expected NULL optional columns, got %+v / %+v", got.OptionalAmount, got.OptionalNote)
		}
		if got.HostileText != hostile {
			t.Fatalf("HostileText mismatch: len=%d want len=%d", len(got.HostileText), len(hostile))
		}
		if got.Slug != "hello-rawgo" {
			t.Fatalf("customSlug round-trip = %q, want hello-rawgo", got.Slug)
		}
		if !got.HappenedAt.Equal(ts) {
			t.Fatalf("DATETIME(6) microsecond mismatch: got %v, want %v", got.HappenedAt, ts)
		}
		if got.BirthDate.Format("2006-01-02") != "1995-05-19" {
			t.Fatalf("DATE mismatch: got %v", got.BirthDate)
		}
		if !bytes.Equal(got.RawBlob, twoMiB) {
			t.Fatalf("2 MiB LONGBLOB mismatch (len=%d)", len(got.RawBlob))
		}
		if !got.Meta.Valid || got.Meta.V.Score != 100 || len(got.Meta.V.Tags) != 2 {
			t.Fatalf("JSONColumn mismatch: %+v", got.Meta)
		}

		// Verify COM_RESET_CONNECTION cleans user session variables when returned to pool!
		singleCfg := appCfg
		singleConn, _ := mysql.NewConnector(singleCfg)
		singleDB, _ := rawsql.OpenAndVerify(ctx, rawsql.Config{
			Dialect: srv.dialect, Connector: singleConn, MaxOpenConns: 1, MaxIdleConns: 1,
		})
		defer singleDB.Close()
		c1, err := singleDB.Conn(ctx)
		if err != nil {
			t.Fatalf("singleDB.Conn: %v", err)
		}
		if _, err := c1.Exec(ctx, "SET @leak_test = 'dirty_value'"); err != nil {
			t.Fatalf("SET @leak_test: %v", err)
		}
		_ = c1.Close() // Returns to idle pool; next checkout runs ResetSession -> COM_RESET_CONNECTION!

		leaked, err := rawsql.SelectScalar[rawsql.Null[string]](ctx, singleDB, "SELECT @leak_test")
		if err != nil {
			t.Fatalf("SELECT @leak_test: %v", err)
		}
		if leaked.Valid {
			t.Fatalf("COM_RESET_CONNECTION did not clear session variable: got %q", leaked.V)
		}
	})

	t.Run("BatchInsert_Upsert_DialectReturning_And_StreamingCleanup", func(t *testing.T) {
		_, err := db.Exec(ctx, `CREATE TABLE inventory (
			sku VARCHAR(64) NOT NULL PRIMARY KEY,
			qty INT NOT NULL,
			unit_price DECIMAL(12, 2) NOT NULL
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
		if err != nil {
			t.Fatalf("CREATE TABLE inventory: %v", err)
		}

		// 1. Bounded ExecBatch (120 rows split into 35-row multi-row chunks)
		batchIns := rawsql.InsertInto("inventory").Columns("sku", "qty", "unit_price")
		for i := 1; i <= 120; i++ {
			batchIns = batchIns.Values(fmt.Sprintf("SKU-%03d", i), i*2, rawsql.MustParseDecimal("9.95"))
		}
		affected, err := batchIns.ExecBatch(ctx, db, 35)
		if err != nil || affected != 120 {
			t.Fatalf("ExecBatch = (%d, %v), want (120, nil)", affected, err)
		}

		// 2. Dialect-verified Upsert (MySQL 8.4 uses `AS _rawgo_new`, MariaDB 12.3 uses `VALUES(...)`!)
		upsertQ := rawsql.InsertInto("inventory").
			Columns("sku", "qty", "unit_price").
			Values("SKU-001", 999, rawsql.MustParseDecimal("14.50")).
			OnConflict(rawsql.UpsertSpec{
				ConflictColumns: []string{"sku"},
				UpdateColumns:   []string{"qty", "unit_price"},
			})
		if _, err := upsertQ.Exec(ctx, db); err != nil {
			t.Fatalf("Upsert Exec on %s failed: %v", srv.kind, err)
		}
		updatedQty, err := rawsql.SelectScalar[int](ctx, db, "SELECT qty FROM inventory WHERE sku = ?", "SKU-001")
		if err != nil || updatedQty != 999 {
			t.Fatalf("upserted qty = (%d, %v), want 999", updatedQty, err)
		}

		// 3. Dialect-specific RETURNING behavior: live-executed on MariaDB 12.3, rejected on MySQL 8.4!
		type InvItem struct {
			SKU       string         `db:"sku"`
			Qty       int            `db:"qty"`
			UnitPrice rawsql.Decimal `db:"unit_price"`
		}
		retIns := rawsql.InsertInto("inventory").
			Columns("sku", "qty", "unit_price").
			Values("SKU-RET", 7, rawsql.MustParseDecimal("3.25")).
			Returning("sku", "qty", "unit_price")
		if srv.kind == "mariadb" {
			gotRet, err := rawsql.One[InvItem](ctx, db, retIns)
			if err != nil || gotRet.SKU != "SKU-RET" || gotRet.Qty != 7 {
				t.Fatalf("MariaDB INSERT ... RETURNING failed: %+v / %v", gotRet, err)
			}
		} else {
			if _, err := rawsql.One[InvItem](ctx, db, retIns); !errors.Is(err, rawsql.ErrUnsupportedFeature) {
				t.Fatalf("MySQL 8.4 expected ErrUnsupportedFeature for RETURNING, got %v", err)
			}
		}

		// 4. Incremental Streaming with early termination + immediate connection reuse!
		seen := 0
		stopSentinel := errors.New("stop-after-5")
		streamErr := rawsql.StreamBuilder[InvItem](ctx, db,
			rawsql.Select("sku", "qty", "unit_price").From("inventory").OrderBy("sku", false),
			func(_ InvItem) error {
				seen++
				if seen == 5 {
					return stopSentinel
				}
				return nil
			},
		)
		if !errors.Is(streamErr, stopSentinel) || seen != 5 {
			t.Fatalf("StreamBuilder early stop = (%v, seen=%d), want stopSentinel, 5", streamErr, seen)
		}
		// Pool must remain completely healthy after early row closure!
		totalRows, err := rawsql.SelectScalar[int64](ctx, db, "SELECT COUNT(*) FROM inventory")
		if err != nil || totalRows < 120 {
			t.Fatalf("post-stream COUNT(*) failed: (%d, %v)", totalRows, err)
		}
	})

	t.Run("PoolExhaustion_ConcurrencyRace_And_OutOfBandKillQueryCancel", func(t *testing.T) {
		// 1. Pool exhaustion timeout classified as KindPoolTimeout (distinct from KindNetworkTimeout!)
		tinyConn, _ := mysql.NewConnector(appCfg)
		tinyDB, err := rawsql.OpenAndVerify(ctx, rawsql.Config{
			Dialect:        srv.dialect,
			Connector:      tinyConn,
			MaxOpenConns:   1,
			MaxIdleConns:   1,
			AcquireTimeout: 90 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("tinyDB OpenAndVerify: %v", err)
		}
		defer tinyDB.Close()

		heldConn, err := tinyDB.Conn(ctx)
		if err != nil {
			t.Fatalf("tinyDB.Conn(1): %v", err)
		}
		_, acquireErr := tinyDB.Conn(ctx)
		_ = heldConn.Close()
		if rawsql.ClassifyKind(acquireErr) != rawsql.KindPoolTimeout || !errors.Is(acquireErr, context.DeadlineExceeded) {
			t.Fatalf("expected KindPoolTimeout + DeadlineExceeded, got %v (kind=%s)", acquireErr, rawsql.ClassifyKind(acquireErr))
		}

		// 2. Out-of-band KILL QUERY cancellation on long-running SELECT SLEEP(5)
		cancelCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, sleepErr := tinyDB.Query(cancelCtx, "SELECT SLEEP(?)", 5)
		elapsed := time.Since(start)
		if sleepErr == nil || !errors.Is(sleepErr, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded on SELECT SLEEP(5), got %v", sleepErr)
		}
		if elapsed > 2*time.Second {
			t.Fatalf("cancellation blocked for %s (expected prompt wakeup + KILL QUERY)", elapsed)
		}
		// Subsequent query on tinyDB (MaxOpenConns=1) MUST succeed on a fresh replacement connection!
		alive, err := rawsql.SelectScalar[int](ctx, tinyDB, "SELECT 42")
		if err != nil || alive != 42 {
			t.Fatalf("pool recovery after KILL QUERY failed: (%d, %v)", alive, err)
		}

		// 3. 10-goroutine concurrent prepared query + write stress under -race
		var wg sync.WaitGroup
		for g := 0; g < 10; g++ {
			wg.Add(1)
			go func(worker int) {
				defer wg.Done()
				for i := 0; i < 8; i++ {
					sku := fmt.Sprintf("SKU-%03d", (worker*8+i)%120+1)
					if _, err := rawsql.SelectScalar[int](ctx, db, "SELECT qty FROM inventory WHERE sku = ?", sku); err != nil {
						t.Errorf("concurrent SelectScalar failed: %v", err)
						return
					}
				}
			}(g)
		}
		wg.Wait()
	})

	t.Run("Transactions_Isolation_ReadOnly_Savepoints_And_RealInnoDBDeadlock", func(t *testing.T) {
		_, err := db.Exec(ctx, `CREATE TABLE accounts (
			id INT NOT NULL PRIMARY KEY,
			balance DECIMAL(14, 2) NOT NULL
		) ENGINE=InnoDB`)
		if err != nil {
			t.Fatalf("CREATE TABLE accounts: %v", err)
		}
		_, err = rawsql.InsertInto("accounts").
			Columns("id", "balance").
			Values(1, rawsql.MustParseDecimal("500.00")).
			Values(2, rawsql.MustParseDecimal("500.00")).
			Exec(ctx, db)
		if err != nil {
			t.Fatalf("seed accounts: %v", err)
		}

		// 1. Unsupported isolation rejected explicitly
		if _, err := db.BeginTx(ctx, rawsql.TxOptions{Isolation: sql.LevelLinearizable}); !errors.Is(err, rawsql.ErrUnsupportedIsolation) {
			t.Fatalf("expected ErrUnsupportedIsolation for LevelLinearizable, got %v", err)
		}

		// 2. ReadOnly: true enforced by the live database server!
		roErr := rawsql.WithTx(ctx, db, rawsql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, func(tx *rawsql.Tx) error {
			_, err := tx.Exec(ctx, "UPDATE accounts SET balance = ? WHERE id = ?", rawsql.MustParseDecimal("999.00"), 1)
			return err
		})
		if roErr == nil {
			t.Fatal("ReadOnly transaction unexpectedly allowed UPDATE on live server!")
		}

		// 3. Panic inside WithTx rolls back changes and re-raises original panic!
		func() {
			defer func() {
				r := recover()
				if r != "simulated-service-panic" {
					t.Fatalf("unexpected panic value: %v", r)
				}
			}()
			_ = rawsql.WithTx(ctx, db, rawsql.TxOptions{}, func(tx *rawsql.Tx) error {
				if _, err := tx.Exec(ctx, "UPDATE accounts SET balance = ? WHERE id = ?", rawsql.MustParseDecimal("0.00"), 1); err != nil {
					t.Fatalf("tx UPDATE before panic: %v", err)
				}
				panic("simulated-service-panic")
			})
		}()
		bal1, _ := rawsql.SelectScalar[rawsql.Decimal](ctx, db, "SELECT balance FROM accounts WHERE id = ?", 1)
		if bal1.String() != "500.00" {
			t.Fatalf("panic did not roll back transaction: balance=%s", bal1)
		}

		// 4. Savepoint partial rollback within an outer committed transaction
		err = rawsql.WithTx(ctx, db, rawsql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *rawsql.Tx) error {
			if _, err := tx.Exec(ctx, "UPDATE accounts SET balance = ? WHERE id = ?", rawsql.MustParseDecimal("450.00"), 1); err != nil {
				return err
			}
			// Optional bonus step fails inside savepoint and rolls back ONLY the savepoint!
			spErr := tx.WithSavepoint(ctx, "optional_bonus", func(spTx *rawsql.Tx) error {
				if _, err := spTx.Exec(ctx, "UPDATE accounts SET balance = ? WHERE id = ?", rawsql.MustParseDecimal("9999.00"), 2); err != nil {
					return err
				}
				return errors.New("abort bonus only")
			})
			if spErr == nil {
				return errors.New("expected savepoint error")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("outer tx with savepoint failed: %v", err)
		}
		b1, _ := rawsql.SelectScalar[rawsql.Decimal](ctx, db, "SELECT balance FROM accounts WHERE id = ?", 1)
		b2, _ := rawsql.SelectScalar[rawsql.Decimal](ctx, db, "SELECT balance FROM accounts WHERE id = ?", 2)
		if b1.String() != "450.00" || b2.String() != "500.00" {
			t.Fatalf("savepoint partial rollback mismatch: b1=%s (want 450.00), b2=%s (want 500.00)", b1, b2)
		}

		// 5. Real 2-Connection InnoDB Deadlock (Error 1213 / SQLSTATE 40001 -> KindDeadlock) + opt-in WithRetryTx!
		txAReady := make(chan struct{})
		txBReady := make(chan struct{})
		var onceA, onceB sync.Once
		var attemptsA, attemptsB atomic.Int32

		var wg sync.WaitGroup
		var errA, errB error
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, errA = rawsql.WithRetryTx(ctx, db, rawsql.RetryPolicy{
				MaxAttempts:                 5,
				BaseBackoff:                 15 * time.Millisecond,
				MaxBackoff:                  80 * time.Millisecond,
				IdempotentCallbackConfirmed: true,
			}, rawsql.TxOptions{}, func(tx *rawsql.Tx) (struct{}, error) {
				att := attemptsA.Add(1)
				if _, err := tx.Exec(ctx, "UPDATE accounts SET balance = balance - 10 WHERE id = ?", 1); err != nil {
					return struct{}{}, err
				}
				if att == 1 {
					onceA.Do(func() { close(txAReady) })
					<-txBReady
				}
				_, err := tx.Exec(ctx, "UPDATE accounts SET balance = balance + 10 WHERE id = ?", 2)
				return struct{}{}, err
			})
		}()
		go func() {
			defer wg.Done()
			_, errB = rawsql.WithRetryTx(ctx, db, rawsql.RetryPolicy{
				MaxAttempts:                 5,
				BaseBackoff:                 15 * time.Millisecond,
				MaxBackoff:                  80 * time.Millisecond,
				IdempotentCallbackConfirmed: true,
			}, rawsql.TxOptions{}, func(tx *rawsql.Tx) (struct{}, error) {
				att := attemptsB.Add(1)
				if _, err := tx.Exec(ctx, "UPDATE accounts SET balance = balance - 5 WHERE id = ?", 2); err != nil {
					return struct{}{}, err
				}
				if att == 1 {
					onceB.Do(func() { close(txBReady) })
					<-txAReady
				}
				_, err := tx.Exec(ctx, "UPDATE accounts SET balance = balance + 5 WHERE id = ?", 1)
				return struct{}{}, err
			})
		}()
		wg.Wait()
		if errA != nil || errB != nil {
			t.Fatalf("WithRetryTx InnoDB deadlock recovery failed: errA=%v errB=%v", errA, errB)
		}
		if attemptsA.Load()+attemptsB.Load() < 3 {
			t.Logf("Note: InnoDB resolved lock order without victim (total attempts=%d)", attemptsA.Load()+attemptsB.Load())
		} else {
			t.Logf("Verified real InnoDB 1213 deadlock victim & automatic retry recovery (attemptsA=%d, attemptsB=%d)", attemptsA.Load(), attemptsB.Load())
		}
		// Total money across accounts 1 and 2 MUST remain conserved (450 + 500 = 950.00)!
		sumBal, err := rawsql.SelectScalar[rawsql.Decimal](ctx, db, "SELECT SUM(balance) FROM accounts")
		if err != nil || sumBal.String() != "950.00" {
			t.Fatalf("money conservation violated after deadlock retry: sum=%s (%v)", sumBal, err)
		}
	})

	t.Run("SafeMigrations_LockExclusion_ChecksumDrift_DirtyInterruption_And_Recovery", func(t *testing.T) {
		migCfg := srv.defaultAppConfig("rawgo_mig")
		migConn, _ := mysql.NewConnector(migCfg)
		migDB, err := rawsql.OpenAndVerify(ctx, rawsql.Config{
			Dialect:      srv.dialect,
			Connector:    migConn,
			MaxOpenConns: 6,
		})
		if err != nil {
			t.Fatalf("migDB OpenAndVerify: %v", err)
		}
		defer migDB.Close()

		// Write real migration files on disk including DELIMITER $$ compound trigger!
		migDir := t.TempDir()
		writeFile := func(name, body string) {
			if err := os.WriteFile(filepath.Join(migDir, name), []byte(body), 0o600); err != nil {
				t.Fatalf("write %s: %v", name, err)
			}
		}
		writeFile("0001_create_widgets.up.sql", `
CREATE TABLE widgets (
    id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    title VARCHAR(128) NOT NULL,
    touch_count INT NOT NULL DEFAULT 0
) ENGINE=InnoDB;

DELIMITER $$
CREATE TRIGGER trg_widgets_touch BEFORE INSERT ON widgets
FOR EACH ROW
BEGIN
    SET NEW.touch_count = NEW.touch_count + 1;
END$$
DELIMITER ;
`)
		writeFile("0001_create_widgets.down.sql", `
DROP TRIGGER IF EXISTS trg_widgets_touch;
DROP TABLE IF EXISTS widgets;
`)
		writeFile("0002_irreversible_audit.up.sql", "-- rawgo:irreversible=true\nCREATE TABLE widget_audit (id BIGINT PRIMARY KEY) ENGINE=InnoDB;")
		writeFile("0002_irreversible_audit.down.sql", "DROP TABLE widget_audit;")

		loaded, err := rawsql.LoadMigrationsFS(os.DirFS(migDir), ".")
		if err != nil {
			t.Fatalf("LoadMigrationsFS: %v", err)
		}

		// 1. Advisory lock exclusion: hold GET_LOCK on a separate pinned *Conn and verify LockTimeout!
		holderConn, err := migDB.Conn(ctx)
		if err != nil {
			t.Fatalf("holderConn: %v", err)
		}
		gotLock, err := rawsql.SelectScalar[int64](ctx, holderConn, "SELECT GET_LOCK(?, 2)", "rawgo_sql_migrate__rawgo_sql_migrations")
		if err != nil || gotLock != 1 {
			_ = holderConn.Close()
			t.Fatalf("holder GET_LOCK failed: (%d, %v)", gotLock, err)
		}

		shortMigrator, _ := rawsql.NewMigrator(migDB, rawsql.MigratorOptions{LockTimeout: 150 * time.Millisecond})
		_ = shortMigrator.Register(loaded...)
		_, lockErr := shortMigrator.Up(ctx)
		_, _ = rawsql.SelectScalar[int64](ctx, holderConn, "SELECT RELEASE_LOCK(?)", "rawgo_sql_migrate__rawgo_sql_migrations")
		_ = holderConn.Close()
		if !errors.Is(lockErr, rawsql.ErrMigrationLockTimeout) || rawsql.ClassifyKind(lockErr) != rawsql.KindLockTimeout {
			t.Fatalf("expected ErrMigrationLockTimeout while lock held, got %v", lockErr)
		}

		// 2. Competing concurrent Migrator.Up goroutines serialize safely without duplicate errors!
		var cwg sync.WaitGroup
		var upCounts atomic.Int32
		for r := 0; r < 3; r++ {
			cwg.Add(1)
			go func() {
				defer cwg.Done()
				m, _ := rawsql.NewMigrator(migDB, rawsql.MigratorOptions{LockTimeout: 5 * time.Second})
				_ = m.Register(loaded...)
				applied, err := m.Up(ctx)
				if err != nil {
					t.Errorf("concurrent Migrator.Up failed: %v", err)
					return
				}
				upCounts.Add(int32(len(applied)))
			}()
		}
		cwg.Wait()
		if upCounts.Load() != 2 {
			t.Fatalf("total applied across 3 competing runners = %d, want exactly 2", upCounts.Load())
		}

		// Verify trigger from 0001 actually works!
		if _, err := migDB.Exec(ctx, "INSERT INTO widgets (title) VALUES (?)", "sprocket"); err != nil {
			t.Fatalf("INSERT widgets: %v", err)
		}
		touches, err := rawsql.SelectScalar[int](ctx, migDB, "SELECT touch_count FROM widgets WHERE title = ?", "sprocket")
		if err != nil || touches != 1 {
			t.Fatalf("trigger touch_count = (%d, %v), want 1", touches, err)
		}

		// 3. Irreversible migration 0002 refuses Down without AllowIrreversible!
		mig2, _ := rawsql.NewMigrator(migDB)
		_ = mig2.Register(loaded...)
		if _, err := mig2.Down(ctx, rawsql.DownOptions{Steps: 1, AllowIrreversible: false}); !errors.Is(err, rawsql.ErrIrreversibleMigration) {
			t.Fatalf("expected ErrIrreversibleMigration on 0002 Down, got %v", err)
		}
		// Succeeds when operator explicitly sets AllowIrreversible: true
		if _, err := mig2.Down(ctx, rawsql.DownOptions{Steps: 1, AllowIrreversible: true}); err != nil {
			t.Fatalf("Down with AllowIrreversible=true failed: %v", err)
		}

		// 4. Checksum drift detection + explicit RepairChecksum
		drifted0001 := loaded[0]
		drifted0001.UpSQL += "\n-- harmless comment edit causing checksum drift"
		driftMig, _ := rawsql.NewMigrator(migDB)
		_ = driftMig.Register(drifted0001, loaded[1])
		if _, err := driftMig.Up(ctx); !errors.Is(err, rawsql.ErrChecksumMismatch) {
			t.Fatalf("expected ErrChecksumMismatch, got %v", err)
		}
		if err := driftMig.RepairChecksum(ctx, "0001", true); err != nil {
			t.Fatalf("RepairChecksum failed: %v", err)
		}

		// 5. Non-transactional multi-statement DDL interruption -> dirty state -> refusal to blindly rerun -> explicit ResolveDirty!
		partialMig := rawsql.Migration{
			Version: "0003",
			Name:    "multi_stmt_partial_ddl",
			UpSQL: `
CREATE TABLE partial_orders (id BIGINT PRIMARY KEY) ENGINE=InnoDB;
ALTER TABLE partial_orders ADD COLUMN reference_code VARCHAR(64) NOT NULL;
`,
		}
		faultMig, _ := rawsql.NewMigrator(migDB, rawsql.MigratorOptions{
			TestHookBeforeStatement: func(version string, stmtIndex int, _ string) error {
				if version == "0003" && stmtIndex == 1 {
					return errors.New("simulated network crash after statement 1 committed")
				}
				return nil
			},
		})
		_ = faultMig.Register(drifted0001, loaded[1], partialMig)
		_, dirtyErr := faultMig.Up(ctx)
		if !errors.Is(dirtyErr, rawsql.ErrMigrationDirty) || !rawsql.IsUncertainOutcome(dirtyErr) {
			t.Fatalf("expected ErrMigrationDirty + uncertain on mid-DDL interruption, got %v", dirtyErr)
		}

		// Subsequent normal Migrator MUST refuse to blindly re-run 0003 (`CREATE TABLE partial_orders` is non-idempotent!)
		cleanMig, _ := rawsql.NewMigrator(migDB)
		_ = cleanMig.Register(drifted0001, loaded[1], partialMig)
		if _, err := cleanMig.Up(ctx); !errors.Is(err, rawsql.ErrMigrationDirty) {
			t.Fatalf("expected cleanMig.Up to block on dirty 0003, got %v", err)
		}

		// Operator inspects schema, drops partial_orders table, calls ResolveDirty(MarkAsRolledBack), and re-applies cleanly!
		if _, err := migDB.Exec(ctx, "DROP TABLE partial_orders"); err != nil {
			t.Fatalf("operator cleanup DROP TABLE partial_orders failed: %v", err)
		}
		if err := cleanMig.ResolveDirty(ctx, rawsql.DirtyResolution{
			Version:          "0003",
			MarkAsRolledBack: true,
			OperatorNote:     "dropped partial_orders after statement 1 interruption",
			Confirm:          true,
		}); err != nil {
			t.Fatalf("ResolveDirty failed: %v", err)
		}
		appliedAfterRecovery, err := cleanMig.Up(ctx)
		if err != nil || len(appliedAfterRecovery) != 1 || appliedAfterRecovery[0].Version != "0003" {
			t.Fatalf("Up after ResolveDirty = (%+v, %v), want 0003 applied", appliedAfterRecovery, err)
		}
	})

	if observedOps.Load() == 0 {
		t.Fatal("Observer recorded 0 OperationEvents during live integration suite")
	}
}
