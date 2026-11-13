package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/twopc"
)

func runDemo() (twopc.TxState, int, error) {
	coord := twopc.NewCoordinator()
	rec, err := coord.Execute("tx-demo-1", []twopc.Participant{
		{ID: "billing", Prepare: func(string) (bool, error) { return true, nil }},
		{ID: "shipping", Prepare: func(string) (bool, error) { return true, nil }},
	})
	if err != nil {
		return "", 0, err
	}
	return rec.State, len(coord.WAL()), nil
}

func main() {
	st, walLen, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("twopc-showcase state=%s wal_entries=%d\n", st, walLen)
}
