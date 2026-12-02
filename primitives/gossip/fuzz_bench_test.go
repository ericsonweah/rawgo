package gossip

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

// FuzzDecodeRGS1Datagram verifies that RGS1 wire decoding and HMAC verification
// never panic on arbitrary untrusted UDP datagram bytes.
func FuzzDecodeRGS1Datagram(f *testing.F) {
	secret := []byte("fuzz-hmac-secret")
	msg := SWIMWireMessage{
		MsgType:     swimMsgPing,
		Seq:         42,
		FromID:      "node-1",
		FromAddr:    "127.0.0.1:7001",
		FromTCPAddr: "127.0.0.1:7002",
		Updates: []GossipUpdate{
			{NodeID: "node-2", Addr: "127.0.0.1:7003", Status: StatusAlive, Incarnation: 3},
		},
	}
	if pktPlain, err := EncodeRGS1Datagram(msg, nil, 1400); err == nil {
		f.Add(pktPlain)
	}
	if pktHMAC, err := EncodeRGS1Datagram(msg, secret, 1400); err == nil {
		f.Add(pktHMAC)
	}
	f.Add([]byte("RGS1\x01\x01\x00\x00\x00\x02{}"))
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 65536 {
			return
		}
		_, _ = DecodeRGS1Datagram(data, nil)
		_, _ = DecodeRGS1Datagram(data, secret)
	})
}

func BenchmarkGossipEncodeDecodeDatagram(b *testing.B) {
	secret := []byte("bench-cluster-secret-key-32bytes")
	msg := SWIMWireMessage{
		MsgType:     swimMsgPing,
		Seq:         1001,
		FromID:      "node-alpha",
		FromAddr:    "10.0.1.10:7946",
		FromTCPAddr: "10.0.1.10:7947",
		Updates: []GossipUpdate{
			{NodeID: "node-beta", Addr: "10.0.1.11:7946", Status: StatusAlive, Incarnation: 4},
			{NodeID: "node-gamma", Addr: "10.0.1.12:7946", Status: StatusSuspect, Incarnation: 2},
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		msg.Seq = uint64(i + 1)
		pkt, err := EncodeRGS1Datagram(msg, secret, 1400)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := DecodeRGS1Datagram(pkt, secret); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSWIMDigestMerge(b *testing.B) {
	storeA := NewAntiEntropyStore("node-a")
	storeB := NewAntiEntropyStore("node-b")
	for i := 0; i < 64; i++ {
		k := fmt.Sprintf("svc:endpoint:%03d", i)
		storeA.Put(k, "10.0.0.1:8080", int64(100+i))
		storeB.Put(k, "10.0.0.1:8080", int64(100+i))
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ts := int64(10_000 + i)
		storeA.Put("svc:endpoint:007", "10.0.0.9:8080", ts)
		digA := storeA.ComputeDigest()
		diffs := storeB.DiffBuckets(digA)
		delta := storeA.EntriesForBuckets(diffs)
		storeB.Merge(delta)
		_ = storeB.ComputeDigest()
	}
}

func TestPhiDetectorForgetOnDeadPeerReapAndGracefulTCPShutdown(t *testing.T) {
	ctx := context.Background()
	ag, err := NewClusterAgent(ClusterConfig{
		NodeID:         "node-reaper",
		BindUDPAddr:    "127.0.0.1:0",
		BindTCPAddr:    "127.0.0.1:0",
		SuspectTimeout: 20 * time.Millisecond,
		DeadRetention:  30 * time.Millisecond,
		TCPTimeout:     5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewClusterAgent: %v", err)
	}
	if err := ag.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Record heartbeats for ephemeral peer, transition SUSPECT -> DEAD -> reaped, and verify Phi resets to 0.
	ag.Detector().RecordHeartbeat("ephemeral-peer", 1000)
	ag.Detector().RecordHeartbeat("ephemeral-peer", 1100)
	if phi := ag.Detector().Phi("ephemeral-peer", 2500); phi <= 0 {
		t.Fatalf("expected positive Phi before reap, got %f", phi)
	}
	t0 := time.Now().UTC()
	ag.SWIM().ApplyUpdateAt(GossipUpdate{
		NodeID:      "ephemeral-peer",
		Addr:        "127.0.0.1:59999",
		Status:      StatusSuspect,
		Incarnation: 1,
	}, t0)
	ag.SWIM().SweepTimeouts(t0.Add(25 * time.Millisecond)) // promotes to DEAD
	ag.SWIM().SweepTimeouts(t0.Add(65 * time.Millisecond)) // reaps DEAD peer + calls detector.Forget
	if phi := ag.Detector().Phi("ephemeral-peer", 3000); phi != 0 {
		t.Fatalf("expected Detector.Forget on reaped DEAD peer (phi=0), got %f", phi)
	}

	// Open an idle inbound TCP connection that stalls without sending RGST1 bytes;
	// Shutdown must actively close tracked TCP sockets instead of waiting 5s TCPTimeout.
	stalledConn, err := net.Dial("tcp", ag.TCPAddr())
	if err != nil {
		t.Fatalf("Dial TCP: %v", err)
	}
	defer stalledConn.Close()
	time.Sleep(15 * time.Millisecond)

	shutStart := time.Now()
	shutCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	if err := ag.Shutdown(shutCtx); err != nil {
		t.Fatalf("Shutdown with stalled inbound TCP conn failed: %v", err)
	}
	if elapsed := time.Since(shutStart); elapsed > 400*time.Millisecond {
		t.Fatalf("expected immediate deterministic TCP socket drain on Shutdown, took %s", elapsed)
	}

	var out, errOut bytes.Buffer
	if code := RunCLI(ctx, []string{"self-test", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("RunCLI self-test exit=%d stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"ok":true`) {
		t.Fatalf("expected ok:true, got %s", out.String())
	}
}
