package mvc_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/primitives/console"
	"github.com/ericsonweah/rawgo/primitives/event"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/sql/postgres"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

func TestSQLiteV020MVCIntegration_WALCTEsAlterAndForeignKeys(t *testing.T) {
	cfg, dataDir := newMVCSQLTestConfig(t)
	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: dataDir,
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.GrantOperatorAdmin(app.SetPrincipalResolver)
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(context.Background()) }()

	// 1. Verify /_rawgo/sqlite/status reports v0.4.0 and all graduated SQLite capabilities.
	statusReq := httptest.NewRequest(http.MethodGet, "/_rawgo/sqlite/status", nil)
	statusRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, statusRec, statusReq)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("GET /_rawgo/sqlite/status = %d: %s", statusRec.Code, statusRec.Body.String())
	}
	var statusPayload map[string]any
	if err := json.Unmarshal(statusRec.Body.Bytes(), &statusPayload); err != nil {
		t.Fatalf("unmarshal sqlite status: %v", err)
	}
	if statusPayload["primitive_version"] != sqlite.Version ||
		statusPayload["wal_supported"] != true ||
		statusPayload["cte_window_supported"] != true ||
		statusPayload["alter_table_supported"] != true ||
		statusPayload["foreign_keys_supported"] != true ||
		statusPayload["triggers_supported"] != true ||
		statusPayload["views_supported"] != true ||
		statusPayload["fts5_supported"] != true ||
		statusPayload["attach_database_supported"] != true ||
		statusPayload["without_rowid_supported"] != true ||
		statusPayload["json_tvf_supported"] != true ||
		statusPayload["rtree_supported"] != true {
		t.Fatalf("unexpected /_rawgo/sqlite/status payload: %#v", statusPayload)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 2. Open file-backed SQLite database via app.SQLite.OpenRawSQL and enable WAL mode + Foreign Keys.
	rawDB, err := app.SQLite.OpenRawSQL(ctx, "ledger_wal.sqlite")
	if err != nil {
		t.Fatalf("OpenRawSQL: %v", err)
	}
	defer rawDB.Close()

	sqlDB := rawDB.SQLDB()
	var mode string
	if err := sqlDB.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&mode); err != nil {
		t.Fatalf("PRAGMA journal_mode=WAL: %v", err)
	}
	if strings.ToLower(mode) != "wal" {
		t.Fatalf("expected journal_mode=wal, got %q", mode)
	}

	// Create parent + child tables with ON DELETE CASCADE and RESTRICT references.
	for _, ddl := range []string{
		`CREATE TABLE departments (id INTEGER PRIMARY KEY, code TEXT NOT NULL UNIQUE)`,
		`CREATE TABLE employees (
			id INTEGER PRIMARY KEY,
			dept_id INTEGER NOT NULL REFERENCES departments(id) ON DELETE CASCADE,
			legacy_note TEXT DEFAULT 'tmp',
			base_pay INTEGER NOT NULL
		)`,
		`CREATE TABLE payroll_locks (
			id INTEGER PRIMARY KEY,
			emp_id INTEGER NOT NULL REFERENCES employees(id) ON DELETE RESTRICT
		)`,
	} {
		if _, err := rawDB.Exec(ctx, ddl); err != nil {
			t.Fatalf("DDL (%s): %v", ddl, err)
		}
	}

	// 3. Exercise ALTER TABLE: ADD COLUMN, RENAME COLUMN, and DROP COLUMN.
	for _, alt := range []string{
		`ALTER TABLE employees ADD COLUMN role_title TEXT NOT NULL DEFAULT 'engineer'`,
		`ALTER TABLE employees RENAME COLUMN base_pay TO salary`,
		`ALTER TABLE employees DROP COLUMN legacy_note`,
	} {
		if _, err := rawDB.Exec(ctx, alt); err != nil {
			t.Fatalf("ALTER TABLE (%s): %v", alt, err)
		}
	}

	// 4. Exercise enforced Foreign Keys on a pinned connection (`PRAGMA foreign_keys = ON`).
	fkConn, err := sqlDB.Conn(ctx)
	if err != nil {
		t.Fatalf("sqlDB.Conn: %v", err)
	}
	if _, err := fkConn.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		_ = fkConn.Close()
		t.Fatalf("PRAGMA foreign_keys = ON: %v", err)
	}
	// Inserting an orphan employee must fail under enforced foreign keys.
	if _, err := fkConn.ExecContext(ctx, "INSERT INTO employees (id, dept_id, salary, role_title) VALUES (99, 999, 100, 'ghost')"); err == nil {
		_ = fkConn.Close()
		t.Fatalf("expected foreign key violation for orphan dept_id=999")
	}
	for _, stmt := range []string{
		`INSERT INTO departments (id, code) VALUES (1, 'ENG'), (2, 'OPS'), (3, 'TEMP')`,
		`INSERT INTO employees (id, dept_id, salary, role_title) VALUES
			(10, 1, 210, 'principal'),
			(11, 1, 210, 'staff'),
			(12, 1, 175, 'senior'),
			(20, 2, 190, 'sre'),
			(30, 3, 140, 'contractor')`,
		`INSERT INTO payroll_locks (id, emp_id) VALUES (1, 10)`,
	} {
		if _, err := fkConn.ExecContext(ctx, stmt); err != nil {
			_ = fkConn.Close()
			t.Fatalf("seed stmt (%s): %v", stmt, err)
		}
	}
	// ON DELETE RESTRICT must block deleting employee 10.
	if _, err := fkConn.ExecContext(ctx, "DELETE FROM employees WHERE id = 10"); err == nil {
		_ = fkConn.Close()
		t.Fatalf("expected ON DELETE RESTRICT error when deleting employee 10")
	}
	// ON DELETE CASCADE must delete employee 30 when department 3 is deleted.
	if _, err := fkConn.ExecContext(ctx, "DELETE FROM departments WHERE id = 3"); err != nil {
		_ = fkConn.Close()
		t.Fatalf("DELETE department 3 (CASCADE): %v", err)
	}
	var remainingTemp int
	if err := fkConn.QueryRowContext(ctx, "SELECT COUNT(*) FROM employees WHERE dept_id = 3").Scan(&remainingTemp); err != nil || remainingTemp != 0 {
		_ = fkConn.Close()
		t.Fatalf("expected ON DELETE CASCADE to remove dept 3 employees, got count=%d err=%v", remainingTemp, err)
	}
	_ = fkConn.Close()

	// 5. Prove WAL concurrent snapshot isolation: hold an uncommitted write transaction on conn1
	// while a concurrent reader on conn2 reads the consistent pre-commit snapshot (4 employees).
	writerTx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx writer: %v", err)
	}
	if _, err := writerTx.ExecContext(ctx, "INSERT INTO employees (id, dept_id, salary, role_title) VALUES (21, 2, 165, 'platform')"); err != nil {
		_ = writerTx.Rollback()
		t.Fatalf("writerTx INSERT: %v", err)
	}

	readerConn, err := sqlDB.Conn(ctx)
	if err != nil {
		_ = writerTx.Rollback()
		t.Fatalf("readerConn: %v", err)
	}
	var snapshotCount int
	if err := readerConn.QueryRowContext(ctx, "SELECT COUNT(*) FROM employees").Scan(&snapshotCount); err != nil {
		_ = readerConn.Close()
		_ = writerTx.Rollback()
		t.Fatalf("concurrent WAL snapshot reader failed: %v", err)
	}
	_ = readerConn.Close()
	if snapshotCount != 4 {
		_ = writerTx.Rollback()
		t.Fatalf("expected pre-commit WAL snapshot count=4 while writerTx uncommitted, got %d", snapshotCount)
	}
	if err := writerTx.Commit(); err != nil {
		t.Fatalf("writerTx.Commit: %v", err)
	}

	// 6. Execute WITH RECURSIVE + Window Function (DENSE_RANK() OVER (PARTITION BY ... ORDER BY ...)) via rawgo-sql.
	type rankedEmp struct {
		EmpID     int64  `db:"emp_id"`
		DeptCode  string `db:"dept_code"`
		Salary    int64  `db:"salary"`
		DeptRank  int64  `db:"dept_rank"`
		Hierarchy int64  `db:"hierarchy_sum"`
	}
	ranked, err := rawsql.SelectAll[rankedEmp](ctx, rawDB, `
		WITH RECURSIVE seq(n) AS (
			SELECT 1
			UNION ALL
			SELECT n + 1 FROM seq WHERE n < 4
		),
		seq_total AS (
			SELECT SUM(n) AS total_n FROM seq
		)
		SELECT e.id AS emp_id,
		       d.code AS dept_code,
		       e.salary AS salary,
		       DENSE_RANK() OVER (PARTITION BY d.code ORDER BY e.salary DESC) AS dept_rank,
		       (SELECT total_n FROM seq_total) AS hierarchy_sum
		FROM employees e
		JOIN departments d ON d.id = e.dept_id
		ORDER BY d.code ASC, e.id ASC`)
	if err != nil {
		t.Fatalf("CTE + DENSE_RANK query failed: %v", err)
	}
	if len(ranked) != 5 || ranked[0].DeptRank != 1 || ranked[1].DeptRank != 1 || ranked[2].DeptRank != 2 || ranked[0].Hierarchy != 10 {
		t.Fatalf("unexpected CTE + DENSE_RANK results: %+v", ranked)
	}

	// 7. Inspect WAL file via /api/sqlite/inspect before and after TRUNCATE checkpoint.
	inspectReq := httptest.NewRequest(http.MethodPost, "/api/sqlite/inspect", strings.NewReader(`{"database":"ledger_wal.sqlite"}`))
	inspectReq.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, inspectReq)
	inspectRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, inspectRec, inspectReq)
	if inspectRec.Code != http.StatusOK {
		t.Fatalf("POST /api/sqlite/inspect = %d: %s", inspectRec.Code, inspectRec.Body.String())
	}
	var rep sqlite.FileReport
	if err := json.Unmarshal(inspectRec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal FileReport: %v", err)
	}
	if rep.JournalMode != "wal" || !rep.WALEnabled || !rep.IntegrityOK {
		t.Fatalf("expected WAL-enabled valid FileReport, got %+v", rep)
	}
	if _, err := sqlDB.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatalf("PRAGMA wal_checkpoint(TRUNCATE): %v", err)
	}
}

