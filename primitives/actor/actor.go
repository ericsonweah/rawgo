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
	ErrActorNotFound     = errors.New("actor: PID not found")
	ErrMailboxFull       = errors.New("actor: mailbox full")
	ErrAskTimeout        = errors.New("actor: Ask timed out")
	ErrNoRemoteTransport = errors.New("actor: no remote transport registered")
	ErrGrainKindUnknown  = errors.New("actor: unknown virtual grain kind")
)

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
	Started    struct{}
	Stopping   struct{}
	Restarting struct{ Reason any }
	Terminated struct{ Who PID }
)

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

// DeadLetterEvent records a message that could not be delivered (unknown actor, stopped actor, or full mailbox).
type DeadLetterEvent struct {
	Target    PID       `json:"target"`
	Sender    PID       `json:"sender"`
	Message   any       `json:"message"`
	Reason    string    `json:"reason"`
	Timestamp time.Time `json:"timestamp"`
}

// RemoteEnvelope is the wire payload used for location-transparent cross-node actor delivery.
type RemoteEnvelope struct {
	Target  PID             `json:"target"`
	Sender  PID             `json:"sender"`
	HighPri bool            `json:"high_pri,omitempty"`
	Payload json.RawMessage `json:"payload"`
}

// RemoteTransport delivers a RemoteEnvelope to a remote actor system node.
type RemoteTransport func(env RemoteEnvelope) error

type envelope struct {
	msg     any
	sender  PID
	replyCh chan any
}

