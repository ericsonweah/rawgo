package postgres

import (
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxQueuedNotifications = 65536
	maxNotifyPayloadBytes  = 8000
)

// ErrListenerClosed is returned when operations are invoked on a closed Listener.
var ErrListenerClosed = errors.New("postgres: listener closed")

// Notification represents an asynchronous PostgreSQL NotificationResponse ('A') frame
// delivered via LISTEN / NOTIFY or pg_notify(channel, payload).
type Notification struct {
	PID     int32
	Channel string
	Payload string
}

// parsePGNotification decodes the body of a PostgreSQL NotificationResponse ('A') message:
// [Int32 backend PID][CString channel][CString payload].
func parsePGNotification(body []byte) (Notification, error) {
	if len(body) < 6 {
		return Notification{}, newPGError("protocol", "08P01", false, fmt.Sprintf("short NotificationResponse (%d bytes)", len(body)), io.ErrUnexpectedEOF)
	}
	pid := int32(binary.BigEndian.Uint32(body[0:4]))
	rest := body[4:]

	chEnd := bytes.IndexByte(rest, 0)
	if chEnd < 0 {
		return Notification{}, newPGError("protocol", "08P01", false, "unterminated channel string in NotificationResponse", io.ErrUnexpectedEOF)
	}
	channel := string(rest[:chEnd])
	rest = rest[chEnd+1:]

	plEnd := bytes.IndexByte(rest, 0)
	if plEnd < 0 {
		return Notification{}, newPGError("protocol", "08P01", false, "unterminated payload string in NotificationResponse", io.ErrUnexpectedEOF)
	}
	payload := string(rest[:plEnd])
	return Notification{
		PID:     pid,
		Channel: channel,
		Payload: payload,
	}, nil
}

// quotePGIdent safely quotes a PostgreSQL SQL identifier (used for LISTEN / UNLISTEN),
// rejecting empty or NUL-containing strings and doubling internal double-quotes.
func quotePGIdent(ident string) (string, error) {
	if ident == "" {
		return "", newPGError("config", "42601", false, "PostgreSQL channel identifier must not be empty", nil)
	}
	if strings.IndexByte(ident, 0) >= 0 {
		return "", newPGError("protocol", "22021", false, "PostgreSQL channel identifier must not contain NUL byte", nil)
	}
	return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"`, nil
}

type listenerCmd struct {
	ctx  context.Context
	fn   func(ctx context.Context, conn *pgConn) error
	resp chan error
}

// Listener manages a dedicated PostgreSQL v3 connection for real-time asynchronous
// LISTEN / NOTIFY pub/sub without leaking goroutines or racing wire frame reads.
type Listener struct {
	conn *pgConn

	cmdCh   chan listenerCmd
	stopCh  chan struct{}
	fatalCh chan struct{}
	notifCh chan Notification

	wakeMu      sync.Mutex
	inPeek      bool
	interrupted bool

	qMu     sync.Mutex
	queue   []Notification
	qSignal chan struct{}

	errMu    sync.Mutex
	fatalErr error

	closed    atomic.Bool
	closeOnce sync.Once
	wg        sync.WaitGroup
}

// DialListener parses dsn, establishes a dedicated PostgreSQL v3 connection,
// and starts real-time NotificationResponse ('A') reception.
func DialListener(ctx context.Context, dsn string) (*Listener, error) {
	cfg, err := ParseDSN(dsn)
	if err != nil {
		return nil, err
	}
	return NewListenerFromConfig(ctx, cfg)
}

// NewListenerFromConfig establishes a dedicated PostgreSQL v3 connection from cfg
// and starts real-time NotificationResponse ('A') reception.
func NewListenerFromConfig(ctx context.Context, cfg Config) (*Listener, error) {
	connector, err := NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	rawConn, err := connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	pc, ok := rawConn.(*pgConn)
	if !ok {
		_ = rawConn.Close()
		return nil, newPGError("protocol", "", false, "unexpected driver connection type for Listener", nil)
	}

	l := &Listener{
		conn:    pc,
		cmdCh:   make(chan listenerCmd, 16),
		stopCh:  make(chan struct{}),
		fatalCh: make(chan struct{}),
		notifCh: make(chan Notification, 64),
		qSignal: make(chan struct{}, 1),
	}

	// Drain any notifications received during startup before launching loops.
	for _, n := range pc.DrainNotifications() {
		l.enqueueNotification(n)
	}

	l.wg.Add(2)
	go l.dispatchLoop()
	go l.ioLoop()
	return l, nil
}

