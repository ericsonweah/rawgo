package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/petri"
)

func runDemo() (map[string]any, error) {
	net := petri.NewNet("checkout-saga-petri-net")
	net.AddPlace("order_created", 1, 1, false)
	net.AddPlace("payment_reserved", 0, 1, false)
	net.AddPlace("inventory_locked", 0, 1, false)
	net.AddPlace("order_completed", 0, 1, true)

	net.AddTransition("reserve_payment", map[string]int{"order_created": 1}, map[string]int{"payment_reserved": 1}, nil)
	net.AddTransition("lock_inventory", map[string]int{"payment_reserved": 1}, map[string]int{"inventory_locked": 1}, nil)
	net.AddTransition("finalize_order", map[string]int{"inventory_locked": 1}, map[string]int{"order_completed": 1}, nil)

	report := net.Explore(1000, petri.InvariantSpec{
		Name:      "single_token_conservation",
		Places:    []string{"order_created", "payment_reserved", "inventory_locked", "order_completed"},
		MaxTokens: 1,
	})

	return map[string]any{
		"net":                 net.Name,
		"deadlock_free":       report.DeadlockFree,
		"invariants_verified": report.InvariantsVerified,
		"reachable_states":    report.ReachableStates,
		"report":              report,
	}, nil
}

func main() {
	res, err := runDemo()
	if err != nil {
		fmt.Fprintf(os.Stderr, "petri-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
