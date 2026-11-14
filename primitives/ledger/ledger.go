package ledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrUnbalancedPostings  = errors.New("ledger: double-entry postings are unbalanced (sum of debits != sum of credits)")
	ErrInsufficientBalance = errors.New("ledger: account balance violates minimum threshold")
	ErrContractRejected    = errors.New("ledger: smart-contract VM rejected transaction")
	ErrGasExhausted        = errors.New("ledger: smart-contract VM exceeded gas limit")
	ErrInvalidProof        = errors.New("ledger: invalid Merkle-Patricia state proof")
	ErrDuplicateTxID       = errors.New("ledger: duplicate transaction ID")
	ErrInvalidTxID         = errors.New("ledger: transaction ID must not be empty")
	ErrIdempotencyConflict = errors.New("ledger: idempotency key reused with conflicting transaction payload")
	ErrUnsupportedCurrency = errors.New("ledger: unsupported or invalid ISO 4217 currency code")
	ErrCurrencyMismatch    = errors.New("ledger: posting currency does not match registered account currency")
	ErrDuplicateAccount    = errors.New("ledger: account already registered with conflicting specification")
	ErrAccountNotFound     = errors.New("ledger: account not found")
	ErrTxNotFound          = errors.New("ledger: transaction not found")
	ErrAlreadyReversed     = errors.New("ledger: transaction has already been reversed")
	ErrJournalCorrupted    = errors.New("ledger: durable journal frame failed CRC32C integrity check or is truncated")
	ErrArithmeticOverflow  = errors.New("ledger: integer minor-unit arithmetic overflow")
)

// ============================================================================
// 1. Content-Addressed Hex-Nibble Merkle-Patricia State Trie & Proofs
// ============================================================================

type trieNode struct {
	children [16]*trieNode
	hasValue bool
	value    []byte
	hashHex  string
}

// MerkleProofStep represents one level along a 16-ary hex-nibble Merkle-Patricia path.
type MerkleProofStep struct {
	Nibble       uint8     `json:"nibble"`
	SiblingHashes [16]string `json:"sibling_hashes"`
	NodeValue    []byte    `json:"node_value,omitempty"`
	HasNodeValue bool      `json:"has_node_value"`
}

// MerkleProof is a cryptographic inclusion or exclusion proof for a key against a StateTrie RootHash.
type MerkleProof struct {
	Key        string            `json:"key"`
	KeyPathHex string            `json:"key_path_hex"`
	Exists     bool              `json:"exists"`
	Value      []byte            `json:"value,omitempty"`
	RootHash   string            `json:"root_hash"`
	Steps      []MerkleProofStep `json:"steps"`
}

// StateTrie is a deterministic 16-ary hex-nibble Merkle-Patricia State Trie.
type StateTrie struct {
	mu   sync.RWMutex
	root *trieNode
}

// NewStateTrie creates an empty StateTrie.
func NewStateTrie() *StateTrie {
	t := &StateTrie{root: &trieNode{}}
	recomputeNodeHash(t.root)
	return t
}

func keyToHexPath(key string) string {
	sum := sha256.Sum256([]byte(key))
	// Use first 8 bytes (16 hex nibbles) for compact deterministic trie depth 16
	return hex.EncodeToString(sum[:8])
}

func nibbleValue(hexChar byte) uint8 {
	if hexChar >= '0' && hexChar <= '9' {
		return hexChar - '0'
	}
	if hexChar >= 'a' && hexChar <= 'f' {
		return 10 + (hexChar - 'a')
	}
	return 0
}

func recomputeNodeHash(n *trieNode) string {
	if n == nil {
		return ""
	}
	h := sha256.New()
	for i := 0; i < 16; i++ {
		if n.children[i] != nil {
			h.Write([]byte(n.children[i].hashHex))
		} else {
			h.Write([]byte{0})
		}
		h.Write([]byte{'|'})
	}
	if n.hasValue {
		h.Write([]byte{1})
		h.Write(n.value)
	} else {
		h.Write([]byte{0})
	}
	n.hashHex = hex.EncodeToString(h.Sum(nil))
	return n.hashHex
}

