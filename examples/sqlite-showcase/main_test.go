package main

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

func TestRunShowcaseEndToEnd(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "showcase.sqlite")

	summary, err := RunShowcase(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}

	if summary.EngineVersion != sqlite.Version {
		t.Fatalf("EngineVersion = %q, want linked engine %q", summary.EngineVersion, sqlite.Version)
	}
	if summary.JournalMode != "wal" {
		t.Fatalf("JournalMode = %q, want %q", summary.JournalMode, "wal")
	}
	if !summary.IntegrityOK || !summary.ArchiveIntegrityOK {
		t.Fatalf("expected IntegrityOK=true and ArchiveIntegrityOK=true, got %v / %v", summary.IntegrityOK, summary.ArchiveIntegrityOK)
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

	// Verify v0.3.0–v0.4.0 triggers, views, FTS5 + R-Tree virtual tables, WITHOUT ROWID, JSON TVFs, and ATTACH archival metrics.
	if summary.TriggerCount != 4 {
		t.Fatalf("TriggerCount = %d, want 4", summary.TriggerCount)
	}
	if summary.ViewCount != 1 {
		t.Fatalf("ViewCount = %d, want 1", summary.ViewCount)
	}
	if summary.VirtualTableCount != 2 {
		t.Fatalf("VirtualTableCount = %d, want 2 (catalog_fts + warehouse_bounds)", summary.VirtualTableCount)
	}
	if summary.WithoutRowIDTableCount != 1 {
		t.Fatalf("WithoutRowIDTableCount = %d, want 1", summary.WithoutRowIDTableCount)
	}
	if summary.SpatialMatchedHub != "SFO" || summary.PolicyTier != "flagship-24x7" || summary.PolicyScopeTags != `["autonomous","cold-chain","rtree"]` || summary.PolicyJSONTreeNodes < 7 {
		t.Fatalf("unexpected v0.4.0 spatial+WITHOUT ROWID+JSON result: hub=%q tier=%q scopes=%s treeNodes=%d",
			summary.SpatialMatchedHub, summary.PolicyTier, summary.PolicyScopeTags, summary.PolicyJSONTreeNodes)
	}
	// 2 BOS inserts + 1 RAWGO-MOD-01 insert + 2 RAWGO-MOD-01 upsert updates = 5 trigger audit events!
	if summary.AuditEventCount != 5 {
		t.Fatalf("AuditEventCount = %d, want 5", summary.AuditEventCount)
	}
	if !summary.TriggerRejectedNegative {
		t.Fatalf("expected BEFORE INSERT trigger guard to reject negative stock")
	}
	if summary.FTSTopSKU != "RAWGO-MOD-01" && summary.FTSTopSKU != "RAWGO-TELEM-04" {
		t.Fatalf("unexpected FTSTopSKU = %q", summary.FTSTopSKU)
	}
	if !strings.Contains(summary.FTSHighlightedTitle, "<b>Autonomous</b>") {
		t.Fatalf("FTSHighlightedTitle = %q, expected <b>Autonomous</b>", summary.FTSHighlightedTitle)
	}
	if !strings.Contains(summary.FTSSnippet, "<mark>") {
		t.Fatalf("FTSSnippet = %q, expected <mark> tags", summary.FTSSnippet)
	}
	// Orders with amount_cents >= 21000: i%25 in {20, 21, 22, 23, 24} -> 5 per 25 orders * 42 cycles = 210 orders!
	if summary.ArchivedHighValueOrders != 210 {
		t.Fatalf("ArchivedHighValueOrders = %d, want 210", summary.ArchivedHighValueOrders)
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
			t.Fatalf("system sqlite3 check on primary DB failed: %v (%s)", err, string(out))
		}
		if got := strings.TrimSpace(string(out)); got != "ok\n105" {
			t.Fatalf("system sqlite3 primary output = %q, want %q", got, "ok\n105")
		}

		archOut, err := exec.Command(sqliteBin, summary.ArchivePath, "PRAGMA integrity_check; SELECT COUNT(*) FROM high_value_orders;").CombinedOutput()
		if err != nil {
			t.Fatalf("system sqlite3 check on attached archive DB failed: %v (%s)", err, string(archOut))
		}
		if got := strings.TrimSpace(string(archOut)); got != "ok\n210" {
			t.Fatalf("system sqlite3 archive output = %q, want %q", got, "ok\n210")
		}
	}
}