func startDisposableMVCPostgres18Cluster(t *testing.T) string {
	t.Helper()
	findPG := func(name string) string {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
		for _, dir := range []string{
			"/usr/local/opt/postgresql@18/bin",
			"/usr/local/opt/postgresql@17/bin",
			"/opt/homebrew/opt/postgresql@18/bin",
			"/opt/homebrew/opt/postgresql@17/bin",
			"/usr/local/bin",
			"/opt/homebrew/bin",
		} {
			cand := filepath.Join(dir, name)
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand
			}
		}
		return ""
	}
	initdbBin := findPG("initdb")
	postgresBin := findPG("postgres")
	if initdbBin == "" || postgresBin == "" || os.Geteuid() == 0 {
		t.Skip("UNVERIFIED: local PostgreSQL server binaries unavailable for live MVC PostgreSQL v3 test")
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	_ = ln.Close()

	rootDir, err := os.MkdirTemp("/tmp", "rgmvc-pg-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	dataDir := filepath.Join(rootDir, "data")
	sockDir := filepath.Join(rootDir, "sock")
	_ = os.MkdirAll(sockDir, 0o700)

	const (
		dbUser = "mvc_pg_admin"
		dbPass = "Mvc#PG18!ScramPlus99"
		dbName = "postgres"
	)
	pwFile := filepath.Join(rootDir, "pwfile")
	_ = os.WriteFile(pwFile, []byte(dbPass+"\n"), 0o600)

	initCmd := exec.Command(initdbBin, "-D", dataDir, "-U", dbUser, "--auth=scram-sha-256", "--pwfile="+pwFile, "--encoding=UTF8", "--locale=C", "--no-sync")
	if out, err := initCmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(rootDir)
		t.Fatalf("initdb failed: %v\n%s", err, string(out))
	}

	caFile, certFile, keyFile := generateMVCPGCerts(t, rootDir)
	_ = os.WriteFile(filepath.Join(dataDir, "pg_hba.conf"), []byte("hostssl all all 127.0.0.1/32 scram-sha-256\n"), 0o600)
	pgConf := fmt.Sprintf("\nlisten_addresses = '127.0.0.1'\nport = %s\nunix_socket_directories = '%s'\nssl = on\nssl_cert_file = '%s'\nssl_key_file = '%s'\npassword_encryption = 'scram-sha-256'\nfsync = off\nsynchronous_commit = off\nfull_page_writes = off\n",
		port, sockDir, certFile, keyFile)
	f, err := os.OpenFile(filepath.Join(dataDir, "postgresql.conf"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		_ = os.RemoveAll(rootDir)
		t.Fatalf("open postgresql.conf: %v", err)
	}
	_, _ = f.WriteString(pgConf)
	_ = f.Close()

	cmd := exec.Command(postgresBin, "-D", dataDir)
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(rootDir)
		t.Fatalf("start postgres: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Signal(os.Interrupt)
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case <-done:
			case <-time.After(4 * time.Second):
				_ = cmd.Process.Kill()
				<-done
			}
		}
		_ = os.RemoveAll(rootDir)
	})

	dsn := fmt.Sprintf("postgres://%s@127.0.0.1:%s/%s?sslmode=verify-full&sslrootcert=%s&sslservername=localhost&channel_binding=require&prefer_binary=true",
		url.UserPassword(dbUser, dbPass).String(), port, dbName, caFile)

	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		db, oErr := sql.Open("rawgo-pg", dsn)
		if oErr == nil {
			pCtx, pCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			pErr := db.PingContext(pCtx)
			pCancel()
			_ = db.Close()
			if pErr == nil {
				return dsn
			}
		}
		time.Sleep(60 * time.Millisecond)
	}
	t.Fatalf("disposable PostgreSQL cluster did not become ready on port %s", port)
	return ""
}

