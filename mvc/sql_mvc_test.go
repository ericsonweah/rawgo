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

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/console"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/queue"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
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
		if p.Name == "sql" && p.ModulePath == "github.com/ericsonweah/rawgo/primitives/sql" && p.Version == "v0.4.0" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected github.com/ericsonweah/rawgo/primitives/sql v0.4.0 in mvc.IntegratedPrimitives()")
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
	requesttest.AddCSRF(t, app.CSRF, httpReq)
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

// ============================================================================
// Coherent Order-Management Reference Application in MVC (`customers`, `orders`,
// `order_items`, `tags`, `order_tags`)
// ============================================================================

type mvcCustomer struct {
	ID        int64                  `db:"id,pk,auto" json:"id"`
	TenantID  int64                  `db:"tenant_id,tenant" json:"tenant_id"`
	Name      string                 `db:"name,fillable" json:"name"`
	Email     string                 `db:"email,fillable" json:"email"`
	Tier      string                 `db:"tier,fillable" json:"tier"`
	CreatedAt time.Time              `db:"created_at,created_at" json:"created_at"`
	UpdatedAt time.Time              `db:"updated_at,updated_at" json:"updated_at"`
	DeletedAt rawsql.Null[time.Time] `db:"deleted_at,soft_delete" json:"-"`
}

func (mvcCustomer) TableName() string { return "customers" }

type mvcOrder struct {
	ID              int64                  `db:"id,pk,auto" json:"id"`
	TenantID        int64                  `db:"tenant_id,tenant" json:"tenant_id"`
	CustomerID      int64                  `db:"customer_id,fillable" json:"customer_id"`
	OrderNumber     string                 `db:"order_number,fillable" json:"order_number"`
	Status          string                 `db:"status,fillable" json:"status"`
	DiscountCents   int64                  `db:"discount_cents,fillable" json:"discount_cents"`
	TaxExempt       bool                   `db:"tax_exempt,fillable" json:"tax_exempt"`
	Notes           string                 `db:"notes,fillable" json:"notes"`
	FulfillmentNote string                 `db:"fulfillment_note,fillable" json:"fulfillment_note"`
	CouponCode      rawsql.Null[string]    `db:"coupon_code,fillable" json:"coupon_code"`
	Total           rawsql.Decimal         `db:"total,fillable" json:"total"`
	InternalFlag    string                 `db:"internal_flag,guarded" json:"-"`
	Version         int64                  `db:"version,version" json:"version"`
	ItemsCount      int64                  `db:"items_count" rawgo:"count_of:Items" json:"items_count"`
	Customer        *mvcCustomer           `rawgo:"relation:belongs_to,fk:customer_id,ref:id" json:"customer,omitempty"`
	Items           []mvcOrderItem         `rawgo:"relation:has_many,fk:order_id,ref:id,order:id asc" json:"items,omitempty"`
	Tags            []mvcOrderTag          `rawgo:"relation:many_to_many,pivot:order_tags,fk:order_id,rfk:tag_id,ref:id,rref:id,order:id asc" json:"tags,omitempty"`
	CreatedAt       time.Time              `db:"created_at,created_at" json:"created_at"`
	UpdatedAt       time.Time              `db:"updated_at,updated_at" json:"updated_at"`
	DeletedAt       rawsql.Null[time.Time] `db:"deleted_at,soft_delete" json:"-"`
}

func (mvcOrder) TableName() string { return "orders" }

type mvcOrderItem struct {
	ID        int64          `db:"id,pk,auto" json:"id"`
	OrderID   int64          `db:"order_id" json:"order_id"`
	SKU       string         `db:"sku" json:"sku"`
	Quantity  int64          `db:"quantity" json:"quantity"`
	UnitPrice rawsql.Decimal `db:"unit_price" json:"unit_price"`
}

func (mvcOrderItem) TableName() string { return "order_items" }

type mvcOrderTag struct {
	ID       int64  `db:"id,pk,auto" json:"id"`
	TenantID int64  `db:"tenant_id,tenant" json:"tenant_id"`
	Name     string `db:"name" json:"name"`
}

func (mvcOrderTag) TableName() string { return "tags" }

type mvcRevenueSummaryRow struct {
	CustomerName string         `db:"customer_name" json:"customer_name"`
	OrderCount   int64          `db:"order_count" json:"order_count"`
	TotalBooked  rawsql.Decimal `db:"total_booked" json:"total_booked"`
}

