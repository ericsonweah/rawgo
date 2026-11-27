package scheduler

import (
	"sync"
	"time"
)

// Clock abstracts time retrieval and timer creation so scheduling, DST
// transitions, wall-clock jumps, and process suspension can be verified
// deterministically without wall-clock sleeps.
type Clock interface {
	// Now returns the current time.
	Now() time.Time
	// NewTimer creates a Timer that will deliver the current time on its channel
	// after at least duration d.
	NewTimer(d time.Duration) Timer
}

// Timer represents a single-shot or resettable timer created by a [Clock].
type Timer interface {
	C() <-chan time.Time
	Stop() bool
	Reset(d time.Duration) bool
}

// RealClock is the default production [Clock] backed by the Go standard library
// [time] package.
type RealClock struct{}

// NewRealClock returns a production [Clock] backed by [time.Now] and [time.NewTimer].
func NewRealClock() RealClock {
	return RealClock{}
}

// Now returns [time.Now].
func (RealClock) Now() time.Time {
	return time.Now()
}

// NewTimer creates a standard library [time.Timer].
func (RealClock) NewTimer(d time.Duration) Timer {
	if d <= 0 {
		d = time.Nanosecond
	}
	return &realTimer{t: time.NewTimer(d)}
}

type realTimer struct {
	t *time.Timer
}

func (rt *realTimer) C() <-chan time.Time {
	return rt.t.C
}

func (rt *realTimer) Stop() bool {
	return rt.t.Stop()
}

func (rt *realTimer) Reset(d time.Duration) bool {
	if d <= 0 {
		d = time.Nanosecond
	}
	return rt.t.Reset(d)
}

// ManualClock is a deterministic, thread-safe controllable [Clock] for testing
// interval and calendar schedules, DST transitions, NTP forward/backward wall-clock
// jumps, and OS process suspension.
type ManualClock struct {
	mu          sync.Mutex
	now         time.Time
	elapsedMono time.Duration
	timers      map[*manualTimer]struct{}
	wallJumped  bool
	wallDelta   time.Duration
}

// NewManualClock creates a [ManualClock] initialized at start.
func NewManualClock(start time.Time) *ManualClock {
	if start.IsZero() {
		start = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	}
	return &ManualClock{
		now:    start,
		timers: make(map[*manualTimer]struct{}),
	}
}

// Now returns the current controlled time.
func (mc *ManualClock) Now() time.Time {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	return mc.now
}

// ElapsedMonotonic returns the total monotonic duration advanced on this clock,
// unaffected by [ManualClock.SetWallClock] jumps.
func (mc *ManualClock) ElapsedMonotonic() time.Duration {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	return mc.elapsedMono
}

// Advance moves both monotonic time and wall-clock time forward by d and fires
// any timers whose deadlines have been reached.
func (mc *ManualClock) Advance(d time.Duration) time.Time {
	mc.mu.Lock()
	if d > 0 {
		mc.now = mc.now.Add(d)
		mc.elapsedMono += d
	}
	now := mc.now
	toFire := mc.collectDueTimersLocked()
	mc.mu.Unlock()

	for _, mt := range toFire {
		mt.deliver(now)
	}
	return now
}

// Suspend simulates process suspension (e.g. SIGSTOP, VM pause, or laptop sleep)
// for duration d: time jumps forward by d in a single step and fires due timers
// once at the resumed instant.
func (mc *ManualClock) Suspend(d time.Duration) time.Time {
	return mc.Advance(d)
}

// SetWallClock simulates an operating-system wall-clock adjustment (such as an
// NTP step forward or backward) without changing elapsed monotonic time.
// Timers driven by elapsed duration remain anchored to monotonic progress, while
// wall-clock observers see the new timestamp on the next wakeup.
func (mc *ManualClock) SetWallClock(newWall time.Time) {
	mc.mu.Lock()
	delta := newWall.Sub(mc.now)
	mc.now = newWall
	mc.wallJumped = true
	mc.wallDelta += delta
	now := mc.now
	toFire := mc.collectDueTimersLocked()
	mc.mu.Unlock()

	for _, mt := range toFire {
		mt.deliver(now)
	}
}

// NewTimer creates a controllable [Timer] bound to mc.
func (mc *ManualClock) NewTimer(d time.Duration) Timer {
	if d < 0 {
		d = 0
	}
	mc.mu.Lock()
	mt := &manualTimer{
		clock:        mc,
		ch:           make(chan time.Time, 1),
		dueMono:      mc.elapsedMono + d,
		active:       true,
		createdAtNow: mc.now,
	}
	mc.timers[mt] = struct{}{}
	fireImmediate := d == 0
	now := mc.now
	if fireImmediate {
		delete(mc.timers, mt)
		mt.active = false
	}
	mc.mu.Unlock()

	if fireImmediate {
		mt.deliver(now)
	}
	return mt
}

func (mc *ManualClock) collectDueTimersLocked() []*manualTimer {
	var due []*manualTimer
	for mt := range mc.timers {
		if mt.active && mc.elapsedMono >= mt.dueMono {
			mt.active = false
			delete(mc.timers, mt)
			due = append(due, mt)
		}
	}
	return due
}

type manualTimer struct {
	clock        *ManualClock
	ch           chan time.Time
	dueMono      time.Duration
	active       bool
	createdAtNow time.Time
}

func (mt *manualTimer) C() <-chan time.Time {
	return mt.ch
}

func (mt *manualTimer) Stop() bool {
	mt.clock.mu.Lock()
	wasActive := mt.active
	mt.active = false
	delete(mt.clock.timers, mt)
	mt.clock.mu.Unlock()
	return wasActive
}

func (mt *manualTimer) Reset(d time.Duration) bool {
	if d < 0 {
		d = 0
	}
	mt.clock.mu.Lock()
	wasActive := mt.active
	// Drain any unread tick
	select {
	case <-mt.ch:
	default:
	}
	mt.dueMono = mt.clock.elapsedMono + d
	now := mt.clock.now
	if d == 0 {
		mt.active = false
		delete(mt.clock.timers, mt)
		mt.clock.mu.Unlock()
		mt.deliver(now)
		return wasActive
	}
	mt.active = true
	mt.clock.timers[mt] = struct{}{}
	mt.clock.mu.Unlock()
	return wasActive
}

func (mt *manualTimer) deliver(now time.Time) {
	select {
	case mt.ch <- now:
	default:
	}
}
