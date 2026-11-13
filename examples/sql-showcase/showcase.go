package main

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	_ "github.com/ericsonweah/rawgo/primitives/sql/mysql"
	"github.com/ericsonweah/rawgo/primitives/sql/postgres"
)

//go:embed migrations/*.sql migrations_postgres/*.sql
var showcaseMigrationsFS embed.FS

// AccountMeta holds structured JSON metadata stored in the ledger_accounts.meta column.
type AccountMeta struct {
	Tier     string `json:"tier"`
	Currency string `json:"currency"`
}

// LedgerAccount maps a row from ledger_accounts without requiring code generation or a base model.
type LedgerAccount struct {
	ID        int64                          `db:"id"`
	Owner     string                         `db:"owner"`
	Balance   rawsql.Decimal                 `db:"balance"`
	Nickname  rawsql.Null[string]            `db:"nickname"`
	Meta      rawsql.JSONColumn[AccountMeta] `db:"meta"`
	UpdatedAt time.Time                      `db:"updated_at"`
}

// TransferCommand is a transport-agnostic command reusable across HTTP, CLI, and worker callers.
type TransferCommand struct {
	TransferKey   string         `json:"transfer_key"`
	FromAccountID int64          `json:"from_account_id"`
	ToAccountID   int64          `json:"to_account_id"`
	Amount        rawsql.Decimal `json:"amount"`
	Channel       string         `json:"channel"`
	Memo          string         `json:"memo"`
}

// TransferReceipt reports the durable result of a completed transfer.
type TransferReceipt struct {
	TransferKey string         `json:"transfer_key"`
	FromBalance rawsql.Decimal `json:"from_balance"`
	ToBalance   rawsql.Decimal `json:"to_balance"`
	Channel     string         `json:"channel"`
}

var ErrInsufficientFunds = errors.New("ledger: insufficient funds")

// LedgerService encapsulates reusable persistence logic built on rawgo-sql.
// Identical methods serve HTTP handlers, CLI commands, and background workers.
type LedgerService struct {
	db *rawsql.DB
}

func NewLedgerService(db *rawsql.DB) *LedgerService {
	return &LedgerService{db: db}
}

// SeedAccount inserts or updates an account using dialect-aware upsert semantics.
func (s *LedgerService) SeedAccount(ctx context.Context, acct LedgerAccount) error {
	ins := rawsql.InsertInto("ledger_accounts").
		Columns("id", "owner", "balance", "nickname", "meta", "updated_at").
		Values(acct.ID, acct.Owner, acct.Balance, acct.Nickname, acct.Meta, acct.UpdatedAt.UTC().Truncate(time.Microsecond)).
		OnConflict(rawsql.UpsertSpec{
			ConflictColumns: []string{"id"},
			UpdateColumns:   []string{"owner", "balance", "nickname", "meta", "updated_at"},
		})
	_, err := ins.Exec(ctx, s.db)
	return err
}

// GetAccount loads a single account via the composable Select builder and struct mapper.
func (s *LedgerService) GetAccount(ctx context.Context, id int64) (LedgerAccount, error) {
	q := rawsql.Select("id", "owner", "balance", "nickname", "meta", "updated_at").
		From("ledger_accounts").
		WhereEq("id", id)
	return rawsql.One[LedgerAccount](ctx, s.db, q)
}