// Put inserts or updates key -> value in the Merkle-Patricia StateTrie and returns the new RootHash.
func (t *StateTrie) Put(key string, value []byte) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	path := keyToHexPath(key)
	valCopy := make([]byte, len(value))
	copy(valCopy, value)

	var insert func(node *trieNode, depth int)
	insert = func(node *trieNode, depth int) {
		if depth == len(path) {
			node.hasValue = true
			node.value = valCopy
			recomputeNodeHash(node)
			return
		}
		nib := nibbleValue(path[depth])
		if node.children[nib] == nil {
			node.children[nib] = &trieNode{}
		}
		insert(node.children[nib], depth+1)
		recomputeNodeHash(node)
	}
	insert(t.root, 0)
	return t.root.hashHex
}

// Get retrieves the value stored for key in the StateTrie.
func (t *StateTrie) Get(key string) ([]byte, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	path := keyToHexPath(key)
	cur := t.root
	for i := 0; i < len(path); i++ {
		nib := nibbleValue(path[i])
		if cur.children[nib] == nil {
			return nil, false
		}
		cur = cur.children[nib]
	}
	if !cur.hasValue {
		return nil, false
	}
	cp := make([]byte, len(cur.value))
	copy(cp, cur.value)
	return cp, true
}

// RootHash returns the current 64-character hex SHA-256 state root of the trie.
func (t *StateTrie) RootHash() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.root.hashHex
}

// GenerateProof produces a cryptographic inclusion (or exclusion) MerkleProof for key.
func (t *StateTrie) GenerateProof(key string) MerkleProof {
	t.mu.RLock()
	defer t.mu.RUnlock()
	path := keyToHexPath(key)
	var steps []MerkleProofStep
	cur := t.root
	exists := true
	for i := 0; i < len(path); i++ {
		nib := nibbleValue(path[i])
		var step MerkleProofStep
		step.Nibble = nib
		step.HasNodeValue = cur.hasValue
		if cur.hasValue {
			step.NodeValue = append([]byte(nil), cur.value...)
		}
		for c := 0; c < 16; c++ {
			if cur.children[c] != nil {
				step.SiblingHashes[c] = cur.children[c].hashHex
			}
		}
		steps = append(steps, step)
		if cur.children[nib] == nil {
			exists = false
			break
		}
		cur = cur.children[nib]
	}

	var val []byte
	if exists && cur.hasValue {
		val = append([]byte(nil), cur.value...)
	} else {
		exists = false
	}

	return MerkleProof{
		Key:        key,
		KeyPathHex: path,
		Exists:     exists,
		Value:      val,
		RootHash:   t.root.hashHex,
		Steps:      steps,
	}
}

// VerifyProof cryptographically verifies an inclusion or exclusion MerkleProof against expectedRootHash.
func VerifyProof(proof MerkleProof, expectedRootHash string) bool {
	if proof.RootHash != expectedRootHash || proof.KeyPathHex != keyToHexPath(proof.Key) || len(proof.Steps) == 0 {
		return false
	}

	var childHash string
	if proof.Exists {
		leaf := &trieNode{
			hasValue: true,
			value:    proof.Value,
		}
		childHash = recomputeNodeHash(leaf)
	} else {
		// Exclusion proof: last step must have empty child at step.Nibble
		last := proof.Steps[len(proof.Steps)-1]
		if last.SiblingHashes[last.Nibble] != "" {
			return false
		}
		childHash = ""
	}

	for i := len(proof.Steps) - 1; i >= 0; i-- {
		step := proof.Steps[i]
		siblings := step.SiblingHashes
		siblings[step.Nibble] = childHash

		h := sha256.New()
		for c := 0; c < 16; c++ {
			if siblings[c] != "" {
				h.Write([]byte(siblings[c]))
			} else {
				h.Write([]byte{0})
			}
			h.Write([]byte{'|'})
		}
		if step.HasNodeValue {
			h.Write([]byte{1})
			h.Write(step.NodeValue)
		} else {
			h.Write([]byte{0})
		}
		childHash = hex.EncodeToString(h.Sum(nil))
	}
	return childHash == expectedRootHash
}

