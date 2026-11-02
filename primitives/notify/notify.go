// Package notify provides a multi-channel notification dispatcher and durable
// recipient-isolated in-app notification inbox with delivery receipts and retry
// semantics using only the Go standard library.
package notify

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	// ErrNotFound indicates a notification does not exist.
	ErrNotFound = errors.New("notify: notification not found")
	// ErrForbiddenRecipient indicates a user attempted to access another recipient's notification.
	ErrForbiddenRecipient = errors.New("notify: recipient access denied")
	// ErrInvalidNotification indicates missing recipient or title/body fields.
	ErrInvalidNotification = errors.New("notify: recipient_id and title are required")
	// ErrDeliveryFailed indicates one or more notification channels failed after all retry attempts.
	ErrDeliveryFailed = errors.New("notify: channel delivery failed")
)

// DeliveryReceipt records the delivery outcome for a specific channel.
type DeliveryReceipt struct {
	Channel   string    `json:"channel"`
	Status    string    `json:"status"` // "delivered" or "failed"
	Attempts  int       `json:"attempts"`
	Error     string    `json:"error,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Notification represents an application notification targeted at a single recipient.
type Notification struct {
	ID               string                     `json:"id"`
	RecipientID      string                     `json:"recipient_id"`
	RecipientAddress string                     `json:"recipient_address,omitempty"`
	Title            string                     `json:"title"`
	Body             string                     `json:"body"`
	Category         string                     `json:"category,omitempty"`
	ActionURL        string                     `json:"action_url,omitempty"`
	Channels         []string                   `json:"channels"`
	Metadata         map[string]string          `json:"metadata,omitempty"`
	Read             bool                       `json:"read"`
	CreatedAt        time.Time                  `json:"created_at"`
	ReadAt           *time.Time                 `json:"read_at,omitempty"`
	Deliveries       map[string]DeliveryReceipt `json:"deliveries"`
}

// Clone returns a deep copy of Notification.
func (n Notification) Clone() Notification {
	cp := n
	if n.Channels != nil {
		cp.Channels = append([]string(nil), n.Channels...)
	}
	if n.Metadata != nil {
		cp.Metadata = make(map[string]string, len(n.Metadata))
		for k, v := range n.Metadata {
			cp.Metadata[k] = v
		}
	}
	if n.Deliveries != nil {
		cp.Deliveries = make(map[string]DeliveryReceipt, len(n.Deliveries))
		for k, v := range n.Deliveries {
			cp.Deliveries[k] = v
		}
	}
	if n.ReadAt != nil {
		t := *n.ReadAt
		cp.ReadAt = &t
	}
	return cp
}

// Channel delivers a Notification over a transport (e.g. "in_app", "mail", "realtime").
type Channel interface {
	Name() string
	Send(ctx context.Context, n Notification) error
}

// ChannelFunc adapts a function to the Channel interface.
type ChannelFunc struct {
	ChannelName string
	Fn          func(ctx context.Context, n Notification) error
}

// Name returns the channel name.
func (cf ChannelFunc) Name() string { return cf.ChannelName }

// Send invokes cf.Fn.
func (cf ChannelFunc) Send(ctx context.Context, n Notification) error {
	return cf.Fn(ctx, n)
}

// Options configures a notification Dispatcher.
type Options struct {
	StoragePath  string
	MaxAttempts  int
	RetryBackoff time.Duration
}

// Dispatcher manages notification channels, retries, and the durable in-app inbox.
type Dispatcher struct {
	mu           sync.RWMutex
	storagePath  string
	maxAttempts  int
	retryBackoff time.Duration
	channels     map[string]Channel
	items        map[string]*Notification
	order        []string
}

// NewDispatcher creates a notification Dispatcher with built-in "in_app" inbox support.
func NewDispatcher(opts Options) (*Dispatcher, error) {
	if opts.MaxAttempts <= 0 {
		opts.MaxAttempts = 2
	}
	if opts.RetryBackoff <= 0 {
		opts.RetryBackoff = 10 * time.Millisecond
	}
	d := &Dispatcher{
		storagePath:  opts.StoragePath,
		maxAttempts:  opts.MaxAttempts,
		retryBackoff: opts.RetryBackoff,
		channels:     make(map[string]Channel),
		items:        make(map[string]*Notification),
	}
	// Built-in in_app channel always succeeds since Dispatcher stores notifications in its inbox
	d.RegisterChannel(ChannelFunc{
		ChannelName: "in_app",
		Fn:          func(ctx context.Context, n Notification) error { return nil },
	})
	if d.storagePath != "" {
		if err := os.MkdirAll(filepath.Dir(d.storagePath), 0o700); err != nil {
			return nil, fmt.Errorf("notify: create storage dir: %w", err)
		}
		if err := d.loadFromDiskLocked(); err != nil {
			return nil, err
		}
	}
	return d, nil
}

func (d *Dispatcher) loadFromDiskLocked() error {
	raw, err := os.ReadFile(d.storagePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var list []*Notification
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	for _, n := range list {
		d.items[n.ID] = n
		d.order = append(d.order, n.ID)
	}
	return nil
}

func (d *Dispatcher) persistLocked() error {
	if d.storagePath == "" {
		return nil
	}
	list := make([]*Notification, 0, len(d.order))
	for _, id := range d.order {
		if n, ok := d.items[id]; ok {
			list = append(list, n)
		}
	}
	encoded, err := json.Marshal(list)
	if err != nil {
		return err
	}
	tmp := d.storagePath + ".tmp"
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, d.storagePath)
}

// RegisterChannel registers a delivery Channel by name.
func (d *Dispatcher) RegisterChannel(ch Channel) {
	if ch == nil || ch.Name() == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.channels[ch.Name()] = ch
}

func newNotificationID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "ntf_" + hex.EncodeToString(b[:])
}

// Dispatch stores n in the recipient's inbox and delivers it across all requested channels
// (defaulting to ["in_app"] if n.Channels is empty), retrying failed channels up to MaxAttempts.
func (d *Dispatcher) Dispatch(ctx context.Context, n Notification) (Notification, error) {
	if err := ctx.Err(); err != nil {
		return Notification{}, err
	}
	n.RecipientID = strings.TrimSpace(n.RecipientID)
	n.Title = strings.TrimSpace(n.Title)
	if n.RecipientID == "" || n.Title == "" {
		return Notification{}, ErrInvalidNotification
	}
	if n.ID == "" {
		n.ID = newNotificationID()
	}
	if len(n.Channels) == 0 {
		n.Channels = []string{"in_app"}
	}
	now := time.Now().UTC()
	n.CreatedAt = now
	n.Deliveries = make(map[string]DeliveryReceipt, len(n.Channels))

	d.mu.RLock()
	chMap := make(map[string]Channel, len(n.Channels))
	for _, chName := range n.Channels {
		if ch, ok := d.channels[chName]; ok {
			chMap[chName] = ch
		}
	}
	maxAttempts := d.maxAttempts
	backoff := d.retryBackoff
	d.mu.RUnlock()

	var deliveryErrs []error
	for _, chName := range n.Channels {
		ch, ok := chMap[chName]
		if !ok {
			err := fmt.Errorf("unknown channel %q", chName)
			n.Deliveries[chName] = DeliveryReceipt{
				Channel:   chName,
				Status:    "failed",
				Attempts:  1,
				Error:     err.Error(),
				UpdatedAt: time.Now().UTC(),
			}
			deliveryErrs = append(deliveryErrs, fmt.Errorf("%w: %v", ErrDeliveryFailed, err))
			continue
		}

		var lastErr error
		attempts := 0
		for attempt := 1; attempt <= maxAttempts; attempt++ {
			attempts = attempt
			lastErr = ch.Send(ctx, n.Clone())
			if lastErr == nil {
				break
			}
			if attempt < maxAttempts {
				select {
				case <-ctx.Done():
					lastErr = ctx.Err()
				case <-time.After(backoff * time.Duration(attempt)):
				}
			}
		}
		if lastErr == nil {
			n.Deliveries[chName] = DeliveryReceipt{
				Channel:   chName,
				Status:    "delivered",
				Attempts:  attempts,
				UpdatedAt: time.Now().UTC(),
			}
		} else {
			n.Deliveries[chName] = DeliveryReceipt{
				Channel:   chName,
				Status:    "failed",
				Attempts:  attempts,
				Error:     lastErr.Error(),
				UpdatedAt: time.Now().UTC(),
			}
			deliveryErrs = append(deliveryErrs, fmt.Errorf("%w (%s): %v", ErrDeliveryFailed, chName, lastErr))
		}
	}

	d.mu.Lock()
	stored := n.Clone()
	d.items[stored.ID] = &stored
	d.order = append(d.order, stored.ID)
	_ = d.persistLocked()
	d.mu.Unlock()

	return stored.Clone(), errors.Join(deliveryErrs...)
}

// ListForRecipient returns notifications belonging exclusively to recipientID, newest first.
func (d *Dispatcher) ListForRecipient(recipientID string, unreadOnly bool) []Notification {
	recipientID = strings.TrimSpace(recipientID)
	if recipientID == "" {
		return nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	var out []Notification
	for i := len(d.order) - 1; i >= 0; i-- {
		n, ok := d.items[d.order[i]]
		if !ok || n.RecipientID != recipientID {
			continue
		}
		if unreadOnly && n.Read {
			continue
		}
		out = append(out, n.Clone())
	}
	return out
}

// GetForRecipient retrieves a single notification if and only if it belongs to recipientID.
func (d *Dispatcher) GetForRecipient(recipientID, notificationID string) (Notification, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	n, ok := d.items[notificationID]
	if !ok {
		return Notification{}, ErrNotFound
	}
	if n.RecipientID != recipientID || recipientID == "" {
		return Notification{}, ErrForbiddenRecipient
	}
	return n.Clone(), nil
}

// MarkReadForRecipient marks notificationID as read if and only if it belongs to recipientID.
func (d *Dispatcher) MarkReadForRecipient(recipientID, notificationID string) (Notification, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	n, ok := d.items[notificationID]
	if !ok {
		return Notification{}, ErrNotFound
	}
	if n.RecipientID != recipientID || recipientID == "" {
		return Notification{}, ErrForbiddenRecipient
	}
	if !n.Read {
		now := time.Now().UTC()
		n.Read = true
		n.ReadAt = &now
		_ = d.persistLocked()
	}
	return n.Clone(), nil
}
