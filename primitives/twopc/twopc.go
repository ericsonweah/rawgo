package twopc

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

var (
	ErrParticipantAborted = errors.New("twopc: one or more participants voted NO during prepare phase")
	ErrDeadlockDetected   = errors.New("twopc: deadlock cycle detected in wait-for graph")
)

// TxState represents the lifecycle state of a 2PC distributed transaction.
type TxState string

const (
	StateInitiated   TxState = "INITIATED"
	StatePrepared    TxState = "PREPARED"
	StateCommitted   TxState = "COMMITTED"
	StateAborted     TxState = "ABORTED"
	StateCompensated TxState = "COMPENSATED"
)

// Participant represents a cohort resource manager in a 2PC / Saga transaction.
type Participant struct {
	ID         string
	Prepare    func(txID string) (bool, error)
	Commit     func(txID string) error
	Abort      func(txID string) error
	Compensate func(txID string) error
}

// LogEntry is a write-ahead coordinator log record used for crash recovery.
type LogEntry struct {
	TxID      string    `json:"tx_id"`
	State     TxState   `json:"state"`
	Timestamp time.Time `json:"timestamp"`
	Detail    string    `json:"detail,omitempty"`
}

// TransactionRecord captures the final outcome and audit trail of a 2PC transaction.
type TransactionRecord struct {
	TxID            string   `json:"tx_id"`
	State           TxState  `json:"state"`
	Participants    []string `json:"participants"`
	PreparedVotes   []string `json:"prepared_votes"`
	CompensatedStep []string `json:"compensated_steps,omitempty"`
}

// Coordinator manages Two-Phase Commit transactions, WAL decision records, and Presumed-Abort recovery.
type Coordinator struct {
	mu           sync.Mutex
	wal          []LogEntry
	transactions map[string]*TransactionRecord
	participants map[string][]Participant
}

// NewCoordinator creates a new 2PC Coordinator.
func NewCoordinator() *Coordinator {
	return &Coordinator{
		transactions: make(map[string]*TransactionRecord),
		participants: make(map[string][]Participant),
	}
}

func (c *Coordinator) appendWAL(txID string, state TxState, detail string) {
	c.wal = append(c.wal, LogEntry{
		TxID:      txID,
		State:     state,
		Timestamp: time.Now().UTC(),
		Detail:    detail,
	})
}

// Execute runs the full 2PC Prepare + Commit/Abort protocol across cohort participants.
// If any participant votes false or errors during Prepare, all prepared participants are aborted
// and compensated in reverse order.
func (c *Coordinator) Execute(txID string, cohorts []Participant) (TransactionRecord, error) {
	c.mu.Lock()
	pNames := make([]string, len(cohorts))
	for i, p := range cohorts {
		pNames[i] = p.ID
	}
	rec := &TransactionRecord{
		TxID:         txID,
		State:        StateInitiated,
		Participants: pNames,
	}
	c.transactions[txID] = rec
	c.participants[txID] = cohorts
	c.appendWAL(txID, StateInitiated, "begin 2PC")
	c.mu.Unlock()

	var preparedIdx []int
	allYes := true
	var prepareErr error

	for i, p := range cohorts {
		vote, err := true, error(nil)
		if p.Prepare != nil {
			vote, err = p.Prepare(txID)
		}
		if err != nil || !vote {
			allYes = false
			prepareErr = err
			break
		}
		preparedIdx = append(preparedIdx, i)
		c.mu.Lock()
		rec.PreparedVotes = append(rec.PreparedVotes, p.ID)
		c.mu.Unlock()
	}

	if !allYes {
		c.mu.Lock()
		rec.State = StateAborted
		c.appendWAL(txID, StateAborted, "prepare failed; rolling back")
		c.mu.Unlock()

		// Abort and compensate in reverse order
		for j := len(preparedIdx) - 1; j >= 0; j-- {
			p := cohorts[preparedIdx[j]]
			if p.Abort != nil {
				_ = p.Abort(txID)
			}
			if p.Compensate != nil {
				_ = p.Compensate(txID)
			}
			c.mu.Lock()
			rec.CompensatedStep = append(rec.CompensatedStep, p.ID)
			c.mu.Unlock()
		}
		c.mu.Lock()
		rec.State = StateCompensated
		c.appendWAL(txID, StateCompensated, "reverse compensation complete")
		out := *rec
		c.mu.Unlock()
		if prepareErr != nil {
			return out, prepareErr
		}
		return out, ErrParticipantAborted
	}

	c.mu.Lock()
	rec.State = StatePrepared
	c.appendWAL(txID, StatePrepared, "all participants voted YES")
	// Write durable COMMIT decision record before Phase 2
	rec.State = StateCommitted
	c.appendWAL(txID, StateCommitted, "commit decision logged")
	c.mu.Unlock()

	for _, p := range cohorts {
		if p.Commit != nil {
			_ = p.Commit(txID)
		}
	}

	c.mu.Lock()
	out := *rec
	c.mu.Unlock()
	return out, nil
}

