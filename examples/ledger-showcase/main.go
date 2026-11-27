package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/ledger"
)

func runDemo() (int64, bool, error) {
	eng := ledger.NewEngine()
	if _, err := eng.Mint("mint-1", "alice", 5000); err != nil {
		return 0, false, err
	}
	if _, err := eng.CommitTransaction(ledger.Transaction{
		TxID: "pay-1",
		Postings: []ledger.Posting{
			{AccountID: "alice", Type: ledger.EntryDebit, AmountCents: 1500},
			{AccountID: "bob", Type: ledger.EntryCredit, AmountCents: 1500},
		},
	}); err != nil {
		return 0, false, err
	}
	blk := eng.SealBlock()
	proof := eng.ProveAccount("bob")
	return eng.Balance("bob"), ledger.VerifyProof(proof, blk.StateRoot), nil
}

func main() {
	bal, ok, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("BobBalance=%d MerkleProofVerified=%v\n", bal, ok)
}