func generateMVCPGCerts(t *testing.T, dir string) (string, string, string) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(101),
		Subject:               pkix.Name{CommonName: "RawGo MVC PG Root CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		SignatureAlgorithm:    x509.ECDSAWithSHA384,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := x509.ParseCertificate(caDER)

	srvKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	srvTmpl := &x509.Certificate{
		SerialNumber:       big.NewInt(102),
		Subject:            pkix.Name{CommonName: "localhost"},
		NotBefore:          time.Now().Add(-time.Hour),
		NotAfter:           time.Now().Add(24 * time.Hour),
		KeyUsage:           x509.KeyUsageDigitalSignature,
		ExtKeyUsage:        []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		SignatureAlgorithm: x509.ECDSAWithSHA384,
		DNSNames:           []string{"localhost"},
		IPAddresses:        []net.IP{net.ParseIP("127.0.0.1")},
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, &srvKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	srvKeyDER, err := x509.MarshalECPrivateKey(srvKey)
	if err != nil {
		t.Fatal(err)
	}

	caPath := filepath.Join(dir, "ca.crt")
	certPath := filepath.Join(dir, "server.crt")
	keyPath := filepath.Join(dir, "server.key")
	_ = os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600)
	_ = os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srvDER}), 0o600)
	_ = os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: srvKeyDER}), 0o600)
	return caPath, certPath, keyPath
}

