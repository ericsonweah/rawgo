package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/eventsource"
)

func runDemo() (eventsource.TimeTravelInspection, []eventsource.StateDiffEntry, error) {
	eng := eventsource.NewEngine(nil)
	_, err := eng.AppendEvents("order-404", 0,
		eventsource.DomainEvent{EventType: "OrderCreated", Payload: map[string]any{"status": "PENDING", "total": 120.0}},
		eventsource.DomainEvent{EventType: "OrderPaid", Payload: map[string]any{"status": "PAID"}},
		eventsource.DomainEvent{EventType: "OrderShipped", Payload: map[string]any{"status": "SHIPPED", "carrier": "RawExpress"}},
	)
	if err != nil {
		return eventsource.TimeTravelInspection{}, nil, err
	}
	_, _ = eng.SaveSnapshot("order-404", 2)
	insp, err := eng.ReplayAtVersion("order-404", 3)
	if err != nil {
		return eventsource.TimeTravelInspection{}, nil, err
	}
	diffs, err := eng.DiffVersions("order-404", 1, 3)
	return insp, diffs, err
}

func main() {
	insp, diffs, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("eventsource-showcase: v=%d snap=%d diffs=%d status=%v\n",
		insp.TargetVersion, insp.SnapshotUsedVer, len(diffs), insp.State["status"])
}
