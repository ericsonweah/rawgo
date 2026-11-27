package actor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	ErrActorNotFound      = errors.New("actor: PID not found")
	ErrMailboxFull        = errors.New("actor: mailbox full")
	ErrAskTimeout         = errors.New("actor: Ask timed out")
	ErrNoRemoteTransport  = errors.New("actor: no remote transport registered")
	ErrGrainKindUnknown   = errors.New("actor: unknown virtual grain kind")
	ErrSystemShuttingDown = errors.New("actor: system is shutting down")
	ErrUncertainDelivery  = errors.New("actor: delivery outcome uncertain after socket write")
	ErrRemoteAuthFailed   = errors.New("actor: remote HMAC-SHA256 authentication failed")
	ErrFrameTooLarge      = errors.New("actor: remote frame exceeds MaxFrameBytes")
	ErrMalformedFrame     = errors.New("actor: malformed RACT1 wire frame")
)

// UncertainDeliveryError reports that bytes were written to a remote transport connection
// before the connection broke or timed out awaiting transport acknowledgment.
// Retrying a non-idempotent message after UncertainDeliveryError may cause duplicate processing.
type UncertainDeliveryError struct {
	Target        PID
	CorrelationID string
	BytesWritten  int
	Cause         error
}

func (e *UncertainDeliveryError) Error() string {
	return fmt.Sprintf("actor: uncertain delivery to %s after writing %d bytes: %v", e.Target.URI(), e.BytesWritten, e.Cause)
}

func (e *UncertainDeliveryError) Unwrap() error { return e.Cause }

func (e *UncertainDeliveryError) Is(target error) bool {
	return target == ErrUncertainDelivery
}

// PID uniquely identifies an actor instance across a local or remote node.
type PID struct {
	Node string `json:"node"`
	ID   string `json:"id"`
}

// URI formats the PID as "actor://<node>/<id>".
func (p PID) URI() string {
	return fmt.Sprintf("actor://%s/%s", p.Node, p.ID)
}

// IsZero reports whether the PID is empty.
func (p PID) IsZero() bool {
	return p.Node == "" && p.ID == ""
}

// Lifecycle messages delivered to actors.
type (
	Started     struct{}
	Stopping    struct{}
	Passivating struct{}
	Restarting  struct{ Reason any }
	Terminated  struct{ Who PID }
)

// EscalatedFailure describes a child panic escalated to its parent supervisor via DirectiveEscalate.
type EscalatedFailure struct {
	Child  PID
	Reason any
}

// SupervisorDirective specifies how a supervisor handles a child panic/failure.
type SupervisorDirective string

const (
	DirectiveResume   SupervisorDirective = "RESUME"
	DirectiveRestart  SupervisorDirective = "RESTART"
	DirectiveStop     SupervisorDirective = "STOP"
	DirectiveEscalate SupervisorDirective = "ESCALATE"
)

// SupervisorKind specifies whether a failure affects only the failing child or all siblings.
type SupervisorKind string

const (
	StrategyOneForOne SupervisorKind = "ONE_FOR_ONE"
	StrategyAllForOne SupervisorKind = "ALL_FOR_ONE"
)

// DeciderFunc inspects a panic/failure value and returns a SupervisorDirective.
type DeciderFunc func(reason any) SupervisorDirective

// SupervisorStrategy configures fault-tolerance supervision for child actors.
type SupervisorStrategy struct {
	Kind       SupervisorKind
	MaxRetries int
	Within     time.Duration
	Decider    DeciderFunc
}

// DefaultSupervisorStrategy returns a OneForOne strategy that restarts children up to 5 times per minute.
func DefaultSupervisorStrategy() SupervisorStrategy {
	return SupervisorStrategy{
		Kind:       StrategyOneForOne,
		MaxRetries: 5,
		Within:     time.Minute,
		Decider: func(any) SupervisorDirective {
			return DirectiveRestart
		},
	}
}

// Actor is the core message-processing contract.
type Actor interface {
	Receive(ctx *Context)
}

// ActorFunc adapts a function to the Actor interface.
type ActorFunc func(ctx *Context)

func (f ActorFunc) Receive(ctx *Context) { f(ctx) }

// Producer constructs a fresh Actor instance (used on initial spawn and on supervisor restarts).
type Producer func() Actor

// Props configures how an actor is spawned and supervised.
type Props struct {
	Producer        Producer
	MailboxCapacity int
	Supervisor      SupervisorStrategy
}

// FromProducer creates Props from a Producer function.
func FromProducer(p Producer) Props {
	return Props{
		Producer:        p,
		MailboxCapacity: 256,
		Supervisor:      DefaultSupervisorStrategy(),
	}
}

// FromFunc creates Props from a stateless ActorFunc.
func FromFunc(fn ActorFunc) Props {
	return FromProducer(func() Actor { return fn })
}

