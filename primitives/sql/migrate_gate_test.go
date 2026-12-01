package rawsql

import (
	"testing"
	"time"
)

func TestEvaluatePreCutoverMigrationGateChecksumDriftAndHazards(t *testing.T) {
	v1 := SchemaMigrationSpec{
		Version: "202611190100",
		Name:    "create_orders",
		UpSQL:   "CREATE TABLE orders (id TEXT PRIMARY KEY, status TEXT NOT NULL);",
	}
	v1Checksum := (Migration{Version: v1.Version, Name: v1.Name, UpSQL: v1.UpSQL}).Checksum()

	// 1. Safe expand migration + comment mentioning DROP TABLE passes cleanly.
	v2Safe := SchemaMigrationSpec{
		Version: "202611190200",
		Name:    "add_customer_note",
		UpSQL:   "-- Never DROP TABLE orders here\nALTER TABLE orders ADD COLUMN note TEXT DEFAULT 'drop table literal safe';",
	}
	repOK := EvaluatePreCutoverMigrationGate(
		[]SchemaMigrationSpec{v1, v2Safe},
		[]AppliedMigrationRecord{{Version: v1.Version, Name: v1.Name, Checksum: v1Checksum, AppliedAt: time.Now().UTC()}},
	)
	if !repOK.Ready || len(repOK.PendingVersions) != 1 || repOK.PendingVersions[0] != "202611190200" {
		t.Fatalf("expected safe migration gate Ready=true with 1 pending version, got %+v", repOK)
	}

	// 2. Destructive DROP COLUMN blocks cutover unless AllowDestructive is explicitly set.
	v3Destructive := SchemaMigrationSpec{
		Version: "202611190300",
		Name:    "drop_legacy_col",
		UpSQL:   "ALTER TABLE orders DROP COLUMN legacy_code;",
	}
	repBlocked := EvaluatePreCutoverMigrationGate(
		[]SchemaMigrationSpec{v1, v3Destructive},
		[]AppliedMigrationRecord{{Version: v1.Version, Name: v1.Name, Checksum: v1Checksum}},
	)
	if repBlocked.Ready || repBlocked.BlockingHazards != 1 || len(repBlocked.Hazards) != 1 || repBlocked.Hazards[0].Code != "DROP_COLUMN" {
		t.Fatalf("expected DROP_COLUMN hazard to block cutover, got %+v", repBlocked)
	}

	v3Approved := v3Destructive
	v3Approved.AllowDestructive = true
	repApproved := EvaluatePreCutoverMigrationGate(
		[]SchemaMigrationSpec{v1, v3Approved},
		[]AppliedMigrationRecord{{Version: v1.Version, Name: v1.Name, Checksum: v1Checksum}},
	)
	if !repApproved.Ready || len(repApproved.Hazards) != 1 {
		t.Fatalf("expected AllowDestructive override to permit cutover while still reporting hazard, got %+v", repApproved)
	}

	// 3. Mutating an already-applied migration triggers SHA-256 ChecksumDrift failure.
	v1Mutated := v1
	v1Mutated.UpSQL = "CREATE TABLE orders (id TEXT PRIMARY KEY, status TEXT, mutated INT);"
	repDrift := EvaluatePreCutoverMigrationGate(
		[]SchemaMigrationSpec{v1Mutated},
		[]AppliedMigrationRecord{{Version: v1.Version, Name: v1.Name, Checksum: v1Checksum}},
	)
	if repDrift.Ready || len(repDrift.ChecksumDrifts) != 1 || repDrift.ChecksumDrifts[0] != v1.Version {
		t.Fatalf("expected checksum drift failure on %s, got %+v", v1.Version, repDrift)
	}
}
