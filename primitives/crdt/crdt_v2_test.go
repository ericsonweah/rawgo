package crdt

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestExportDeltaSinceODeltaIndexingAndJSONRebuild(t *testing.T) {
	docA := NewDocument("doc:perf", "node-a")
	docB := NewDocument("doc:perf", "node-b")

	for i := 0; i < 1998; i++ {
		switch i % 4 {
		case 0:
			docA.SetRegister(fmt.Sprintf("reg-%d", i%12), i)
		case 1:
			docA.AddCounter("hits", 1)
		case 2:
			docA.AddSetElement("tags", fmt.Sprintf("tag-%d", i%20))
		case 3:
			docA.AddAWSetElement("members", fmt.Sprintf("user-%d", i%15))
		}
	}

	initialDelta := docA.ExportDeltaSince(docB.GetVClock())
	if len(initialDelta.Ops) != 1998 {
		t.Fatalf("expected 1998 initial ops, got %d", len(initialDelta.Ops))
	}
	docB.ApplyDelta(initialDelta)

	// Append 2 new operations to bring docA to 2,000 ops total.
	docA.AddCounter("hits", 7)
	docA.SetRegister("status", "ready")

	incDelta := docA.ExportDeltaSince(docB.GetVClock())
	if len(incDelta.Ops) != 2 {
		t.Fatalf("expected O(Delta) export of exactly 2 unseen ops, got %d", len(incDelta.Ops))
	}
	docB.ApplyDelta(incDelta)

	if docA.MerkleDigest() != docB.MerkleDigest() {
		t.Fatalf("expected converged MerkleDigest, got A=%s B=%s", docA.MerkleDigest(), docB.MerkleDigest())
	}

	// Verify cached MerkleDigest performs 0 heap allocations when clean.
	_ = docA.MerkleDigest()
	allocs := testing.AllocsPerRun(100, func() {
		_ = docA.MerkleDigest()
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs on clean MerkleDigest(), got %v", allocs)
	}

	// Verify direct JSON deserialization lazily rebuilds opsByNode and preserves HLC monotonicity.
	rawJSON, err := json.Marshal(docA)
	if err != nil {
		t.Fatalf("json.Marshal(docA): %v", err)
	}
	var unmarshaled Document
	if err := json.Unmarshal(rawJSON, &unmarshaled); err != nil {
		t.Fatalf("json.Unmarshal(docA): %v", err)
	}
	if unmarshaled.MerkleDigest() != docA.MerkleDigest() {
		t.Fatalf("expected identical MerkleDigest after JSON round-trip, got %s vs %s",
			unmarshaled.MerkleDigest(), docA.MerkleDigest())
	}

	// Mutate deserialized document and ensure delta export indexes properly.
	unmarshaled.AddCounter("hits", 3)
	postJSONDelta := unmarshaled.ExportDeltaSince(docB.GetVClock())
	if len(postJSONDelta.Ops) != 1 {
		t.Fatalf("expected 1 new op after JSON rebuild + mutate, got %d", len(postJSONDelta.Ops))
	}
	docB.ApplyDelta(postJSONDelta)
	if unmarshaled.MerkleDigest() != docB.MerkleDigest() {
		t.Fatalf("diverged after JSON rebuild delta sync: %s vs %s", unmarshaled.MerkleDigest(), docB.MerkleDigest())
	}
}

func TestCausalContextDotSetAndAWSetTombstoneFreeConvergence(t *testing.T) {
	// 1. Out-of-order CausalContext compression + Dot text marshaling with colons in NodeID
	cc := NewCausalContext()
	cc.Add(Dot{NodeID: "127.0.0.1:9001", Seq: 3})
	cc.Add(Dot{NodeID: "127.0.0.1:9001", Seq: 2})
	if len(cc.Detached) != 2 || cc.Compact["127.0.0.1:9001"] != 0 {
		t.Fatalf("expected 2 detached dots before Seq=1 arrives, got %+v", cc)
	}
	cc.Add(Dot{NodeID: "127.0.0.1:9001", Seq: 1})
	if len(cc.Detached) != 0 || cc.Compact["127.0.0.1:9001"] != 3 {
		t.Fatalf("expected contiguous compression to Compact=3 and 0 detached, got %+v", cc)
	}

	rawCC, err := json.Marshal(&CausalContext{
		Compact:  map[string]uint64{"n1": 2},
		Detached: map[Dot]struct{}{{NodeID: "127.0.0.1:9001", Seq: 5}: {}},
	})
	if err != nil {
		t.Fatalf("CausalContext json.Marshal failed: %v", err)
	}
	var decodedCC CausalContext
	if err := json.Unmarshal(rawCC, &decodedCC); err != nil {
		t.Fatalf("CausalContext json.Unmarshal failed: %v", err)
	}
	if !decodedCC.Has(Dot{NodeID: "127.0.0.1:9001", Seq: 5}) || !decodedCC.Has(Dot{NodeID: "n1", Seq: 2}) {
		t.Fatalf("unexpected decoded CausalContext: %+v", decodedCC)
	}

	// 2. DotSet causal removal without tombstones
	ds1 := NewDotSet()
	d1 := ds1.Add("node-a")
	d2 := ds1.Add("node-a")
	ds2 := ds1.Clone()
	ds2.RemoveDot(d1)
	ds1.Merge(ds2)
	if ds1.Has(d1) || !ds1.Has(d2) || ds1.Len() != 1 {
		t.Fatalf("unexpected DotSet after causal remove merge: len=%d d1=%v d2=%v", ds1.Len(), ds1.Has(d1), ds1.Has(d2))
	}

	// 3. AWSet tombstone-free churn + concurrent Add-Wins
	awA := NewAWSet()
	awB := NewAWSet()
	for i := 0; i < 250; i++ {
		elem := fmt.Sprintf("ephemeral-%d", i)
		dAdd := awA.Add(elem, "node-a")
		awB.Merge(dAdd)
		dRem := awB.Remove(elem)
		awA.Merge(dRem)
	}
	if len(awA.Elements()) != 0 || awA.DotCount() != 0 || len(awA.Entries) != 0 || len(awA.Context.Detached) != 0 {
		t.Fatalf("expected 0 active elements, 0 dots, and 0 tombstones after 250 add/remove cycles; got entries=%d detached=%d",
			len(awA.Entries), len(awA.Context.Detached))
	}
	if awA.Context.Compact["node-a"] != 250 {
		t.Fatalf("expected compact watermark 250, got %d", awA.Context.Compact["node-a"])
	}

	// Seed shared element, then concurrent Remove on A and Add on B -> Add-Wins!
	awB.Merge(awA.Add("session:root", "node-a"))
	remDelta := awA.Remove("session:root")
	addDelta := awB.Add("session:root", "node-b")

	// Apply in opposite orders on A and B + idempotent replay
	awA.Merge(addDelta)
	awA.Merge(addDelta)
	awB.Merge(remDelta)
	awB.Merge(remDelta)

	if !reflect.DeepEqual(awA.Elements(), []string{"session:root"}) || !reflect.DeepEqual(awA.Elements(), awB.Elements()) {
		t.Fatalf("expected Add-Wins convergence [session:root], got A=%v B=%v", awA.Elements(), awB.Elements())
	}

	// Verify Document AWSet integration including out-of-order op application
	doc1 := NewDocument("doc:aw", "n1")
	doc2 := NewDocument("doc:aw", "n2")
	opAdd := doc1.AddAWSetElement("online", "alice")
	opRem := doc1.RemoveAWSetElement("online", "alice")

	// Apply Remove op BEFORE Add op on doc2 -> causal context still eliminates removed dot!
	doc2.ApplyDelta(DeltaBatch{DocID: "doc:aw", FromNodeID: "n1", Ops: []OpEntry{opRem, opAdd}, Clock: doc1.GetVClock()})
	if len(doc2.AWSetElements("online")) != 0 || doc1.MerkleDigest() != doc2.MerkleDigest() {
		t.Fatalf("expected out-of-order AWSet ops to converge to empty set, got elems=%v d1=%s d2=%s",
			doc2.AWSetElements("online"), doc1.MerkleDigest(), doc2.MerkleDigest())
	}
}

func TestRGATextEscapeFreeInsertAndCollaborativeDeleteText(t *testing.T) {
	// 1. Escape-free fast path allocation check on pre-allocated RGAText
	rga := NewRGAText()
	rga.Vertices = make([]RGAVertex, 0, 256)
	var prev HLCTimestamp
	seq := uint32(1)
	allocs := testing.AllocsPerRun(100, func() {
		if len(rga.Vertices) >= 200 {
			rga.Vertices = rga.Vertices[:0]
			prev = HLCTimestamp{}
		}
		seq++
		id := HLCTimestamp{WallMillis: 1700000000000, Logical: seq, NodeID: "n1"}
		rga.InsertVertex(RGAVertex{ID: id, AfterID: prev, Value: 'x'})
		prev = id
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocs on pre-sized RGAText.InsertVertex, got %v", allocs)
	}

	// 2. Test spillover >16 concurrent sibling insertions at the exact same anchor
	var concurrentVxs []RGAVertex
	anchor := HLCTimestamp{WallMillis: 100, Logical: 1, NodeID: "seed"}
	for i := 0; i < 24; i++ {
		concurrentVxs = append(concurrentVxs, RGAVertex{
			ID:      HLCTimestamp{WallMillis: 200, Logical: uint32(i + 1), NodeID: fmt.Sprintf("peer-%02d", i)},
			AfterID: anchor,
			Value:   rune('A' + i),
		})
	}
	rForward := NewRGAText()
	rForward.InsertVertex(RGAVertex{ID: anchor, Value: '['})
	for i := 0; i < len(concurrentVxs); i++ {
		rForward.InsertVertex(concurrentVxs[i])
	}

	rReverse := NewRGAText()
	rReverse.InsertVertex(RGAVertex{ID: anchor, Value: '['})
	for i := len(concurrentVxs) - 1; i >= 0; i-- {
		rReverse.InsertVertex(concurrentVxs[i])
	}
	if rForward.String() != rReverse.String() {
		t.Fatalf("RGAText spillover tie-breaking diverged: forward=%q vs reverse=%q", rForward.String(), rReverse.String())
	}

	// 3. Collaborative Document.DeleteText + concurrent InsertText + bounds verification
	docA := NewDocument("doc:collab", "node-a")
	docB := NewDocument("doc:collab", "node-b")
	docC := NewDocument("doc:collab", "node-c")

	if _, err := docA.InsertText("editor", 0, "Hello RawGo World!"); err != nil {
		t.Fatalf("InsertText failed: %v", err)
	}
	seed := docA.ExportDeltaSince(nil)
	docB.ApplyDelta(seed)
	docC.ApplyDelta(seed)

	// Out-of-bounds DeleteText must fail atomically without mutating text.
	if _, err := docA.DeleteText("editor", 10, 20); !errors.Is(err, ErrIndexOutOfRange) {
		t.Fatalf("expected ErrIndexOutOfRange, got %v", err)
	}
	if docA.TextValue("editor") != "Hello RawGo World!" {
		t.Fatalf("unexpected partial mutation after failed DeleteText: %q", docA.TextValue("editor"))
	}

	// Concurrent edits:
	// - node-a deletes "RawGo " (index 6, length 6) -> "Hello World!"
	// - node-b deletes "World" (index 12, length 5) and inserts "Distributed CRDT" at 12
	// - node-c inserts "v0.2 " at index 6
	if _, err := docA.DeleteText("editor", 6, 6); err != nil {
		t.Fatalf("docA DeleteText: %v", err)
	}
	if _, err := docB.DeleteText("editor", 12, 5); err != nil {
		t.Fatalf("docB DeleteText: %v", err)
	}
	if _, err := docB.InsertText("editor", 12, "Distributed CRDT"); err != nil {
		t.Fatalf("docB InsertText: %v", err)
	}
	if _, err := docC.InsertText("editor", 6, "v0.2 "); err != nil {
		t.Fatalf("docC InsertText: %v", err)
	}

	// Exchange deltas across all 3 replicas (plus duplicate replay for idempotency)
	dA := docA.ExportDeltaSince(nil)
	dB := docB.ExportDeltaSince(nil)
	dC := docC.ExportDeltaSince(nil)

	for _, target := range []*Document{docA, docB, docC} {
		target.ApplyDelta(dC)
		target.ApplyDelta(dA)
		target.ApplyDelta(dB)
		target.ApplyDelta(dA) // idempotent replay
	}

	if docA.TextValue("editor") != docB.TextValue("editor") || docB.TextValue("editor") != docC.TextValue("editor") {
		t.Fatalf("collaborative DeleteText/InsertText diverged: A=%q B=%q C=%q",
			docA.TextValue("editor"), docB.TextValue("editor"), docC.TextValue("editor"))
	}
	if docA.MerkleDigest() != docB.MerkleDigest() || docB.MerkleDigest() != docC.MerkleDigest() {
		t.Fatalf("MerkleDigests diverged after DeleteText: A=%s B=%s C=%s",
			docA.MerkleDigest(), docB.MerkleDigest(), docC.MerkleDigest())
	}
}

func TestCompactOpLogDocumentOptionsAndFullStateFallback(t *testing.T) {
	// 1. Payload admission limits + bounded MaxOpLogEntries
	docBounded := NewDocumentWithOptions("doc:bounded", "node-a", DocumentOptions{
		MaxOpLogEntries: 25,
		MaxPayloadBytes: 64,
	})
	if _, err := docBounded.SetRegisterChecked("oversized", strings.Repeat("X", 128)); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge on SetRegisterChecked, got %v", err)
	}
	if _, err := docBounded.InsertText("body", 0, strings.Repeat("Y", 128)); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge on InsertText, got %v", err)
	}

	for i := 0; i < 80; i++ {
		docBounded.AddCounter("score", 2)
	}
	if len(docBounded.OpLog) > 25 {
		t.Fatalf("expected OpLog bounded to <= 25 entries, got %d", len(docBounded.OpLog))
	}
	if docBounded.CompactedClock()["node-a"] != 55 {
		t.Fatalf("expected CompactedClock[node-a]=55, got %v", docBounded.CompactedClock())
	}

	// 2. Explicit CompactOpLog + incremental vs lagging full-state fallback + multi-hop C
	docA := NewDocument("doc:compact", "node-a")
	docFast := NewDocument("doc:compact", "node-fast")
	docLag := NewDocument("doc:compact", "node-lag")
	docHop := NewDocument("doc:compact", "node-hop")

	for i := 1; i <= 100; i++ {
		docA.AddCounter("events", 1)
		if i == 20 {
			// docLag only syncs up to seq=20 before going offline
			docLag.ApplyDelta(docA.ExportDeltaSince(docLag.GetVClock()))
		}
		if i == 85 {
			// docFast syncs up to seq=85
			docFast.ApplyDelta(docA.ExportDeltaSince(docFast.GetVClock()))
		}
	}
	docA.SetRegister("headline", "Compacted Safely")
	docA.AddAWSetElement("roles", "admin")

	// Offline docLag performs concurrent local writes while partitioned!
	docLag.AddCounter("events", 500)
	docLag.AddAWSetElement("roles", "auditor")

	// Compact docA's OpLog up to seq=80
	pruned := docA.CompactOpLog(VectorClock{"node-a": 80})
	if pruned != 80 {
		t.Fatalf("expected 80 pruned OpLog entries, got %d", pruned)
	}

	// Up-to-date docFast (at 85 >= 80) MUST get incremental delta without full state snapshot
	fastBatch := docA.ExportDeltaSince(docFast.GetVClock())
	if fastBatch.FullStateRequired || fastBatch.StateSnapshot != nil {
		t.Fatalf("expected incremental delta for caught-up peer docFast, got FullStateRequired=true")
	}
	if len(fastBatch.Ops) != 17 {
		t.Fatalf("expected 17 incremental ops (86..102), got %d", len(fastBatch.Ops))
	}
	docFast.ApplyDelta(fastBatch)
	if docFast.MerkleDigest() != docA.MerkleDigest() {
		t.Fatalf("docFast failed to converge incrementally: %s vs %s", docFast.MerkleDigest(), docA.MerkleDigest())
	}

	// Lagging docLag (at 20 < 80) MUST receive seamless FullStateRequired + StateSnapshot
	lagBatch := docA.ExportDeltaSince(docLag.GetVClock())
	if !lagBatch.FullStateRequired || lagBatch.StateSnapshot == nil {
		t.Fatalf("expected FullStateRequired=true for lagging peer at seq=20")
	}
	if applied := docLag.ApplyDelta(lagBatch); applied == 0 {
		t.Fatalf("expected non-zero applied count on snapshot fallback")
	}
	// Push docLag's concurrent writes back to docA
	docA.ApplyDelta(docLag.ExportDeltaSince(docA.GetVClock()))

	if docA.CounterValue("events") != 600 || docLag.CounterValue("events") != 600 {
		t.Fatalf("expected converged counter 600 (preserve concurrent writes!), got A=%d Lag=%d",
			docA.CounterValue("events"), docLag.CounterValue("events"))
	}
	if docA.MerkleDigest() != docLag.MerkleDigest() {
		t.Fatalf("docA and docLag diverged after full-state fallback: A=%s Lag=%s",
			docA.MerkleDigest(), docLag.MerkleDigest())
	}

	// Replaying an old already-compacted op (seq=10 <= 80) must be ignored idempotently!
	oldDup := DeltaBatch{
		DocID:      "doc:compact",
		FromNodeID: "node-a",
		Clock:      VectorClock{"node-a": 10},
		Ops: []OpEntry{{
			OpID:   "node-a:10",
			NodeID: "node-a",
			Seq:    10,
			Kind:   OpIncCounter,
			Key:    "events",
			Delta:  9999,
		}},
	}
	if dupApplied := docA.ApplyDelta(oldDup); dupApplied != 0 || docA.CounterValue("events") != 600 {
		t.Fatalf("compacted duplicate op corrupted counter! applied=%d events=%d", dupApplied, docA.CounterValue("events"))
	}

	// Multi-hop transitive convergence: docHop syncs ONLY from docLag (which caught up via snapshot!)
	hopBatch := docLag.ExportDeltaSince(docHop.GetVClock())
	if !hopBatch.FullStateRequired {
		t.Fatalf("expected docLag to propagate FullStateRequired to brand-new docHop")
	}
	docHop.ApplyDelta(hopBatch)
	if docHop.MerkleDigest() != docA.MerkleDigest() {
		t.Fatalf("multi-hop peer docHop failed to converge: %s vs %s", docHop.MerkleDigest(), docA.MerkleDigest())
	}
}

