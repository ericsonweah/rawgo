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

	if summary.EngineVersion != "v0.2.0" {
		t.Fatalf("EngineVersion = %q, want %q", summary.EngineVersion, "v0.2.0")
	}
	if summary.JournalMode != "wal" {
		t.Fatalf("JournalMode = %q, want %q", summary.JournalMode, "wal")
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
	if summary.WALSnapshotOrderCount != 0 {
		t.Fatalf("WALSnapshotOrderCount = %d, want 0 (pre-commit snapshot isolation)", summary.WALSnapshotOrderCount)
	}
	if summary.CascadedDeletedSKUs != 2 {
		t.Fatalf("CascadedDeletedSKUs = %d, want 2 (ON DELETE CASCADE)", summary.CascadedDeletedSKUs)
	}
	if summary.MaxHierarchyDepth != 3 || summary.DeepestRegionPath != "GLOBAL -> AMERICAS -> US-WEST -> SFO-HUB" {
		t.Fatalf("unexpected recursive hierarchy result: depth=%d path=%q", summary.MaxHierarchyDepth, summary.DeepestRegionPath)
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
	// SFO gets 2/3 of 1050 = 700 orders (rank 1), NYC gets 350 orders (rank 2), DEN gets 0 orders (rank 3).
	sfo := summary.WarehouseSummaries[0]
	nyc := summary.WarehouseSummaries[1]
	den := summary.WarehouseSummaries[2]
	if sfo.Code != "SFO" || sfo.Tier != "flagship" || sfo.OrderCount != 700 || sfo.DenseRank != 1 || sfo.RunningNetworkCents != sfo.TotalCents {
		t.Fatalf("unexpected SFO summary: %+v", sfo)
	}
	if nyc.Code != "NYC" || nyc.Tier != "flagship" || nyc.OrderCount != 350 || nyc.DenseRank != 2 || nyc.RunningNetworkCents != sfo.TotalCents+nyc.TotalCents {
		t.Fatalf("unexpected NYC summary: %+v", nyc)
	}
	if den.Code != "DEN" || den.Tier != "regional" || den.OrderCount != 0 || den.DenseRank != 3 || den.MaxOrderRef.Valid || den.RunningNetworkCents != sfo.TotalCents+nyc.TotalCents {
		t.Fatalf("unexpected DEN summary: %+v", den)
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