// SimulateInFlightPrepared records a transaction stuck in PREPARED state (prior to commit decision) for recovery testing.
func (c *Coordinator) SimulateInFlightPrepared(txID string, cohorts []Participant) {
	c.mu.Lock()
	defer c.mu.Unlock()
	pNames := make([]string, len(cohorts))
	for i, p := range cohorts {
		pNames[i] = p.ID
	}
	c.transactions[txID] = &TransactionRecord{
		TxID:          txID,
		State:         StatePrepared,
		Participants:  pNames,
		PreparedVotes: pNames,
	}
	c.participants[txID] = cohorts
	c.appendWAL(txID, StatePrepared, "in-flight prepared before crash")
}

// RecoverInFlight implements Presumed-Abort recovery: any transaction in PREPARED without a COMMIT decision
// is aborted and compensated in reverse order.
func (c *Coordinator) RecoverInFlight() []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	var recovered []string
	for txID, rec := range c.transactions {
		if rec.State == StatePrepared || rec.State == StateInitiated {
			cohorts := c.participants[txID]
			for i := len(cohorts) - 1; i >= 0; i-- {
				if cohorts[i].Abort != nil {
					_ = cohorts[i].Abort(txID)
				}
				if cohorts[i].Compensate != nil {
					_ = cohorts[i].Compensate(txID)
				}
				rec.CompensatedStep = append(rec.CompensatedStep, cohorts[i].ID)
			}
			rec.State = StateCompensated
			c.appendWAL(txID, StateCompensated, "presumed-abort crash recovery")
			recovered = append(recovered, txID)
		}
	}
	return recovered
}

// WAL returns a snapshot of the coordinator's write-ahead log.
func (c *Coordinator) WAL() []LogEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]LogEntry, len(c.wal))
	copy(out, c.wal)
	return out
}

// LockManager tracks resource lock owners and detects Wait-For Graph deadlock cycles.
type LockManager struct {
	mu      sync.Mutex
	owners  map[string]string            // resourceID -> holding txID
	waitFor map[string]map[string]bool   // waitingTxID -> set of blocking txIDs
}

// NewLockManager creates a deadlock-aware lock manager.
func NewLockManager() *LockManager {
	return &LockManager{
		owners:  make(map[string]string),
		waitFor: make(map[string]map[string]bool),
	}
}

// Acquire attempts to acquire resourceID for txID. If another transaction holds resourceID,
// it records a wait-for edge and checks whether that edge completes a deadlock cycle.
func (lm *LockManager) Acquire(txID, resourceID string) ([]string, error) {
	lm.mu.Lock()
	defer lm.mu.Unlock()

	holder, held := lm.owners[resourceID]
	if !held || holder == txID {
		lm.owners[resourceID] = txID
		return nil, nil
	}

	if lm.waitFor[txID] == nil {
		lm.waitFor[txID] = make(map[string]bool)
	}
	lm.waitFor[txID][holder] = true

	if cycle := lm.findCycleLocked(txID); len(cycle) > 0 {
		delete(lm.waitFor[txID], holder)
		return cycle, fmt.Errorf("%w: %v", ErrDeadlockDetected, cycle)
	}
	return nil, nil
}

// Release releases all locks held by txID and removes incoming/outgoing wait-for edges.
func (lm *LockManager) Release(txID string) {
	lm.mu.Lock()
	defer lm.mu.Unlock()
	for res, owner := range lm.owners {
		if owner == txID {
			delete(lm.owners, res)
		}
	}
	delete(lm.waitFor, txID)
	for waiter := range lm.waitFor {
		delete(lm.waitFor[waiter], txID)
	}
}

func (lm *LockManager) findCycleLocked(start string) []string {
	visited := make(map[string]bool)
	var path []string

	var dfs func(curr string) bool
	dfs = func(curr string) bool {
		path = append(path, curr)
		visited[curr] = true
		for next := range lm.waitFor[curr] {
			if next == start {
				path = append(path, start)
				return true
			}
			if !visited[next] {
				if dfs(next) {
					return true
				}
			}
		}
		path = path[:len(path)-1]
		return false
	}

	if dfs(start) {
		return path
	}
	return nil
}