// WithMailboxCapacity sets the bounded user mailbox capacity.
func (p Props) WithMailboxCapacity(cap int) Props {
	p.MailboxCapacity = cap
	return p
}

// WithSupervisor sets the child supervision strategy.
func (p Props) WithSupervisor(s SupervisorStrategy) Props {
	p.Supervisor = s
	return p
}

// GrainOptions configures virtual grain lifecycle policies such as idle passivation.
type GrainOptions struct {
	IdleTimeout time.Duration
}

type grainRegistration struct {
	props Props
	opts  GrainOptions
}

// DeadLetterEvent records a message that could not be delivered (unknown actor, stopped actor, or full mailbox).
type DeadLetterEvent struct {
	Target    PID       `json:"target"`
	Sender    PID       `json:"sender"`
	Message   any       `json:"message"`
	Reason    string    `json:"reason"`
	Timestamp time.Time `json:"timestamp"`
}

// RemoteEnvelope is the wire payload used for location-transparent cross-node actor delivery and remote Ask replies.
type RemoteEnvelope struct {
	Target        PID             `json:"target"`
	Sender        PID             `json:"sender"`
	HighPri       bool            `json:"high_pri,omitempty"`
	CorrelationID string          `json:"correlation_id,omitempty"`
	IsReply       bool            `json:"is_reply,omitempty"`
	ErrorText     string          `json:"error_text,omitempty"`
	Payload       json.RawMessage `json:"payload"`
}

// RemoteTransport delivers a RemoteEnvelope to a remote actor system node.
type RemoteTransport func(env RemoteEnvelope) error

// ============================================================================
// Pooled Epoch-Guarded Ask Waiter & GC-Safe Power-of-Two Ring Mailbox
// ============================================================================

type askWaiter struct {
	mu    sync.Mutex
	token uint64
	ch    chan any
}

var askWaiterPool = sync.Pool{
	New: func() any {
		return &askWaiter{
			token: 1,
			ch:    make(chan any, 1),
		}
	},
}

func acquireAskWaiter() (*askWaiter, uint64) {
	w := askWaiterPool.Get().(*askWaiter)
	w.mu.Lock()
	w.token++
	tok := w.token
	select {
	case <-w.ch:
	default:
	}
	w.mu.Unlock()
	return w, tok
}

func (w *askWaiter) deliver(tok uint64, reply any) {
	w.mu.Lock()
	if w.token == tok {
		select {
		case w.ch <- reply:
		default:
		}
	}
	w.mu.Unlock()
}

func (w *askWaiter) release() {
	w.mu.Lock()
	w.token++
	select {
	case <-w.ch:
	default:
	}
	w.mu.Unlock()
	askWaiterPool.Put(w)
}

var askTimerPool = sync.Pool{
	New: func() any {
		t := time.NewTimer(time.Hour)
		t.Stop()
		return t
	},
}

func acquireTimer(d time.Duration) *time.Timer {
	t := askTimerPool.Get().(*time.Timer)
	t.Reset(d)
	return t
}

func releaseTimer(t *time.Timer) {
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
	askTimerPool.Put(t)
}

type envelope struct {
	msg           any
	sender        PID
	replyCh       chan any
	waiter        *askWaiter
	waiterToken   uint64
	remoteCorrID  string
}

// envelopeRing is a power-of-two circular ring buffer that zeroes popped slots so
// message pointers and reply waiters never remain pinned in backing arrays for the GC.
type envelopeRing struct {
	buf    []envelope
	head   int
	tail   int
	count  int
	maxCap int // 0 = unbounded system queue, >0 = bounded user mailbox
}

func nextPow2(v int) int {
	p := 16
	for p < v {
		p <<= 1
	}
	return p
}

func (r *envelopeRing) push(env envelope) bool {
	if r.maxCap > 0 && r.count >= r.maxCap {
		return false
	}
	if len(r.buf) == 0 {
		initCap := 16
		if r.maxCap > 0 && r.maxCap < initCap {
			initCap = nextPow2(r.maxCap)
		}
		r.buf = make([]envelope, initCap)
	} else if r.count == len(r.buf) {
		newLen := len(r.buf) << 1
		newBuf := make([]envelope, newLen)
		if r.head < r.tail {
			copy(newBuf, r.buf[r.head:r.tail])
		} else {
			n := copy(newBuf, r.buf[r.head:])
			copy(newBuf[n:], r.buf[:r.tail])
		}
		clear(r.buf)
		r.buf = newBuf
		r.head = 0
		r.tail = r.count
	}
	r.buf[r.tail] = env
	r.tail = (r.tail + 1) & (len(r.buf) - 1)
	r.count++
	return true
}

