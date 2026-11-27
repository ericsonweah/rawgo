package realtime_test

import (
	"context"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/realtime"
)

// Ordinary Go code owns the broker and subscription; no MVC bootstrap is needed.
// Subscribe is a trusted in-process API. Browser-facing ServeHTTP endpoints must
// configure Options.Authorize for their application's access policy.
func ExampleBroker() {
	broker := realtime.NewBroker(realtime.Options{ClientBuffer: 4, ReplayCapacity: 4, MaxClients: 2})
	defer broker.Shutdown(context.Background())
	messages, _, unsubscribe, err := broker.Subscribe("orders", 0)
	if err != nil {
		fmt.Println(err)
		return
	}
	defer unsubscribe()
	if _, err := broker.Publish("orders", "updated", map[string]string{"id": "order-1"}); err != nil {
		fmt.Println(err)
		return
	}
	message := <-messages
	fmt.Println(message.Event, message.Data)
	// Output: updated {"id":"order-1"}
}
