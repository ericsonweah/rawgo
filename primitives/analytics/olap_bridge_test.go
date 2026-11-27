package analytics

import "testing"

func TestExportActiveRowsAndTableNamesForOLAP(t *testing.T) {
	eng := NewEngine()
	_ = eng.Upsert("orders", map[string]any{"id": "o1", "amount": 150.0})
	_ = eng.Upsert("orders", map[string]any{"id": "o2", "amount": 250.0})
	_ = eng.Delete("orders", "o1")

	names := eng.TableNames()
	if len(names) != 1 || names[0] != "orders" {
		t.Fatalf("unexpected TableNames: %v", names)
	}
	rows, err := eng.ExportActiveRows("orders")
	if err != nil || len(rows) != 1 || rows[0]["id"] != "o2" {
		t.Fatalf("unexpected ExportActiveRows: rows=%+v err=%v", rows, err)
	}
}
