package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/zkp"
)

func runDemo() (uint64, bool, error) {
	c := zkp.NewCircuit()
	wProd := c.AllocPublic() // 1
	wA := c.AllocSecret()    // 2
	wB := c.AllocSecret()    // 3
	// Prove knowledge of factors a * b = 91 (7 * 13)
	c.AddConstraint(map[int]uint64{wA: 1}, map[int]uint64{wB: 1}, map[int]uint64{wProd: 1})

	pf, err := c.Prove([]uint64{1, 91, 7, 13})
	if err != nil {
		return 0, false, err
	}
	err = c.Verify(pf)
	return pf.Tau, err == nil, nil
}

func main() {
	tau, ok, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("zkp-showcase tau=%d verified=%v\n", tau, ok)
}