func TestRCRD1TCPThreeNodeMultiHopShortCircuitAuthAndFrameBounds(t *testing.T) {
	const secret = "rawgo-v020-hmac-secret"

	n1 := NewSyncNode(SyncNodeConfig{NodeID: "n1", ClusterSecret: secret})
	n2 := NewSyncNode(SyncNodeConfig{NodeID: "n2", ClusterSecret: secret})
	n3 := NewSyncNode(SyncNodeConfig{NodeID: "n3", ClusterSecret: secret})
	defer n1.Close()
	defer n2.Close()
	defer n3.Close()

	addr1, err := n1.StartTCP("127.0.0.1:0")
	if err != nil {
		t.Fatalf("n1.StartTCP: %v", err)
	}
	addr2, err := n2.StartTCP("127.0.0.1:0")
	if err != nil {
		t.Fatalf("n2.StartTCP: %v", err)
	}
	addr3, err := n3.StartTCP("127.0.0.1:0")
	if err != nil {
		t.Fatalf("n3.StartTCP: %v", err)
	}

	// Concurrent independent mutations across all 3 nodes (including int register for JSON float64 wire check)
	d1 := n1.GetOrCreateDocument("doc:mesh")
	d1.SetRegister("version", 2) // int(2) in memory -> float64(2) over JSON wire!
	d1.AddCounter("commits", 10)
	d1.AddAWSetElement("maintainers", "alice")
	_, _ = d1.InsertText("notes", 0, "Alpha")

	d2 := n2.GetOrCreateDocument("doc:mesh")
	d2.AddCounter("commits", 5)
	d2.AddAWSetElement("maintainers", "bob")
	_, _ = d2.InsertText("notes", 0, "Beta ")

	d3 := n3.GetOrCreateDocument("doc:mesh")
	d3.AddCounter("commits", -2)
	d3.AddSetElement("labels", "zero-deps")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Multi-hop gossip: n1 <-> n2, then n2 <-> n3, then n1 <-> n2
	if rep, err := n1.SyncDocumentTCP(ctx, addr2, "doc:mesh"); err != nil || !rep.Converged {
		t.Fatalf("n1<->n2 sync 1 failed: rep=%+v err=%v", rep, err)
	}
	if rep, err := n2.SyncDocumentTCP(ctx, addr3, "doc:mesh"); err != nil || !rep.Converged {
		t.Fatalf("n2<->n3 sync failed: rep=%+v err=%v", rep, err)
	}
	if rep, err := n1.SyncDocumentTCP(ctx, addr2, "doc:mesh"); err != nil || !rep.Converged {
		t.Fatalf("n1<->n2 sync 2 failed: rep=%+v err=%v", rep, err)
	}

	if d1.MerkleDigest() != d2.MerkleDigest() || d2.MerkleDigest() != d3.MerkleDigest() {
		t.Fatalf("3-node mesh failed to converge: d1=%s d2=%s d3=%s",
			d1.MerkleDigest(), d2.MerkleDigest(), d3.MerkleDigest())
	}
	if d1.CounterValue("commits") != 13 {
		t.Fatalf("expected commits=13 across 3 nodes, got %d", d1.CounterValue("commits"))
	}

	// Verify 1-RTT O(1) short-circuit when already converged (0 ops pushed/pulled)
	scRep, err := n1.SyncDocumentTCP(ctx, addr3, "doc:mesh")
	if err != nil {
		t.Fatalf("short-circuit sync failed: %v", err)
	}
	if !scRep.ShortCircuited || scRep.OpsPushed != 0 || scRep.OpsPulled != 0 || !scRep.Converged {
		t.Fatalf("expected 1-RTT short-circuit with 0 ops, got %+v", scRep)
	}
	if n1.Stats().ShortCircuits == 0 || n3.Stats().ShortCircuits == 0 {
		t.Fatalf("expected ShortCircuits incremented on both n1 and n3: n1=%+v n3=%+v", n1.Stats(), n3.Stats())
	}

	// Compact n1's OpLog and sync a brand-new 4th node -> verify FullStateFallbacks over TCP!
	d1.CompactOpLog(d1.GetVClock())
	n4 := NewSyncNode(SyncNodeConfig{NodeID: "n4", ClusterSecret: secret})
	defer n4.Close()
	fbRep, err := n4.SyncDocumentTCP(ctx, addr1, "doc:mesh")
	if err != nil {
		t.Fatalf("n4 full-state fallback sync failed: %v", err)
	}
	if !fbRep.FullStateUsed || !fbRep.Converged {
		t.Fatalf("expected FullStateUsed=true and Converged=true, got %+v", fbRep)
	}
	d4, _ := n4.GetDocument("doc:mesh")
	if d4.MerkleDigest() != d1.MerkleDigest() || n1.Stats().FullStateFallbacks == 0 || n4.Stats().FullStateFallbacks == 0 {
		t.Fatalf("expected converged digest and FullStateFallbacks>0: n1=%+v n4=%+v", n1.Stats(), n4.Stats())
	}

	// Verify constant-time HMAC-SHA256 rejection for wrong secret and missing secret
	rogue := NewSyncNode(SyncNodeConfig{NodeID: "rogue", ClusterSecret: "wrong-secret"})
	defer rogue.Close()
	if _, err := rogue.SyncDocumentTCP(ctx, addr1, "doc:mesh"); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("expected ErrAuthFailed for wrong ClusterSecret, got %v", err)
	}
	if n1.Stats().AuthFailures == 0 || rogue.Stats().AuthFailures == 0 {
		t.Fatalf("expected AuthFailures tracked on both server and client: n1=%+v rogue=%+v", n1.Stats(), rogue.Stats())
	}

	// Verify MaxFrameBytes enforcement over TCP (inbound oversized PUSH_DELTA)
	tiny := NewSyncNode(SyncNodeConfig{NodeID: "tiny", ClusterSecret: secret, MaxFrameBytes: 512})
	defer tiny.Close()
	tinyAddr, err := tiny.StartTCP("127.0.0.1:0")
	if err != nil {
		t.Fatalf("tiny.StartTCP: %v", err)
	}
	bigNode := NewSyncNode(SyncNodeConfig{NodeID: "big", ClusterSecret: secret})
	defer bigNode.Close()
	bigDoc := bigNode.GetOrCreateDocument("doc:big")
	bigDoc.SetRegister("blob", strings.Repeat("Z", 2048))
	if _, err := bigNode.SyncDocumentTCP(ctx, tinyAddr, "doc:big"); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("expected ErrFrameTooLarge when exceeding peer MaxFrameBytes, got %v", err)
	}

	// Concurrent multi-goroutine TCP sync stress test (verified race-free under -race)
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			d1.AddCounter("concurrent", 1)
			_, _ = n1.SyncDocumentTCP(ctx, addr2, "doc:mesh")
			_, _ = n2.SyncDocumentTCP(ctx, addr3, "doc:mesh")
		}(g)
	}
	wg.Wait()
	_, _ = n1.SyncDocumentTCP(ctx, addr2, "doc:mesh")
	_, _ = n2.SyncDocumentTCP(ctx, addr3, "doc:mesh")
	_, _ = n1.SyncDocumentTCP(ctx, addr3, "doc:mesh")
	if d1.MerkleDigest() != d2.MerkleDigest() || d2.MerkleDigest() != d3.MerkleDigest() {
		t.Fatalf("concurrent TCP sync diverged: %s / %s / %s", d1.MerkleDigest(), d2.MerkleDigest(), d3.MerkleDigest())
	}
}

