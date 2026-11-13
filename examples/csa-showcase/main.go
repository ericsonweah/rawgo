package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/csa"
)

func main() {
	idx := csa.BuildCSA([]byte("ACGTACGT_GATTACA_ACGTACGT"), 4)
	lrs, lrsLen := idx.LongestRepeatedSubstring()
	mems := idx.FindMaximalExactMatches([]byte("TT_GATTACA_GG"), 5)
	fmt.Printf("CSA LRS=%q (len=%d), MEMs=%+v\n", lrs, lrsLen, mems)
}