func (r *envelopeRing) pop() (envelope, bool) {
	if r.count == 0 {
		return envelope{}, false
	}
	idx := r.head
	env := r.buf[idx]
	r.buf[idx] = envelope{} // Zero slot immediately for GC safety
	r.head = (idx + 1) & (len(r.buf) - 1)
	r.count--
	return env, true
}

type internalEscalateMsg struct {
	child  PID
	reason any
}

type actorCell struct {
	system       *System
	self         PID
	parent       PID
	props        Props
	isGrain      bool
	idleTimeout  time.Duration
	lastActiveNs atomic.Int64
	mu           sync.Mutex
	instance     Actor
	children     map[string]*actorCell
	highQueue    envelopeRing
	normalQueue  envelopeRing
	signalCh     chan struct{}
	stopCh       chan struct{}
	stopped      atomic.Bool
	restarts     []time.Time
	restartCount atomic.Uint64
	loopCtx      Context
}

// Context provides execution context to an Actor during Receive.
type Context struct {
	cell   *actorCell
	env    envelope
	system *System
}

// Self returns the actor's own PID.
func (c *Context) Self() PID { return c.cell.self }

// Sender returns the sender PID of the current message (if any).
func (c *Context) Sender() PID { return c.env.sender }

// Parent returns the parent supervisor's PID (if any).
func (c *Context) Parent() PID { return c.cell.parent }

// Message returns the currently processed message.
func (c *Context) Message() any { return c.env.msg }

// System returns the hosting Actor System.
func (c *Context) System() *System { return c.system }

// RestartCount returns how many times this actor cell has been restarted by its supervisor.
func (c *Context) RestartCount() uint64 { return c.cell.restartCount.Load() }

// Respond replies to a local Ask, a remote cross-node Ask, or sends a message back to Sender().
func (c *Context) Respond(reply any) {
	if c.env.waiter != nil {
		c.env.waiter.deliver(c.env.waiterToken, reply)
		return
	}
	if c.env.replyCh != nil {
		select {
		case c.env.replyCh <- reply:
		default:
		}
		return
	}
	if c.env.remoteCorrID != "" && !c.env.sender.IsZero() {
		_ = c.system.sendRemoteReply(c.env.sender, c.cell.self, c.env.remoteCorrID, reply, "")
		return
	}
	if !c.env.sender.IsZero() {
		_ = c.system.SendWithSender(c.env.sender, c.cell.self, reply)
	}
}

// SpawnChild spawns a supervised child actor under the current actor.
func (c *Context) SpawnChild(name string, props Props) (PID, error) {
	childID := c.cell.self.ID + "/" + strings.TrimSpace(name)
	return c.system.spawnInternal(childID, c.cell.self, props, false, 0)
}

// SystemOptions configures capacity and background housekeeping limits for an Actor System.
type SystemOptions struct {
	MaxDeadLetters     int
	GrainSweepInterval time.Duration
}

// SystemStats provides operational telemetry for an Actor System.
type SystemStats struct {
	ActiveActors          int    `json:"active_actors"`
	SpawnedTotal          uint64 `json:"spawned_total"`
	StoppedTotal          uint64 `json:"stopped_total"`
	RestartsTotal         uint64 `json:"restarts_total"`
	DeadLettersTotal      uint64 `json:"dead_letters_total"`
	DeadLettersBuffered   int    `json:"dead_letters_buffered"`
	DeadLettersEvicted    uint64 `json:"dead_letters_evicted"`
	ActivatedGrainsTotal  uint64 `json:"activated_grains_total"`
	PassivatedGrainsTotal uint64 `json:"passivated_grains_total"`
	RemoteSentTotal       uint64 `json:"remote_sent_total"`
	RemoteRecvTotal       uint64 `json:"remote_recv_total"`
	RemoteUncertainTotal  uint64 `json:"remote_uncertain_total"`
}

type remoteAskEntry struct {
	waiter *askWaiter
	token  uint64
}

// System manages actor lifecycles, circular ring mailboxes, supervision trees, virtual grains, and remote transport.
type System struct {
	mu              sync.RWMutex
	grainMu         sync.Mutex
	nodeName        string
	maxDeadLetters  int
	seq             atomic.Uint64
	askSeq          atomic.Uint64
	shuttingDown    atomic.Bool
	stopReaperOnce  sync.Once
	reaperStopCh    chan struct{}
	loopWg          sync.WaitGroup
	cells           map[string]*actorCell
	grainKinds      map[string]grainRegistration
	deadRing        []DeadLetterEvent
	deadHead        int
	deadCount       int
	remoteTransport RemoteTransport
	remoteCloser    func() error
	remoteAskMu     sync.Mutex
	remoteAsks      map[string]remoteAskEntry

	spawnedTotal     atomic.Uint64
	stoppedTotal     atomic.Uint64
	restartsTotal    atomic.Uint64
	deadTotal        atomic.Uint64
	deadEvicted      atomic.Uint64
	grainsActivated  atomic.Uint64
	grainsPassivated atomic.Uint64
	remoteSent       atomic.Uint64
	remoteRecv       atomic.Uint64
	remoteUncertain  atomic.Uint64
}

