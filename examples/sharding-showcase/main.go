package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/sharding"
)

func runDemo() (string, int32, int) {
	ring := sharding.NewConsistentRing(32)
	ring.AddNode("shard-alpha")
	ring.AddNode("shard-beta")
	owner := ring.Locate("tenant-42")
	bucket := sharding.JumpConsistentHash(42, 8)
	moves := sharding.PlanRebalance(32, []string{"shard-alpha", "shard-beta"}, []string{"shard-alpha", "shard-beta", "shard-gamma"})
	return owner, bucket, len(moves)
}

func main() {
	owner, bucket, moves := runDemo()
	fmt.Printf("sharding-showcase owner=%s bucket=%d moves=%d\n", owner, bucket, moves)
}