// ============================================================================
// 2. Deterministic Smart-Contract Rule Stack VM (Gas-Metered)
// ============================================================================

// OpCode defines an instruction in the deterministic Smart-Contract Stack VM.
type OpCode string

const (
	OpPushInt        OpCode = "PUSH_INT"
	OpLoadBalance    OpCode = "LOAD_BALANCE"      // pushes current balance of OperandAccount
	OpLoadTxAmount   OpCode = "LOAD_TX_AMOUNT"    // pushes total debit amount of transaction
	OpLoadSignatures OpCode = "LOAD_SIGNATURES"   // pushes count of quorum signatures on transaction
	OpAdd            OpCode = "ADD"
	OpSub            OpCode = "SUB"
	OpGTE            OpCode = "GTE"               // pops b, pops a; pushes 1 if a >= b else 0
	OpEQ             OpCode = "EQ"                // pops b, pops a; pushes 1 if a == b else 0
	OpAnd            OpCode = "AND"
	OpAssertTrue     OpCode = "ASSERT_TRUE"       // pops top; fails contract if <= 0
)

// Instruction is a single operation in a Smart-Contract rule program.
type Instruction struct {
	Op             OpCode `json:"op"`
	OperandInt     int64  `json:"operand_int,omitempty"`
	OperandAccount string `json:"operand_account,omitempty"`
}

// ContractProgram defines a gas-metered deterministic validation script attached to an account or ledger.
type ContractProgram struct {
	Name         string        `json:"name"`
	GasLimit     int           `json:"gas_limit"`
	Instructions []Instruction `json:"instructions"`
}

// EvalContract executes a ContractProgram against the current account balances and candidate Transaction.
func EvalContract(prog ContractProgram, balances map[string]int64, tx Transaction) (int, error) {
	gasLimit := prog.GasLimit
	if gasLimit <= 0 {
		gasLimit = 100
	}
	var stack []int64
	pop := func() (int64, error) {
		if len(stack) == 0 {
			return 0, fmt.Errorf("%w: stack underflow", ErrContractRejected)
		}
		v := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		return v, nil
	}

	totalDebit := int64(0)
	for _, p := range tx.Postings {
		if p.Type == EntryDebit {
			totalDebit += p.AmountCents
		}
	}

	gasUsed := 0
	for _, inst := range prog.Instructions {
		gasUsed++
		if gasUsed > gasLimit {
			return gasUsed, ErrGasExhausted
		}
		switch inst.Op {
		case OpPushInt:
			stack = append(stack, inst.OperandInt)
		case OpLoadBalance:
			stack = append(stack, balances[strings.TrimSpace(inst.OperandAccount)])
		case OpLoadTxAmount:
			stack = append(stack, totalDebit)
		case OpLoadSignatures:
			stack = append(stack, int64(len(tx.Signatures)))
		case OpAdd:
			b, err := pop()
			if err != nil {
				return gasUsed, err
			}
			a, err := pop()
			if err != nil {
				return gasUsed, err
			}
			stack = append(stack, a+b)
		case OpSub:
			b, err := pop()
			if err != nil {
				return gasUsed, err
			}
			a, err := pop()
			if err != nil {
				return gasUsed, err
			}
			stack = append(stack, a-b)
		case OpGTE:
			b, err := pop()
			if err != nil {
				return gasUsed, err
			}
			a, err := pop()
			if err != nil {
				return gasUsed, err
			}
			if a >= b {
				stack = append(stack, 1)
			} else {
				stack = append(stack, 0)
			}
		case OpEQ:
			b, err := pop()
			if err != nil {
				return gasUsed, err
			}
			a, err := pop()
			if err != nil {
				return gasUsed, err
			}
			if a == b {
				stack = append(stack, 1)
			} else {
				stack = append(stack, 0)
			}
		case OpAnd:
			b, err := pop()
			if err != nil {
				return gasUsed, err
			}
			a, err := pop()
			if err != nil {
				return gasUsed, err
			}
			if a > 0 && b > 0 {
				stack = append(stack, 1)
			} else {
				stack = append(stack, 0)
			}
		case OpAssertTrue:
			v, err := pop()
			if err != nil {
				return gasUsed, err
			}
			if v <= 0 {
				return gasUsed, fmt.Errorf("%w: contract %q assertion failed", ErrContractRejected, prog.Name)
			}
		default:
			return gasUsed, fmt.Errorf("%w: unknown opcode %q", ErrContractRejected, inst.Op)
		}
	}
	return gasUsed, nil
}

