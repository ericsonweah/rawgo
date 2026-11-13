package actor

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRemoteTCPTransportAskBackpressureAuthAndUncertainDelivery(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	secret := []byte("rawgo-actor-ract1-secret")
	sysA := NewSystem("node-a")
	defer sysA.Shutdown(context.Background())
	sysB := NewSystem("node-b")
	defer sysB.Shutdown(context.Background())

	trA := NewTCPTransport(TCPTransportConfig{
		BindAddr:      "127.0.0.1:0",
		ClusterSecret: secret,
		MaxFrameBytes: 64 << 10,
	})
	trB := NewTCPTransport(TCPTransportConfig{
		BindAddr:      "127.0.0.1:0",
		ClusterSecret: secret,
		MaxFrameBytes: 64 << 10,
	})
	if err := trA.Start(ctx); err != nil {
		t.Fatalf("trA.Start: %v", err)
	}
	if err := trB.Start(ctx); err != nil {
		t.Fatalf("trB.Start: %v", err)
	}
	sysA.AttachTCPTransport(trA)
	sysB.AttachTCPTransport(trB)

	trA.RegisterPeer("node-b", trB.Addr())
	trB.RegisterPeer("node-a", trA.Addr())

	// 1. Cross-node Ask over real TCP ("RACT1") to both spawned actor and remote virtual grain
	echoPID, err := sysB.Spawn("echo", FromFunc(func(c *Context) {
		if m, ok := c.Message().(string); ok {
			c.Respond("ack:" + m)
		}
	}))
	if err != nil {
		t.Fatalf("sysB.Spawn echo: %v", err)
	}

	reply, err := sysA.Ask(ctx, echoPID, "ping-over-tcp", 2*time.Second)
	if err != nil || reply != "ack:ping-over-tcp" {
		t.Fatalf("expected cross-node TCP Ask reply 'ack:ping-over-tcp', got %v err=%v", reply, err)
	}

	sysB.RegisterGrainKind("accumulator", FromProducer(func() Actor {
		sum := 0.0
		return ActorFunc(func(c *Context) {
			if v, ok := c.Message().(float64); ok {
				sum += v
				c.Respond(sum)
			}
		})
	}))
	remoteGrain := PID{Node: "node-b", ID: "grain:accumulator/acct-7"}
	r1, err := sysA.Ask(ctx, remoteGrain, 12.5, 2*time.Second)
	if err != nil || r1 != 12.5 {
		t.Fatalf("expected remote grain Ask 12.5, got %v err=%v", r1, err)
	}
	r2, err := sysA.Ask(ctx, remoteGrain, 7.5, 2*time.Second)
	if err != nil || r2 != 20.0 {
		t.Fatalf("expected remote grain Ask 20.0, got %v err=%v", r2, err)
	}

	// 2. Remote mailbox backpressure propagated synchronously via RACT1 transport ACK
	blockCh := make(chan struct{})
	slowPID, err := sysB.Spawn("slow", FromFunc(func(c *Context) {
		if _, isStart := c.Message().(Started); isStart {
			return
		}
		<-blockCh
	}).WithMailboxCapacity(1))
	if err != nil {
		t.Fatalf("sysB.Spawn slow: %v", err)
	}
	// Message 1 enters Receive and blocks; Message 2 fills normalQueue (cap=1); Message 3 hits ErrMailboxFull!
	var sawFull bool
	for i := 0; i < 8; i++ {
		if sendErr := sysA.Send(slowPID, "load"); errors.Is(sendErr, ErrMailboxFull) {
			sawFull = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(blockCh)
	if !sawFull {
		t.Fatalf("expected remote ErrMailboxFull backpressure across TCP transport")
	}

	// 3. Wrong HMAC-SHA256 secret rejected
	rogueTr := NewTCPTransport(TCPTransportConfig{
		ClusterSecret: []byte("wrong-secret"),
	})
	defer rogueTr.Close()
	rogueTr.RegisterPeer("node-b", trB.Addr())
	err = rogueTr.SendEnvelope(RemoteEnvelope{
		Target:  echoPID,
		Payload: []byte(`"spoof"`),
	})
	if !errors.Is(err, ErrRemoteAuthFailed) {
		t.Fatalf("expected ErrRemoteAuthFailed for rogue secret, got %v", err)
	}
	if trB.Stats().AuthFailures == 0 {
		t.Fatalf("expected trB AuthFailures >= 1, got %+v", trB.Stats())
	}

	// 4. Mid-flight TCP disconnect after frame write -> explicit *UncertainDeliveryError
	dropLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("dropLn Listen: %v", err)
	}
	defer dropLn.Close()
	go func() {
		c, acceptErr := dropLn.Accept()
		if acceptErr != nil {
			return
		}
		// Read the RACT1 envelope off the wire, then abruptly close before sending transport ACK!
		_, _ = DecodeRACT1Envelope(c, secret, 64<<10)
		_ = c.Close()
	}()

	trA.RegisterPeer("node-drop", dropLn.Addr().String())
	dropErr := sysA.Send(PID{Node: "node-drop", ID: "worker"}, "non-idempotent-charge")
	if !errors.Is(dropErr, ErrUncertainDelivery) {
		t.Fatalf("expected ErrUncertainDelivery on post-write socket close, got %v", dropErr)
	}
	var ude *UncertainDeliveryError
	if !errors.As(dropErr, &ude) || ude.BytesWritten <= 0 {
		t.Fatalf("expected *UncertainDeliveryError with BytesWritten > 0, got %+v", dropErr)
	}
	if sysA.Stats().RemoteUncertainTotal == 0 {
		t.Fatalf("expected RemoteUncertainTotal >= 1, got %+v", sysA.Stats())
	}
}

func TestHierarchicalEscalationRecursiveStopSingleFlightGrainPassivationAndBoundedDeadLetters(t *testing.T) {
	sys := NewSystemWithOptions("local-v2", SystemOptions{
		MaxDeadLetters: 8,
	})

	// 1. DirectiveEscalate: child panic escalates to parent supervisor, which restarts itself
	parentRestarted := make(chan EscalatedFailure, 1)
	childReady := make(chan PID, 2)

	childProps := FromFunc(func(c *Context) {
		if c.Message() == "explode" {
			panic("fatal-db-corruption")
		}
	})

	parentProps := FromProducer(func() Actor {
		return ActorFunc(func(c *Context) {
			switch m := c.Message().(type) {
			case Started:
				cp, err := c.SpawnChild("db-worker", childProps)
				if err == nil {
					childReady <- cp
				}
			case Restarting:
				if ef, ok := m.Reason.(EscalatedFailure); ok {
					select {
					case parentRestarted <- ef:
					default:
					}
				}
				cp, err := c.SpawnChild("db-worker", childProps)
				if err == nil {
					childReady <- cp
				}
			}
		})
	}).WithSupervisor(SupervisorStrategy{
		Kind:       StrategyOneForOne,
		MaxRetries: 5,
		Within:     time.Minute,
		Decider: func(reason any) SupervisorDirective {
			// Escalate child failures up to parent; when parent handles EscalatedFailure, parent's root default restarts parent!
			if reason == "fatal-db-corruption" {
				return DirectiveEscalate
			}
			return DirectiveRestart
		},
	})

	supPID, err := sys.Spawn("supervisor", parentProps)
	if err != nil {
		t.Fatalf("Spawn supervisor: %v", err)
	}

	var firstChild PID
	select {
	case firstChild = <-childReady:
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for initial child spawn")
	}

	_ = sys.Send(firstChild, "explode")

	select {
	case ef := <-parentRestarted:
		if ef.Child != firstChild || ef.Reason != "fatal-db-corruption" {
			t.Fatalf("unexpected EscalatedFailure: %+v", ef)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for DirectiveEscalate parent restart")
	}

	// Wait for replacement child after parent restart, then verify recursive bottom-up Stop order
	var secondChild PID
	select {
	case secondChild = <-childReady:
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for respawned child")
	}
	_ = secondChild

	var stopOrderMu sync.Mutex
	var stopOrder []string
	treeParent, _ := sys.Spawn("tree-root", FromFunc(func(c *Context) {
		switch c.Message().(type) {
		case Started:
			_, _ = c.SpawnChild("leaf", FromFunc(func(lc *Context) {
				if _, ok := lc.Message().(Stopping); ok {
					stopOrderMu.Lock()
					stopOrder = append(stopOrder, "leaf")
					stopOrderMu.Unlock()
				}
			}))
		case Stopping:
			stopOrderMu.Lock()
			stopOrder = append(stopOrder, "root")
			stopOrderMu.Unlock()
		}
	}))
	// Ensure Started ran and spawned leaf
	time.Sleep(25 * time.Millisecond)
	if err := sys.Stop(treeParent); err != nil {
		t.Fatalf("Stop(treeParent): %v", err)
	}
	stopOrderMu.Lock()
	gotOrder := append([]string(nil), stopOrder...)
	stopOrderMu.Unlock()
	if len(gotOrder) != 2 || gotOrder[0] != "leaf" || gotOrder[1] != "root" {
		t.Fatalf("expected bottom-up stop order [leaf root], got %v", gotOrder)
	}
	_ = sys.Stop(supPID)

	// 2. Single-flight cold virtual grain activation + IdleTimeout passivation & reactivation
	var coldActivations atomic.Int32
	var passivations atomic.Int32
	sys.RegisterGrainKindWithOptions("session", FromProducer(func() Actor {
		coldActivations.Add(1)
		hits := 0
		return ActorFunc(func(c *Context) {
			switch c.Message().(type) {
			case Passivating:
				passivations.Add(1)
			case string:
				hits++
				c.Respond(hits)
			}
		})
	}), GrainOptions{
		IdleTimeout: 40 * time.Millisecond,
	})

	gPID := sys.GrainPID("session", "u-99")
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, askErr := sys.Ask(context.Background(), gPID, "touch", time.Second); askErr != nil {
				t.Errorf("concurrent grain Ask error: %v", askErr)
			}
		}()
	}
	wg.Wait()
	if coldActivations.Load() != 1 {
		t.Fatalf("expected single-flight cold grain Producer() count == 1, got %d", coldActivations.Load())
	}

	time.Sleep(60 * time.Millisecond)
	if n := sys.SweepIdleGrains(time.Now().UTC()); n != 1 || passivations.Load() != 1 {
		t.Fatalf("expected 1 passivated grain and Passivating{} delivery, got swept=%d passivations=%d", n, passivations.Load())
	}

	// Reactivate transparently on next message
	val, err := sys.Ask(context.Background(), gPID, "touch", time.Second)
	if err != nil || val.(int) != 1 || coldActivations.Load() != 2 {
		t.Fatalf("expected clean grain reactivation (hits=1, activations=2), got val=%v activations=%d err=%v",
			val, coldActivations.Load(), err)
	}

	// 3. Bounded circular dead-letter ring (MaxDeadLetters = 8)
	for i := 0; i < 25; i++ {
		_ = sys.Send(PID{Node: "local-v2", ID: "missing"}, i)
	}
	dls := sys.DeadLetters()
	st := sys.Stats()
	if len(dls) != 8 || st.DeadLettersEvicted == 0 {
		t.Fatalf("expected bounded 8 dead letters with evictions > 0, got len=%d stats=%+v", len(dls), st)
	}
	if dls[len(dls)-1].Message.(int) != 24 {
		t.Fatalf("expected newest dead letter to be 24, got %v", dls[len(dls)-1].Message)
	}

	// 4. Deterministic System.Shutdown(ctx)
	if err := sys.Shutdown(context.Background()); err != nil {
		t.Fatalf("sys.Shutdown: %v", err)
	}
	if _, err := sys.Spawn("post-shutdown", FromFunc(func(*Context) {})); !errors.Is(err, ErrSystemShuttingDown) {
		t.Fatalf("expected ErrSystemShuttingDown after Shutdown, got %v", err)
	}
}
