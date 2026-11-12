package main

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"time"

	"rawgo.local/mvc/core"
	aipack "rawgo.local/mvc/packs/ai"
	datapack "rawgo.local/mvc/packs/data"
	"rawgo.local/primitives/config"
	"rawgo.local/primitives/mcp"
)

func runDemo() (int, string, error) {
	tmpDir, err := os.MkdirTemp("", "rawgo-core-showcase-*")
	if err != nil {
		return 0, "", err
	}
	defer os.RemoveAll(tmpDir)

	cfg := config.New()
	cfg.Set("APP_NAME", "CoreShowcase")
	cfg.Set("APP_SECRET", "rawgo-core-showcase-secret-key-2026")
	cfg.Set("DATA_DIR", tmpDir)

	dp := datapack.New()
	ap := aipack.New()

	app, err := core.New(core.Options{
		Config:     cfg,
		Extensions: []core.Extension{dp, ap},
	})
	if err != nil {
		return 0, "", err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := app.Start(ctx); err != nil {
		return 0, "", err
	}
	defer func() { _ = app.Shutdown(ctx) }()

	if _, err := dp.SQLiteDB.ExecContext(ctx, `CREATE TABLE notes (id INTEGER PRIMARY KEY AUTOINCREMENT, title TEXT NOT NULL)`); err != nil {
		return 0, "", err
	}
	if _, err := dp.SQLiteDB.ExecContext(ctx, `INSERT INTO notes (title) VALUES (?)`, "Lean Core + Pure-Go SQLite + MCP"); err != nil {
		return 0, "", err
	}

	app.RegisterOperation("notes.latest", func(opCtx context.Context, _ *core.App, _ map[string]any) (any, error) {
		var title string
		if qerr := dp.SQLiteDB.QueryRowContext(opCtx, `SELECT title FROM notes ORDER BY id DESC LIMIT 1`).Scan(&title); qerr != nil {
			return nil, qerr
		}
		return map[string]any{"title": title}, nil
	})

	srv := httptest.NewServer(app.Handler())
	defer srv.Close()

	mcpCli, err := mcp.DialHTTP(ctx, srv.URL+"/_mcp", mcp.HTTPClientConfig{})
	if err != nil {
		return 0, "", err
	}
	defer mcpCli.Close()

	res, err := mcpCli.CallTool(ctx, "core.execute_operation", map[string]any{
		"operation": "notes.latest",
	})
	if err != nil || len(res.Content) == 0 {
		return 0, "", fmt.Errorf("MCP CallTool failed: %w", err)
	}
	txt, _ := res.Content[0].(mcp.TextContent)
	return len(app.ActivePrimitives()), txt.Text, nil
}

func main() {
	activeCount, mcpText, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("mvc-core-showcase active_primitives=%d mcp_result=%s\n", activeCount, mcpText)
}