// NewSystem creates an Actor System for nodeName with a bounded 1,024-entry dead-letter ring.
func NewSystem(nodeName string) *System {
	return NewSystemWithOptions(nodeName, SystemOptions{
		MaxDeadLetters: 1024,
	})
}

// NewSystemWithOptions creates an Actor System with explicit dead-letter bounds and optional grain sweep cadence.
func NewSystemWithOptions(nodeName string, opts SystemOptions) *System {
	if strings.TrimSpace(nodeName) == "" {
		nodeName = "local"
	}
	if opts.MaxDeadLetters <= 0 {
		opts.MaxDeadLetters = 1024
	}
	s := &System{
		nodeName:       strings.TrimSpace(nodeName),
		maxDeadLetters: opts.MaxDeadLetters,
		reaperStopCh:   make(chan struct{}),
		cells:          make(map[string]*actorCell),
		grainKinds:     make(map[string]grainRegistration),
		deadRing:       make([]DeadLetterEvent, opts.MaxDeadLetters),
		remoteAsks:     make(map[string]remoteAskEntry),
	}
	if opts.GrainSweepInterval > 0 {
		s.loopWg.Add(1)
		go s.grainReaperLoop(opts.GrainSweepInterval)
	}
	return s
}

func (s *System) grainReaperLoop(interval time.Duration) {
	defer s.loopWg.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.reaperStopCh:
			return
		case now := <-ticker.C:
			_ = s.SweepIdleGrains(now.UTC())
		}
	}
}

// NodeName returns this actor system's node identifier.
func (s *System) NodeName() string { return s.nodeName }

// SetRemoteTransport registers a location-transparent transport hook for remote PIDs.
func (s *System) SetRemoteTransport(rt RemoteTransport) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.remoteTransport = rt
}

// AttachTCPTransport binds a TCPTransport to this System for both outbound Send/Ask and inbound DeliverRemote,
// and closes it automatically during System.Shutdown.
func (s *System) AttachTCPTransport(tr *TCPTransport) {
	if tr == nil {
		return
	}
	tr.BindSystem(s)
	s.mu.Lock()
	s.remoteTransport = tr.SendEnvelope
	s.remoteCloser = tr.Close
	s.mu.Unlock()
}

// Spawn creates and starts a top-level actor with an optional name.
func (s *System) Spawn(name string, props Props) (PID, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = fmt.Sprintf("actor-%d", s.seq.Add(1))
	}
	return s.spawnInternal(name, PID{}, props, false, 0)
}

func (s *System) spawnInternal(id string, parent PID, props Props, isGrain bool, idleTimeout time.Duration) (PID, error) {
	if s.shuttingDown.Load() {
		return PID{}, ErrSystemShuttingDown
	}
	if props.MailboxCapacity <= 0 {
		props.MailboxCapacity = 256
	}
	if props.Supervisor.Decider == nil {
		props.Supervisor = DefaultSupervisorStrategy()
	}

	pid := PID{Node: s.nodeName, ID: id}

	s.mu.Lock()
	if s.shuttingDown.Load() {
		s.mu.Unlock()
		return PID{}, ErrSystemShuttingDown
	}
	if _, exists := s.cells[id]; exists {
		s.mu.Unlock()
		return pid, nil
	}
	cell := &actorCell{
		system:      s,
		self:        pid,
		parent:      parent,
		props:       props,
		isGrain:     isGrain,
		idleTimeout: idleTimeout,
		instance:    props.Producer(),
		children:    make(map[string]*actorCell),
		normalQueue: envelopeRing{maxCap: props.MailboxCapacity},
		signalCh:    make(chan struct{}, 1),
		stopCh:      make(chan struct{}),
	}
	cell.lastActiveNs.Store(time.Now().UTC().UnixNano())
	s.cells[id] = cell
	if !parent.IsZero() {
		if pCell, ok := s.cells[parent.ID]; ok {
			pCell.mu.Lock()
			pCell.children[id] = cell
			pCell.mu.Unlock()
		}
	}
	s.spawnedTotal.Add(1)
	s.loopWg.Add(1)
	s.mu.Unlock()

	go cell.runLoop()
	_ = cell.enqueue(envelope{msg: Started{}}, true)
	return pid, nil
}