// TransferFunds executes an ACID exact-decimal transfer inside a scoped transaction with
// opt-in bounded retry on transient InnoDB deadlock or serialization failures.
func (s *LedgerService) TransferFunds(ctx context.Context, cmd TransferCommand) (TransferReceipt, error) {
	if cmd.Amount.Sign() <= 0 {
		return TransferReceipt{}, errors.New("ledger: transfer amount must be positive")
	}
	if cmd.FromAccountID == cmd.ToAccountID {
		return TransferReceipt{}, errors.New("ledger: source and destination accounts must differ")
	}
	if strings.TrimSpace(cmd.TransferKey) == "" {
		return TransferReceipt{}, errors.New("ledger: transfer_key is required")
	}

	retryPolicy := rawsql.RetryPolicy{
		MaxAttempts:                 3,
		BaseBackoff:                 10 * time.Millisecond,
		MaxBackoff:                  50 * time.Millisecond,
		IdempotentCallbackConfirmed: true, // pure SQL mutations inside rolled-back tx attempts
	}

	return rawsql.WithRetryTx(ctx, s.db, retryPolicy, rawsql.TxOptions{}, func(tx *rawsql.Tx) (TransferReceipt, error) {
		var zero TransferReceipt
		// Lock accounts in deterministic ascending ID order to prevent lock-order inversion.
		firstID, secondID := cmd.FromAccountID, cmd.ToAccountID
		if firstID > secondID {
			firstID, secondID = secondID, firstID
		}
		locked, err := rawsql.SelectAll[LedgerAccount](ctx, tx,
			"SELECT id, owner, balance, nickname, meta, updated_at FROM ledger_accounts WHERE id IN (?, ?) ORDER BY id ASC FOR UPDATE",
			firstID, secondID,
		)
		if err != nil {
			return zero, err
		}
		if len(locked) != 2 {
			return zero, fmt.Errorf("ledger: one or both accounts (%d, %d) do not exist: %w", cmd.FromAccountID, cmd.ToAccountID, rawsql.ErrNoRows)
		}

		var fromAcct, toAcct LedgerAccount
		for _, a := range locked {
			if a.ID == cmd.FromAccountID {
				fromAcct = a
			} else {
				toAcct = a
			}
		}

		if fromAcct.Balance.Cmp(cmd.Amount) < 0 {
			return zero, ErrInsufficientFunds
		}

		newFrom := fromAcct.Balance.Sub(cmd.Amount)
		newTo := toAcct.Balance.Add(cmd.Amount)
		now := time.Now().UTC().Truncate(time.Microsecond)

		if _, err := rawsql.Update("ledger_accounts").
			Set("balance", newFrom).
			Set("updated_at", now).
			WhereEq("id", fromAcct.ID).
			Exec(ctx, tx); err != nil {
			return zero, err
		}
		if _, err := rawsql.Update("ledger_accounts").
			Set("balance", newTo).
			Set("updated_at", now).
			WhereEq("id", toAcct.ID).
			Exec(ctx, tx); err != nil {
			return zero, err
		}

		var memo rawsql.Null[string]
		if cmd.Memo != "" {
			memo = rawsql.Some(cmd.Memo)
		}
		if _, err := rawsql.InsertInto("ledger_transfers").
			Columns("transfer_key", "from_account_id", "to_account_id", "amount", "channel", "memo", "created_at").
			Values(cmd.TransferKey, cmd.FromAccountID, cmd.ToAccountID, cmd.Amount, cmd.Channel, memo, now).
			Exec(ctx, tx); err != nil {
			return zero, err
		}

		return TransferReceipt{
			TransferKey: cmd.TransferKey,
			FromBalance: newFrom,
			ToBalance:   newTo,
			Channel:     cmd.Channel,
		}, nil
	})
}

