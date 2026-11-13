package main

import (
	"context"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/raft"
)

func runShowcase() (string, error) {
	ctx := context.Background()
	cluster := raft.NewCluster([]string{"node-a", "node-b", "node-c"}, raft.Config{
		PreVote:          true,
		LeaseReadEnabled: true,
		LeaseDuration:    2 * time.Second,
	})
	leader := cluster.Nodes["node-a"]
	if err := leader.Campaign(ctx); err != nil {
		return "", err
	}
	if _, err := leader.ProposeKV(ctx, "cluster:epoch", []byte("epoch-42")); err != nil {
		return "", err
	}
	lock, err := leader.AcquireLock(ctx, "scheduler:leader", "node-a", 15*time.Second, nil)
	if err != nil {
		return "", err
	}
	val, readIdx, _, err := leader.LinearizableGet(ctx, "cluster:epoch")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("leader=%s val=%s readIdx=%d fencingToken=%d", leader.Status().NodeID, string(val), readIdx, lock.FencingToken), nil
}

func main() {
	out, err := runShowcase()
	if err != nil {
		panic(err)
	}
	fmt.Println(out)
}