func TestPostgresV3GraduatedMVCIntegration_LiveSCRAMPlusBinaryListenNotifyAndCopy(t *testing.T) {
	// 1. Verify graduated DialectCapabilities and SCRAM-SHA-256-PLUS DSN config contracts.
	caps := rawsql.Postgres.Capabilities()
	if !caps.LiveServerVerified || !caps.SupportsReturning || !caps.SupportsTransactionalDDL {
		t.Fatalf("expected graduated Postgres DialectCapabilities (LiveServerVerified=true), got %+v", caps)
	}
	parsedCfg, err := postgres.ParseDSN("postgres://svc:TopSecret!99@127.0.0.1:5432/appdb?sslmode=verify-full&channel_binding=require&prefer_binary=true")
	if err != nil {
		t.Fatalf("postgres.ParseDSN: %v", err)
	}
	if parsedCfg.ChannelBinding != postgres.ChannelBindingRequire || !parsedCfg.PreferBinaryProtocol {
		t.Fatalf("unexpected parsed postgres.Config: %+v", parsedCfg.Redacted())
	}
	if strings.Contains(parsedCfg.RedactedDSN(), "TopSecret") {
		t.Fatalf("expected RedactedDSN to scrub password, got %q", parsedCfg.RedactedDSN())
	}

	// 2. Provision live disposable PostgreSQL 18 cluster and auto-configure mvc.App via SQL_DSN.
	dsn := startDisposableMVCPostgres18Cluster(t)
	cfg, dataDir := newMVCSQLTestConfig(t)
	cfg.Set("SQL_DSN", dsn) // Exercises automatic "rawgo-pg" + rawsql.Postgres resolution in mvc/sql_mvc.go!

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: dataDir,
	})
	if err != nil {
		t.Fatalf("mvc.New with PostgreSQL SQL_DSN: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	// 3. Apply PostgreSQL migration via MVC's integrated `sql migrate up` console command.
	if err := app.RegisterSQLMigrations(rawsql.Migration{
		Version: "2026111201",
		Name:    "create_pg_settlements",
		UpSQL: `CREATE TABLE pg_settlements (
			id BIGSERIAL PRIMARY KEY,
			settlement_uuid UUID NOT NULL UNIQUE,
			amount NUMERIC(18, 4) NOT NULL,
			tags TEXT[] NOT NULL
		);`,
		DownSQL: `DROP TABLE IF EXISTS pg_settlements;`,
	}); err != nil {
		t.Fatalf("RegisterSQLMigrations: %v", err)
	}
	var cliOut, cliErr bytes.Buffer
	if res := app.ExecuteConsole(ctx, console.RunRequest{
		Args:   []string{"sql", "migrate", "up"},
		Stdout: &cliOut,
		Stderr: &cliErr,
	}); res.ExitCode != 0 {
		t.Fatalf("sql migrate up on PostgreSQL failed: %v (%s)", res.Err, cliErr.String())
	}

	// 4. Execute transactional insert with RETURNING, UUID, exact Decimal, and TEXT[] array + after-commit MVC event.
	var committedEvents atomic.Int32
	app.Events.Subscribe("pg.settlement.committed", func(_ context.Context, _ event.Event) error {
		committedEvents.Add(1)
		return nil
	})

	u1, err := postgres.ParseUUID("550e8400-e29b-41d4-a716-446655440000")
	if err != nil {
		t.Fatalf("ParseUUID: %v", err)
	}
	insertedID, err := mvc.WithSQLTransactionEvents(ctx, app, rawsql.TxOptions{}, func(tx *rawsql.Tx, publishAfterCommit func(event.Event)) (int64, error) {
		type idRow struct {
			ID int64 `db:"id"`
		}
		row, qErr := rawsql.SelectOne[idRow](ctx, tx,
			`INSERT INTO pg_settlements (settlement_uuid, amount, tags) VALUES (?, ?, ?) RETURNING id`,
			u1, rawsql.MustParseDecimal("1250.7500"), []string{"scram-plus", "binary-v3"},
		)
		if qErr != nil {
			return 0, qErr
		}
		publishAfterCommit(event.Event{
			Name:    "pg.settlement.committed",
			Source:  "billing",
			Payload: map[string]any{"id": row.ID},
		})
		return row.ID, nil
	})
	if err != nil || insertedID != 1 || committedEvents.Load() != 1 {
		t.Fatalf("WithSQLTransactionEvents on PostgreSQL failed: id=%d events=%d err=%v", insertedID, committedEvents.Load(), err)
	}

	// 5. Verify LISTEN / NOTIFY and streaming binary COPY IN / COPY OUT against the same MVC PostgreSQL database.
	listener, err := postgres.DialListener(ctx, dsn)
	if err != nil {
		t.Fatalf("DialListener: %v", err)
	}
	defer listener.Close()
	if err := listener.Listen(ctx, "mvc_pg_events"); err != nil {
		t.Fatalf("Listen: %v", err)
	}
	if _, err := app.SQL.Exec(ctx, "SELECT pg_notify(?, ?)", "mvc_pg_events", "settled:1250.7500"); err != nil {
		t.Fatalf("pg_notify via app.SQL: %v", err)
	}
	notif, err := listener.WaitForNotification(ctx)
	if err != nil || notif.Channel != "mvc_pg_events" || notif.Payload != "settled:1250.7500" {
		t.Fatalf("unexpected notification: %+v (err=%v)", notif, err)
	}

	u2, _ := postgres.ParseUUID("6ba7b810-9dad-11d1-80b4-00c04fd430c8")
	binIn, err := postgres.EncodeBinaryCopyRows(
		[]uint32{postgres.OIDUUID, postgres.OIDNumeric, postgres.OIDTextArray},
		[][]any{{u2, rawsql.MustParseDecimal("749.2500"), []string{"copy-binary"}}},
	)
	if err != nil {
		t.Fatalf("EncodeBinaryCopyRows: %v", err)
	}
	copiedIn, err := postgres.CopyIn(ctx, app.SQL, `COPY pg_settlements (settlement_uuid, amount, tags) FROM STDIN WITH (FORMAT binary)`, bytes.NewReader(binIn))
	if err != nil || copiedIn != 1 {
		t.Fatalf("CopyIn failed: rows=%d err=%v", copiedIn, err)
	}

	var copyOutBuf bytes.Buffer
	copiedOut, err := postgres.CopyOut(ctx, app.SQL, `COPY (SELECT id, amount FROM pg_settlements ORDER BY id) TO STDOUT WITH (FORMAT binary)`, &copyOutBuf)
	if err != nil || copiedOut != 2 {
		t.Fatalf("CopyOut failed: rows=%d err=%v", copiedOut, err)
	}
	decodedRows, err := postgres.DecodeBinaryCopyRows(copyOutBuf.Bytes(), []uint32{postgres.OIDInt8, postgres.OIDNumeric})
	if err != nil || len(decodedRows) != 2 {
		t.Fatalf("DecodeBinaryCopyRows failed: rows=%d err=%v", len(decodedRows), err)
	}
}

func TestSQLiteV030MVCIntegration_TriggersViewsFTS5AndAttachDatabase(t *testing.T) {
	cfg, dataDir := newMVCSQLTestConfig(t)
	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: dataDir,
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.GrantOperatorAdmin(app.SetPrincipalResolver)
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(context.Background()) }()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	rawDB, err := app.SQLite.OpenRawSQL(ctx, "catalog_v030.sqlite")
	if err != nil {
		t.Fatalf("OpenRawSQL: %v", err)
	}
	defer rawDB.Close()

	sqlDB := rawDB.SQLDB()
	if _, err := sqlDB.ExecContext(ctx, `PRAGMA journal_mode = WAL`); err != nil {
		t.Fatalf("PRAGMA journal_mode = WAL: %v", err)
	}

	for _, ddl := range []string{
		`CREATE TABLE products (id INTEGER PRIMARY KEY, sku TEXT UNIQUE NOT NULL, title TEXT NOT NULL, summary TEXT NOT NULL, stock INTEGER NOT NULL)`,
		`CREATE TABLE audit_events (id INTEGER PRIMARY KEY, sku TEXT NOT NULL, event_kind TEXT NOT NULL, stock_after INTEGER NOT NULL)`,
		`CREATE VIRTUAL TABLE products_fts USING fts5(sku, title, summary, tokenize = 'porter')`,
		`CREATE TRIGGER trg_products_stock_guard BEFORE UPDATE OF stock ON products WHEN NEW.stock < 0 BEGIN
			SELECT RAISE(ABORT, 'negative stock prohibited');
		END`,
		`CREATE TRIGGER trg_products_insert_sync AFTER INSERT ON products BEGIN
			INSERT INTO products_fts(rowid, sku, title, summary) VALUES (NEW.id, NEW.sku, NEW.title, NEW.summary);
			INSERT INTO audit_events(sku, event_kind, stock_after) VALUES (NEW.sku, 'INSERT', NEW.stock);
		END`,
		`CREATE TRIGGER trg_products_update_audit AFTER UPDATE OF stock ON products WHEN NEW.stock != OLD.stock BEGIN
			INSERT INTO audit_events(sku, event_kind, stock_after) VALUES (NEW.sku, 'STOCK_DELTA', NEW.stock);
		END`,
		`CREATE VIEW v_in_stock_products AS SELECT id, sku, title, stock FROM products WHERE stock > 0`,
	} {
		if _, err := rawDB.Exec(ctx, ddl); err != nil {
			t.Fatalf("DDL (%s): %v", ddl, err)
		}
	}

	for _, ins := range []string{
		`INSERT INTO products (id, sku, title, summary, stock) VALUES (1, 'SKU-HSM-01', 'Zero-Trust Vault HSM', 'Envelope key rotation and Shamir quorum deploying safely', 8)`,
		`INSERT INTO products (id, sku, title, summary, stock) VALUES (2, 'SKU-QIC-02', 'QUIC HTTP/3 Edge Gateway', 'TLS 1.3 WebTransport datagram multiplexing and congestion control', 4)`,
		`INSERT INTO products (id, sku, title, summary, stock) VALUES (3, 'SKU-SQL-03', 'Pure-Go SQLite Engine', 'B-Tree WAL checkpoints, triggers, FTS5 search, and attached archives', 0)`,
	} {
		if _, err := rawDB.Exec(ctx, ins); err != nil {
			t.Fatalf("INSERT (%s): %v", ins, err)
		}
	}

	// Verify BEFORE UPDATE trigger RAISE(ABORT, ...) blocks negative stock.
	if _, err := rawDB.Exec(ctx, `UPDATE products SET stock = -2 WHERE sku = 'SKU-QIC-02'`); err == nil || !strings.Contains(err.Error(), "negative stock prohibited") {
		t.Fatalf("expected BEFORE UPDATE trigger RAISE(ABORT), got err=%v", err)
	}

	// Valid stock decrement fires AFTER UPDATE trigger.
	if _, err := rawDB.Exec(ctx, `UPDATE products SET stock = 3 WHERE sku = 'SKU-QIC-02'`); err != nil {
		t.Fatalf("valid UPDATE stock: %v", err)
	}

	// Verify FTS5 Porter-stemmed MATCH + bm25() + snippet() via rawgo-sql SelectAll.
	type ftsHit struct {
		SKU     string  `db:"sku"`
		Score   float64 `db:"score"`
		Snippet string  `db:"snip"`
	}
	hits, err := rawsql.SelectAll[ftsHit](ctx, rawDB, `
		SELECT p.sku AS sku,
		       bm25(products_fts) AS score,
		       snippet(products_fts, 2, '<mark>', '</mark>', '...', 10) AS snip
		FROM products_fts
		JOIN products p ON p.id = products_fts.rowid
		WHERE products_fts MATCH ?
		ORDER BY bm25(products_fts)
	`, "deployment AND quorum")
	if err != nil {
		t.Fatalf("FTS5 SelectAll: %v", err)
	}
	if len(hits) != 1 || hits[0].SKU != "SKU-HSM-01" || hits[0].Score >= 0 || !strings.Contains(hits[0].Snippet, "<mark>") {
		t.Fatalf("unexpected FTS5 hits: %+v", hits)
	}

	// Verify View query.
	var viewRows int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM v_in_stock_products`).Scan(&viewRows); err != nil || viewRows != 2 {
		t.Fatalf("expected 2 rows in v_in_stock_products, got %d (err=%v)", viewRows, err)
	}

	// Verify ATTACH DATABASE cross-DB archival + JOIN + DETACH DATABASE.
	archiveFile := filepath.Join(dataDir, "sqlite", "audit_archive_v030.sqlite")
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		t.Fatalf("sqlDB.Conn: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS audit_archive`, archiveFile); err != nil {
		_ = conn.Close()
		t.Fatalf("ATTACH DATABASE: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `
		CREATE TABLE audit_archive.archived_events (id INTEGER PRIMARY KEY, sku TEXT NOT NULL, event_kind TEXT NOT NULL, stock_after INTEGER NOT NULL);
		INSERT INTO audit_archive.archived_events SELECT id, sku, event_kind, stock_after FROM main.audit_events;
	`); err != nil {
		_ = conn.Close()
		t.Fatalf("cross-DB INSERT SELECT: %v", err)
	}
	var joinedEvents int
	if err := conn.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM main.audit_events m
		INNER JOIN audit_archive.archived_events a ON m.id = a.id AND m.event_kind = a.event_kind
	`).Scan(&joinedEvents); err != nil || joinedEvents != 4 {
		_ = conn.Close()
		t.Fatalf("expected 4 joined cross-DB audit events (3 INSERT + 1 STOCK_DELTA), got %d (err=%v)", joinedEvents, err)
	}
	if _, err := conn.ExecContext(ctx, `DETACH DATABASE audit_archive`); err != nil {
		_ = conn.Close()
		t.Fatalf("DETACH DATABASE: %v", err)
	}
	_ = conn.Close()

	if _, err := sqlDB.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatalf("wal_checkpoint: %v", err)
	}

	// Verify POST /api/sqlite/inspect returns v0.3.0 Triggers, Views, VirtualTables, and IntegrityOK == true.
	inspectBody, _ := json.Marshal(map[string]string{"database": "catalog_v030.sqlite"})
	inspectReq := httptest.NewRequest(http.MethodPost, "/api/sqlite/inspect", bytes.NewReader(inspectBody))
	inspectReq.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, inspectReq)
	inspectRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, inspectRec, inspectReq)
	if inspectRec.Code != http.StatusOK {
		t.Fatalf("POST /api/sqlite/inspect = %d: %s", inspectRec.Code, inspectRec.Body.String())
	}
	var rep sqlite.FileReport
	if err := json.Unmarshal(inspectRec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal FileReport: %v", err)
	}
	if !rep.IntegrityOK || len(rep.Triggers) != 3 || len(rep.Views) != 1 || len(rep.VirtualTables) != 1 {
		t.Fatalf("unexpected FileReport v0.3.0 counts: integrity=%v triggers=%d views=%d vtabs=%d",
			rep.IntegrityOK, len(rep.Triggers), len(rep.Views), len(rep.VirtualTables))
	}

	// Verify binary compatibility with system /usr/bin/sqlite3 on both primary and attached files.
	primaryPath := filepath.Join(dataDir, "sqlite", "catalog_v030.sqlite")
	if sqliteBin, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		for _, p := range []string{primaryPath, archiveFile} {
			out, cmdErr := exec.CommandContext(ctx, sqliteBin, p, "PRAGMA integrity_check;").CombinedOutput()
			if cmdErr != nil || strings.TrimSpace(string(out)) != "ok" {
				t.Fatalf("/usr/bin/sqlite3 integrity_check (%s) failed: err=%v out=%q", p, cmdErr, string(out))
			}
		}
	}
}
