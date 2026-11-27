package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/vass"
)

func runShowcase() error {
	net := &vass.VASSNet{
		Places:      []string{"Idle", "CriticalSection", "Mutex"},
		Transitions: []string{"Acquire", "Release"},
		Pre: [][]int{
			{1, 0, 1},
			{0, 1, 0},
		},
		Post: [][]int{
			{0, 1, 0},
			{1, 0, 1},
		},
		Initial: []int{2, 0, 1},
	}
	rep, err := vass.BuildKarpMillerTree(net, 500)
	if err != nil {
		return err
	}
	if !rep.Bounded || !rep.DeadlockFree || rep.PlaceBounds[1] != 1 {
		return fmt.Errorf("unexpected VASS report: %+v", rep)
	}
	fmt.Printf("VASS nodes=%d bounded=%v deadlockFree=%v invariants=%d\n",
		rep.TreeNodes, rep.Bounded, rep.DeadlockFree, len(rep.PlaceInvariants))
	return nil
}

func main() {
	if err := runShowcase(); err != nil {
		panic(err)
	}
}