func (cell *actorCell) enqueue(env envelope, highPriority bool) error {
	if cell.stopped.Load() {
		cell.system.recordDeadLetter(cell.self, env.sender, env.msg, "actor_stopped")
		return ErrActorNotFound
	}
	cell.mu.Lock()
	if cell.stopped.Load() {
		cell.mu.Unlock()
		cell.system.recordDeadLetter(cell.self, env.sender, env.msg, "actor_stopped")
		return ErrActorNotFound
	}
	if highPriority {
		cell.highQueue.push(env)
	} else {
		if !cell.normalQueue.push(env) {
			cell.mu.Unlock()
			cell.system.recordDeadLetter(cell.self, env.sender, env.msg, "mailbox_full")
			return ErrMailboxFull
		}
	}
	cell.lastActiveNs.Store(time.Now().UTC().UnixNano())
	cell.mu.Unlock()

	select {
	case cell.signalCh <- struct{}{}:
	default:
	}
	return nil
}

func (cell *actorCell) popNext() (envelope, bool) {
	cell.mu.Lock()
	defer cell.mu.Unlock()
	if env, ok := cell.highQueue.pop(); ok {
		return env, true
	}
	return cell.normalQueue.pop()
}

func (cell *actorCell) runLoop() {
	defer cell.system.loopWg.Done()
	for {
		for {
			if cell.stopped.Load() {
				return
			}
			env, ok := cell.popNext()
			if !ok {
				break
			}
			if esc, isEsc := env.msg.(internalEscalateMsg); isEsc {
				cell.handleFailure(EscalatedFailure{Child: esc.child, Reason: esc.reason})
				continue
			}
			cell.invokeLoopReceive(env)
			if cell.isGrain {
				cell.lastActiveNs.Store(time.Now().UTC().UnixNano())
			}
		}
		select {
		case <-cell.stopCh:
			return
		case <-cell.signalCh:
		}
	}
}

func (cell *actorCell) invokeLoopReceive(env envelope) {
	defer func() {
		cell.loopCtx.env = envelope{} // Clear references immediately after Receive
		if r := recover(); r != nil {
			cell.handleFailure(r)
		}
	}()
	cell.loopCtx = Context{
		cell:   cell,
		env:    env,
		system: cell.system,
	}
	cell.mu.Lock()
	inst := cell.instance
	cell.mu.Unlock()
	if inst != nil {
		inst.Receive(&cell.loopCtx)
	}
}

func (cell *actorCell) invokeLifecycleSync(msg any) {
	defer func() {
		_ = recover()
	}()
	cell.mu.Lock()
	inst := cell.instance
	cell.mu.Unlock()
	if inst != nil {
		ctx := Context{
			cell:   cell,
			env:    envelope{msg: msg},
			system: cell.system,
		}
		inst.Receive(&ctx)
	}
}

func (cell *actorCell) handleFailure(reason any) {
	strat := cell.props.Supervisor
	var pCell *actorCell
	if !cell.parent.IsZero() {
		cell.system.mu.RLock()
		pCell = cell.system.cells[cell.parent.ID]
		cell.system.mu.RUnlock()
		if pCell != nil {
			strat = pCell.props.Supervisor
		}
	}

	directive := DirectiveRestart
	if strat.Decider != nil {
		directive = strat.Decider(reason)
	}

	switch directive {
	case DirectiveResume:
		return
	case DirectiveStop:
		_ = cell.system.Stop(cell.self)
		return
	case DirectiveEscalate:
		if pCell != nil {
			_ = pCell.enqueue(envelope{msg: internalEscalateMsg{child: cell.self, reason: reason}}, true)
			return
		}
		// Top-level actor with no parent stops on unhandled escalation
		_ = cell.system.Stop(cell.self)
		return
	default:
		if pCell != nil && strat.Kind == StrategyAllForOne {
			pCell.restartAllChildren(reason)
			return
		}
		cell.restartSelf(reason, strat)
	}
}

func (cell *actorCell) snapshotChildren() []*actorCell {
	cell.mu.Lock()
	defer cell.mu.Unlock()
	if len(cell.children) == 0 {
		return nil
	}
	out := make([]*actorCell, 0, len(cell.children))
	for _, ch := range cell.children {
		out = append(out, ch)
	}
	return out
}

func (cell *actorCell) restartSelf(reason any, strat SupervisorStrategy) {
	// Stop existing children before recreating this actor's state so restarts never orphan child subtrees
	for _, ch := range cell.snapshotChildren() {
		_ = cell.system.stopCellInternal(ch.self, false, false)
	}

	now := time.Now().UTC()
	cell.mu.Lock()
	if strat.Within > 0 {
		cutoff := now.Add(-strat.Within)
		kept := cell.restarts[:0]
		for _, t := range cell.restarts {
			if t.After(cutoff) {
				kept = append(kept, t)
			}
		}
		cell.restarts = kept
	}
	if strat.MaxRetries > 0 && len(cell.restarts) >= strat.MaxRetries {
		cell.mu.Unlock()
		_ = cell.system.Stop(cell.self)
		return
	}
	cell.restarts = append(cell.restarts, now)
	cell.instance = cell.props.Producer()
	cell.restartCount.Add(1)
	cell.system.restartsTotal.Add(1)
	inst := cell.instance
	cell.mu.Unlock()

	if inst != nil {
		ctx := Context{
			cell:   cell,
			env:    envelope{msg: Restarting{Reason: reason}},
			system: cell.system,
		}
		func() {
			defer func() { _ = recover() }()
			inst.Receive(&ctx)
		}()
	}
}

