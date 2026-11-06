package mvc_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"rawgo.local/mvc"
	"rawgo.local/primitives/config"
	"rawgo.local/primitives/console"
	"rawgo.local/primitives/event"
	"rawgo.local/primitives/queue"
	rawsql "rawgo.local/primitives/sql"
)

func newMVCSQLTestConfig(t *testing.T) (*config.Config, string) {
	t.Helper()
	dataDir := t.TempDir()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":      "RawGo SQL MVC Test",
		"APP_ENV":       "testing",
		"APP_SECRET":    "super-secret-mvc-sql-test-key-32b!",
		"DATA_DIR":      dataDir,
		"QUEUE_WORKERS": "0",
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	return cfg, dataDir
}

func TestSQLMVCIntegratedManifestAndUnconfiguredSafety(t *testing.T) {
	found := false
	for _, p := range mvc.IntegratedPrimitives() {
		if p.Name == "sql" && p.ModulePath == "rawgo.local/primitives/sql" && p.Version == "v0.1.0" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected rawgo.local/primitives/sql v0.1.0 in mvc.IntegratedPrimitives()")
	}

	cfg, dataDir := newMVCSQLTestConfig(t)
	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: dataDir,
	})
	if err != nil {
		t.Fatalf("mvc.New unconfigured SQL: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	if app.SQL != nil || app.SQLMigrator != nil {
		t.Fatalf("expected app.SQL and app.SQLMigrator to remain nil when SQL is not configured")
	}

	if _, err := mvc.WithSQLTransaction(context.Background(), app, rawsql.TxOptions{}, func(tx *rawsql.Tx) (int, error) {
		return 1, nil
	}); !errors.Is(err, mvc.ErrSQLNotConfigured) {
		t.Fatalf("expected ErrSQLNotConfigured, got %v", err)
	}

	var stdout, stderr bytes.Buffer
	res := app.ExecuteConsole(context.Background(), console.RunRequest{
		Args:   []string{"sql", "migrate", "status"},
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if res.ExitCode == 0 || !errors.Is(res.Err, mvc.ErrSQLNotConfigured) {
		t.Fatalf("expected ErrSQLNotConfigured from sql migrate status, got code=%d err=%v", res.ExitCode, res.Err)
	}
}

func startDisposableMVCSQLServer(t *testing.T) (string, rawsql.Dialect) {
	t.Helper()
	const (
		mysqlDaemon  = "/usr/local/opt/mysql@8.4/bin/mysqld"
		mysqlBaseDir = "/usr/local/opt/mysql@8.4"
		mariaDaemon  = "/usr/local/opt/mariadb/bin/mariadbd"
		mariaInstall = "/usr/local/opt/mariadb/bin/mariadb-install-db"
		mariaBaseDir = "/usr/local/opt/mariadb"
	)

	workDir, err := os.MkdirTemp("/tmp", "rgsql-mvc-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	dataDir := filepath.Join(workDir, "data")
	sockPath := filepath.Join(workDir, "s.sock")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = os.RemoveAll(workDir)
		t.Fatalf("Listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	var cmd *exec.Cmd
	var dialect rawsql.Dialect
	isMaria := false

	if _, err := os.Stat(mysqlDaemon); err == nil {
		dialect = rawsql.MySQL
		initCmd := exec.Command(mysqlDaemon, "--no-defaults", "--initialize-insecure", "--basedir="+mysqlBaseDir, "--datadir="+dataDir)
		if out, err := initCmd.CombinedOutput(); err != nil {
			_ = os.RemoveAll(workDir)
			t.Fatalf("mysqld init failed: %v\n%s", err, string(out))
		}
		cmd = exec.Command(mysqlDaemon,
			"--no-defaults",
			"--basedir="+mysqlBaseDir,
			"--datadir="+dataDir,
			"--socket="+sockPath,
			fmt.Sprintf("--port=%d", port),
			"--bind-address=127.0.0.1",
			"--mysqlx=0",
			"--pid-file="+filepath.Join(workDir, "my.pid"),
			"--log-error="+filepath.Join(workDir, "mysqld.err"),
		)
	} else if _, err := os.Stat(mariaDaemon); err == nil {
		dialect = rawsql.MariaDB
		isMaria = true
		initCmd := exec.Command(mariaInstall, "--no-defaults", "--basedir="+mariaBaseDir, "--datadir="+dataDir, "--auth-root-authentication-method=normal", "--skip-test-db")
		if out, err := initCmd.CombinedOutput(); err != nil {
			_ = os.RemoveAll(workDir)
			t.Fatalf("mariadb-install-db failed: %v\n%s", err, string(out))
		}
		cmd = exec.Command(mariaDaemon,
			"--no-defaults",
			"--basedir="+mariaBaseDir,
			"--datadir="+dataDir,
			"--socket="+sockPath,
			fmt.Sprintf("--port=%d", port),
			"--bind-address=127.0.0.1",
			"--pid-file="+filepath.Join(workDir, "my.pid"),
			"--log-error="+filepath.Join(workDir, "mariadbd.err"),
		)
	} else {
		_ = os.RemoveAll(workDir)
		t.Skip("UNVERIFIED: neither mysqld nor mariadbd installed locally for live MVC SQL test")
	}

	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(workDir)
		t.Fatalf("start db daemon: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Signal(syscall.SIGTERM)
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case <-done:
			case <-time.After(8 * time.Second):
				_ = cmd.Process.Kill()
				<-done
			}
		}
		_ = os.RemoveAll(workDir)
	})

	adminDB, err := sql.Open("rawgo-mysql", fmt.Sprintf("root@unix(%s)/?tls=disable", sockPath))
	if err != nil {
		t.Fatalf("sql.Open admin: %v", err)
	}
	defer adminDB.Close()

	deadline := time.Now().Add(25 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		err = adminDB.PingContext(ctx)
		cancel()
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("disposable server did not become ready: %v", err)
		}
		time.Sleep(150 * time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := adminDB.ExecContext(ctx, "CREATE DATABASE mvc_sql_app"); err != nil {
		t.Fatalf("CREATE DATABASE: %v", err)
	}
	if isMaria {
		if _, err := adminDB.ExecContext(ctx, "CREATE USER 'mvcuser'@'127.0.0.1' IDENTIFIED BY 'Mvc#Secret99'"); err != nil {
			t.Fatalf("CREATE USER: %v", err)
		}
	} else {
		if _, err := adminDB.ExecContext(ctx, "CREATE USER 'mvcuser'@'127.0.0.1' IDENTIFIED WITH caching_sha2_password BY 'Mvc#Secret99'"); err != nil {
			t.Fatalf("CREATE USER: %v", err)
		}
	}
	if _, err := adminDB.ExecContext(ctx, "GRANT ALL PRIVILEGES ON mvc_sql_app.* TO 'mvcuser'@'127.0.0.1'"); err != nil {
		t.Fatalf("GRANT: %v", err)
	}
	_, _ = adminDB.ExecContext(ctx, "FLUSH PRIVILEGES")

	dsn := fmt.Sprintf("mysql://mvcuser:Mvc%%23Secret99@127.0.0.1:%d/mvc_sql_app?tls=disable&allowPublicKeyRetrieval=true", port)
	return dsn, dialect
}

type mvcInvoiceRow struct {
	ID        int64          `db:"id"`
	OrderKey  string         `db:"order_key"`
	Channel   string         `db:"channel"`
	Amount    rawsql.Decimal `db:"amount"`
	CreatedAt time.Time      `db:"created_at"`
}

func TestSQLMVCFullCompositionAcrossHTTPCLIAndQueue(t *testing.T) {
	dsn, dialect := startDisposableMVCSQLServer(t)
	cfg, dataDir := newMVCSQLTestConfig(t)

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: dataDir,
		SQLConfig: &rawsql.Config{
			DriverName: "rawgo-mysql",
			DSN:        dsn,
			Dialect:    dialect,
		},
	})
	if err != nil {
		t.Fatalf("mvc.New with SQLConfig: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// 1. Register SQL migrations and verify they are NOT run implicitly until requested
	if err := app.RegisterSQLMigrations(rawsql.Migration{
		Version: "2026110601",
		Name:    "create_mvc_invoices",
		UpSQL: `CREATE TABLE mvc_invoices (
			id BIGINT AUTO_INCREMENT PRIMARY KEY,
			order_key VARCHAR(64) NOT NULL UNIQUE,
			channel VARCHAR(32) NOT NULL,
			amount DECIMAL(18, 4) NOT NULL,
			created_at DATETIME(6) NOT NULL
		) ENGINE=InnoDB;`,
		DownSQL: `DROP TABLE IF EXISTS mvc_invoices;`,
	}); err != nil {
		t.Fatalf("RegisterSQLMigrations: %v", err)
	}

	// Apply migrations via integrated MVC console command `sql migrate up`
	var cliOut, cliErr bytes.Buffer
	upRes := app.ExecuteConsole(ctx, console.RunRequest{
		Args:   []string{"sql", "migrate", "up"},
		Stdout: &cliOut,
		Stderr: &cliErr,
	})
	if upRes.ExitCode != 0 {
		t.Fatalf("sql migrate up failed (exit=%d): err=%v stderr=%s", upRes.ExitCode, upRes.Err, cliErr.String())
	}
	if !strings.Contains(cliOut.String(), "applied 1 migration(s)") {
		t.Fatalf("unexpected migrate output: %q", cliOut.String())
	}

	// Track domain events and ensure redacted telemetry never leaks the DSN password
	var invoiceCreatedEvents atomic.Int32
	var leakedSecret atomic.Bool
	app.Events.Subscribe("billing.invoice.created", func(_ context.Context, _ event.Event) error {
		invoiceCreatedEvents.Add(1)
		return nil
	})
	app.Events.Subscribe("sql.operation", func(_ context.Context, ev event.Event) error {
		raw, _ := json.Marshal(ev.Metadata)
		if strings.Contains(string(raw), "Mvc#Secret99") || strings.Contains(string(raw), "Mvc%23Secret99") {
			leakedSecret.Store(true)
		}
		return nil
	})

	// 2. Register ONE reusable business operation using WithSQLRetryTransactionEvents
	app.RegisterOperation("billing.record_invoice", func(ctx context.Context, a *mvc.App, input map[string]any) (any, error) {
		orderKey, _ := input["order_key"].(string)
		channel, _ := input["channel"].(string)
		amountStr, _ := input["amount"].(string)
		failAfterInsert, _ := input["fail_after_insert"].(bool)

		amt, err := rawsql.ParseDecimal(amountStr)
		if err != nil {
			return nil, err
		}
		policy := rawsql.RetryPolicy{
			MaxAttempts:                 3,
			BaseBackoff:                 10 * time.Millisecond,
			IdempotentCallbackConfirmed: true,
		}
		return mvc.WithSQLRetryTransactionEvents(ctx, a, policy, rawsql.TxOptions{}, func(tx *rawsql.Tx, publishAfterCommit func(event.Event)) (string, error) {
			now := time.Now().UTC().Truncate(time.Microsecond)
			if _, err := rawsql.InsertInto("mvc_invoices").
				Columns("order_key", "channel", "amount", "created_at").
				Values(orderKey, channel, amt, now).
				Exec(ctx, tx); err != nil {
				return "", err
			}
			publishAfterCommit(event.Event{
				Name:    "billing.invoice.created",
				Source:  "billing",
				Payload: map[string]string{"order_key": orderKey, "channel": channel, "amount": amt.String()},
			})
			if failAfterInsert {
				return "", errors.New("simulated business rule abort after SQL insert")
			}
			return orderKey, nil
		})
	})

	// 2a. Expose over HTTP controller (`/api/invoices`)
	app.Router.Handle(http.MethodPost, "/api/invoices", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		body["channel"] = "http"
		out, err := app.ExecuteOperation(r.Context(), "billing.record_invoice", body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = fmt.Fprintf(w, "%v", out)
	}))

	// 2b. Expose over Console CLI (`invoice-record`)
	if err := app.RegisterOperationAsConsoleCommand(
		"invoice-record",
		"Record an invoice via reusable MVC operation",
		"billing.record_invoice",
		console.FlagSpec{Name: "order_key", Type: console.TypeString, Required: true},
		console.FlagSpec{Name: "amount", Type: console.TypeString, Required: true},
		console.FlagSpec{Name: "channel", Type: console.TypeString, Default: "cli"},
	); err != nil {
		t.Fatalf("RegisterOperationAsConsoleCommand: %v", err)
	}

	// 2c. Expose over Queue worker (`job.record_invoice`)
	app.Queue.Register("job.record_invoice", func(qCtx context.Context, job queue.Job) error {
		payload := map[string]any{
			"order_key": job.Payload["order_key"],
			"amount":    job.Payload["amount"],
			"channel":   "queue",
		}
		_, err := app.ExecuteOperation(qCtx, "billing.record_invoice", payload)
		return err
	})

	// Invoke via HTTP
	httpReq := httptest.NewRequest(http.MethodPost, "/api/invoices", strings.NewReader(`{"order_key":"ord-http-1","amount":"125.5000"}`))
	httpReq.Header.Set("X-Requested-With", "XMLHttpRequest")
	httpRec := httptest.NewRecorder()
	app.Router.ServeHTTP(httpRec, httpReq)
	if httpRec.Code != http.StatusCreated {
		t.Fatalf("HTTP controller status = %d, body = %s", httpRec.Code, httpRec.Body.String())
	}

	// Invoke via CLI
	cliOut.Reset()
	cliErr.Reset()
	cliRes := app.ExecuteConsole(ctx, console.RunRequest{
		Args:   []string{"invoice-record", "--order_key=ord-cli-1", "--amount=74.2500"},
		Stdout: &cliOut,
		Stderr: &cliErr,
	})
	if cliRes.ExitCode != 0 {
		t.Fatalf("CLI invoice-record failed: err=%v stderr=%s", cliRes.Err, cliErr.String())
	}

	// Invoke via Queue
	if _, err := app.Queue.Enqueue(ctx, queue.Job{
		Type:    "job.record_invoice",
		Payload: map[string]string{"order_key": "ord-queue-1", "amount": "300.1250"},
	}); err != nil {
		t.Fatalf("Queue.Enqueue: %v", err)
	}
	if _, err := app.Queue.ProcessNext(ctx); err != nil {
		t.Fatalf("Queue.ProcessNext: %v", err)
	}

	// Verify rollback discards publishAfterCommit events AND rolls back the row!
	if _, err := app.ExecuteOperation(ctx, "billing.record_invoice", map[string]any{
		"order_key":         "ord-aborted-1",
		"channel":           "direct",
		"amount":            "999.0000",
		"fail_after_insert": true,
	}); err == nil {
		t.Fatalf("expected simulated abort error")
	}

	if got := invoiceCreatedEvents.Load(); got != 3 {
		t.Fatalf("expected exactly 3 committed billing.invoice.created events (aborted tx discarded), got %d", got)
	}
	if leakedSecret.Load() {
		t.Fatalf("DSN password leaked into sql.operation event metadata")
	}

	// Verify persisted rows and exact Decimal sum via rawsql.All
	rows, err := rawsql.All[mvcInvoiceRow](ctx, app.SQL,
		rawsql.Select("id", "order_key", "channel", "amount", "created_at").
			From("mvc_invoices").
			OrderBy("id", false),
	)
	if err != nil {
		t.Fatalf("rawsql.All: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("expected 3 durable invoices, got %d", len(rows))
	}
	total := rawsql.ZeroDecimal()
	for _, r := range rows {
		total = total.Add(r.Amount)
	}
	if total.String() != "499.8750" {
		t.Fatalf("expected exact decimal sum 499.8750, got %s", total.String())
	}

	// Verify /healthz includes passing "sql" probe
	healthReq := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	healthRec := httptest.NewRecorder()
	app.Router.ServeHTTP(healthRec, healthReq)
	if healthRec.Code != http.StatusOK || !strings.Contains(healthRec.Body.String(), `"sql"`) {
		t.Fatalf("expected /healthz 200 containing sql probe, got %d: %s", healthRec.Code, healthRec.Body.String())
	}

	// Verify Shutdown closes owned app.SQL handle cleanly
	if err := app.Shutdown(ctx); err != nil {
		t.Fatalf("app.Shutdown: %v", err)
	}
	if err := app.SQL.Ping(ctx); !errors.Is(err, rawsql.ErrClosedHandle) {
		t.Fatalf("expected ErrClosedHandle after app.Shutdown, got %v", err)
	}
}