// Listen subscribes this Listener connection to one or more PostgreSQL notification channels.
func (l *Listener) Listen(ctx context.Context, channels ...string) error {
	if len(channels) == 0 {
		return nil
	}
	quoted := make([]string, len(channels))
	for i, ch := range channels {
		q, err := quotePGIdent(ch)
		if err != nil {
			return err
		}
		quoted[i] = q
	}
	return l.doCommand(ctx, func(cmdCtx context.Context, c *pgConn) error {
		for _, q := range quoted {
			if _, err := c.execSimpleLocked(cmdCtx, "LISTEN "+q, false); err != nil {
				return err
			}
		}
		return nil
	})
}

// Unlisten unsubscribes this Listener connection from one or more PostgreSQL notification channels.
func (l *Listener) Unlisten(ctx context.Context, channels ...string) error {
	if len(channels) == 0 {
		return nil
	}
	quoted := make([]string, len(channels))
	for i, ch := range channels {
		q, err := quotePGIdent(ch)
		if err != nil {
			return err
		}
		quoted[i] = q
	}
	return l.doCommand(ctx, func(cmdCtx context.Context, c *pgConn) error {
		for _, q := range quoted {
			if _, err := c.execSimpleLocked(cmdCtx, "UNLISTEN "+q, false); err != nil {
				return err
			}
		}
		return nil
	})
}

// UnlistenAll unsubscribes this Listener connection from all channels (`UNLISTEN *`).
func (l *Listener) UnlistenAll(ctx context.Context) error {
	return l.doCommand(ctx, func(cmdCtx context.Context, c *pgConn) error {
		_, err := c.execSimpleLocked(cmdCtx, "UNLISTEN *", false)
		return err
	})
}

// Notify publishes a notification on channel with payload using parameterized
// Extended Query execution (`SELECT pg_notify($1, $2)`).
func (l *Listener) Notify(ctx context.Context, channel, payload string) error {
	if channel == "" {
		return newPGError("config", "42601", false, "PostgreSQL NOTIFY channel must not be empty", nil)
	}
	if strings.IndexByte(channel, 0) >= 0 || strings.IndexByte(payload, 0) >= 0 {
		return newPGError("protocol", "22021", false, "PostgreSQL NOTIFY channel/payload must not contain NUL byte", nil)
	}
	if len(payload) > maxNotifyPayloadBytes {
		return newPGError("protocol", "22023", false,
			fmt.Sprintf("PostgreSQL NOTIFY payload (%d bytes) exceeds 8000-byte limit", len(payload)), nil)
	}
	args := []driver.NamedValue{
		{Ordinal: 1, Value: channel},
		{Ordinal: 2, Value: payload},
	}
	return l.doCommand(ctx, func(cmdCtx context.Context, c *pgConn) error {
		_, err := c.execExtendedLocked(cmdCtx, "", "SELECT pg_notify($1, $2)", args, true)
		return err
	})
}

// Ping verifies connection liveness via an Extended Query Sync ('S') round-trip.
func (l *Listener) Ping(ctx context.Context) error {
	return l.doCommand(ctx, func(cmdCtx context.Context, c *pgConn) error {
		return c.pingLocked(cmdCtx)
	})
}

// Notifications returns a read-only channel delivering asynchronous Notification events in order.
// The returned channel is closed when the Listener is closed or encounters an unrecoverable socket error.
func (l *Listener) Notifications() <-chan Notification {
	return l.notifCh
}

