package rawsql_test

import (
	"strings"
	"testing"

	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/sql/mysql"
	"github.com/ericsonweah/rawgo/primitives/sql/postgres"
)

func FuzzRebind(f *testing.F) {
	seeds := []string{
		"SELECT * FROM users WHERE id = ? AND email = ?",
		"SELECT '?' AS lit, \"col?1\", `tbl?2` FROM items WHERE meta ?? 'k' AND x = ?",
		"SELECT $tag$? body ?$tag$, /* ? comment */ a FROM t WHERE b = ? -- ? line\n AND c = ?",
		"'unterminated ? quote",
		"/* unterminated ? block",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, query string) {
		pgOut, pgCount := rawsql.Rebind(rawsql.Postgres, query)
		myOut, myCount := rawsql.Rebind(rawsql.MySQL, query)
		// When neither dollar-quotes ($), backticks (`), `#` comments, nor backslash escapes (\) are present,
		// Postgres and MySQL lexical placeholder counts must agree identically.
		if !strings.ContainsAny(query, "$`#\\") && pgCount != myCount {
			t.Fatalf("placeholder count mismatch between Postgres (%d) and MySQL (%d) for %q", pgCount, myCount, query)
		}
		if pgCount == 0 && !strings.Contains(query, "??") && pgOut != query {
			t.Fatalf("Rebind mutated zero-placeholder query %q -> %q", query, pgOut)
		}
		_ = myOut
	})
}

func FuzzSplitStatements(f *testing.F) {
	seeds := []string{
		"CREATE TABLE t (id INT); INSERT INTO t VALUES (1);",
		"DELIMITER $$\nCREATE TRIGGER tr BEFORE INSERT ON t FOR EACH ROW BEGIN SET NEW.id = 1; END$$\nDELIMITER ;\nSELECT 1;",
		"CREATE FUNCTION fn() RETURNS void AS $$ BEGIN PERFORM 1; END; $$ LANGUAGE plpgsql; SELECT 2;",
		"SELECT 'a;b''c'; -- comment ;\n /* block ; */ SELECT 3;",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, script string) {
		_, _ = rawsql.SplitStatements(rawsql.MySQL, script)
		_, _ = rawsql.SplitStatements(rawsql.Postgres, script)
	})
}

func FuzzParseDecimal(f *testing.F) {
	for _, s := range []string{"0", "-0.00", "12345.67890", "+99999999999999999999999999999.999999999999", "1e5", "e0", "+e1", "-e1", "1e", "1e+", "abc", "."} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, input string) {
		d, err := rawsql.ParseDecimal(input)
		if err != nil {
			return
		}
		rt, err := rawsql.ParseDecimal(d.String())
		if err != nil {
			t.Fatalf("round-trip ParseDecimal(%q) failed: %v", d.String(), err)
		}
		if d.Cmp(rt) != 0 {
			t.Fatalf("Cmp mismatch: %s vs %s", d.String(), rt.String())
		}
	})
}

func FuzzRedactDSN(f *testing.F) {
	for _, s := range []string{
		"mysql://user:secret@127.0.0.1:3306/db",
		"postgres://u:p@localhost:5432/db?sslmode=disable",
		"admin:pw123@tcp(localhost:3306)/app",
		"host=localhost user=u password=secret dbname=d",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, dsn string) {
		_ = rawsql.RedactDSN(dsn)
		_, _ = mysql.ParseDSN(dsn)
		_, _ = postgres.ParseDSN(dsn)
	})
}
