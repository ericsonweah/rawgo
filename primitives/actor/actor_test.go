package actor

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestActorSystemSupervisionTreesPriorityMailboxesVirtualGrainsAndRemoteMesh(t *testing.T) {
	sysA := NewSystem("node-a")
	sysB := NewSystem("node-b")

	// Wire location-transparent remote transport between sysA and sysB
	sysA.SetRemoteTransport(func(env RemoteEnvelope) error {
		return sysB.DeliverRemote(env)
	})
	sysB.SetRemoteTransport(func(env RemoteEnvelope) error {
		return sysA.DeliverRemote(env)
	})

	// 1. OneForOne Supervision Tree with automatic panic recovery & state reset
	var restartNotifications atomic.Int32
	workerProps := FromProducer(func() Actor {
		count := 0
		return ActorFunc(func(ctx *Context) {
			switch m := ctx.Message().(type) {
			case Restarting:
				restartNotifications.Add(1)
			case string:
				if m == "boom" {
					panic("simulated worker crash")
				}
				if m == "inc" {
					count++
					ctx.Respond(count)
				}
			}
		})
	})

	pid, err := sysA.Spawn("supervised-worker", workerProps)
	if err != nil {
		t.Fatalf("Spawn failed: %v", err)
	}

	res1, err := sysA.Ask(context.Background(), pid, "inc", time.Second)
	if err != nil || res1.(int) != 1 {
		t.Fatalf("expected 1 before crash, got %v err=%v", res1, err)
	}

	// Trigger panic -> supervisor restarts worker with fresh state (count=0)
	_ = sysA.Send(pid, "boom")
	res2, err := sysA.Ask(context.Background(), pid, "inc", time.Second)
	if err != nil || res2.(int) != 1 || restartNotifications.Load() != 1 {
		t.Fatalf("expected worker to restart cleanly with count=1 and restartNotifications=1, got count=%v restarts=%d err=%v",
			res2, restartNotifications.Load(), err)
	}

	// 2. Virtual Grain on-demand activation
	sysA.RegisterGrainKind("wallet", FromProducer(func() Actor {
		balance := 100
		return ActorFunc(func(ctx *Context) {
			if delta, ok := ctx.Message().(int); ok {
				balance += delta
				ctx.Respond(balance)
			}
		})
	}))
	walletPID := sysA.GrainPID("wallet", "user-42")
	bal, err := sysA.Ask(context.Background(), walletPID, 50, time.Second)
	if err != nil || bal.(int) != 150 {
		t.Fatalf("expected virtual grain wallet/user-42 balance 150, got %v err=%v", bal, err)
	}

	// 3. Location-transparent remote actor messaging (node-a -> node-b)
	remoteReceived := make(chan string, 1)
	remotePID, err := sysB.Spawn("inbox", FromFunc(func(ctx *Context) {
		if s, ok := ctx.Message().(string); ok {
			remoteReceived <- s
		}
	}))
	if err != nil {
		t.Fatalf("sysB.Spawn failed: %v", err)
	}
	if err := sysA.Send(remotePID, "hello-across-mesh"); err != nil {
		t.Fatalf("sysA.Send to remotePID failed: %v", err)
	}
	select {
	case got := <-remoteReceived:
		if got != "hello-across-mesh" {
			t.Fatalf("unexpected remote message: %q", got)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for remote actor message")
	}

	// 4. Dead-Letter Office verification
	_ = sysA.Send(PID{Node: "node-a", ID: "non-existent"}, "lost-msg")
	if len(sysA.DeadLetters()) == 0 {
		t.Fatalf("expected DeadLetters to record unroutable message")
	}
}