// WaitForNotification blocks until the next Notification arrives, ctx is canceled/expired,
// or the Listener closes.
func (l *Listener) WaitForNotification(ctx context.Context) (*Notification, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	var doneCh <-chan struct{}
	if ctx != nil {
		doneCh = ctx.Done()
	}
	select {
	case <-doneCh:
		return nil, ctx.Err()
	case n, ok := <-l.notifCh:
		if !ok {
			return nil, l.terminalError()
		}
		return &n, nil
	}
}

// Close cleanly terminates the dedicated Listener connection and waits for all internal
// goroutines to exit. Calling Close multiple times is safe and idempotent.
func (l *Listener) Close() error {
	var closeErr error
	l.closeOnce.Do(func() {
		l.closed.Store(true)
		close(l.stopCh)
		l.wakeReader()
		l.wg.Wait()
		closeErr = l.conn.Close()
	})
	return closeErr
}

func (l *Listener) doCommand(ctx context.Context, fn func(ctx context.Context, c *pgConn) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if l.closed.Load() {
		return ErrListenerClosed
	}

	cmd := listenerCmd{
		ctx:  ctx,
		fn:   fn,
		resp: make(chan error, 1),
	}

	l.wakeMu.Lock()
	if l.closed.Load() {
		l.wakeMu.Unlock()
		return ErrListenerClosed
	}
	select {
	case <-l.fatalCh:
		l.wakeMu.Unlock()
		return l.terminalError()
	case <-l.stopCh:
		l.wakeMu.Unlock()
		return ErrListenerClosed
	case l.cmdCh <- cmd:
		if l.inPeek {
			l.interrupted = true
			_ = l.conn.netConn.SetReadDeadline(time.Now())
		}
		l.wakeMu.Unlock()
	default:
		l.wakeMu.Unlock()
		// Fallback blocking send if cmdCh buffer is full.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-l.fatalCh:
			return l.terminalError()
		case <-l.stopCh:
			return ErrListenerClosed
		case l.cmdCh <- cmd:
			l.wakeReader()
		}
	}

	select {
	case err := <-cmd.resp:
		return err
	case <-ctx.Done():
		// Wait for ioLoop to finish handling or canceling cmd so conn ownership stays serialized.
		select {
		case err := <-cmd.resp:
			if err != nil {
				return err
			}
			return ctx.Err()
		case <-l.fatalCh:
			return ctx.Err()
		case <-l.stopCh:
			return ErrListenerClosed
		}
	}
}

func (l *Listener) wakeReader() {
	l.wakeMu.Lock()
	if l.inPeek {
		l.interrupted = true
		_ = l.conn.netConn.SetReadDeadline(time.Now())
	}
	l.wakeMu.Unlock()
}

func (l *Listener) ioLoop() {
	defer l.wg.Done()
	defer l.drainPendingCommands()

	for {
		// 1. Drain all queued synchronous commands first.
		for {
			select {
			case <-l.stopCh:
				return
			case cmd := <-l.cmdCh:
				l.runSingleCommand(cmd)
				if !l.conn.IsValid() {
					l.recordFatal(newPGError("connect", "08006", false, "listener connection invalidated", nil))
					return
				}
				continue
			default:
			}
			break
		}

		// 2. Coordinated idle Peek(1) so zero bytes are consumed if woken by a command or Close().
		l.wakeMu.Lock()
		if l.closed.Load() {
			l.wakeMu.Unlock()
			return
		}
		if len(l.cmdCh) > 0 {
			l.wakeMu.Unlock()
			continue
		}
		needPeek := l.conn.rd.Buffered() == 0
		if needPeek {
			l.inPeek = true
			l.interrupted = false
			_ = l.conn.netConn.SetReadDeadline(time.Time{})
		}
		l.wakeMu.Unlock()

		if needPeek {
			_, peekErr := l.conn.rd.Peek(1)

			l.wakeMu.Lock()
			wasInterrupted := l.interrupted
			l.inPeek = false
			l.interrupted = false
			_ = l.conn.netConn.SetReadDeadline(time.Time{})
			l.wakeMu.Unlock()

			if peekErr != nil {
				if l.closed.Load() {
					return
				}
				var netErr net.Error
				if wasInterrupted && errors.As(peekErr, &netErr) && netErr.Timeout() {
					continue
				}
				l.conn.poisoned.Store(true)
				l.recordFatal(l.conn.wrapNetErr("listener read failed", peekErr))
				return
			}
		}

		// 3. At least 1 byte of an asynchronous backend frame is ready; read full frame with bounded deadline.
		_ = l.conn.netConn.SetReadDeadline(time.Now().Add(5 * time.Second))
		typ, body, err := l.conn.readRawFrame()
		_ = l.conn.netConn.SetReadDeadline(time.Time{})
		if err != nil {
			if l.closed.Load() {
				return
			}
			l.recordFatal(err)
			return
		}

		switch typ {
		case 'A':
			n, parseErr := parsePGNotification(body)
			if parseErr != nil {
				l.conn.poisoned.Store(true)
				l.recordFatal(parseErr)
				return
			}
			l.enqueueNotification(n)
		case 'N', 'S':
			// NoticeResponse or ParameterStatus (e.g. TimeZone/application_name reload) — safe to ignore.
		case 'E':
			srvErr := parsePGServerError(body, "")
			if srvErr.Severity == "FATAL" || srvErr.Severity == "PANIC" || strings.HasPrefix(srvErr.SQLState, "08") || strings.HasPrefix(srvErr.SQLState, "57P") {
				l.conn.poisoned.Store(true)
				l.recordFatal(srvErr)
				return
			}
		default:
			l.conn.poisoned.Store(true)
			l.recordFatal(newPGError("protocol", "08P01", false, fmt.Sprintf("unexpected frame '%c' on idle listener connection", typ), nil))
			return
		}
	}
}