type actorCell struct {
	system       *System
	self         PID
	parent       PID
	props        Props
	mu           sync.Mutex
	instance     Actor
	children     map[string]*actorCell
	highQueue    []envelope
	normalQueue  []envelope
	signalCh     chan struct{}
	stopCh       chan struct{}
	stopped      atomic.Bool
	restarts     []time.Time
	restartCount atomic.Uint64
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

// Respond replies to an Ask caller or sends a message back to Sender().
func (c *Context) Respond(reply any) {
	if c.env.replyCh != nil {
		select {
		case c.env.replyCh <- reply:
		default:
		}
		return
	}
	if !c.env.sender.IsZero() {
		_ = c.system.SendWithSender(c.env.sender, c.cell.self, reply)
	}
}

// SpawnChild spawns a supervised child actor under the current actor.
func (c *Context) SpawnChild(name string, props Props) (PID, error) {
	childID := c.cell.self.ID + "/" + strings.TrimSpace(name)
	return c.system.spawnInternal(childID, c.cell.self, props)
}

// System manages actor lifecycles, mailboxes, supervision, virtual grains, and remote transport.
type System struct {
	mu              sync.RWMutex
	nodeName        string
	seq             atomic.Uint64
	cells           map[string]*actorCell
	grainKinds      map[string]Props
	deadLetters     []DeadLetterEvent
	remoteTransport RemoteTransport
}

// NewSystem creates an Actor System for nodeName.
func NewSystem(nodeName string) *System {
	if strings.TrimSpace(nodeName) == "" {
		nodeName = "local"
	}
	return &System{
		nodeName:   strings.TrimSpace(nodeName),
		cells:      make(map[string]*actorCell),
		grainKinds: make(map[string]Props),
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

// Spawn creates and starts a top-level actor with an optional name.
func (s *System) Spawn(name string, props Props) (PID, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = fmt.Sprintf("actor-%d", s.seq.Add(1))
	}
	return s.spawnInternal(name, PID{}, props)
}

func (s *System) spawnInternal(id string, parent PID, props Props) (PID, error) {
	if props.MailboxCapacity <= 0 {
		props.MailboxCapacity = 256
	}
	if props.Supervisor.Decider == nil {
		props.Supervisor = DefaultSupervisorStrategy()
	}

	pid := PID{Node: s.nodeName, ID: id}
	cell := &actorCell{
		system:   s,
		self:     pid,
		parent:   parent,
		props:    props,
		instance: props.Producer(),
		children: make(map[string]*actorCell),
		signalCh: make(chan struct{}, 1),
		stopCh:   make(chan struct{}),
	}

	s.mu.Lock()
	if _, exists := s.cells[id]; exists {
		s.mu.Unlock()
		return pid, nil
	}
	s.cells[id] = cell
	if !parent.IsZero() {
		if pCell, ok := s.cells[parent.ID]; ok {
			pCell.mu.Lock()
			pCell.children[id] = cell
			pCell.mu.Unlock()
		}
	}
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
	if highPriority {
		cell.highQueue = append(cell.highQueue, env)
	} else {
		if len(cell.normalQueue) >= cell.props.MailboxCapacity {
			cell.mu.Unlock()
			cell.system.recordDeadLetter(cell.self, env.sender, env.msg, "mailbox_full")
			return ErrMailboxFull
		}
		cell.normalQueue = append(cell.normalQueue, env)
	}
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
	if len(cell.highQueue) > 0 {
		env := cell.highQueue[0]
		cell.highQueue = cell.highQueue[1:]
		return env, true
	}
	if len(cell.normalQueue) > 0 {
		env := cell.normalQueue[0]
		cell.normalQueue = cell.normalQueue[1:]
		return env, true
	}
	return envelope{}, false
}

func (cell *actorCell) runLoop() {
	for {
		for {
			if cell.stopped.Load() {
				return
			}
			env, ok := cell.popNext()
			if !ok {
				break
			}
			cell.invokeReceive(env)
		}
		select {
		case <-cell.stopCh:
			return
		case <-cell.signalCh:
		}
	}
}

func (cell *actorCell) invokeReceive(env envelope) {
	defer func() {
		if r := recover(); r != nil {
			cell.handleFailure(r)
		}
	}()
	ctx := &Context{
		cell:   cell,
		env:    env,
		system: cell.system,
	}
	cell.mu.Lock()
	inst := cell.instance
	cell.mu.Unlock()
	if inst != nil {
		inst.Receive(ctx)
	}
}

func (cell *actorCell) handleFailure(reason any) {
	strat := cell.props.Supervisor
	if !cell.parent.IsZero() {
		cell.system.mu.RLock()
		pCell, ok := cell.system.cells[cell.parent.ID]
		cell.system.mu.RUnlock()
		if ok {
			strat = pCell.props.Supervisor
			if strat.Kind == StrategyAllForOne {
				pCell.restartAllChildren(reason)
				return
			}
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
	default:
		cell.restartSelf(reason, strat)
	}
}

func (cell *actorCell) restartSelf(reason any, strat SupervisorStrategy) {
	now := time.Now().UTC()
	cell.mu.Lock()
	if strat.Within > 0 {
		cutoff := now.Add(-strat.Within)
		var recent []time.Time
		for _, t := range cell.restarts {
			if t.After(cutoff) {
				recent = append(recent, t)
			}
		}
		cell.restarts = recent
	}
	if strat.MaxRetries > 0 && len(cell.restarts) >= strat.MaxRetries {
		cell.mu.Unlock()
		_ = cell.system.Stop(cell.self)
		return
	}
	cell.restarts = append(cell.restarts, now)
	cell.instance = cell.props.Producer()
	cell.restartCount.Add(1)
	inst := cell.instance
	cell.mu.Unlock()

	if inst != nil {
		inst.Receive(&Context{
			cell:   cell,
			env:    envelope{msg: Restarting{Reason: reason}},
			system: cell.system,
		})
	}
}

func (cell *actorCell) restartAllChildren(reason any) {
	cell.mu.Lock()
	children := make([]*actorCell, 0, len(cell.children))
	for _, ch := range cell.children {
		children = append(children, ch)
	}
	strat := cell.props.Supervisor
	cell.mu.Unlock()

	for _, ch := range children {
		ch.restartSelf(reason, strat)
	}
}

// Stop gracefully terminates the actor identified by pid and notifies its parent.
func (s *System) Stop(pid PID) error {
	s.mu.Lock()
	cell, ok := s.cells[pid.ID]
	if !ok {
		s.mu.Unlock()
		return ErrActorNotFound
	}
	delete(s.cells, pid.ID)
	s.mu.Unlock()

	if cell.stopped.Swap(true) {
		return nil
	}
	cell.invokeReceive(envelope{msg: Stopping{}})
	close(cell.stopCh)

	if !cell.parent.IsZero() {
		_ = s.SendPriority(cell.parent, Terminated{Who: pid})
	}
	return nil
}

// Send dispatches a normal-priority message to target (locally or over RemoteTransport).
func (s *System) Send(target PID, msg any) error {
	return s.SendWithSender(target, PID{}, msg)
}

// SendPriority dispatches a high-priority system/urgent message to target.
func (s *System) SendPriority(target PID, msg any) error {
	return s.deliver(target, PID{}, msg, nil, true)
}

// SendWithSender dispatches a message to target with an explicit sender PID.
func (s *System) SendWithSender(target, sender PID, msg any) error {
	return s.deliver(target, sender, msg, nil, false)
}

// Ask sends msg to target and awaits a response via Context.Respond within timeout.
func (s *System) Ask(ctx context.Context, target PID, msg any, timeout time.Duration) (any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	replyCh := make(chan any, 1)
	if err := s.deliver(target, PID{}, msg, replyCh, false); err != nil {
		return nil, err
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case res := <-replyCh:
		return res, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, ErrAskTimeout
	}
}

func (s *System) deliver(target, sender PID, msg any, replyCh chan any, highPri bool) error {
	if target.Node != "" && target.Node != s.nodeName {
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
		return rt(RemoteEnvelope{
			Target:  target,
			Sender:  sender,
			HighPri: highPri,
			Payload: raw,
		})
	}

	s.mu.RLock()
	cell, ok := s.cells[target.ID]
	s.mu.RUnlock()
	if !ok {
		// Check if target is a virtual grain ("grain:<kind>/<identity>")
		if strings.HasPrefix(target.ID, "grain:") {
			if spawnedCell, err := s.activateGrain(target.ID); err == nil {
				cell = spawnedCell
				ok = true
			}
		}
	}
	if !ok {
		s.recordDeadLetter(target, sender, msg, "actor_not_found")
		return ErrActorNotFound
	}
	return cell.enqueue(envelope{msg: msg, sender: sender, replyCh: replyCh}, highPri)
}

// DeliverRemote delivers an incoming RemoteEnvelope received from another node.
func (s *System) DeliverRemote(env RemoteEnvelope) error {
	var decoded any
	if len(env.Payload) > 0 {
		_ = json.Unmarshal(env.Payload, &decoded)
	}
	return s.deliver(PID{Node: s.nodeName, ID: env.Target.ID}, env.Sender, decoded, nil, env.HighPri)
}

// ============================================================================
// Virtual Grains (On-Demand Keyed Actors) & Dead-Letter Office
// ============================================================================

// RegisterGrainKind registers a virtual actor kind that activates automatically on first message.
func (s *System) RegisterGrainKind(kind string, props Props) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.grainKinds[strings.TrimSpace(kind)] = props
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
	s.mu.RLock()
	props, ok := s.grainKinds[kind]
	s.mu.RUnlock()
	if !ok {
		return nil, ErrGrainKindUnknown
	}
	if _, err := s.spawnInternal(grainID, PID{}, props); err != nil {
		return nil, err
	}
	s.mu.RLock()
	cell := s.cells[grainID]
	s.mu.RUnlock()
	return cell, nil
}

func (s *System) recordDeadLetter(target, sender PID, msg any, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deadLetters = append(s.deadLetters, DeadLetterEvent{
		Target:    target,
		Sender:    sender,
		Message:   msg,
		Reason:    reason,
		Timestamp: time.Now().UTC(),
	})
}

// DeadLetters returns a copy of all recorded DeadLetterEvents.
func (s *System) DeadLetters() []DeadLetterEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]DeadLetterEvent, len(s.deadLetters))
	copy(out, s.deadLetters)
	return out
}
