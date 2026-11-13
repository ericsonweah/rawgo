package main

import (
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/dkg"
)

func main() {
	params := dkg.DefaultSafePrimeGroup()
	res, err := dkg.RunJointFeldmanDKG(params, 3, 5, map[int]bool{5: true})
	if err != nil {
		fmt.Fprintf(os.Stderr, "dkg error: %v\n", err)
		os.Exit(1)
	}
	sig, err := dkg.ThresholdSignSchnorr(params, res.JointPublicKey, 3, res.ParticipantShares[:3], []byte("epoch-beacon-seed"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "sign error: %v\n", err)
		os.Exit(1)
	}
	ok := dkg.VerifySchnorrSignature(params, res.JointPublicKey, []byte("epoch-beacon-seed"), sig)
	fmt.Printf("Joint-Feldman DKG 3-of-5: qualified=%v disqualified=%v verified=%v\n",
		res.QualifiedDealers, res.DisqualifiedNodes, ok)
}
