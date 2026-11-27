package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/oram"
)

func runShowcase() (string, string, int, error) {
	tree := oram.NewPathORAM(4, 4, 16, 16)
	_, _, err := tree.Access(true, 3, []byte("oblivious-val-03"))
	if err != nil {
		return "", "", 0, err
	}
	out, _, err := tree.Access(false, 3, nil)
	if err != nil {
		return "", "", 0, err
	}

	db := [][]byte{[]byte("rec-0000"), []byte("rec-1111"), []byte("rec-2222")}
	q0, q1, err := oram.GenerateTwoServerPIRQueries(3, 1)
	if err != nil {
		return "", "", 0, err
	}
	pirRec := oram.ReconstructPIRBlock(oram.AnswerPIRQuery(db, q0), oram.AnswerPIRQuery(db, q1))

	sse := oram.NewSSEIndex()
	td := oram.DeriveSSETrapdoor([]byte("secret-master-key"), "tag:confidential")
	sse.AddEncryptedPosting(td, "doc-1")
	sse.AddEncryptedPosting(td, "doc-2")
	hits := sse.SearchTrapdoor(td)
	return string(out), string(pirRec), len(hits), nil
}

func main() {
	oramVal, pirVal, sseHits, err := runShowcase()
	if err != nil {
		panic(err)
	}
	fmt.Printf("ORAM=%q PIR=%q SSEHits=%d\n", oramVal, pirVal, sseHits)
}