func (l *Listener) runSingleCommand(cmd listenerCmd) {
	l.conn.mu.Lock()
	err := cmd.fn(cmd.ctx, l.conn)
	drained := l.conn.drainNotificationsLocked()
	l.conn.mu.Unlock()

	for _, n := range drained {
		l.enqueueNotification(n)
	}
	cmd.resp <- err
}

func (l *Listener) drainPendingCommands() {
	termErr := l.terminalError()
	for {
		select {
		case cmd := <-l.cmdCh:
			cmd.resp <- termErr
		default:
			return
		}
	}
}

func (l *Listener) enqueueNotification(n Notification) {
	l.qMu.Lock()
	if len(l.queue) < maxQueuedNotifications {
		l.queue = append(l.queue, n)
	}
	l.qMu.Unlock()

	select {
	case l.qSignal <- struct{}{}:
	default:
	}
}

func (l *Listener) dispatchLoop() {
	defer l.wg.Done()
	defer close(l.notifCh)

	for {
		l.qMu.Lock()
		if len(l.queue) == 0 {
			l.qMu.Unlock()
			select {
			case <-l.stopCh:
				return
			case <-l.fatalCh:
				// Flush any final queued notifications before closing notifCh.
				l.flushRemainingNotifications()
				return
			case <-l.qSignal:
				continue
			}
		}
		next := l.queue[0]
		l.queue[0] = Notification{}
		l.queue = l.queue[1:]
		if len(l.queue) == 0 {
			l.queue = nil
		}
		l.qMu.Unlock()

		select {
		case <-l.stopCh:
			return
		case l.notifCh <- next:
		}
	}
}

func (l *Listener) flushRemainingNotifications() {
	for {
		l.qMu.Lock()
		if len(l.queue) == 0 {
			l.qMu.Unlock()
			return
		}
		next := l.queue[0]
		l.queue = l.queue[1:]
		l.qMu.Unlock()

		select {
		case <-l.stopCh:
			return
		case l.notifCh <- next:
		default:
			return
		}
	}
}

func (l *Listener) recordFatal(err error) {
	l.errMu.Lock()
	if l.fatalErr == nil {
		l.fatalErr = err
		close(l.fatalCh)
	}
	l.errMu.Unlock()
}

func (l *Listener) terminalError() error {
	if l.closed.Load() {
		return ErrListenerClosed
	}
	l.errMu.Lock()
	err := l.fatalErr
	l.errMu.Unlock()
	if err != nil {
		return err
	}
	return ErrListenerClosed
}