func (cell *actorCell) restartAllChildren(reason any) {
	children := cell.snapshotChildren()
	cell.mu.Lock()
	strat := cell.props.Supervisor
	cell.mu.Unlock()

	for _, ch := range children {
		ch.restartSelf(reason, strat)
	}
}

// Stop gracefully terminates the actor identified by pid (recursively stopping its child subtree first) and notifies its parent.
func (s *System) Stop(pid PID) error {
	return s.stopCellInternal(pid, true, false)
}

func (s *System) stopCellInternal(pid PID, notifyParent bool, passivating bool) error {
	s.mu.RLock()
	cell, ok := s.cells[pid.ID]
	s.mu.RUnlock()
	if !ok {
		return ErrActorNotFound
	}

	// 1. Recursively stop child actors bottom-up before stopping parent
	for _, ch := range cell.snapshotChildren() {
		_ = s.stopCellInternal(ch.self, false, false)
	}

	// 2. Unregister from system and parent's children map
	s.mu.Lock()
	delete(s.cells, pid.ID)
	if !cell.parent.IsZero() {
		if pCell, pOk := s.cells[cell.parent.ID]; pOk {
			pCell.mu.Lock()
			delete(pCell.children, pid.ID)
			pCell.mu.Unlock()
		}
	}
	s.mu.Unlock()

	if cell.stopped.Swap(true) {
		return nil
	}
	s.stoppedTotal.Add(1)
	if passivating {
		s.grainsPassivated.Add(1)
		cell.invokeLifecycleSync(Passivating{})
	}
	cell.invokeLifecycleSync(Stopping{})
	close(cell.stopCh)

	if notifyParent && !cell.parent.IsZero() && !s.shuttingDown.Load() {
		_ = s.SendPriority(cell.parent, Terminated{Who: pid})
	}
	return nil
}

