package notify_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"rawgo.local/primitives/notify"
)

func TestMultiChannelDeliveryRetriesAndRecipientIsolation(t *testing.T) {
	storageFile := filepath.Join(t.TempDir(), "notifications.json")
	disp, err := notify.NewDispatcher(notify.Options{
		StoragePath:  storageFile,
		MaxAttempts:  2,
		RetryBackoff: 5 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}

	var mailAttempts atomic.Int32
	disp.RegisterChannel(notify.ChannelFunc{
		ChannelName: "mail",
		Fn: func(ctx context.Context, n notify.Notification) error {
			if mailAttempts.Add(1) == 1 {
				return errors.New("transient smtp timeout")
			}
			return nil
		},
	})
	disp.RegisterChannel(notify.ChannelFunc{
		ChannelName: "broken_webhook",
		Fn: func(ctx context.Context, n notify.Notification) error {
			return errors.New("webhook 502 bad gateway")
		},
	})

	ctx := context.Background()

	// 1. Dispatch to Alice across in_app and mail (mail succeeds on 2nd attempt)
	n1, err := disp.Dispatch(ctx, notify.Notification{
		RecipientID:      "u-alice",
		RecipientAddress: "alice@example.org",
		Title:            "Incident #101 Assigned",
		Body:             "Please investigate latency spike.",
		Channels:         []string{"in_app", "mail"},
	})
	if err != nil {
		t.Fatalf("Dispatch n1: %v", err)
	}
	if n1.Deliveries["mail"].Status != "delivered" || n1.Deliveries["mail"].Attempts != 2 {
		t.Errorf("mail receipt = %+v, want delivered in 2 attempts", n1.Deliveries["mail"])
	}

	// 2. Dispatch with failing channel records visible failure while keeping in_app notification
	n2, err := disp.Dispatch(ctx, notify.Notification{
		RecipientID: "u-alice",
		Title:       "Webhook Alert",
		Channels:    []string{"in_app", "broken_webhook"},
	})
	if !errors.Is(err, notify.ErrDeliveryFailed) {
		t.Fatalf("expected ErrDeliveryFailed, got %v", err)
	}
	if n2.Deliveries["broken_webhook"].Status != "failed" || n2.Deliveries["broken_webhook"].Attempts != 2 {
		t.Errorf("broken_webhook receipt = %+v", n2.Deliveries["broken_webhook"])
	}

	// 3. Cross-recipient isolation: Bob cannot read or mark Alice's notifications
	if got, err := disp.GetForRecipient("u-bob", n1.ID); !errors.Is(err, notify.ErrForbiddenRecipient) || got.Title != "" {
		t.Errorf("Bob reading Alice notification: got=%+v, err=%v", got, err)
	}
	if _, err := disp.MarkReadForRecipient("u-bob", n1.ID); !errors.Is(err, notify.ErrForbiddenRecipient) {
		t.Errorf("Bob marking Alice notification read: err=%v, want ErrForbiddenRecipient", err)
	}
	if bobList := disp.ListForRecipient("u-bob", false); len(bobList) != 0 {
		t.Errorf("Bob list len = %d, want 0", len(bobList))
	}

	// 4. Alice can list and mark her own notification read
	if _, err := disp.MarkReadForRecipient("u-alice", n1.ID); err != nil {
		t.Fatalf("Alice MarkRead: %v", err)
	}
	unread := disp.ListForRecipient("u-alice", true)
	if len(unread) != 1 || unread[0].ID != n2.ID {
		t.Errorf("Alice unread = %+v, want only n2", unread)
	}
}
