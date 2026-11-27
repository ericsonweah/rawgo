package crdt

import (
	"reflect"
	"testing"
)

func TestCRDTConvergencePNCounterLWWSetORSetRGATextAndMultiMasterDocument(t *testing.T) {
	// 1. PNCounter convergence (commutativity + idempotency)
	cA := NewPNCounter()
	cB := NewPNCounter()
	cA.Increment("node-a", 15)
	cA.Decrement("node-a", 3)
	cB.Increment("node-b", 20)
	cB.Decrement("node-b", 5)

	cA.Merge(cB)
	cB.Merge(cA)
	cB.Merge(cA) // idempotent
	if cA.Value() != 27 || cB.Value() != 27 {
		t.Fatalf("expected converged PNCounter value 27, got cA=%d cB=%d", cA.Value(), cB.Value())
	}

	// 2. LWWElementSet with add-bias on tie
	clockA := NewHLC("node-a")
	clockB := NewHLC("node-b")
	lwwA := NewLWWElementSet()
	lwwB := NewLWWElementSet()
	ts1 := clockA.Now()
	lwwA.Add("feature:dark-mode", ts1)
	lwwB.Remove("feature:dark-mode", ts1) // equal timestamp -> add wins!
	ts2 := clockB.Update(ts1)
	lwwB.Add("feature:live-sync", ts2)

	lwwA.Merge(lwwB)
	lwwB.Merge(lwwA)
	if !reflect.DeepEqual(lwwA.Elements(), []string{"feature:dark-mode", "feature:live-sync"}) {
		t.Fatalf("unexpected LWWElementSet elements: %+v", lwwA.Elements())
	}

	// 3. ORSet (Observed-Remove / Add-Wins Set)
	orA := NewORSet()
	orB := NewORSet()
	orA.Add("tag:go", "node-a")
	orA.Add("tag:crdt", "node-a")
	orB.Merge(orA)

	// Concurrent remove on A and re-add on B -> Add-Wins!
	orA.Remove("tag:go")
	orB.Add("tag:go", "node-b")
	orA.Merge(orB)
	orB.Merge(orA)
	if !reflect.DeepEqual(orA.Elements(), orB.Elements()) || !orA.Contains("tag:go") {
		t.Fatalf("expected add-wins ORSet convergence with tag:go retained, got A=%v B=%v", orA.Elements(), orB.Elements())
	}

	// 4. RGAText concurrent collaborative editing
	rga1 := NewRGAText()
	rga2 := NewRGAText()
	if _, err := rga1.InsertStringAt(0, "RawGo", clockA); err != nil {
		t.Fatalf("InsertStringAt failed: %v", err)
	}
	rga2.Merge(rga1)

	// Concurrent insertions at index 5 ("!" on node-a, " Rocks" on node-b)
	if _, err := rga1.InsertStringAt(5, "!", clockA); err != nil {
		t.Fatalf("rga1 insert failed: %v", err)
	}
	if _, err := rga2.InsertStringAt(5, " Rocks", clockB); err != nil {
		t.Fatalf("rga2 insert failed: %v", err)
	}
	rga1.Merge(rga2)
	rga2.Merge(rga1)
	if rga1.String() != rga2.String() {
		t.Fatalf("RGAText replicas diverged: rga1=%q vs rga2=%q", rga1.String(), rga2.String())
	}

	// 5. Multi-Master Document Delta Anti-Entropy Synchronization
	docA := NewDocument("doc:architecture", "node-a")
	docB := NewDocument("doc:architecture", "node-b")

	docA.SetRegister("title", "RawGo Distributed Systems")
	docA.AddCounter("likes", 10)
	docA.AddSetElement("collaborators", "alice")
	if _, err := docA.InsertText("body", 0, "Hello "); err != nil {
		t.Fatalf("docA InsertText: %v", err)
	}

	// Sync initial delta A -> B
	deltaAB := docA.ExportDeltaSince(docB.VClock)
	if applied := docB.ApplyDelta(deltaAB); applied == 0 {
		t.Fatalf("expected non-zero delta ops applied on docB")
	}

	// Concurrent mutations on both replicas
	docA.AddCounter("likes", 5)
	docA.AddSetElement("collaborators", "bob")
	_, _ = docA.InsertText("body", 6, "World")

	docB.AddCounter("likes", -2)
	docB.AddSetElement("collaborators", "carol")
	_, _ = docB.InsertText("body", 6, "CRDT ")

	// Exchange deltas in both directions
	deltaFromA := docA.ExportDeltaSince(docB.VClock)
	deltaFromB := docB.ExportDeltaSince(docA.VClock)
	docB.ApplyDelta(deltaFromA)
	docA.ApplyDelta(deltaFromB)

	if docA.MerkleDigest() != docB.MerkleDigest() {
		t.Fatalf("expected identical MerkleDigest after delta sync, got A=%s B=%s (A=%+v B=%+v)",
			docA.MerkleDigest(), docB.MerkleDigest(), docA.SnapshotMap(), docB.SnapshotMap())
	}
	if docA.CounterValue("likes") != 13 {
		t.Fatalf("expected likes=13, got %d", docA.CounterValue("likes"))
	}
}
