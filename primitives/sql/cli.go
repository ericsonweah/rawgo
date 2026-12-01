package rawsql

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"reflect"
	"time"
)

// RunTestSelfCheck verifies SQL query building, dialect rebinding, and lock-free struct plan mapping in-memory.
func RunTestSelfCheck(_ context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("rawgo-sql self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	start := time.Now()
	type sampleModel struct {
		ID    int64  `db:"id"`
		Email string `db:"email"`
	}
	plan, err := getStructMappingPlan(reflect.TypeFor[sampleModel]())
	if err != nil || plan == nil {
		if err == nil {
			err = fmt.Errorf("nil struct mapping plan")
		}
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(map[string]any{"ok": false, "primitive": "sql", "error": err.Error()})
		} else {
			fmt.Fprintf(stderr, "rawgo-sql error: %v\n", err)
		}
		return 1
	}
	q, qArgs, err := Select("id", "email").From("users").WhereEq("id", int64(7)).Build(Postgres)
	if err != nil || len(qArgs) != 1 || q == "" {
		if err == nil {
			err = fmt.Errorf("unexpected query build output %q", q)
		}
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(map[string]any{"ok": false, "primitive": "sql", "error": err.Error()})
		} else {
			fmt.Fprintf(stderr, "rawgo-sql error: %v\n", err)
		}
		return 1
	}
	report := map[string]any{
		"ok":           true,
		"primitive":    "sql",
		"rebound_sql":  q,
		"cached_plans": MapperCacheLen(),
		"duration_ms":  time.Since(start).Milliseconds(),
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(report)
	} else {
		fmt.Fprintf(stdout, "rawgo-sql self-test PASS (%dms)\n", report["duration_ms"])
	}
	return 0
}