func TestDocumentStoreCRC32CWALTornTailSnapshotAndLockFencing(t *testing.T) {
	dir := t.TempDir()

	store, err := OpenDocumentStore(dir)
	if err != nil {
		t.Fatalf("OpenDocumentStore: %v", err)
	}

	// 1. LOCK fencing: concurrent OpenDocumentStore on the same directory must fail with ErrStoreLocked
	if _, lockErr := OpenDocumentStore(dir); !errors.Is(lockErr, ErrStoreLocked) {
		_ = store.Close()
		t.Fatalf("expected ErrStoreLocked on concurrent OpenDocumentStore, got %v", lockErr)
	}

	// 2. Write WAL deltas and documents
	producer := NewDocument("doc:durable", "node-p")
	producer.SetRegister("title", "Crash-Safe CRDT")
	producer.AddCounter("views", 42)
	producer.AddAWSetElement("tags", "wal-crc32c")
	_, _ = producer.InsertText("content", 0, "RawGo Durable State")

	if err := store.AppendDelta(producer.ExportDeltaSince(nil)); err != nil {
		_ = store.Close()
		t.Fatalf("AppendDelta: %v", err)
	}

	insp1, err := InspectStoreDir(dir)
	if err != nil {
		_ = store.Close()
		t.Fatalf("InspectStoreDir: %v", err)
	}
	if !insp1.WALMagicValid || insp1.WALValidRecords != 1 || insp1.WALTornTail {
		_ = store.Close()
		t.Fatalf("unexpected initial store inspection: %+v", insp1)
	}

	// 3. Compact atomic snapshot (.tmp -> fsync -> rename) + append post-snapshot delta
	if err := store.CompactSnapshot(); err != nil {
		_ = store.Close()
		t.Fatalf("CompactSnapshot: %v", err)
	}
	if store.Stats().WALBytes != int64(len(WALMagic)) {
		_ = store.Close()
		t.Fatalf("expected WAL reset to %d bytes after snapshot, got %d", len(WALMagic), store.Stats().WALBytes)
	}

	preSnapClock := producer.GetVClock()
	producer.AddCounter("views", 8)
	_, _ = producer.DeleteText("content", 0, 6) // delete "RawGo " -> "Durable State"
	if err := store.AppendDelta(producer.ExportDeltaSince(preSnapClock)); err != nil {
		_ = store.Close()
		t.Fatalf("AppendDelta post-snapshot: %v", err)
	}
	expectedDigest := producer.MerkleDigest()

	if err := store.Close(); err != nil {
		t.Fatalf("store.Close: %v", err)
	}

	// 4. Simulate an interrupted crash:
	//    - Append a 19-byte torn/corrupt record to the tail of crdt.wal
	//    - Leave an orphaned snapshot.json.tmp file in dir
	walPath := filepath.Join(dir, "crdt.wal")
	wf, err := os.OpenFile(walPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open wal for torn tail injection: %v", err)
	}
	tornBytes := []byte{walKindDelta, 0, 0, 1, 0, 0xde, 0xad, 0xbe, 0xef, '{', '"', 'd', 'o', 'c', '_', 'i', 'd', '"', ':'}
	if _, err := wf.Write(tornBytes); err != nil {
		_ = wf.Close()
		t.Fatalf("write torn tail: %v", err)
	}
	_ = wf.Close()
	if err := os.WriteFile(filepath.Join(dir, "snapshot.json.tmp"), []byte("{partial-tmp"), 0o600); err != nil {
		t.Fatalf("write stale tmp: %v", err)
	}

	inspTorn, err := InspectStoreDir(dir)
	if err != nil {
		t.Fatalf("InspectStoreDir on torn WAL: %v", err)
	}
	if !inspTorn.WALTornTail || inspTorn.WALTornTailBytes != int64(len(tornBytes)) || !inspTorn.TempSnapshotExists {
		t.Fatalf("expected InspectStoreDir to detect %d-byte torn tail and tmp file, got %+v", len(tornBytes), inspTorn)
	}

	// 5. Reopen store -> verify automatic torn-tail truncation and 100% lossless state recovery!
	recovered, err := OpenDocumentStore(dir)
	if err != nil {
		t.Fatalf("OpenDocumentStore recovery failed: %v", err)
	}
	defer recovered.Close()

	st := recovered.Stats()
	if st.TornTailRecoveries != 1 || st.TruncatedBytes != int64(len(tornBytes)) {
		t.Fatalf("expected 1 torn-tail recovery of %d bytes, got %+v", len(tornBytes), st)
	}

	recDoc, ok := recovered.GetDocument("doc:durable")
	if !ok {
		t.Fatalf("expected doc:durable recovered")
	}
	if recDoc.CounterValue("views") != 50 || recDoc.TextValue("content") != "Durable State" {
		t.Fatalf("unexpected recovered document state: views=%d text=%q", recDoc.CounterValue("views"), recDoc.TextValue("content"))
	}
	if recDoc.MerkleDigest() != expectedDigest {
		t.Fatalf("expected recovered digest %s, got %s", expectedDigest, recDoc.MerkleDigest())
	}

	inspClean, err := InspectStoreDir(dir)
	if err != nil {
		t.Fatalf("InspectStoreDir post-recovery: %v", err)
	}
	if inspClean.WALTornTail || inspClean.TempSnapshotExists {
		t.Fatalf("expected clean WAL and removed tmp snapshot post-recovery, got %+v", inspClean)
	}
}