func TestMVCSQL_OrderManagementDomainShowcase(t *testing.T) {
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
		t.Fatalf("mvc.New: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// 1. Register and apply schema migrations (including schema evolution 0002_add_fulfillment_note)
	if err := app.RegisterSQLMigrations(
		rawsql.Migration{
			Version: "2026110801",
			Name:    "create_order_management_tables",
			UpSQL: `CREATE TABLE customers (
				id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
				tenant_id BIGINT NOT NULL,
				name VARCHAR(128) NOT NULL,
				email VARCHAR(160) NOT NULL,
				tier VARCHAR(32) NOT NULL DEFAULT 'standard',
				created_at DATETIME(6) NOT NULL,
				updated_at DATETIME(6) NOT NULL,
				deleted_at DATETIME(6) NULL,
				INDEX idx_customers_tenant (tenant_id, id)
			) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

			CREATE TABLE orders (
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
				internal_flag VARCHAR(64) NOT NULL DEFAULT 'normal',
				version BIGINT NOT NULL DEFAULT 1,
				created_at DATETIME(6) NOT NULL,
				updated_at DATETIME(6) NOT NULL,
				deleted_at DATETIME(6) NULL,
				INDEX idx_orders_tenant_status (tenant_id, status, id),
				CONSTRAINT fk_mvc_orders_customer FOREIGN KEY (customer_id) REFERENCES customers(id)
			) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

			CREATE TABLE order_items (
				id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
				order_id BIGINT NOT NULL,
				sku VARCHAR(64) NOT NULL,
				quantity BIGINT NOT NULL,
				unit_price DECIMAL(14, 2) NOT NULL,
				INDEX idx_order_items_order (order_id, id),
				CONSTRAINT fk_mvc_items_order FOREIGN KEY (order_id) REFERENCES orders(id) ON DELETE CASCADE
			) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

			CREATE TABLE tags (
				id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
				tenant_id BIGINT NOT NULL,
				name VARCHAR(64) NOT NULL,
				INDEX idx_tags_tenant (tenant_id, id)
			) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

			CREATE TABLE order_tags (
				order_id BIGINT NOT NULL,
				tag_id BIGINT NOT NULL,
				PRIMARY KEY (order_id, tag_id)
			) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;`,
			DownSQL: `DROP TABLE IF EXISTS order_tags; DROP TABLE IF EXISTS order_items; DROP TABLE IF EXISTS orders; DROP TABLE IF EXISTS tags; DROP TABLE IF EXISTS customers;`,
		},
		rawsql.Migration{
			Version: "2026110802",
			Name:    "add_fulfillment_note_to_orders",
			UpSQL:   `ALTER TABLE orders ADD COLUMN fulfillment_note VARCHAR(255) NOT NULL DEFAULT '' AFTER notes;`,
			DownSQL: `ALTER TABLE orders DROP COLUMN fulfillment_note;`,
		},
	); err != nil {
		t.Fatalf("RegisterSQLMigrations: %v", err)
	}

	var cliOut, cliErr bytes.Buffer
	if res := app.ExecuteConsole(ctx, console.RunRequest{
		Args:   []string{"sql", "migrate", "up"},
		Stdout: &cliOut,
		Stderr: &cliErr,
	}); res.ExitCode != 0 {
		t.Fatalf("sql migrate up failed: %v (%s)", res.Err, cliErr.String())
	}

	const tenantID = int64(42)
	var afterCommitPublished atomic.Int32
	app.Events.Subscribe("orders.placed", func(_ context.Context, _ event.Event) error {
		afterCommitPublished.Add(1)
		return nil
	})

	// Seed customer and tags
	cust := mvcCustomer{TenantID: tenantID, Name: "Acme Logistics", Email: "ops@acme.example", Tier: "enterprise"}
	if err := mvc.SQLModelForTenant[mvcCustomer](app, tenantID).Create(ctx, &cust); err != nil {
		t.Fatalf("Create customer: %v", err)
	}
	tagPriority := mvcOrderTag{TenantID: tenantID, Name: "Priority"}
	tagCustoms := mvcOrderTag{TenantID: tenantID, Name: "CustomsCleared"}
	_ = mvc.SQLModelForTenant[mvcOrderTag](app, tenantID).Create(ctx, &tagPriority)
	_ = mvc.SQLModelForTenant[mvcOrderTag](app, tenantID).Create(ctx, &tagCustoms)

	// Workflow 1: Create order with line items & tags in one transaction + after-commit event
	createdOrder, err := mvc.WithSQLTransaction(ctx, app, rawsql.TxOptions{}, func(tx *rawsql.Tx) (mvcOrder, error) {
		ord := mvcOrder{
			TenantID:        tenantID,
			CustomerID:      cust.ID,
			OrderNumber:     "MVC-ORD-1001",
			Status:          "paid",
			DiscountCents:   250,
			TaxExempt:       true,
			Notes:           "Hold at gate 3",
			FulfillmentNote: "Palletized",
			CouponCode:      rawsql.Some("ENT250"),
			Total:           rawsql.MustParseDecimal("450.00"),
		}
		if err := mvc.SQLModelTx[mvcOrder](tx).ForTenant(tenantID).Create(ctx, &ord); err != nil {
			return mvcOrder{}, err
		}
		items := []mvcOrderItem{
			{OrderID: ord.ID, SKU: "RACK-42U", Quantity: 1, UnitPrice: rawsql.MustParseDecimal("350.00")},
			{OrderID: ord.ID, SKU: "PDU-20A", Quantity: 2, UnitPrice: rawsql.MustParseDecimal("50.00")},
		}
		if _, err := mvc.SQLModelTx[mvcOrderItem](tx).CreateMany(ctx, items, 10); err != nil {
			return mvcOrder{}, err
		}
		if err := mvc.SQLModelTx[mvcOrder](tx).ForTenant(tenantID).AttachManyToMany(ctx, ord.ID, "Tags", []any{tagPriority.ID, tagCustoms.ID}); err != nil {
			return mvcOrder{}, err
		}
		tx.OnAfterCommit(func(cCtx context.Context) error {
			return app.Events.Publish(cCtx, event.Event{
				Name:    "orders.placed",
				Source:  "orders",
				Payload: map[string]any{"order_id": ord.ID, "order_number": ord.OrderNumber},
			})
		})
		return ord, nil
	})
	if err != nil {
		t.Fatalf("Workflow 1 create order transaction failed: %v", err)
	}
	if afterCommitPublished.Load() != 1 {
		t.Fatalf("expected 1 after-commit orders.placed event, got %d", afterCommitPublished.Load())
	}

	// Workflow 2: Expose HTTP endpoint `/api/orders` returning paginated orders with Customer, Items, Tags & ItemsCount under a 5-query budget
	app.Router.Handle(http.MethodGet, "/api/orders", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bctx, tracker := rawsql.WithQueryBudget(r.Context(), 5)
		page, qErr := mvc.SQLModelForTenant[mvcOrder](app, tenantID).
			WhereEq("status", "paid").
			WithCount("Items").
			With("Customer", "Tags").
			WithConstrained("Items", func(rq *rawsql.RelationQuery) *rawsql.RelationQuery {
				return rq.PerParentLimit(5)
			}).
			OrderBy("id", rawsql.Desc).
			Paginate(bctx, 1, 10)
		if qErr != nil {
			http.Error(w, qErr.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("X-SQL-Query-Count", fmt.Sprintf("%d", tracker.QueryCount()))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(page)
	}))

	getReq := httptest.NewRequest(http.MethodGet, "/api/orders", nil)
	getRec := httptest.NewRecorder()
	app.Router.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /api/orders status=%d body=%s", getRec.Code, getRec.Body.String())
	}
	if getRec.Header().Get("X-SQL-Query-Count") != "5" {
		t.Fatalf("expected X-SQL-Query-Count=5, got %q", getRec.Header().Get("X-SQL-Query-Count"))
	}

	// Workflow 3: Partial update preserving omitted columns while writing explicit 0, false, "", and SQL NULL
	patch := rawsql.NewChangeset[mvcOrder]().
		Set("discount_cents", int64(0)).
		Set("tax_exempt", false).
		Set("notes", "").
		SetNull("coupon_code")
	if err := mvc.SQLModelForTenant[mvcOrder](app, tenantID).PatchModel(ctx, &createdOrder, patch); err != nil {
		t.Fatalf("Workflow 3 PatchModel failed: %v", err)
	}
	reloaded, err := mvc.SQLModelForTenant[mvcOrder](app, tenantID).Find(ctx, createdOrder.ID)
	if err != nil {
		t.Fatalf("Find reloaded order: %v", err)
	}
	if reloaded.DiscountCents != 0 || reloaded.TaxExempt || reloaded.Notes != "" || reloaded.CouponCode.Valid || reloaded.FulfillmentNote != "Palletized" {
		t.Fatalf("unexpected reloaded state after PatchModel: %+v", reloaded)
	}

	// Workflow 4: Combine ORM write and handwritten parameterized SQL report in one transaction
	report, err := mvc.WithSQLTransaction(ctx, app, rawsql.TxOptions{}, func(tx *rawsql.Tx) ([]mvcRevenueSummaryRow, error) {
		if err := mvc.SQLModelTx[mvcOrder](tx).ForTenant(tenantID).PatchModel(ctx, &reloaded,
			rawsql.NewChangeset[mvcOrder]().Set("fulfillment_note", "Dispatched via Carrier #7"),
		); err != nil {
			return nil, err
		}
		return rawsql.SelectAll[mvcRevenueSummaryRow](ctx, tx, `
			SELECT c.name AS customer_name,
			       COUNT(o.id) AS order_count,
			       CAST(COALESCE(SUM(o.total), 0.00) AS DECIMAL(14,2)) AS total_booked
			FROM customers c
			INNER JOIN orders o ON o.customer_id = c.id AND o.deleted_at IS NULL
			WHERE c.tenant_id = ? AND o.tenant_id = ?
			GROUP BY c.id, c.name`, tenantID, tenantID)
	})
	if err != nil || len(report) != 1 || report[0].CustomerName != "Acme Logistics" || report[0].TotalBooked.String() != "450.00" {
		t.Fatalf("Workflow 4 mixed ORM + handwritten SQL report failed: %+v (%v)", report, err)
	}
}
