package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/crdt"
)

func RunShowcase() (string, error) {
	docA := crdt.NewDocument("doc:collab", "replica-a")
	docB := crdt.NewDocument("doc:collab", "replica-b")

	docA.SetRegister("status", "published")
	docA.AddCounter("views", 42)
	docA.AddSetElement("tags", "crdt")
	if _, err := docA.InsertText("content", 0, "Zero-Dependency "); err != nil {
		return "", err
	}

	docB.ApplyDelta(docA.ExportDeltaSince(docB.VClock))
	docB.AddCounter("views", 8)
	docB.AddSetElement("tags", "mesh")
	if _, err := docB.InsertText("content", 16, "CRDTs"); err != nil {
		return "", err
	}

	docA.ApplyDelta(docB.ExportDeltaSince(docA.VClock))
	return fmt.Sprintf("converged=%v views=%d text=%q tags=%d",
		docA.MerkleDigest() == docB.MerkleDigest(),
		docA.CounterValue("views"),
		docA.TextValue("content"),
		len(docA.SetElements("tags")),
	), nil
}

func main() {
	out, err := RunShowcase()
	if err != nil {
		panic(err)
	}
	fmt.Println(out)
}
