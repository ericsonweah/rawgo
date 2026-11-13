package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/ipa"
)

func runShowcase() error {
	params, err := ipa.DefaultIPAParams(8)
	if err != nil {
		return err
	}
	a := []int64{3, 1, 4, 1, 5, 9, 2, 6}
	b := []int64{2, 7, 1, 8, 2, 8, 1, 8}
	proof, err := ipa.ProveInnerProduct(params, a, b)
	if err != nil {
		return err
	}
	if !ipa.VerifyInnerProduct(params, proof) {
		return fmt.Errorf("IPA verification failed")
	}
	rp, err := ipa.ProveRangeBitDecomposition(params, 173, 42)
	if err != nil {
		return err
	}
	if !ipa.VerifyRangeBitDecomposition(params, rp) {
		return fmt.Errorf("range proof verification failed")
	}
	fmt.Printf("IPA innerProduct=%d rounds=%d rangeProofBits=%d verified=true\n",
		proof.InnerProduct, proof.Rounds, rp.BitLength)
	return nil
}

func main() {
	if err := runShowcase(); err != nil {
		panic(err)
	}
}
