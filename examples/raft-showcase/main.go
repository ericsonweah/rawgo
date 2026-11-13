package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ericsonweah/rawgo/primitives/raft"
)

func runShowcase() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	baseDir, err := os.MkdirTemp("", "rawgo-raft-showcase-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(baseDir)

	nodeIDs := []string{"node-a", "node-b", "node-c"}
	nodes := make(map[string]*raft.Node, 3)
	trs := make(map[string]*raft.TCPTransport, 3)
	addrs := make(map[string]string, 3)
	secret := "showcase-raft-cluster-hmac-secret"

	closeAll := func() {
		for _, tr := range trs {
			_ = tr.Close()
		}
		for _, n := range nodes {
			_ = n.Close()
		}
	}

	for _, id := range nodeIDs {
		n, err := raft.OpenNode(raft.Config{
			NodeID:           id,
			Peers:            nodeIDs,
			DataDir:          filepath.Join(baseDir, id),
			WALOptions:       raft.WALOptions{SyncPolicy: raft.SyncAlways},
			PreVote:          true,
			LeaseReadEnabled: true,
			LeaseDuration:    2 * time.Second,
		})
		if err != nil {
			closeAll()
			return "", err
		}
		nodes[id] = n
		tr, err := raft.NewTCPTransport(n, raft.TCPTransportConfig{
			NodeID:        id,
			ListenAddr:    "127.0.0.1:0",
			ClusterSecret: secret,
		})
		if err != nil {
			closeAll()
			return "", err
		}
		n.SetTransport(tr)
		trs[id] = tr
		addrs[id] = tr.Addr()
	}
	for _, tr := range trs {
		tr.SetPeers(addrs)
	}

	leader := nodes["node-a"]
	if err := leader.Campaign(ctx); err != nil {
		closeAll()
		return "", err
	}

	res1, err := leader.Propose(ctx, raft.CommandOp{
		Op:          "kv_put",
		Key:         "cluster:epoch",
		Value:       []byte("epoch-42"),
		ClientID:    "showcase-client",
		SequenceNum: 1,
	})
	if err != nil {
		closeAll()
		return "", err
	}
	// Retry identical (ClientID, SequenceNum) -> idempotently deduplicated
	resDup, err := leader.Propose(ctx, raft.CommandOp{
		Op:          "kv_put",
		Key:         "cluster:epoch",
		Value:       []byte("epoch-42"),
		ClientID:    "showcase-client",
		SequenceNum: 1,
	})
	if err != nil || !resDup.Deduplicated || resDup.Index != res1.Index {
		closeAll()
		return "", fmt.Errorf("expected deduplicated session retry, got %+v err=%v", resDup, err)
	}

	lock, err := leader.AcquireLock(ctx, "scheduler:leader", "node-a", 15*time.Second, nil)
	if err != nil {
		closeAll()
		return "", err
	}
	if _, err := leader.TakeSnapshot(0); err != nil {
		closeAll()
		return "", err
	}
	val, readIdx, _, err := leader.LinearizableGet(ctx, "cluster:epoch")
	closeAll()
	if err != nil {
		return "", err
	}

	insp, err := raft.InspectWALDir(filepath.Join(baseDir, "node-a"))
	if err != nil || !insp.HasSnapshot {
		return "", fmt.Errorf("expected durable WAL snapshot, got insp=%+v err=%v", insp, err)
	}

	return fmt.Sprintf("leader=%s val=%s readIdx=%d fencingToken=%d snapIdx=%d transport=tcp+hmac",
		"node-a", string(val), readIdx, lock.FencingToken, insp.SnapshotMetadata.LastIncludedIndex), nil
}

func main() {
	out, err := runShowcase()
	if err != nil {
		panic(err)
	}
	fmt.Println(out)
}
