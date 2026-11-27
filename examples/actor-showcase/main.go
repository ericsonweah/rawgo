package main

import (
	"context"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/actor"
)

func RunShowcase() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	secret := []byte("actor-showcase-ract1-secret")
	sysA := actor.NewSystem("showcase-node-a")
	defer sysA.Shutdown(context.Background())
	sysB := actor.NewSystem("showcase-node-b")
	defer sysB.Shutdown(context.Background())

	trA := actor.NewTCPTransport(actor.TCPTransportConfig{BindAddr: "127.0.0.1:0", ClusterSecret: secret})
	trB := actor.NewTCPTransport(actor.TCPTransportConfig{BindAddr: "127.0.0.1:0", ClusterSecret: secret})
	if err := trA.Start(ctx); err != nil {
		return "", err
	}
	if err := trB.Start(ctx); err != nil {
		return "", err
	}
	sysA.AttachTCPTransport(trA)
	sysB.AttachTCPTransport(trB)
	trA.RegisterPeer("showcase-node-b", trB.Addr())
	trB.RegisterPeer("showcase-node-a", trA.Addr())

	sysB.RegisterGrainKindWithOptions("counter", actor.FromProducer(func() actor.Actor {
		total := 0
		return actor.ActorFunc(func(c *actor.Context) {
			switch m := c.Message().(type) {
			case float64:
				if m < 0 {
					panic("negative value triggers supervisor restart")
				}
				total += int(m)
				c.Respond(total)
			case int:
				if m < 0 {
					panic("negative value triggers supervisor restart")
				}
				total += m
				c.Respond(total)
			}
		})
	}), actor.GrainOptions{IdleTimeout: 30 * time.Millisecond})

	remoteGrain := actor.PID{Node: "showcase-node-b", ID: "grain:counter/orders"}
	v1, err := sysA.Ask(ctx, remoteGrain, 10, time.Second)
	if err != nil {
		return "", err
	}
	_ = sysA.Send(remoteGrain, -1) // remote panic & automatic OneForOne restart
	v2, err := sysA.Ask(ctx, remoteGrain, 5, time.Second)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("before_restart=%v after_restart=%v", v1, v2), nil
}

func main() {
	out, err := RunShowcase()
	if err != nil {
		panic(err)
	}
	fmt.Println(out)
}
