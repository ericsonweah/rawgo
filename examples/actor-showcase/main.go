package main

import (
	"context"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/actor"
)

func RunShowcase() (string, error) {
	sys := actor.NewSystem("showcase-node")
	sys.RegisterGrainKind("counter", actor.FromProducer(func() actor.Actor {
		total := 0
		return actor.ActorFunc(func(ctx *actor.Context) {
			switch m := ctx.Message().(type) {
			case int:
				if m < 0 {
					panic("negative value triggers supervisor restart")
				}
				total += m
				ctx.Respond(total)
			}
		})
	}))

	grainPID := sys.GrainPID("counter", "orders")
	v1, err := sys.Ask(context.Background(), grainPID, 10, time.Second)
	if err != nil {
		return "", err
	}
	_ = sys.Send(grainPID, -1) // panic & automatic OneForOne restart
	v2, err := sys.Ask(context.Background(), grainPID, 5, time.Second)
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