// ============================================================================
// 3. Double-Entry Immutable Financial Ledger & Block Sealer
// ============================================================================

// EntryType indicates whether a posting is a DEBIT or CREDIT.
type EntryType string

const (
	EntryDebit  EntryType = "DEBIT"
	EntryCredit EntryType = "CREDIT"
)

// Posting represents a single leg of a balanced double-entry financial transaction.
// For Chart-of-Accounts registered accounts, normal balance follows GAAP rules
// (DEBIT increases Asset/Expense/ContraLiability; CREDIT increases Liability/Equity/Revenue/ContraAsset).
// For unregistered legacy accounts, CREDIT adds +AmountCents and DEBIT subtracts -AmountCents.
type Posting struct {
	AccountID   string    `json:"account_id"`
	Type        EntryType `json:"type"`
	AmountCents int64     `json:"amount_cents"`
	AmountMinor int64     `json:"amount_minor,omitempty"`
	Currency    string    `json:"currency,omitempty"`
	Memo        string    `json:"memo,omitempty"`
}

func (p Posting) effectiveMinorAmount() (int64, bool) {
	if p.AmountCents > 0 && p.AmountMinor > 0 && p.AmountCents != p.AmountMinor {
		return 0, false
	}
	if p.AmountCents > 0 {
		return p.AmountCents, true
	}
	if p.AmountMinor > 0 {
		return p.AmountMinor, true
	}
	return 0, false
}

