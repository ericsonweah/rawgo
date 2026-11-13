package rawsql_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/sql/mysql"
)

type benchAccountRow struct {
	ID      int64          `db:"id"`
	Email   string         `db:"email"`
	Region  string         `db:"region"`
	Balance rawsql.Decimal `db:"balance"`
}

func setupBenchmarkTable(b *testing.B, srv *disposableServer) (*sql.DB, *rawsql.DB) {
	b.Helper()
	ctx := context.Background()
	cfg := srv.defaultAppConfig("rawgo_test")
	// Use Unix socket for reproducible low-jitter local wire measurement AND compare identical driver across layers!
	cfg.Network = "unix"
	cfg.Addr = srv.socketPath
	cfg.User = "native_u"
	cfg.Password = "NativePass#2026"
	cfg.TLSMode = mysql.TLSModeDisable

	conn, err := mysql.NewConnector(cfg)
	if err != nil {
		b.Fatalf("NewConnector: %v", err)
	}
	stdDB := sql.OpenDB(conn)
	stdDB.SetMaxOpenConns(16)
	stdDB.SetMaxIdleConns(16)

	rDB, err := rawsql.FromSQL(stdDB, srv.dialect, rawsql.WithStatementCache(64))
	if err != nil {
		b.Fatalf("FromSQL: %v", err)
	}
	b.Cleanup(func() {
		_ = rDB.Close()
		_ = stdDB.Close()
	})

	_, _ = stdDB.ExecContext(ctx, "DROP TABLE IF EXISTS bench_accounts")
	_, err = stdDB.ExecContext(ctx, `CREATE TABLE bench_accounts (
		id BIGINT NOT NULL PRIMARY KEY,
		email VARCHAR(128) NOT NULL,
		region VARCHAR(32) NOT NULL,
		balance DECIMAL(14, 2) NOT NULL,
		INDEX idx_region (region)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	if err != nil {
		b.Fatalf("CREATE TABLE bench_accounts: %v", err)
	}

	ins := rawsql.InsertInto("bench_accounts").Columns("id", "email", "region", "balance")
	for i := 1; i <= 100; i++ {
		region := "us-east"
		if i%2 == 0 {
			region = "eu-central"
		}
		ins = ins.Values(int64(i), fmt.Sprintf("user%03d@example.org", i), region, rawsql.MustParseDecimal("1250.75"))
	}
	if _, err := ins.ExecBatch(ctx, rDB, 100); err != nil {
		b.Fatalf("seed bench_accounts: %v", err)
	}
	return stdDB, rDB
}

func BenchmarkMySQL84Layers(b *testing.B) {
	srv := startDisposableMySQL84(b)
	b.Logf("Server: Oracle MySQL %s (darwin/amd64, unix socket, same rawgo-mysql driver)", srv.version)
	runLayerBenchmarks(b, srv)
}

func BenchmarkMariaDB12Layers(b *testing.B) {
	srv := startDisposableMariaDB12(b)
	b.Logf("Server: MariaDB %s (darwin/amd64, unix socket, same rawgo-mysql driver)", srv.version)
	runLayerBenchmarks(b, srv)
}

func runLayerBenchmarks(b *testing.B, srv *disposableServer) {
	ctx := context.Background()
	stdDB, rDB := setupBenchmarkTable(b, srv)

	b.Run("DirectStdlibSQL_PreparedSingleRow", func(b *testing.B) {
		stmt, err := stdDB.PrepareContext(ctx, "SELECT id, email, region, balance FROM bench_accounts WHERE id = ?")
		if err != nil {
			b.Fatalf("Prepare: %v", err)
		}
		defer stmt.Close()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			var id int64
			var email, region string
			var bal rawsql.Decimal
			if err := stmt.QueryRowContext(ctx, int64((i%100)+1)).Scan(&id, &email, &region, &bal); err != nil {
				b.Fatalf("Scan: %v", err)
			}
		}
	})

	b.Run("RawSQL_SelectOne_CachedStmtAndMapper", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			row, err := rawsql.SelectOne[benchAccountRow](ctx, rDB,
				"SELECT id, email, region, balance FROM bench_accounts WHERE id = ?", int64((i%100)+1))
			if err != nil || row.ID == 0 {
				b.Fatalf("SelectOne: %v", err)
			}
		}
	})

	b.Run("RawSQL_BuilderAndMapper_SingleRow", func(b *testing.B) {
		base := rawsql.Select("id", "email", "region", "balance").From("bench_accounts")
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			row, err := rawsql.One[benchAccountRow](ctx, rDB, base.WhereEq("id", int64((i%100)+1)))
			if err != nil || row.ID == 0 {
				b.Fatalf("One: %v", err)
			}
		}
	})

	b.Run("DirectStdlibSQL_Prepared50Rows", func(b *testing.B) {
		stmt, err := stdDB.PrepareContext(ctx, "SELECT id, email, region, balance FROM bench_accounts WHERE region = ? LIMIT 50")
		if err != nil {
			b.Fatalf("Prepare: %v", err)
		}
		defer stmt.Close()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			rows, err := stmt.QueryContext(ctx, "us-east")
			if err != nil {
				b.Fatalf("Query: %v", err)
			}
			out := make([]benchAccountRow, 0, 50)
			for rows.Next() {
				var item benchAccountRow
				if err := rows.Scan(&item.ID, &item.Email, &item.Region, &item.Balance); err != nil {
					rows.Close()
					b.Fatalf("Scan: %v", err)
				}
				out = append(out, item)
			}
			if err := rows.Close(); err != nil {
				b.Fatalf("Close: %v", err)
			}
			if len(out) != 50 {
				b.Fatalf("len=%d", len(out))
			}
		}
	})

	b.Run("RawSQL_BuilderAndMapper_50Rows", func(b *testing.B) {
		q := rawsql.Select("id", "email", "region", "balance").From("bench_accounts").WhereEq("region", "us-east").Limit(50)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			out, err := rawsql.All[benchAccountRow](ctx, rDB, q)
			if err != nil || len(out) != 50 {
				b.Fatalf("All: %d / %v", len(out), err)
			}
		}
	})

	b.Run("RawSQL_Concurrent8_CachedSelectOne", func(b *testing.B) {
		b.SetParallelism(8)
		b.ReportAllocs()
		b.ResetTimer()
		b.RunParallel(func(pb *testing.PB) {
			k := int64(1)
			for pb.Next() {
				row, err := rawsql.SelectOne[benchAccountRow](ctx, rDB,
					"SELECT id, email, region, balance FROM bench_accounts WHERE id = ?", (k%100)+1)
				if err != nil || row.ID == 0 {
					b.Fatalf("Parallel SelectOne: %v", err)
				}
				k++
			}
		})
	})
}