func TestStandaloneHTTPHandlerEndpointsAndAuth(t *testing.T) {
	const secret = "http-cluster-hmac"
	node := NewSyncNode(SyncNodeConfig{
		NodeID:        "http-node-1",
		ClusterSecret: secret,
		DocOptions:    DocumentOptions{MaxPayloadBytes: 128},
	})
	srv := httptest.NewServer(node.HTTPHandler())
	defer srv.Close()

	signBody := func(body []byte) string {
		m := hmac.New(sha256.New, []byte(secret))
		_, _ = m.Write(body)
		return hex.EncodeToString(m.Sum(nil))
	}

	doSigned := func(method, path string, payload any) (*http.Response, []byte) {
		t.Helper()
		var raw []byte
		if payload != nil {
			var err error
			raw, err = json.Marshal(payload)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
		}
		req, err := http.NewRequest(method, srv.URL+path, bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-CRDT-Signature", signBody(raw))
		} else {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("HTTP %s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return resp, buf.Bytes()
	}

	// 1. Unauthenticated request must return 401 and increment AuthFailures
	unauthResp, _ := http.Get(srv.URL + "/stats")
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized || node.Stats().AuthFailures != 1 {
		t.Fatalf("expected 401 and AuthFailures=1, got status=%d stats=%+v", unauthResp.StatusCode, node.Stats())
	}

	// 2. POST /mutate across multiple CRDT types
	mutations := []HTTPMutateRequest{
		{DocID: "doc:http", Kind: "SET_REGISTER", Key: "name", Value: "RawGo CRDT HTTP"},
		{DocID: "doc:http", Kind: "INC_COUNTER", Key: "stars", Delta: 25},
		{DocID: "doc:http", Kind: "AWSET_ADD", Key: "topics", Element: "distributed"},
		{DocID: "doc:http", Kind: "INSERT_TEXT", Key: "readme", Index: 0, Text: "Hello HTTP World"},
		{DocID: "doc:http", Kind: "DELETE_TEXT", Key: "readme", Index: 6, Length: 5},
	}
	for _, m := range mutations {
		resp, body := doSigned(http.MethodPost, "/mutate", m)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST /mutate (%s) failed: status=%d body=%s", m.Kind, resp.StatusCode, string(body))
		}
	}

	// Oversized payload must return 413 Request Entity Too Large
	resp413, _ := doSigned(http.MethodPost, "/mutate", HTTPMutateRequest{
		DocID: "doc:http",
		Kind:  "SET_REGISTER",
		Key:   "huge",
		Value: strings.Repeat("A", 256),
	})
	if resp413.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized payload, got %d", resp413.StatusCode)
	}

	// 3. GET /doc?id=doc:http
	docResp, docBody := doSigned(http.MethodGet, "/doc?id=doc:http", nil)
	if docResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /doc failed: status=%d body=%s", docResp.StatusCode, string(docBody))
	}
	var gotDoc struct {
		MerkleDigest string         `json:"merkle_digest"`
		Snapshot     map[string]any `json:"snapshot"`
	}
	if err := json.Unmarshal(docBody, &gotDoc); err != nil {
		t.Fatalf("decode GET /doc: %v", err)
	}
	textsMap := gotDoc.Snapshot["texts"].(map[string]any)
	if textsMap["readme"] != "Hello World" {
		t.Fatalf("expected readme='Hello World', got %q", textsMap["readme"])
	}

	// 4. POST /delta bidirectional sync with external peer Document
	peerDoc := NewDocument("doc:http", "peer-browser")
	peerDoc.AddCounter("stars", 5)
	peerOut := peerDoc.ExportDeltaSince(nil)

	deltaResp, deltaBody := doSigned(http.MethodPost, "/delta", peerOut)
	if deltaResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /delta failed: status=%d body=%s", deltaResp.StatusCode, string(deltaBody))
	}
	var serverReply DeltaBatch
	if err := json.Unmarshal(deltaBody, &serverReply); err != nil {
		t.Fatalf("decode DeltaBatch reply: %v", err)
	}
	peerDoc.ApplyDelta(serverReply)

	serverDoc, _ := node.GetDocument("doc:http")
	if peerDoc.MerkleDigest() != serverDoc.MerkleDigest() || peerDoc.CounterValue("stars") != 30 {
		t.Fatalf("HTTP delta sync failed to converge: peer=%s server=%s stars=%d",
			peerDoc.MerkleDigest(), serverDoc.MerkleDigest(), peerDoc.CounterValue("stars"))
	}

	// 5. GET /stats
	statsResp, statsBody := doSigned(http.MethodGet, "/stats", nil)
	if statsResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /stats failed: %d", statsResp.StatusCode)
	}
	var st SyncStats
	if err := json.Unmarshal(statsBody, &st); err != nil {
		t.Fatalf("decode stats: %v", err)
	}
	if st.SyncRuns == 0 || st.OpsPushed == 0 || st.OpsPulled == 0 {
		t.Fatalf("expected populated SyncStats after HTTP /delta, got %+v", st)
	}
}