// Shutdown stops new spawns, closes any attached TCPTransport, stops all actors recursively, and waits for all actor loops to exit.
func (s *System) Shutdown(ctx context.Context) error {
	s.shuttingDown.Store(true)
	s.stopReaperOnce.Do(func() {
		close(s.reaperStopCh)
	})

	s.mu.Lock()
	closer := s.remoteCloser
	s.remoteCloser = nil
	roots := make([]PID, 0, len(s.cells))
	for _, cell := range s.cells {
		if cell.parent.IsZero() {
			roots = append(roots, cell.self)
		}
	}
	// Include any remaining cells whose parent was already removed
	if len(roots) == 0 {
		for _, cell := range s.cells {
			roots = append(roots, cell.self)
		}
	}
	s.mu.Unlock()

	if closer != nil {
		_ = closer()
	}
	for _, pid := range roots {
		_ = s.stopCellInternal(pid, false, false)
	}

	done := make(chan struct{})
	go func() {
		s.loopWg.Wait()
		close(done)
	}()

	if ctx == nil {
		<-done
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Stats returns point-in-time operational telemetry for the Actor System.
func (s *System) Stats() SystemStats {
	s.mu.RLock()
	active := len(s.cells)
	dlBuf := s.deadCount
	s.mu.RUnlock()
	return SystemStats{
		ActiveActors:          active,
		SpawnedTotal:          s.spawnedTotal.Load(),
		StoppedTotal:          s.stoppedTotal.Load(),
		RestartsTotal:         s.restartsTotal.Load(),
		DeadLettersTotal:      s.deadTotal.Load(),
		DeadLettersBuffered:   dlBuf,
		DeadLettersEvicted:    s.deadEvicted.Load(),
		ActivatedGrainsTotal:  s.grainsActivated.Load(),
		PassivatedGrainsTotal: s.grainsPassivated.Load(),
		RemoteSentTotal:       s.remoteSent.Load(),
		RemoteRecvTotal:       s.remoteRecv.Load(),
		RemoteUncertainTotal:  s.remoteUncertain.Load(),
	}
}

// Send dispatches a normal-priority message to target (locally or over RemoteTransport).
func (s *System) Send(target PID, msg any) error {
	return s.SendWithSender(target, PID{}, msg)
}

// SendPriority dispatches a high-priority system/urgent message to target.
func (s *System) SendPriority(target PID, msg any) error {
	return s.deliver(target, PID{}, msg, nil, 0, "", false, true)
}

// SendWithSender dispatches a message to target with an explicit sender PID.
func (s *System) SendWithSender(target, sender PID, msg any) error {
	return s.deliver(target, sender, msg, nil, 0, "", false, false)
}

// Ask sends msg to target (local or remote) and awaits a response via Context.Respond within timeout.
func (s *System) Ask(ctx context.Context, target PID, msg any, timeout time.Duration) (any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}

	waiter, tok := acquireAskWaiter()
	defer waiter.release()

	var corrID string
	isRemote := target.Node != "" && target.Node != s.nodeName
	sender := PID{}
	if isRemote {
		corrID = fmt.Sprintf("ask-%s-%d", s.nodeName, s.askSeq.Add(1))
		sender = PID{Node: s.nodeName, ID: "$ask"}
		s.remoteAskMu.Lock()
		s.remoteAsks[corrID] = remoteAskEntry{waiter: waiter, token: tok}
		s.remoteAskMu.Unlock()
		defer func() {
			s.remoteAskMu.Lock()
			delete(s.remoteAsks, corrID)
			s.remoteAskMu.Unlock()
		}()
	}

	if err := s.deliver(target, sender, msg, waiter, tok, corrID, false, false); err != nil {
		return nil, err
	}

	timer := acquireTimer(timeout)
	defer releaseTimer(timer)

	select {
	case res := <-waiter.ch:
		if errStr, isErr := res.(remoteAskError); isErr {
			return nil, errors.New(string(errStr))
		}
		return res, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, ErrAskTimeout
	}
}

type remoteAskError string

func (s *System) sendRemoteReply(target, sender PID, corrID string, reply any, errText string) error {
	s.mu.RLock()
	rt := s.remoteTransport
	s.mu.RUnlock()
	if rt == nil {
		return ErrNoRemoteTransport
	}
	var raw json.RawMessage
	if errText == "" {
		b, err := json.Marshal(reply)
		if err != nil {
			errText = err.Error()
		} else {
			raw = b
		}
	}
	err := rt(RemoteEnvelope{
		Target:        target,
		Sender:        sender,
		HighPri:       true,
		CorrelationID: corrID,
		IsReply:       true,
		ErrorText:     errText,
		Payload:       raw,
	})
	if err == nil {
		s.remoteSent.Add(1)
	} else if errors.Is(err, ErrUncertainDelivery) {
		s.remoteUncertain.Add(1)
	}
	return err
}

func (s *System) deliver(
	target, sender PID,
	msg any,
	waiter *askWaiter,
	waiterToken uint64,
	corrID string,
	fromRemote bool,
	highPri bool,
) error {
	if s.shuttingDown.Load() {
		return ErrSystemShuttingDown
	}
	if !fromRemote && target.Node != "" && target.Node != s.nodeName {
		s.mu.RLock()
		rt := s.remoteTransport
		s.mu.RUnlock()
		if rt == nil {
			s.recordDeadLetter(target, sender, msg, "no_remote_transport")
			return ErrNoRemoteTransport
		}
		raw, err := json.Marshal(msg)
		if err != nil {
			return err
		}
		err = rt(RemoteEnvelope{
			Target:        target,
			Sender:        sender,
			HighPri:       highPri,
			CorrelationID: corrID,
			Payload:       raw,
		})
		if err == nil {
			s.remoteSent.Add(1)
		} else if errors.Is(err, ErrUncertainDelivery) {
			s.remoteUncertain.Add(1)
		}
		return err
	}

	s.mu.RLock()
	cell, ok := s.cells[target.ID]
	s.mu.RUnlock()
	if !ok && strings.HasPrefix(target.ID, "grain:") {
		if spawnedCell, err := s.activateGrain(target.ID); err == nil && spawnedCell != nil {
			cell = spawnedCell
			ok = true
		}
	}
	if !ok {
		s.recordDeadLetter(target, sender, msg, "actor_not_found")
		return ErrActorNotFound
	}

	env := envelope{
		msg:         msg,
		sender:      sender,
		waiter:      waiter,
		waiterToken: waiterToken,
	}
	if fromRemote && corrID != "" {
		env.remoteCorrID = corrID
	}
	return cell.enqueue(env, highPri)
}

// DeliverRemote delivers an incoming RemoteEnvelope (message or Ask reply) received from another node.
func (s *System) DeliverRemote(env RemoteEnvelope) error {
	s.remoteRecv.Add(1)
	if env.IsReply && env.CorrelationID != "" {
		s.remoteAskMu.Lock()
		entry, ok := s.remoteAsks[env.CorrelationID]
		s.remoteAskMu.Unlock()
		if !ok {
			return nil
		}
		if env.ErrorText != "" {
			entry.waiter.deliver(entry.token, remoteAskError(env.ErrorText))
			return nil
		}
		var decoded any
		if len(env.Payload) > 0 {
			_ = json.Unmarshal(env.Payload, &decoded)
		}
		entry.waiter.deliver(entry.token, decoded)
		return nil
	}

	var decoded any
	if len(env.Payload) > 0 {
		_ = json.Unmarshal(env.Payload, &decoded)
	}
	err := s.deliver(PID{Node: s.nodeName, ID: env.Target.ID}, env.Sender, decoded, nil, 0, env.CorrelationID, true, env.HighPri)
	if err != nil && env.CorrelationID != "" && !env.Sender.IsZero() {
		_ = s.sendRemoteReply(env.Sender, PID{Node: s.nodeName, ID: env.Target.ID}, env.CorrelationID, nil, err.Error())
	}
	return err
}

// ============================================================================
// Virtual Grains (Single-Flight Activation & Idle Passivation) + Dead-Letter Ring
// ============================================================================

// RegisterGrainKind registers a virtual actor kind that activates automatically on first message.
func (s *System) RegisterGrainKind(kind string, props Props) {
	s.RegisterGrainKindWithOptions(kind, props, GrainOptions{})
}

// RegisterGrainKindWithOptions registers a virtual actor kind with optional IdleTimeout passivation.
func (s *System) RegisterGrainKindWithOptions(kind string, props Props, opts GrainOptions) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.grainKinds[strings.TrimSpace(kind)] = grainRegistration{
		props: props,
		opts:  opts,
	}
}