// Transaction represents an atomic, balanced double-entry journal transaction.
type Transaction struct {
	TxID           string            `json:"tx_id"`
	IdempotencyKey string            `json:"idempotency_key,omitempty"`
	ExternalRef    string            `json:"external_ref,omitempty"`
	Description    string            `json:"description"`
	Postings       []Posting         `json:"postings"`
	Contract       string            `json:"contract,omitempty"`
	Signatures     []string          `json:"signatures,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	ReversalOfTxID string            `json:"reversal_of_tx_id,omitempty"`
	ReversedByTxID string            `json:"reversed_by_tx_id,omitempty"`
	ReversalReason string            `json:"reversal_reason,omitempty"`
	GasUsed        int               `json:"gas_used"`
	StateRoot      string            `json:"state_root"`
	Timestamp      time.Time         `json:"timestamp"`
}

type idempotencyRecord struct {
	txID        string
	fingerprint string
}

// Block represents a sealed batch of double-entry transactions committed into the Merkle-Patricia StateTrie.
type Block struct {
	Height       int           `json:"height"`
	PrevHash     string        `json:"prev_hash"`
	BlockHash    string        `json:"block_hash"`
	StateRoot    string        `json:"state_root"`
	TxRoot       string        `json:"tx_root"`
	Transactions []Transaction `json:"transactions"`
	Timestamp    time.Time     `json:"timestamp"`
}

// Engine manages double-entry accounts, Chart-of-Accounts definitions, smart-contract rules,
// the Merkle-Patricia StateTrie, sealed blocks, and optional CRC32C FileJournal persistence.
type Engine struct {
	mu             sync.RWMutex
	trie           *StateTrie
	balances       map[string]int64
	debitTotals    map[string]int64
	creditTotals   map[string]int64
	accounts       map[string]AccountSpec
	allowOverdraft map[string]bool
	contracts      map[string]ContractProgram
	committedTxs   []Transaction
	txIndexByID    map[string]int
	idempotency    map[string]idempotencyRecord
	reversedBy     map[string]string
	pendingTxs     []Transaction
	blocks         []Block
	journal        *FileJournal
}

// NewEngine creates a new double-entry Ledger Engine.
func NewEngine() *Engine {
	return &Engine{
		trie:           NewStateTrie(),
		balances:       make(map[string]int64),
		debitTotals:    make(map[string]int64),
		creditTotals:   make(map[string]int64),
		accounts:       make(map[string]AccountSpec),
		allowOverdraft: map[string]bool{"treasury_genesis": true},
		contracts:      make(map[string]ContractProgram),
		txIndexByID:    make(map[string]int),
		idempotency:    make(map[string]idempotencyRecord),
		reversedBy:     make(map[string]string),
	}
}

// SetAllowOverdraft configures whether an account (such as a central treasury/issuance account) may hold a negative balance.
func (e *Engine) SetAllowOverdraft(accountID string, allow bool) {
	e.mu.Lock()
	e.allowOverdraft[strings.TrimSpace(accountID)] = allow
	e.mu.Unlock()
}

// RegisterContract registers a named Smart-Contract program on the ledger.
func (e *Engine) RegisterContract(prog ContractProgram) {
	e.mu.Lock()
	e.contracts[strings.TrimSpace(prog.Name)] = prog
	e.mu.Unlock()
}

// Mint funds an account from `"treasury_genesis"` via a balanced double-entry transaction.
func (e *Engine) Mint(txID, toAccountID string, amountCents int64) (Transaction, error) {
	return e.CommitTransaction(Transaction{
		TxID:        txID,
		Description: "mint",
		Postings: []Posting{
			{AccountID: "treasury_genesis", Type: EntryDebit, AmountCents: amountCents},
			{AccountID: toAccountID, Type: EntryCredit, AmountCents: amountCents},
		},
	})
}

func safeAddInt64(a, b int64) (int64, bool) {
	if b > 0 && a > math.MaxInt64-b {
		return 0, false
	}
	if b < 0 && a < math.MinInt64-b {
		return 0, false
	}
	return a + b, true
}

func computeTxPayloadFingerprint(tx Transaction) string {
	h := sha256.New()
	h.Write([]byte(tx.Description))
	h.Write([]byte{0})
	h.Write([]byte(tx.ExternalRef))
	h.Write([]byte{0})
	h.Write([]byte(strings.TrimSpace(tx.Contract)))
	h.Write([]byte{0})
	h.Write([]byte(tx.ReversalOfTxID))
	h.Write([]byte{0})
	for _, sig := range tx.Signatures {
		h.Write([]byte(sig))
		h.Write([]byte{'|'})
	}
	h.Write([]byte{0})
	for _, p := range tx.Postings {
		h.Write([]byte(p.AccountID))
		h.Write([]byte{'|'})
		h.Write([]byte(p.Type))
		h.Write([]byte{'|'})
		h.Write([]byte(strconv.FormatInt(p.AmountCents, 10)))
		h.Write([]byte{'|'})
		h.Write([]byte(p.Currency))
		h.Write([]byte{'|'})
		h.Write([]byte(p.Memo))
		h.Write([]byte{';'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// CommitTransaction validates per-currency double-entry conservation (`Sum(DEBIT_c) == Sum(CREDIT_c)`),
// enforces unique TxID and fingerprinted IdempotencyKey semantics, runs any referenced Smart-Contract VM program,
// updates account balances and the Merkle-Patricia StateTrie, and appends to FileJournal if attached.
func (e *Engine) CommitTransaction(tx Transaction) (Transaction, error) {
	return e.commitTransactionInternal(tx, true)
}

func (e *Engine) commitTransactionInternal(tx Transaction, persistJournal bool) (Transaction, error) {
	tx.TxID = strings.TrimSpace(tx.TxID)
	tx.IdempotencyKey = strings.TrimSpace(tx.IdempotencyKey)
	tx.ExternalRef = strings.TrimSpace(tx.ExternalRef)
	if tx.TxID == "" {
		return Transaction{}, ErrInvalidTxID
	}
	if len(tx.Postings) < 2 {
		return Transaction{}, ErrUnbalancedPostings
	}

	normPostings := make([]Posting, len(tx.Postings))
	for i, p := range tx.Postings {
		acc := strings.TrimSpace(p.AccountID)
		if acc == "" {
			return Transaction{}, ErrAccountNotFound
		}
		amt, ok := p.effectiveMinorAmount()
		if !ok || amt <= 0 {
			return Transaction{}, ErrUnbalancedPostings
		}
		if p.Type != EntryDebit && p.Type != EntryCredit {
			return Transaction{}, ErrUnbalancedPostings
		}
		normPostings[i] = Posting{
			AccountID:   acc,
			Type:        p.Type,
			AmountCents: amt,
			AmountMinor: amt,
			Currency:    strings.ToUpper(strings.TrimSpace(p.Currency)),
			Memo:        p.Memo,
		}
	}
	tx.Postings = normPostings

	e.mu.Lock()
	defer e.mu.Unlock()

	// Resolve currencies against registered Chart-of-Accounts specs and validate ISO 4217 codes
	debitsByCur := make(map[string]int64)
	creditsByCur := make(map[string]int64)
	seenCurrencies := make(map[string]struct{})
	for i := range tx.Postings {
		p := &tx.Postings[i]
		if spec, registered := e.accounts[p.AccountID]; registered {
			if p.Currency == "" {
				p.Currency = spec.Currency
			} else if p.Currency != spec.Currency {
				return Transaction{}, fmt.Errorf("%w: account %q is %s but posting specified %s",
					ErrCurrencyMismatch, p.AccountID, spec.Currency, p.Currency)
			}
		} else {
			if p.Currency == "" {
				p.Currency = "USD"
			}
			if _, err := CurrencyScale(p.Currency); err != nil {
				return Transaction{}, err
			}
		}
		seenCurrencies[p.Currency] = struct{}{}
		if p.Type == EntryDebit {
			next, ok := safeAddInt64(debitsByCur[p.Currency], p.AmountCents)
			if !ok {
				return Transaction{}, ErrArithmeticOverflow
			}
			debitsByCur[p.Currency] = next
		} else {
			next, ok := safeAddInt64(creditsByCur[p.Currency], p.AmountCents)
			if !ok {
				return Transaction{}, ErrArithmeticOverflow
			}
			creditsByCur[p.Currency] = next
		}
	}

	fingerprint := computeTxPayloadFingerprint(tx)

	// Fingerprinted IdempotencyKey replay & conflict check
	if tx.IdempotencyKey != "" {
		if rec, exists := e.idempotency[tx.IdempotencyKey]; exists {
			if rec.fingerprint != fingerprint {
				return Transaction{}, fmt.Errorf("%w: idempotency_key=%q", ErrIdempotencyConflict, tx.IdempotencyKey)
			}
			if existingIdx, ok := e.txIndexByID[rec.txID]; ok {
				if tx.TxID != rec.txID {
					if _, txIDTaken := e.txIndexByID[tx.TxID]; txIDTaken {
						return Transaction{}, fmt.Errorf("%w: %q", ErrDuplicateTxID, tx.TxID)
					}
				}
				return cloneTransaction(e.committedTxs[existingIdx]), nil
			}
		}
	}

	// Reject duplicate TxID
	if _, exists := e.txIndexByID[tx.TxID]; exists {
		return Transaction{}, fmt.Errorf("%w: %q", ErrDuplicateTxID, tx.TxID)
	}

	// Enforce per-currency balance conservation: every currency leg must independently balance!
	for cur := range seenCurrencies {
		dSum := debitsByCur[cur]
		cSum := creditsByCur[cur]
		if dSum <= 0 || cSum <= 0 || dSum != cSum {
			return Transaction{}, fmt.Errorf("%w: currency %s debits=%d credits=%d", ErrUnbalancedPostings, cur, dSum, cSum)
		}
	}

	if tx.Contract != "" {
		prog, ok := e.contracts[strings.TrimSpace(tx.Contract)]
		if !ok {
			return Transaction{}, fmt.Errorf("%w: unknown contract %q", ErrContractRejected, tx.Contract)
		}
		gas, err := EvalContract(prog, e.balances, tx)
		if err != nil {
			return Transaction{}, err
		}
		tx.GasUsed = gas
	}

	// Stage balance changes under CoA normal-balance rules (for registered accounts)
	// or legacy wallet rules (for unregistered accounts).
	staged := make(map[string]int64, len(e.balances))
	for k, v := range e.balances {
		staged[k] = v
	}
	stagedDebits := make(map[string]int64, len(tx.Postings))
	stagedCredits := make(map[string]int64, len(tx.Postings))
	touched := make(map[string]bool)

	for _, p := range tx.Postings {
		acc := p.AccountID
		touched[acc] = true
		var delta int64
		if spec, registered := e.accounts[acc]; registered {
			if spec.Type.IsDebitNormal() {
				if p.Type == EntryDebit {
					delta = p.AmountCents
				} else {
					delta = -p.AmountCents
				}
			} else {
				if p.Type == EntryCredit {
					delta = p.AmountCents
				} else {
					delta = -p.AmountCents
				}
			}
		} else {
			if p.Type == EntryCredit {
				delta = p.AmountCents
			} else {
				delta = -p.AmountCents
			}
		}
		nextBal, ok := safeAddInt64(staged[acc], delta)
		if !ok {
			return Transaction{}, ErrArithmeticOverflow
		}
		staged[acc] = nextBal
		if p.Type == EntryDebit {
			dNext, ok := safeAddInt64(stagedDebits[acc], p.AmountCents)
			if !ok {
				return Transaction{}, ErrArithmeticOverflow
			}
			stagedDebits[acc] = dNext
		} else {
			cNext, ok := safeAddInt64(stagedCredits[acc], p.AmountCents)
			if !ok {
				return Transaction{}, ErrArithmeticOverflow
			}
			stagedCredits[acc] = cNext
		}
	}

	for acc := range touched {
		if spec, registered := e.accounts[acc]; registered {
			if spec.EnforceNonNegative && staged[acc] < 0 && !e.allowOverdraft[acc] {
				return Transaction{}, fmt.Errorf("%w: account %q would drop to %d", ErrInsufficientBalance, acc, staged[acc])
			}
		} else {
			if staged[acc] < 0 && !e.allowOverdraft[acc] {
				return Transaction{}, fmt.Errorf("%w: account %q would drop to %d", ErrInsufficientBalance, acc, staged[acc])
			}
		}
	}

	// Save previous trie/balance state for touched accounts in case journal disk write fails
	type prevAccState struct {
		bal      int64
		hadTrie  bool
		trieVal  []byte
	}
	prevStates := make(map[string]prevAccState, len(touched))
	sortedAccs := make([]string, 0, len(touched))
	for acc := range touched {
		sortedAccs = append(sortedAccs, acc)
		tv, ok := e.trie.Get(acc)
		prevStates[acc] = prevAccState{bal: e.balances[acc], hadTrie: ok, trieVal: tv}
	}
	sort.Strings(sortedAccs)
	for _, acc := range sortedAccs {
		e.balances[acc] = staged[acc]
		e.trie.Put(acc, []byte(strconv.FormatInt(staged[acc], 10)))
	}

	if tx.Timestamp.IsZero() {
		tx.Timestamp = time.Now().UTC()
	}
	tx.StateRoot = e.trie.RootHash()

	if persistJournal && e.journal != nil {
		if err := e.journal.appendTransaction(tx); err != nil {
			// Roll back balances and trie values stored for existing accounts
			for _, acc := range sortedAccs {
				ps := prevStates[acc]
				e.balances[acc] = ps.bal
				if ps.hadTrie {
					e.trie.Put(acc, ps.trieVal)
				}
			}
			return Transaction{}, err
		}
	}

	for acc, dAmt := range stagedDebits {
		e.debitTotals[acc] += dAmt
	}
	for acc, cAmt := range stagedCredits {
		e.creditTotals[acc] += cAmt
	}

	storedTx := cloneTransaction(tx)
	idx := len(e.committedTxs)
	e.committedTxs = append(e.committedTxs, storedTx)
	e.txIndexByID[storedTx.TxID] = idx
	if storedTx.IdempotencyKey != "" {
		e.idempotency[storedTx.IdempotencyKey] = idempotencyRecord{
			txID:        storedTx.TxID,
			fingerprint: fingerprint,
		}
	}
	e.pendingTxs = append(e.pendingTxs, storedTx)
	return cloneTransaction(storedTx), nil
}

func cloneTransaction(tx Transaction) Transaction {
	cp := tx
	if len(tx.Postings) > 0 {
		cp.Postings = append([]Posting(nil), tx.Postings...)
	}
	if len(tx.Signatures) > 0 {
		cp.Signatures = append([]string(nil), tx.Signatures...)
	}
	if len(tx.Metadata) > 0 {
		cp.Metadata = make(map[string]string, len(tx.Metadata))
		for k, v := range tx.Metadata {
			cp.Metadata[k] = v
		}
	}
	return cp
}

// Balance returns the current balance (in cents) of accountID.
func (e *Engine) Balance(accountID string) int64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.balances[strings.TrimSpace(accountID)]
}

// ProveAccount generates a cryptographic Merkle-Patricia proof for accountID's balance.
func (e *Engine) ProveAccount(accountID string) MerkleProof {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.trie.GenerateProof(strings.TrimSpace(accountID))
}

// SealBlock commits all pending transactions into an immutable hash-chained Block.
func (e *Engine) SealBlock() Block {
	e.mu.Lock()
	defer e.mu.Unlock()

	prevHash := strings.Repeat("0", 64)
	if len(e.blocks) > 0 {
		prevHash = e.blocks[len(e.blocks)-1].BlockHash
	}
	txHash := sha256.New()
	for _, tx := range e.pendingTxs {
		txHash.Write([]byte(tx.TxID + "|" + tx.StateRoot + ";"))
	}
	txRoot := hex.EncodeToString(txHash.Sum(nil))
	stateRoot := e.trie.RootHash()
	height := len(e.blocks) + 1

	bh := sha256.Sum256(bytes.Join([][]byte{
		[]byte(strconv.Itoa(height)),
		[]byte(prevHash),
		[]byte(stateRoot),
		[]byte(txRoot),
	}, []byte("|")))

	blk := Block{
		Height:       height,
		PrevHash:     prevHash,
		BlockHash:    hex.EncodeToString(bh[:]),
		StateRoot:    stateRoot,
		TxRoot:       txRoot,
		Transactions: append([]Transaction(nil), e.pendingTxs...),
		Timestamp:    time.Now().UTC(),
	}
	e.pendingTxs = nil
	e.blocks = append(e.blocks, blk)
	return blk
}
