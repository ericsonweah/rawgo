package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/timedauto"
)

func runReport() (map[string]any, error) {
	ta := &timedauto.TimedAutomaton{
		Clocks: []string{"x", "y"},
		Locations: []timedauto.Location{
			{Name: "idle"},
			{Name: "waiting", Invariants: []timedauto.ClockConstraint{{Clock: "x", Op: "<=", Bound: 5}}},
			{Name: "committed"},
			{Name: "timeout_violation"},
		},
		InitialLocation: "idle",
		Edges: []timedauto.Edge{
			{Source: "idle", Target: "waiting", Action: "send_req", Resets: []string{"x", "y"}},
			{
				Source: "waiting",
				Target: "committed",
				Action: "recv_ack",
				Guards: []timedauto.ClockConstraint{
					{Clock: "x", Op: ">=", Bound: 2},
					{Clock: "y", Op: "<=", Bound: 5},
				},
			},
			{
				Source: "waiting",
				Target: "timeout_violation",
				Action: "late_ack",
				Guards: []timedauto.ClockConstraint{{Clock: "x", Op: ">=", Bound: 8}},
			},
		},
	}

	committed, err := timedauto.VerifyTimedReachability(ta, "committed")
	if err != nil {
		return nil, err
	}
	violation, err := timedauto.VerifyTimedReachability(ta, "timeout_violation")
	if err != nil {
		return nil, err
	}

	return map[string]any{
		"subsystem": "timedauto",
		"committed": committed,
		"violation": violation,
	}, nil
}

func main() {
	rep, err := runReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
