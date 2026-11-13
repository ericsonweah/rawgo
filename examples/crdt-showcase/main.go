package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/ericsonweah/rawgo/primitives/crdt"
)

func RunShowcase() (string, error) {
	storeDir, err := os.MkdirTemp("", "rawgo-crdt-showcase-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(storeDir)

	storeA, err := crdt.OpenDocumentStoreWithOptions(storeDir, crdt.StoreOptions{
		NodeID:     "replica-a",
		SyncWrites: true,
	})
	if err != nil {
		return "", err
	}

	const secret = "rawgo-wave3-crdt-hmac-secret"
	nodeA := crdt.NewSyncNode(crdt.SyncNodeConfig{
		NodeID:        "replica-a",
		ClusterSecret: secret,
		Store:         storeA,
	})
	nodeB := crdt.NewSyncNode(crdt.SyncNodeConfig{
		NodeID:        "replica-b",
		ClusterSecret: secret,
	})
	nodeC := crdt.NewSyncNode(crdt.SyncNodeConfig{
		NodeID:        "replica-c",
		ClusterSecret: secret,
	})
	defer func() {
		_ = nodeC.Close()
		_ = nodeB.Close()
		_ = nodeA.Close()
		_ = storeA.Close()
	}()

	addrB, err := nodeB.StartTCP("127.0.0.1:0")
	if err != nil {
		return "", err
	}
	addrA, err := nodeA.StartTCP("127.0.0.1:0")
	if err != nil {
		return "", err
	}

	docA := nodeA.GetOrCreateDocument("doc:collab")
	docA.SetRegister("status", "published")
	docA.AddCounter("views", 42)
	docA.AddAWSetElement("tags", "crdt")
	docA.AddAWSetElement("tags", "legacy")
	docA.RemoveAWSetElement("tags", "legacy") // tombstone-free CausalContext AWSet removal
	if _, err := docA.InsertText("content", 0, "Zero-Third-Party-Dependency "); err != nil {
		return "", err
	}
	if _, err := docA.DeleteText("content", 5, 12); err != nil { // remove "Third-Party-" -> "Zero-Dependency "
		return "", err
	}
	if err := storeA.SaveDocument(docA); err != nil {
		return "", err
	}

	docB := nodeB.GetOrCreateDocument("doc:collab")
	docB.AddCounter("views", 8)
	docB.AddAWSetElement("tags", "mesh")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Bidirectional RCRD1 framed TCP delta sync between replica-a and replica-b
	rep1, err := nodeA.SyncDocumentTCP(ctx, addrB, "doc:collab")
	if err != nil {
		return "", err
	}
	if _, err := docB.InsertText("content", 16, "CRDTs"); err != nil {
		return "", err
	}
	rep2, err := nodeB.SyncDocumentTCP(ctx, addrA, "doc:collab")
	if err != nil {
		return "", err
	}
	// Repeat sync verifies 1-RTT Merkle short-circuit (0 ops transferred)
	repShort, err := nodeA.SyncDocumentTCP(ctx, addrB, "doc:collab")
	if err != nil {
		return "", err
	}

	// 2. Compact OpLog on replica-a and verify lagging replica-c converges via automatic full-state fallback
	_ = docA.CompactOpLog(docA.VClock.Clone())
	repFallback, err := nodeC.SyncDocumentTCP(ctx, addrA, "doc:collab")
	if err != nil {
		return "", err
	}
	docC := nodeC.GetOrCreateDocument("doc:collab")

	// 3. Close nodeA + storeA, inspect RWCRDWL1 WAL directory, and reopen DocumentStore to verify durability
	_ = nodeA.Close()
	if err := storeA.Close(); err != nil {
		return "", err
	}
	insp, err := crdt.InspectStoreDir(storeDir)
	if err != nil {
		return "", err
	}
	reopened, err := crdt.OpenDocumentStore(storeDir)
	if err != nil {
		return "", err
	}
	defer func() { _ = reopened.Close() }()
	recoveredDoc, ok := reopened.GetDocument("doc:collab")
	if !ok {
		return "", fmt.Errorf("expected doc:collab in reopened DocumentStore")
	}

	allConverged := rep1.Converged && rep2.Converged && repShort.ShortCircuited &&
		repFallback.FullStateUsed &&
		docA.MerkleDigest() == docB.MerkleDigest() &&
		docA.MerkleDigest() == docC.MerkleDigest() &&
		recoveredDoc.MerkleDigest() == docA.MerkleDigest() &&
		insp.WALMagicValid

	return fmt.Sprintf("converged=%v short_circuit=%v fallback=%v wal_valid=%v views=%d text=%q aw_tags=%v",
		allConverged,
		repShort.ShortCircuited,
		repFallback.FullStateUsed,
		insp.WALMagicValid,
		recoveredDoc.CounterValue("views"),
		recoveredDoc.TextValue("content"),
		recoveredDoc.AWSetElements("tags"),
	), nil
}

func main() {
	out, err := RunShowcase()
	if err != nil {
		panic(err)
	}
	fmt.Println(out)
}