func BenchmarkCRDTExportDeltaIncremental2000Ops(b *testing.B) {
	doc := NewDocument("doc:bench", "node-a")
	peer := NewDocument("doc:bench", "node-b")

	for i := 0; i < 1998; i++ {
		switch i % 4 {
		case 0:
			doc.SetRegister(fmt.Sprintf("k-%d", i%10), i)
		case 1:
			doc.AddCounter("views", 1)
		case 2:
			doc.AddSetElement("tags", fmt.Sprintf("t-%d", i%16))
		case 3:
			doc.AddAWSetElement("peers", fmt.Sprintf("p-%d", i%16))
		}
	}
	peer.ApplyDelta(doc.ExportDeltaSince(nil))
	peerClock := peer.GetVClock()

	// Add 2 new operations on the 2,000-op document.
	doc.AddCounter("views", 1)
	doc.SetRegister("k-0", 9999)
	_ = doc.MerkleDigest()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		batch := doc.ExportDeltaSince(peerClock)
		if len(batch.Ops) != 2 {
			b.Fatalf("expected 2 ops, got %d", len(batch.Ops))
		}
	}
}

func BenchmarkCRDTExportDeltaDirtyMutate2000Ops(b *testing.B) {
	doc := NewDocument("doc:bench-dirty", "node-a")
	for i := 0; i < 2000; i++ {
		doc.AddCounter("views", 1)
	}
	peerClock := doc.GetVClock()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		doc.AddCounter("views", 1)
		batch := doc.ExportDeltaSince(peerClock)
		peerClock[doc.NodeID] = batch.Clock[doc.NodeID]
	}
}

func BenchmarkCRDTMerkleDigestCached(b *testing.B) {
	doc := NewDocument("doc:digest", "node-a")
	doc.SetRegister("title", "Zero-Alloc Cached Merkle")
	doc.AddCounter("count", 100)
	_, _ = doc.InsertText("body", 0, "Collaborative CRDT text sequence")
	_ = doc.MerkleDigest()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = doc.MerkleDigest()
	}
}

func BenchmarkRGATextInsertVertexEscapeFree(b *testing.B) {
	rga := NewRGAText()
	rga.Vertices = make([]RGAVertex, 0, 1024)
	var prev HLCTimestamp

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if len(rga.Vertices) == 1024 {
			rga.Vertices = rga.Vertices[:0]
			prev = HLCTimestamp{}
		}
		id := HLCTimestamp{WallMillis: 1700000000000, Logical: uint32(i + 1), NodeID: "bench"}
		rga.InsertVertex(RGAVertex{ID: id, AfterID: prev, Value: 'a'})
		prev = id
	}
}
