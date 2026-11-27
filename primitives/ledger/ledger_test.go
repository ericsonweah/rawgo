package ledger

import (
	"errors"
	"testing"
)

func TestMerklePatriciaTrieProofsDoubleEntryLedgerAndSmartContractVM(t *testing.T) {
	eng := NewEngine()

	// 1. Register a deterministic Smart-Contract requiring >= 2 quorum signatures AND tx amount <= 50,000 cents
	eng.RegisterContract(ContractProgram{
		Name:     "escrow_quorum_guard",
		GasLimit: 50,
		Instructions: []Instruction{
			{Op: OpLoadSignatures},
			{Op: OpPushInt, OperandInt: 2},
			{Op: OpGTE},
			{Op: OpPushInt, OperandInt: 50000},
			{Op: OpLoadTxAmount},
			{Op: OpGTE},
			{Op: OpAnd},
			{Op: OpAssertTrue},
		},
	})

	// 2. Mint 100,000 cents ($1,000.00) into escrow_vault
	if _, err := eng.Mint("tx-mint-1", "escrow_vault", 100000); err != nil {
		t.Fatalf("Mint failed: %v", err)
	}

	// 3. Reject unbalanced postings
	_, err := eng.CommitTransaction(Transaction{
		TxID: "tx-unbalanced",
		Postings: []Posting{
			{AccountID: "escrow_vault", Type: EntryDebit, AmountCents: 1000},
			{AccountID: "merchant_a", Type: EntryCredit, AmountCents: 900},
		},
	})
	if !errors.Is(err, ErrUnbalancedPostings) {
		t.Fatalf("expected ErrUnbalancedPostings, got %v", err)
	}

	// 4. Reject contract violation (only 1 signature instead of required 2)
	_, err = eng.CommitTransaction(Transaction{
		TxID:       "tx-no-quorum",
		Contract:   "escrow_quorum_guard",
		Signatures: []string{"sig-alice"},
		Postings: []Posting{
			{AccountID: "escrow_vault", Type: EntryDebit, AmountCents: 25000},
			{AccountID: "merchant_a", Type: EntryCredit, AmountCents: 25000},
		},
	})
	if !errors.Is(err, ErrContractRejected) {
		t.Fatalf("expected ErrContractRejected, got %v", err)
	}

	// 5. Commit valid multi-signature contract transfer of 25,000 cents
	txOK, err := eng.CommitTransaction(Transaction{
		TxID:       "tx-quorum-ok",
		Contract:   "escrow_quorum_guard",
		Signatures: []string{"sig-alice", "sig-bob"},
		Postings: []Posting{
			{AccountID: "escrow_vault", Type: EntryDebit, AmountCents: 25000},
			{AccountID: "merchant_a", Type: EntryCredit, AmountCents: 25000},
		},
	})
	if err != nil {
		t.Fatalf("CommitTransaction valid failed: %v", err)
	}
	if eng.Balance("escrow_vault") != 75000 || eng.Balance("merchant_a") != 25000 || txOK.GasUsed != 8 {
		t.Fatalf("unexpected balances or gas: escrow=%d merchant=%d gas=%d",
			eng.Balance("escrow_vault"), eng.Balance("merchant_a"), txOK.GasUsed)
	}

	// 6. Seal Block & Verify Merkle-Patricia Inclusion and Exclusion Proofs
	blk := eng.SealBlock()
	if blk.Height != 1 || len(blk.Transactions) != 2 {
		t.Fatalf("unexpected sealed block: %+v", blk)
	}

	incProof := eng.ProveAccount("merchant_a")
	if !incProof.Exists || string(incProof.Value) != "25000" || !VerifyProof(incProof, blk.StateRoot) {
		t.Fatalf("inclusion proof verification failed: %+v", incProof)
	}
	// Tampering with proof value must fail verification
	tampered := incProof
	tampered.Value = []byte("999999")
	if VerifyProof(tampered, blk.StateRoot) {
		t.Fatalf("expected tampered Merkle proof to fail verification")
	}

	excProof := eng.ProveAccount("non_existent_account")
	if excProof.Exists || !VerifyProof(excProof, blk.StateRoot) {
		t.Fatalf("exclusion proof verification failed: %+v", excProof)
	}
}
