package main

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunShowcaseEndToEnd(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "showcase.sqlite")

	summary, err := RunShowcase(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}

	if !summary.IntegrityOK {
		t.Fatalf("expected IntegrityOK=true")
	}
	if summary.PageSize != 4096 {
		t.Fatalf("PageSize = %d, want 4096", summary.PageSize)
	}
	if summary.UserVersion != 2026 {
		t.Fatalf("UserVersion = %d, want 2026", summary.UserVersion)
	}
	if summary.TotalOrders != 1050 {
		t.Fatalf("TotalOrders = %d, want 1050", summary.TotalOrders)
	}
	if summary.TableInteriorPages == 0 || summary.TableLeafPages < 2 {
		t.Fatalf("expected multi-page Table B-Tree (interior>0, leaf>=2), got interior=%d leaf=%d",
			summary.TableInteriorPages, summary.TableLeafPages)
	}
	if summary.IndexInteriorPages == 0 || summary.IndexLeafPages < 2 {
		t.Fatalf("expected multi-page Index B-Tree (interior>0, leaf>=2), got interior=%d leaf=%d",
			summary.IndexInteriorPages, summary.IndexLeafPages)
	}

	if len(summary.WarehouseSummaries) != 3 {
		t.Fatalf("expected 3 warehouse summary rows, got %d", len(summary.WarehouseSummaries))
	}
	// SFO gets 2/3 of 1050 = 700 orders, NYC gets 350 orders, DEN gets 0 orders (rolled back savepoint!).
	if summary.WarehouseSummaries[0].Code != "SFO" || summary.WarehouseSummaries[0].OrderCount != 700 {
		t.Fatalf("unexpected SFO summary: %+v", summary.WarehouseSummaries[0])
	}
	if summary.WarehouseSummaries[1].Code != "NYC" || summary.WarehouseSummaries[1].OrderCount != 350 {
		t.Fatalf("unexpected NYC summary: %+v", summary.WarehouseSummaries[1])
	}
	if summary.WarehouseSummaries[2].Code != "DEN" || summary.WarehouseSummaries[2].OrderCount != 0 || summary.WarehouseSummaries[2].MaxOrderRef.Valid {
		t.Fatalf("unexpected DEN summary: %+v", summary.WarehouseSummaries[2])
	}

	if sqliteBin, err := exec.LookPath("sqlite3"); err == nil {
		out, err := exec.Command(sqliteBin, dbPath, "PRAGMA integrity_check; SELECT stock FROM inventory WHERE sku = 'RAWGO-MOD-01';").CombinedOutput()
		if err != nil {
			t.Fatalf("system sqlite3 check failed: %v (%s)", err, string(out))
		}
		if got := strings.TrimSpace(string(out)); got != "ok\n105" {
			t.Fatalf("system sqlite3 output = %q, want %q", got, "ok\n105")
		}
	}
}