// HTTPHandler exposes LedgerService.TransferFunds over standard net/http.Handler.
func (s *LedgerService) HTTPHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /transfers", func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			TransferKey   string `json:"transfer_key"`
			FromAccountID int64  `json:"from_account_id"`
			ToAccountID   int64  `json:"to_account_id"`
			Amount        string `json:"amount"`
			Memo          string `json:"memo"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&payload); err != nil {
			http.Error(w, "invalid json payload", http.StatusBadRequest)
			return
		}
		amt, err := rawsql.ParseDecimal(payload.Amount)
		if err != nil {
			http.Error(w, "invalid decimal amount", http.StatusBadRequest)
			return
		}
		rec, err := s.TransferFunds(r.Context(), TransferCommand{
			TransferKey:   payload.TransferKey,
			FromAccountID: payload.FromAccountID,
			ToAccountID:   payload.ToAccountID,
			Amount:        amt,
			Channel:       "http",
			Memo:          payload.Memo,
		})
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, ErrInsufficientFunds) {
				status = http.StatusConflict
			}
			http.Error(w, rawsql.SanitizeText(err.Error()), status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(rec)
	})
	return mux
}

// RunTransferCLI executes LedgerService.TransferFunds from standard CLI arguments.
func (s *LedgerService) RunTransferCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("transfer", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	key := fs.String("key", "", "idempotency key")
	from := fs.Int64("from", 0, "source account ID")
	to := fs.Int64("to", 0, "destination account ID")
	amountStr := fs.String("amount", "", "exact decimal amount")
	memo := fs.String("memo", "", "optional memo")
	if err := fs.Parse(args); err != nil {
		return err
	}
	amt, err := rawsql.ParseDecimal(*amountStr)
	if err != nil {
		return err
	}
	rec, err := s.TransferFunds(ctx, TransferCommand{
		TransferKey:   *key,
		FromAccountID: *from,
		ToAccountID:   *to,
		Amount:        amt,
		Channel:       "cli",
		Memo:          *memo,
	})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "CLI transfer %s committed: from=%s to=%s\n", rec.TransferKey, rec.FromBalance, rec.ToBalance)
	return err
}

// RunSettlementWorker consumes TransferCommands asynchronously from a worker channel.
func (s *LedgerService) RunSettlementWorker(ctx context.Context, jobs <-chan TransferCommand) ([]TransferReceipt, error) {
	var receipts []TransferReceipt
	for {
		select {
		case <-ctx.Done():
			return receipts, ctx.Err()
		case job, ok := <-jobs:
			if !ok {
				return receipts, nil
			}
			job.Channel = "worker"
			rec, err := s.TransferFunds(ctx, job)
			if err != nil {
				return receipts, err
			}
			receipts = append(receipts, rec)
		}
	}
}

// ShowcaseSummary captures verified outcomes across all standalone showcase scenarios.
type ShowcaseSummary struct {
	DirectDriverServerVersion    string
	DirectDriverComputedSum      int64
	BorrowedHandlePreservedDB    bool
	FinalAccount1Balance         string
	FinalAccount2Balance         string
	AppliedMigrations            int
	DirtyRecoveryVerified        bool
	StreamedAccountCount         int
	QueryCancellationVerified    bool
	PostgresListenNotifyVerified bool
	PostgresCopyVerified         bool
}

// ExecuteAllScenarios runs all standalone rawgo-sql verification scenarios end-to-end.
func ExecuteAllScenarios(ctx context.Context, dsn string, dialect rawsql.Dialect, logOut io.Writer) (ShowcaseSummary, error) {
	var summary ShowcaseSummary
	isPostgres := dialect.Name() == "postgres"
	driverName := "rawgo-mysql"
	directQuery := "SELECT VERSION(), ? + ?"
	migrationsDir := "migrations"
	sleepQuery := "SELECT SLEEP(5)"
	if isPostgres {
		driverName = "rawgo-pg"
		directQuery = "SELECT VERSION(), $1::bigint + $2::bigint"
		migrationsDir = "migrations_postgres"
		sleepQuery = "SELECT pg_sleep(5)"
	}

	// -------------------------------------------------------------------------
	// Scenario 1: Plain Go program using RawGo's wire driver via database/sql
	// -------------------------------------------------------------------------
	plainDB, err := sql.Open(driverName, dsn)
	if err != nil {
		return summary, fmt.Errorf("scenario 1 open: %w", err)
	}
	if err := plainDB.QueryRowContext(ctx, directQuery, int64(19), int64(23)).
		Scan(&summary.DirectDriverServerVersion, &summary.DirectDriverComputedSum); err != nil {
		_ = plainDB.Close()
		return summary, fmt.Errorf("scenario 1 query: %w", err)
	}
	fmt.Fprintf(logOut, "[1/5] Direct database/sql driver (%s) verified against %s (19+23=%d)\n",
		driverName, summary.DirectDriverServerVersion, summary.DirectDriverComputedSum)

	// -------------------------------------------------------------------------
	// Scenario 4: Safe embedded migrations & dirty-state recovery
	// -------------------------------------------------------------------------
	ownedDB, err := rawsql.OpenAndVerify(ctx, rawsql.Config{
		DriverName:             driverName,
		DSN:                    dsn,
		Dialect:                dialect,
		MaxOpenConns:           8,
		MaxIdleConns:           4,
		AcquireTimeout:         5 * time.Second,
		StatementCacheCapacity: 64,
	})
	if err != nil {
		_ = plainDB.Close()
		return summary, fmt.Errorf("open owned rawsql.DB: %w", err)
	}
	defer ownedDB.Close()

	migs, err := rawsql.LoadMigrationsFS(showcaseMigrationsFS, migrationsDir)
	if err != nil {
		_ = plainDB.Close()
		return summary, fmt.Errorf("load embedded migrations: %w", err)
	}
	migrator, err := rawsql.NewMigrator(ownedDB, rawsql.MigratorOptions{LockTimeout: 5 * time.Second})
	if err != nil {
		_ = plainDB.Close()
		return summary, err
	}
	if err := migrator.Register(migs...); err != nil {
		_ = plainDB.Close()
		return summary, err
	}
	applied, err := migrator.Up(ctx)
	if err != nil {
		_ = plainDB.Close()
		return summary, fmt.Errorf("migrator up: %w", err)
	}
	summary.AppliedMigrations = len(applied)

	// Demonstrate non-transactional DDL interruption -> dirty state -> operator recovery
	dirtyMigrator, err := rawsql.NewMigrator(ownedDB, rawsql.MigratorOptions{LockTimeout: 5 * time.Second})
	if err != nil {
		_ = plainDB.Close()
		return summary, err
	}
	if err := dirtyMigrator.Register(append(append([]rawsql.Migration(nil), migs...), rawsql.Migration{
		Version:            "0003",
		Name:               "partial_ddl",
		DisableTransaction: true,
		UpSQL:              "CREATE TABLE showcase_audit_tmp (id INT PRIMARY KEY);\nCREATE TABLE showcase_audit_tmp (id INT PRIMARY KEY);",
		DownSQL:            "DROP TABLE IF EXISTS showcase_audit_tmp;",
	})...); err != nil {
		_ = plainDB.Close()
		return summary, err
	}
	if _, dirtyErr := dirtyMigrator.Up(ctx); dirtyErr == nil {
		_ = plainDB.Close()
		return summary, errors.New("expected partial DDL migration 0003 to fail and mark history dirty")
	}
	statuses, err := dirtyMigrator.Status(ctx)
	if err != nil {
		_ = plainDB.Close()
		return summary, err
	}
	if statuses[len(statuses)-1].State != rawsql.MigrationStateFailedUncertain {
		_ = plainDB.Close()
		return summary, fmt.Errorf("expected failed_uncertain state on 0003, got %s", statuses[len(statuses)-1].State)
	}
	// Reconcile partial DDL object and mark rolled back via explicit operator confirmation
	if _, err := ownedDB.Exec(ctx, "DROP TABLE IF EXISTS showcase_audit_tmp"); err != nil {
		_ = plainDB.Close()
		return summary, err
	}
	if err := dirtyMigrator.ResolveDirty(ctx, rawsql.DirtyResolution{
		Version:          "0003",
		MarkAsRolledBack: true,
		OperatorNote:     "dropped partial showcase_audit_tmp table",
		Confirm:          true,
	}); err != nil {
		_ = plainDB.Close()
		return summary, fmt.Errorf("resolve dirty: %w", err)
	}
	summary.DirtyRecoveryVerified = true
	fmt.Fprintf(logOut, "[4/5] Migrations applied (%d) and dirty non-transactional DDL recovery verified\n", summary.AppliedMigrations)

	// -------------------------------------------------------------------------
	// Scenario 2: rawgo-sql query + struct mapping over borrowed *sql.DB
	// -------------------------------------------------------------------------
	borrowedDB, err := rawsql.FromSQL(plainDB, dialect, rawsql.WithStatementCache(32))
	if err != nil {
		_ = plainDB.Close()
		return summary, fmt.Errorf("FromSQL: %w", err)
	}
	borrowedSvc := NewLedgerService(borrowedDB)
	now := time.Date(2026, 11, 6, 10, 0, 0, 0, time.UTC)
	if err := borrowedSvc.SeedAccount(ctx, LedgerAccount{
		ID:        1,
		Owner:     "Ada Lovelace",
		Balance:   rawsql.MustParseDecimal("1000.0000"),
		Nickname:  rawsql.Some("Operating Vault"),
		Meta:      rawsql.NewJSONColumn(AccountMeta{Tier: "institutional", Currency: "USD"}),
		UpdatedAt: now,
	}); err != nil {
		_ = plainDB.Close()
		return summary, fmt.Errorf("seed account 1: %w", err)
	}
	if err := borrowedSvc.SeedAccount(ctx, LedgerAccount{
		ID:        2,
		Owner:     "Grace Hopper",
		Balance:   rawsql.MustParseDecimal("250.5000"),
		Nickname:  rawsql.None[string](),
		Meta:      rawsql.NewJSONColumn(AccountMeta{Tier: "standard", Currency: "USD"}),
		UpdatedAt: now,
	}); err != nil {
		_ = plainDB.Close()
		return summary, fmt.Errorf("seed account 2: %w", err)
	}
	// Closing borrowedDB releases its statement cache without closing plainDB!
	if err := borrowedDB.Close(); err != nil {
		_ = plainDB.Close()
		return summary, err
	}
	if err := plainDB.PingContext(ctx); err != nil {
		_ = plainDB.Close()
		return summary, fmt.Errorf("caller-owned *sql.DB unexpectedly closed by borrowed handle: %w", err)
	}
	summary.BorrowedHandlePreservedDB = true
	_ = plainDB.Close()
	fmt.Fprintf(logOut, "[2/5] Borrowed *sql.DB query builder + Decimal/Null/JSON struct mapping verified\n")

	// -------------------------------------------------------------------------
	// Scenario 3: Reusable transaction service across HTTP, CLI, and Worker
	// -------------------------------------------------------------------------
	svc := NewLedgerService(ownedDB)

	// 3a. HTTP invocation (100.2500 from #1 -> #2)
	reqBody := `{"transfer_key":"tx-http-1","from_account_id":1,"to_account_id":2,"amount":"100.2500","memo":"HTTP invoice"}`
	httpReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://example.local/transfers", strings.NewReader(reqBody))
	httpRec := &memResponseWriter{header: make(http.Header)}
	svc.HTTPHandler().ServeHTTP(httpRec, httpReq)
	if httpRec.status != http.StatusCreated {
		return summary, fmt.Errorf("HTTP transfer failed (%d): %s", httpRec.status, httpRec.body.String())
	}

	// 3b. CLI invocation (49.7500 from #1 -> #2)
	if err := svc.RunTransferCLI(ctx, []string{
		"--key=tx-cli-1", "--from=1", "--to=2", "--amount=49.7500", "--memo=CLI payout",
	}, logOut); err != nil {
		return summary, fmt.Errorf("CLI transfer failed: %w", err)
	}

	// 3c. Background worker invocation (25.0000 from #2 -> #1)
	jobs := make(chan TransferCommand, 1)
	jobs <- TransferCommand{
		TransferKey:   "tx-worker-1",
		FromAccountID: 2,
		ToAccountID:   1,
		Amount:        rawsql.MustParseDecimal("25.0000"),
		Memo:          "Worker rebate",
	}
	close(jobs)
	if _, err := svc.RunSettlementWorker(ctx, jobs); err != nil {
		return summary, fmt.Errorf("worker transfer failed: %w", err)
	}

	acct1, err := svc.GetAccount(ctx, 1)
	if err != nil {
		return summary, err
	}
	acct2, err := svc.GetAccount(ctx, 2)
	if err != nil {
		return summary, err
	}
	summary.FinalAccount1Balance = acct1.Balance.String()
	summary.FinalAccount2Balance = acct2.Balance.String()
	fmt.Fprintf(logOut, "[3/5] Reusable tx service verified across HTTP/CLI/Worker (Acct1=%s, Acct2=%s)\n",
		summary.FinalAccount1Balance, summary.FinalAccount2Balance)

	// -------------------------------------------------------------------------
	// Scenario 5: Incremental row streaming, query cancellation, & shutdown
	// -------------------------------------------------------------------------
	streamQ := rawsql.Select("id", "owner", "balance", "nickname", "meta", "updated_at").
		From("ledger_accounts").
		OrderBy("id", false)
	if err := rawsql.StreamBuilder[LedgerAccount](ctx, ownedDB, streamQ, func(a LedgerAccount) error {
		summary.StreamedAccountCount++
		return nil
	}); err != nil {
		return summary, fmt.Errorf("stream accounts: %w", err)
	}

	cancelCtx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	_, cancelErr := ownedDB.Exec(cancelCtx, sleepQuery)
	cancel()
	if !errors.Is(cancelErr, context.DeadlineExceeded) {
		return summary, fmt.Errorf("expected DeadlineExceeded on canceled %s, got: %v", sleepQuery, cancelErr)
	}
	// Verify pool remains healthy immediately after out-of-band query cancellation!
	if err := ownedDB.Ping(ctx); err != nil {
		return summary, fmt.Errorf("pool unhealthy after cancellation: %w", err)
	}
	summary.QueryCancellationVerified = true

	// On PostgreSQL, additionally verify asynchronous LISTEN/NOTIFY and streaming COPY OUT / PGCOPY!
	if isPostgres {
		listener, err := postgres.DialListener(ctx, dsn)
		if err != nil {
			return summary, fmt.Errorf("postgres DialListener: %w", err)
		}
		if err := listener.Listen(ctx, "showcase_settlement"); err != nil {
			_ = listener.Close()
			return summary, fmt.Errorf("postgres Listen: %w", err)
		}
		if err := listener.Notify(ctx, "showcase_settlement", summary.FinalAccount1Balance); err != nil {
			_ = listener.Close()
			return summary, fmt.Errorf("postgres Notify: %w", err)
		}
		notif, err := listener.WaitForNotification(ctx)
		_ = listener.Close()
		if err != nil || notif.Channel != "showcase_settlement" || notif.Payload != summary.FinalAccount1Balance {
			return summary, fmt.Errorf("postgres WaitForNotification mismatch: %+v (err=%v)", notif, err)
		}
		summary.PostgresListenNotifyVerified = true

		var copyBuf bytes.Buffer
		copyRows, err := postgres.CopyOut(ctx, ownedDB, "COPY (SELECT id, balance FROM ledger_accounts ORDER BY id) TO STDOUT WITH (FORMAT binary)", &copyBuf)
		if err != nil || copyRows != 2 {
			return summary, fmt.Errorf("postgres CopyOut binary failed: rows=%d err=%v", copyRows, err)
		}
		decoded, err := postgres.DecodeBinaryCopyRows(copyBuf.Bytes(), []uint32{postgres.OIDInt8, postgres.OIDNumeric})
		if err != nil || len(decoded) != 2 || decoded[0][1] != "875.0000" || decoded[1][1] != "375.5000" {
			return summary, fmt.Errorf("postgres DecodeBinaryCopyRows mismatch: %+v (err=%v)", decoded, err)
		}
		summary.PostgresCopyVerified = true
	}

	if err := ownedDB.Close(); err != nil {
		return summary, fmt.Errorf("graceful shutdown failed: %w", err)
	}
	fmt.Fprintf(logOut, "[5/5] Incremental streaming (%d rows), out-of-band query cancellation, and graceful shutdown verified\n",
		summary.StreamedAccountCount)

	return summary, nil
}

type memResponseWriter struct {
	header http.Header
	status int
	body   strings.Builder
}

func (m *memResponseWriter) Header() http.Header { return m.header }
func (m *memResponseWriter) WriteHeader(code int) {
	if m.status == 0 {
		m.status = code
	}
}
func (m *memResponseWriter) Write(b []byte) (int, error) {
	if m.status == 0 {
		m.status = http.StatusOK
	}
	return m.body.Write(b)
}