// GrainPID returns the deterministic PID for a virtual grain (kind, identity).
func (s *System) GrainPID(kind, identity string) PID {
	return PID{
		Node: s.nodeName,
		ID:   fmt.Sprintf("grain:%s/%s", strings.TrimSpace(kind), strings.TrimSpace(identity)),
	}
}

func (s *System) activateGrain(grainID string) (*actorCell, error) {
	trimmed := strings.TrimPrefix(grainID, "grain:")
	slash := strings.IndexByte(trimmed, '/')
	if slash <= 0 {
		return nil, ErrGrainKindUnknown
	}
	kind := trimmed[:slash]

	// Serialize cold activations so Producer() runs at most once per grain identity
	s.grainMu.Lock()
	defer s.grainMu.Unlock()

	s.mu.RLock()
	if existing, ok := s.cells[grainID]; ok {
		s.mu.RUnlock()
		return existing, nil
	}
	reg, ok := s.grainKinds[kind]
	s.mu.RUnlock()
	if !ok {
		return nil, ErrGrainKindUnknown
	}

	if _, err := s.spawnInternal(grainID, PID{}, reg.props, true, reg.opts.IdleTimeout); err != nil {
		return nil, err
	}
	s.grainsActivated.Add(1)
	s.mu.RLock()
	cell := s.cells[grainID]
	s.mu.RUnlock()
	return cell, nil
}

// SweepIdleGrains passivates active virtual grains whose IdleTimeout has elapsed with an empty mailbox,
// delivering Passivating{} and Stopping{} before reclaiming their goroutines and cells.
func (s *System) SweepIdleGrains(now time.Time) int {
	nowNs := now.UTC().UnixNano()
	s.mu.RLock()
	var idlePIDs []PID
	for _, cell := range s.cells {
		if !cell.isGrain || cell.idleTimeout <= 0 || cell.stopped.Load() {
			continue
		}
		lastNs := cell.lastActiveNs.Load()
		if nowNs-lastNs < cell.idleTimeout.Nanoseconds() {
			continue
		}
		cell.mu.Lock()
		empty := cell.highQueue.count == 0 && cell.normalQueue.count == 0
		cell.mu.Unlock()
		if empty {
			idlePIDs = append(idlePIDs, cell.self)
		}
	}
	s.mu.RUnlock()

	passivated := 0
	for _, pid := range idlePIDs {
		if err := s.stopCellInternal(pid, false, true); err == nil {
			passivated++
		}
	}
	return passivated
}

func (s *System) recordDeadLetter(target, sender PID, msg any, reason string) {
	ev := DeadLetterEvent{
		Target:    target,
		Sender:    sender,
		Message:   msg,
		Reason:    reason,
		Timestamp: time.Now().UTC(),
	}
	s.deadTotal.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.maxDeadLetters <= 0 {
		return
	}
	if s.deadCount < s.maxDeadLetters {
		idx := (s.deadHead + s.deadCount) % s.maxDeadLetters
		s.deadRing[idx] = ev
		s.deadCount++
	} else {
		s.deadRing[s.deadHead] = ev
		s.deadHead = (s.deadHead + 1) % s.maxDeadLetters
		s.deadEvicted.Add(1)
	}
}

// DeadLetters returns a chronological snapshot of recorded DeadLetterEvents within the bounded ring buffer.
func (s *System) DeadLetters() []DeadLetterEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]DeadLetterEvent, s.deadCount)
	for i := 0; i < s.deadCount; i++ {
		out[i] = s.deadRing[(s.deadHead+i)%s.maxDeadLetters]
	}
	return out
}
