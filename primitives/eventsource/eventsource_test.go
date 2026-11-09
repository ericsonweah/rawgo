package eventsource

import (
	"errors"
	"testing"
)

func TestEventSourcingUpcastersSnapshotsCQRSProjectionsAndTimeTravel(t *testing.T) {
	eng := NewEngine(nil)

	// 1. Register v1->v2 schema upcaster (renames "amt" -> "delta_balance" and adds "currency": "USD")
	eng.RegisterUpcaster("AccountCredited", 1, 2, func(p map[string]any) map[string]any {
		if amt, ok := p["amt"]; ok {
			p["delta_balance"] = amt
			delete(p, "amt")
		}
		if _, ok := p["currency"]; !ok {
			p["currency"] = "USD"
		}
		return p
	})

	// 2. Append events with optimistic concurrency check
	_, err := eng.AppendEvents("acct-101", 0,
		DomainEvent{EventType: "AccountOpened", SchemaVersion: 1, Payload: map[string]any{"owner": "Alice", "balance": 0.0}},
		DomainEvent{EventType: "AccountCredited", SchemaVersion: 1, Payload: map[string]any{"amt": 500.0}},
	)
	if err != nil {
		t.Fatalf("AppendEvents v1..v2 failed: %v", err)
	}

	// Stale expectedVersion=1 must fail with ErrConcurrencyConflict
	if _, err := eng.AppendEvents("acct-101", 1, DomainEvent{EventType: "AccountCredited", Payload: map[string]any{"amt": 100.0}}); !errors.Is(err, ErrConcurrencyConflict) {
		t.Fatalf("expected ErrConcurrencyConflict, got %v", err)
	}

	// Save snapshot at v2, then append v3
	if _, err := eng.SaveSnapshot("acct-101", 2); err != nil {
		t.Fatalf("SaveSnapshot at v2 failed: %v", err)
	}
	_, err = eng.AppendEvents("acct-101", 2,
		DomainEvent{EventType: "AccountCredited", SchemaVersion: 2, Payload: map[string]any{"delta_balance": 250.0, "currency": "USD"}},
	)
	if err != nil {
		t.Fatalf("AppendEvents v3 failed: %v", err)
	}

	// 3. Replay at v3 uses snapshot@v2 (only 1 event applied on top of snapshot)
	insp, err := eng.ReplayAtVersion("acct-101", 3)
	if err != nil {
		t.Fatalf("ReplayAtVersion 3 failed: %v", err)
	}
	if insp.SnapshotUsedVer != 2 || insp.EventsApplied != 1 || insp.State["balance"] != 750.0 {
		t.Fatalf("unexpected ReplayAtVersion 3 inspection: %+v", insp)
	}

	// 4. Time-travel diff between v1 and v3
	diffs, err := eng.DiffVersions("acct-101", 1, 3)
	if err != nil || len(diffs) == 0 {
		t.Fatalf("DiffVersions failed: diffs=%+v err=%v", diffs, err)
	}

	// 5. Counterfactual branch fork at v2
	if _, err := eng.ForkBranchAtVersion("acct-101", "acct-101/what-if-debit", 2); err != nil {
		t.Fatalf("ForkBranchAtVersion failed: %v", err)
	}
	_, _ = eng.AppendEvents("acct-101/what-if-debit", 2,
		DomainEvent{EventType: "AccountDebited", SchemaVersion: 2, Payload: map[string]any{"delta_balance": -120.0}},
	)
	branchInsp, err := eng.ReplayAtVersion("acct-101/what-if-debit", 3)
	if err != nil || branchInsp.State["balance"] != 380.0 {
		t.Fatalf("expected counterfactual branch balance=380.0, got %+v (err=%v)", branchInsp, err)
	}

	// 6. Idempotent CQRS projection & full rebuild
	totalCredits := 0.0
	eng.RegisterProjection("credits_summary", func(ev DomainEvent) error {
		if ev.StreamID == "acct-101" && ev.EventType == "AccountCredited" {
			if d, ok := ev.Payload["delta_balance"].(float64); ok {
				totalCredits += d
			}
		}
		return nil
	}, func() {
		totalCredits = 0
	})

	if _, err := eng.CatchUpAll(); err != nil || totalCredits != 750.0 {
		t.Fatalf("expected CQRS projection totalCredits=750.0, got %.1f (err=%v)", totalCredits, err)
	}
	if _, err := eng.RebuildProjection("credits_summary"); err != nil || totalCredits != 750.0 {
		t.Fatalf("expected RebuildProjection totalCredits=750.0, got %.1f (err=%v)", totalCredits, err)
	}
}
