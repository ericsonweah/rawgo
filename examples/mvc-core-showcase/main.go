package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	obspack "github.com/ericsonweah/rawgo/mvc/packs/observability"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	protocolpack "github.com/ericsonweah/rawgo/mvc/packs/protocol"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/feature"
	"github.com/ericsonweah/rawgo/primitives/mcp"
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
	pp := protocolpack.New()
	op := opspack.New()
	obp := obspack.New()
	cp := commercepack.New()

	app, err := core.New(core.Options{
		Config:     cfg,
		Extensions: []core.Extension{dp, ap, pp, op, obp, cp},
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
	if _, err := dp.SQLiteDB.ExecContext(ctx, `INSERT INTO notes (title) VALUES (?)`, "Lean Core + 6 Domain Packs + Pure-Go SQLite + MCP"); err != nil {
		return 0, "", err
	}
	if err := op.Vault.PutSecret("app/stripe", map[string]string{"mode": "deterministic"}); err != nil {
		return 0, "", err
	}
	if err := cp.Features.Upsert(feature.Flag{Key: "pdf_invoices", Enabled: true, RolloutBasisPoints: 10000}); err != nil {
		return 0, "", err
	}
	pdfOut, err := cp.RenderInvoicePDF("INV-CORE-01", "en-US", "USD", []commercepack.InvoiceLine{
		{Description: "Core Domain Pack Suite", Quantity: 1, UnitMinor: 9900},
	})
	if err != nil || !bytes.HasPrefix(pdfOut.Bytes, []byte("%PDF-1.7")) {
		return 0, "", fmt.Errorf("RenderInvoicePDF failed: %v", err)
	}

	app.RegisterOperation("notes.latest", func(opCtx context.Context, _ *core.App, _ map[string]any) (any, error) {
		var title string
		if qerr := dp.SQLiteDB.QueryRowContext(opCtx, `SELECT title FROM notes ORDER BY id DESC LIMIT 1`).Scan(&title); qerr != nil {
			return nil, qerr
		}
		return map[string]any{"title": title, "invoice_pages": pdfOut.PageCount}, nil
	})

	srv := httptest.NewServer(obp.Middleware(app.Handler()))
	defer srv.Close()

	wafResp, err := http.Get(srv.URL + "/.env")
	if err != nil {
		return 0, "", err
	}
	wafResp.Body.Close()
	if wafResp.StatusCode != http.StatusForbidden {
		return 0, "", fmt.Errorf("expected WAF 403 on /.env, got %d", wafResp.StatusCode)
	}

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
