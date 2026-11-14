package formula

import (
	"errors"
	"math"
	"testing"
)

func TestReactiveFormulaDAGCylesAndFinancialFunctions(t *testing.T) {
	sheet := NewSheet()

	var observed []CellDelta
	sheet.Subscribe(func(deltas []CellDelta) {
		observed = append(observed, deltas...)
	})

	// Populate cashflows in A1:A4 (-1000 initial outlay, +400, +400, +500 inflows)
	_, _ = sheet.SetValue("A1", -1000)
	_, _ = sheet.SetValue("A2", 400)
	_, _ = sheet.SetValue("A3", 400)
	_, _ = sheet.SetValue("A4", 500)

	if _, err := sheet.SetFormula("B1", "=SUM(A2:A4)"); err != nil {
		t.Fatalf("SetFormula B1 failed: %v", err)
	}
	if _, err := sheet.SetFormula("B2", "=NPV(0.10, A2:A4) + A1"); err != nil {
		t.Fatalf("SetFormula B2 (NPV) failed: %v", err)
	}
	if _, err := sheet.SetFormula("B3", "=IRR(A1:A4)"); err != nil {
		t.Fatalf("SetFormula B3 (IRR) failed: %v", err)
	}
	if _, err := sheet.SetFormula("C1", "=IF(B2 > 0, B1 * 2, 0)"); err != nil {
		t.Fatalf("SetFormula C1 (IF) failed: %v", err)
	}

	if got := sheet.Get("B1"); got != 1300 {
		t.Fatalf("expected B1=1300, got %v", got)
	}
	if got := sheet.Get("B2"); math.Abs(got-69.8723) > 0.01 {
		t.Fatalf("expected net NPV ~ 69.8723, got %v", got)
	}
	if got := sheet.Get("B3"); math.Abs(got-0.1404) > 0.01 {
		t.Fatalf("expected IRR ~ 14.04%%, got %v", got)
	}
	if got := sheet.Get("C1"); got != 2600 {
		t.Fatalf("expected C1=2600, got %v", got)
	}

	// Mutating A4 from 500 -> 800 must topologically recompute B1, B2, B3, and C1!
	deltas, err := sheet.SetValue("A4", 800)
	if err != nil {
		t.Fatalf("SetValue(A4) failed: %v", err)
	}
	if len(deltas) != 5 {
		t.Fatalf("expected 5 topological deltas (A4, B1, B2, B3, C1), got %d", len(deltas))
	}
	if got := sheet.Get("C1"); got != 3200 {
		t.Fatalf("expected reactive C1=3200 after A4 update, got %v", got)
	}

	// Verify circular reference detection rejects cycle B1 -> C1 -> B1
	if _, err := sheet.SetFormula("B1", "=C1 + 10"); err != ErrCircularReference {
		t.Fatalf("expected ErrCircularReference, got %v", err)
	}

	// Verify explicit division-by-zero rejection (both direct and reactive upstream zeroing)
	if _, err := sheet.SetFormula("D1", "=100 / 0"); !errors.Is(err, ErrDivisionByZero) {
		t.Fatalf("expected ErrDivisionByZero for =100 / 0, got %v", err)
	}
	if _, err := sheet.SetFormula("D1", "=100 / (5 - 5)"); !errors.Is(err, ErrDivisionByZero) {
		t.Fatalf("expected ErrDivisionByZero for =100 / (5 - 5), got %v", err)
	}
	if _, err := sheet.SetValue("E1", 4); err != nil {
		t.Fatalf("SetValue E1 failed: %v", err)
	}
	if _, err := sheet.SetFormula("E2", "=100 / E1"); err != nil {
		t.Fatalf("SetFormula E2 failed: %v", err)
	}
	if got := sheet.Get("E2"); got != 25 {
		t.Fatalf("expected E2=25, got %v", got)
	}
	if _, err := sheet.SetValue("E1", 0); !errors.Is(err, ErrDivisionByZero) {
		t.Fatalf("expected ErrDivisionByZero when upstream E1 becomes 0, got %v", err)
	}
}
