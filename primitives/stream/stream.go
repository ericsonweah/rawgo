package stream

import (
	"errors"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrTopicNotFound indicates the requested topic does not exist.
	ErrTopicNotFound = errors.New("stream: topic not found")
	// ErrPartitionOutOfRange indicates a partition ID is invalid for the topic.
	ErrPartitionOutOfRange = errors.New("stream: partition out of range")
	// ErrFencedProducerEpoch indicates a producer attempted to write with a stale epoch.
	ErrFencedProducerEpoch = errors.New("stream: producer epoch fenced")
	// ErrTransactionNotFound indicates an unknown or already finalized transaction ID.
	ErrTransactionNotFound = errors.New("stream: transaction not found or not active")
	// ErrIllegalGeneration indicates a consumer group offset commit used a stale GenerationID.
	ErrIllegalGeneration = errors.New("stream: illegal consumer group generation")
	// ErrNotPartitionOwner indicates a consumer member attempted to poll/commit a partition not assigned to it.
	ErrNotPartitionOwner = errors.New("stream: member is not assigned to partition")
)

// IsolationLevel controls whether consumers observe uncommitted/aborted transactional records.
type IsolationLevel string

const (
	IsolationReadUncommitted IsolationLevel = "read_uncommitted"
	IsolationReadCommitted   IsolationLevel = "read_committed"
)

// TxStatus represents the lifecycle state of a transactional producer batch.
type TxStatus string

const (
	TxStatusNone      TxStatus = ""
	TxStatusInFlight  TxStatus = "in_flight"
	TxStatusCommitted TxStatus = "committed"
	TxStatusAborted   TxStatus = "aborted"
)

// Record represents an immutable message appended to a topic partition log.
type Record struct {
	Topic          string            `json:"topic"`
	Partition      int               `json:"partition"`
	Offset         int64             `json:"offset"`
	Key            string            `json:"key,omitempty"`
	Value          []byte            `json:"value"`
	Headers        map[string]string `json:"headers,omitempty"`
	Timestamp      time.Time         `json:"timestamp"`
	ProducerID     string            `json:"producer_id,omitempty"`
	ProducerEpoch  uint64            `json:"producer_epoch,omitempty"`
	SequenceNumber uint64            `json:"sequence_number,omitempty"`
	TransactionID  string            `json:"transaction_id,omitempty"`
	TxStatus       TxStatus          `json:"tx_status,omitempty"`
}

// PublishRequest defines a message to be published to a topic.
type PublishRequest struct {
	Topic          string            `json:"topic"`
	Partition      *int              `json:"partition,omitempty"`
	Key            string            `json:"key,omitempty"`
	Value          []byte            `json:"value"`
	Headers        map[string]string `json:"headers,omitempty"`
	ProducerID     string            `json:"producer_id,omitempty"`
	ProducerEpoch  uint64            `json:"producer_epoch,omitempty"`
	SequenceNumber uint64            `json:"sequence_number,omitempty"`
	TransactionID  string            `json:"transaction_id,omitempty"`
}

// PublishAck reports the assigned partition and offset of a published record.
type PublishAck struct {
	Topic         string `json:"topic"`
	Partition     int    `json:"partition"`
	Offset        int64  `json:"offset"`
	Deduplicated  bool   `json:"deduplicated"`
	TransactionID string `json:"transaction_id,omitempty"`
}

type producerState struct {
	epoch   uint64
	seenSeq map[uint64]PublishAck
}

type txPendingRef struct {
	topic     string
	partition int
	offset    int64
}

type activeTransaction struct {
	txID       string
	producerID string
	epoch      uint64
	status     TxStatus
	records    []txPendingRef
	startedAt  time.Time
}

// Partition is an append-only ordered log within a Topic.
type Partition struct {
	ID      int
	records []Record
}

// Topic is a named stream divided into N ordered Partitions.
type Topic struct {
	Name       string
	Partitions []*Partition
	rrCounter  atomic.Uint64
}

// ConsumerGroupState describes the current generation, members, Assignments, and committed offsets of a ConsumerGroup.
type ConsumerGroupState struct {
	GroupID          string                   `json:"group_id"`
	Topic            string                   `json:"topic"`
	GenerationID     uint64                   `json:"generation_id"`
	Members          []string                 `json:"members"`
	Assignments      map[string][]int         `json:"assignments"`
	PartitionOwners  map[int]string           `json:"partition_owners"`
	CommittedOffsets map[int]int64            `json:"committed_offsets"`
	UpdatedAt        time.Time                `json:"updated_at"`
}

type consumerGroup struct {
	groupID          string
	topic            string
	generationID     uint64
	members          map[string]time.Time
	assignments      map[string][]int
	partitionOwners  map[int]string
	committedOffsets map[int]int64
	deliveryAttempts map[string]int // "part:offset" -> attempts
	updatedAt        time.Time
}

// BrokerOptions configures the distributed Pub/Sub commit-log broker.
type BrokerOptions struct {
	DefaultPartitions   int `json:"default_partitions"`
	MaxDeliveryAttempts int `json:"max_delivery_attempts"`
}

func (o BrokerOptions) withDefaults() BrokerOptions {
	if o.DefaultPartitions <= 0 {
		o.DefaultPartitions = 4
	}
	if o.MaxDeliveryAttempts <= 0 {
		o.MaxDeliveryAttempts = 3
	}
	return o
}

// Broker coordinates partitioned commit logs, idempotent/transactional producers,
// cooperative sticky consumer groups, and dead-letter routing.
type Broker struct {
	mu           sync.RWMutex
	opts         BrokerOptions
	topics       map[string]*Topic
	producers    map[string]*producerState
	transactions map[string]*activeTransaction
	groups       map[string]*consumerGroup
	onAppend     func(Record)
}

// NewBroker creates a new stream Broker.
func NewBroker(opts ...BrokerOptions) *Broker {
	var cfg BrokerOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	cfg = cfg.withDefaults()
	return &Broker{
		opts:         cfg,
		topics:       make(map[string]*Topic),
		producers:    make(map[string]*producerState),
		transactions: make(map[string]*activeTransaction),
		groups:       make(map[string]*consumerGroup),
	}
}

// OnAppend registers a callback invoked whenever a record is appended.
func (b *Broker) OnAppend(fn func(Record)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.onAppend = fn
}

// CreateTopic creates a partitioned topic if it does not already exist.
func (b *Broker) CreateTopic(name string, numPartitions int) (*Topic, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("stream: topic name is required")
	}
	if numPartitions <= 0 {
		numPartitions = b.opts.DefaultPartitions
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ensureTopicLocked(name, numPartitions), nil
}

func (b *Broker) ensureTopicLocked(name string, numPartitions int) *Topic {
	if t, ok := b.topics[name]; ok {
		return t
	}
	if numPartitions <= 0 {
		numPartitions = b.opts.DefaultPartitions
	}
	parts := make([]*Partition, numPartitions)
	for i := 0; i < numPartitions; i++ {
		parts[i] = &Partition{ID: i}
	}
	t := &Topic{
		Name:       name,
		Partitions: parts,
	}
	b.topics[name] = t
	return t
}

// RegisterProducerEpoch registers or bumps the monotonic epoch for an idempotent/transactional producer,
// fencing any older producer instances with the same producerID.
func (b *Broker) RegisterProducerEpoch(producerID string, epoch uint64) error {
	producerID = strings.TrimSpace(producerID)
	if producerID == "" {
		return errors.New("stream: producer_id is required")
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	ps, ok := b.producers[producerID]
	if !ok {
		b.producers[producerID] = &producerState{
			epoch:   epoch,
			seenSeq: make(map[uint64]PublishAck),
		}
		return nil
	}
	if epoch < ps.epoch {
		return ErrFencedProducerEpoch
	}
	if epoch > ps.epoch {
		ps.epoch = epoch
		ps.seenSeq = make(map[uint64]PublishAck)
	}
	return nil
}

// BeginTransaction starts an atomic multi-partition transaction.
func (b *Broker) BeginTransaction(txID, producerID string, epoch uint64) error {
	txID = strings.TrimSpace(txID)
	producerID = strings.TrimSpace(producerID)
	if txID == "" || producerID == "" {
		return errors.New("stream: transaction_id and producer_id are required")
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	if ps, ok := b.producers[producerID]; ok {
		if epoch < ps.epoch {
			return ErrFencedProducerEpoch
		}
		if epoch > ps.epoch {
			ps.epoch = epoch
			ps.seenSeq = make(map[uint64]PublishAck)
		}
	} else {
		b.producers[producerID] = &producerState{
			epoch:   epoch,
			seenSeq: make(map[uint64]PublishAck),
		}
	}

	b.transactions[txID] = &activeTransaction{
		txID:       txID,
		producerID: producerID,
		epoch:      epoch,
		status:     TxStatusInFlight,
		startedAt:  time.Now().UTC(),
	}
	return nil
}

// Publish appends a record to a topic partition with idempotent deduplication and optional transaction staging.
func (b *Broker) Publish(req PublishRequest) (PublishAck, error) {
	topicName := strings.TrimSpace(req.Topic)
	if topicName == "" {
		return PublishAck{}, errors.New("stream: topic is required")
	}

	b.mu.Lock()
	t := b.ensureTopicLocked(topicName, b.opts.DefaultPartitions)

	// 1. Verify producer epoch & idempotent sequence deduplication
	if req.ProducerID != "" {
		ps, ok := b.producers[req.ProducerID]
		if !ok {
			ps = &producerState{
				epoch:   req.ProducerEpoch,
				seenSeq: make(map[uint64]PublishAck),
			}
			b.producers[req.ProducerID] = ps
		} else {
			if req.ProducerEpoch < ps.epoch {
				b.mu.Unlock()
				return PublishAck{}, ErrFencedProducerEpoch
			}
			if req.ProducerEpoch > ps.epoch {
				ps.epoch = req.ProducerEpoch
				ps.seenSeq = make(map[uint64]PublishAck)
			}
			if req.SequenceNumber > 0 {
				if prevAck, dup := ps.seenSeq[req.SequenceNumber]; dup {
					b.mu.Unlock()
					prevAck.Deduplicated = true
					return prevAck, nil
				}
			}
		}
	}

	// 2. Verify active transaction if TransactionID is set
	txStatus := TxStatusNone
	var activeTx *activeTransaction
	if req.TransactionID != "" {
		tx, ok := b.transactions[req.TransactionID]
		if !ok || tx.status != TxStatusInFlight {
			b.mu.Unlock()
			return PublishAck{}, ErrTransactionNotFound
		}
		if req.ProducerID != "" && tx.producerID != req.ProducerID {
			b.mu.Unlock()
			return PublishAck{}, ErrFencedProducerEpoch
		}
		activeTx = tx
		txStatus = TxStatusInFlight
	}

	// 3. Choose partition
	partIdx := 0
	if req.Partition != nil {
		partIdx = *req.Partition
		if partIdx < 0 || partIdx >= len(t.Partitions) {
			b.mu.Unlock()
			return PublishAck{}, ErrPartitionOutOfRange
		}
	} else if req.Key != "" {
		h := fnv.New32a()
		_, _ = h.Write([]byte(req.Key))
		partIdx = int(h.Sum32()) % len(t.Partitions)
	} else {
		partIdx = int(t.rrCounter.Add(1)-1) % len(t.Partitions)
	}

	part := t.Partitions[partIdx]
	offset := int64(len(part.records))
	hdrs := make(map[string]string, len(req.Headers))
	for k, v := range req.Headers {
		hdrs[k] = v
	}
	rec := Record{
		Topic:          topicName,
		Partition:      partIdx,
		Offset:         offset,
		Key:            req.Key,
		Value:          append([]byte(nil), req.Value...),
		Headers:        hdrs,
		Timestamp:      time.Now().UTC(),
		ProducerID:     req.ProducerID,
		ProducerEpoch:  req.ProducerEpoch,
		SequenceNumber: req.SequenceNumber,
		TransactionID:  req.TransactionID,
		TxStatus:       txStatus,
	}
	part.records = append(part.records, rec)

	ack := PublishAck{
		Topic:         topicName,
		Partition:     partIdx,
		Offset:        offset,
		TransactionID: req.TransactionID,
	}
	if req.ProducerID != "" && req.SequenceNumber > 0 {
		b.producers[req.ProducerID].seenSeq[req.SequenceNumber] = ack
	}
	if activeTx != nil {
		activeTx.records = append(activeTx.records, txPendingRef{
			topic:     topicName,
			partition: partIdx,
			offset:    offset,
		})
	}
	hook := b.onAppend
	b.mu.Unlock()

	if hook != nil && txStatus == TxStatusNone {
		hook(rec)
	}
	return ack, nil
}

// CommitTransaction atomically marks all records in txID as committed.
func (b *Broker) CommitTransaction(txID string) error {
	return b.CommitTransactionWithOffsets(txID, "", 0, nil)
}

// CommitTransactionWithOffsets atomically commits all produced records in txID and advances consumer group offsets
// in a single exactly-once coordinator transition.
func (b *Broker) CommitTransactionWithOffsets(txID, groupID string, generationID uint64, offsets map[int]int64) error {
	b.mu.Lock()
	tx, ok := b.transactions[txID]
	if !ok || tx.status != TxStatusInFlight {
		b.mu.Unlock()
		return ErrTransactionNotFound
	}
	if groupID != "" && len(offsets) > 0 {
		cg, ok := b.groups[groupID]
		if !ok || (generationID > 0 && cg.generationID != generationID) {
			b.mu.Unlock()
			return ErrIllegalGeneration
		}
		for part, off := range offsets {
			cg.committedOffsets[part] = off
		}
		cg.updatedAt = time.Now().UTC()
	}

	var committedRecords []Record
	for _, ref := range tx.records {
		if t, ok := b.topics[ref.topic]; ok && ref.partition < len(t.Partitions) {
			p := t.Partitions[ref.partition]
			if ref.offset >= 0 && int(ref.offset) < len(p.records) {
				p.records[ref.offset].TxStatus = TxStatusCommitted
				committedRecords = append(committedRecords, p.records[ref.offset])
			}
		}
	}
	tx.status = TxStatusCommitted
	hook := b.onAppend
	b.mu.Unlock()

	if hook != nil {
		for _, r := range committedRecords {
			hook(r)
		}
	}
	return nil
}

// AbortTransaction marks all records in txID as aborted so ReadCommitted consumers never observe them.
func (b *Broker) AbortTransaction(txID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	tx, ok := b.transactions[txID]
	if !ok || tx.status != TxStatusInFlight {
		return ErrTransactionNotFound
	}
	for _, ref := range tx.records {
		if t, ok := b.topics[ref.topic]; ok && ref.partition < len(t.Partitions) {
			p := t.Partitions[ref.partition]
			if ref.offset >= 0 && int(ref.offset) < len(p.records) {
				p.records[ref.offset].TxStatus = TxStatusAborted
			}
		}
	}
	tx.status = TxStatusAborted
	return nil
}

// JoinGroup registers memberID in groupID for topic and triggers a Cooperative Sticky partition rebalance.
func (b *Broker) JoinGroup(groupID, topic, memberID string) (ConsumerGroupState, error) {
	groupID = strings.TrimSpace(groupID)
	topic = strings.TrimSpace(topic)
	memberID = strings.TrimSpace(memberID)
	if groupID == "" || topic == "" || memberID == "" {
		return ConsumerGroupState{}, errors.New("stream: group_id, topic, and member_id are required")
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	t := b.ensureTopicLocked(topic, b.opts.DefaultPartitions)
	cg, ok := b.groups[groupID]
	if !ok {
		cg = &consumerGroup{
			groupID:          groupID,
			topic:            topic,
			members:          make(map[string]time.Time),
			assignments:      make(map[string][]int),
			partitionOwners:  make(map[int]string),
			committedOffsets: make(map[int]int64),
			deliveryAttempts: make(map[string]int),
		}
		b.groups[groupID] = cg
	}
	cg.members[memberID] = time.Now().UTC()
	b.rebalanceCooperativeStickyLocked(cg, len(t.Partitions))
	return b.snapshotGroupLocked(cg), nil
}

// LeaveGroup removes memberID from groupID and rebalances remaining members using Cooperative Sticky assignment.
func (b *Broker) LeaveGroup(groupID, memberID string) (ConsumerGroupState, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	cg, ok := b.groups[groupID]
	if !ok {
		return ConsumerGroupState{}, errors.New("stream: consumer group not found")
	}
	delete(cg.members, memberID)
	delete(cg.assignments, memberID)
	t := b.ensureTopicLocked(cg.topic, b.opts.DefaultPartitions)
	b.rebalanceCooperativeStickyLocked(cg, len(t.Partitions))
	return b.snapshotGroupLocked(cg), nil
}

// rebalanceCooperativeStickyLocked preserves existing partition ownership wherever possible while balancing load.
func (b *Broker) rebalanceCooperativeStickyLocked(cg *consumerGroup, numPartitions int) {
	cg.generationID++
	cg.updatedAt = time.Now().UTC()

	members := make([]string, 0, len(cg.members))
	for m := range cg.members {
		members = append(members, m)
	}
	sort.Strings(members)

	newAssign := make(map[string][]int, len(members))
	newOwners := make(map[int]string, numPartitions)
	if len(members) == 0 {
		cg.assignments = newAssign
		cg.partitionOwners = newOwners
		return
	}

	minQuota := numPartitions / len(members)
	extra := numPartitions % len(members)
	maxQuotaForMember := func(idx int) int {
		if idx < extra {
			return minQuota + 1
		}
		return minQuota
	}
	memberIndex := make(map[string]int, len(members))
	for i, m := range members {
		memberIndex[m] = i
	}

	unassigned := make([]int, 0, numPartitions)
	// Step 1: Sticky retention of prior owned partitions up to each member's target quota
	for p := 0; p < numPartitions; p++ {
		prevOwner := cg.partitionOwners[p]
		if idx, active := memberIndex[prevOwner]; active && len(newAssign[prevOwner]) < maxQuotaForMember(idx) {
			newAssign[prevOwner] = append(newAssign[prevOwner], p)
			newOwners[p] = prevOwner
		} else {
			unassigned = append(unassigned, p)
		}
	}

	// Step 2: Assign remaining partitions to under-quota members
	uIdx := 0
	for i, m := range members {
		quota := maxQuotaForMember(i)
		for len(newAssign[m]) < quota && uIdx < len(unassigned) {
			p := unassigned[uIdx]
			uIdx++
			newAssign[m] = append(newAssign[m], p)
			newOwners[p] = m
		}
		sort.Ints(newAssign[m])
	}

	cg.assignments = newAssign
	cg.partitionOwners = newOwners
}

func (b *Broker) snapshotGroupLocked(cg *consumerGroup) ConsumerGroupState {
	members := make([]string, 0, len(cg.members))
	for m := range cg.members {
		members = append(members, m)
	}
	sort.Strings(members)
	assignCopy := make(map[string][]int, len(cg.assignments))
	for m, parts := range cg.assignments {
		assignCopy[m] = append([]int(nil), parts...)
	}
	ownersCopy := make(map[int]string, len(cg.partitionOwners))
	for p, m := range cg.partitionOwners {
		ownersCopy[p] = m
	}
	offsetsCopy := make(map[int]int64, len(cg.committedOffsets))
	for p, off := range cg.committedOffsets {
		offsetsCopy[p] = off
	}
	return ConsumerGroupState{
		GroupID:          cg.groupID,
		Topic:            cg.topic,
		GenerationID:     cg.generationID,
		Members:          members,
		Assignments:      assignCopy,
		PartitionOwners:  ownersCopy,
		CommittedOffsets: offsetsCopy,
		UpdatedAt:        cg.updatedAt,
	}
}

// GroupState returns the current state of groupID.
func (b *Broker) GroupState(groupID string) (ConsumerGroupState, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	cg, ok := b.groups[groupID]
	if !ok {
		return ConsumerGroupState{}, false
	}
	return b.snapshotGroupLocked(cg), true
}

// Poll fetches up to maxRecords unread records across all partitions assigned to memberID in groupID.
func (b *Broker) Poll(groupID, memberID string, maxRecords int, isolation IsolationLevel) ([]Record, error) {
	if maxRecords <= 0 {
		maxRecords = 32
	}
	if isolation == "" {
		isolation = IsolationReadCommitted
	}

	b.mu.RLock()
	defer b.mu.RUnlock()

	cg, ok := b.groups[groupID]
	if !ok {
		return nil, errors.New("stream: consumer group not found")
	}
	t, ok := b.topics[cg.topic]
	if !ok {
		return nil, ErrTopicNotFound
	}
	assignedParts := cg.assignments[memberID]
	if len(assignedParts) == 0 {
		return nil, nil
	}

	var out []Record
	for _, partID := range assignedParts {
		if partID < 0 || partID >= len(t.Partitions) {
			continue
		}
		p := t.Partitions[partID]
		startOffset := cg.committedOffsets[partID]
		for off := startOffset; off < int64(len(p.records)); off++ {
			rec := p.records[off]
			if isolation == IsolationReadCommitted {
				if rec.TxStatus == TxStatusInFlight || rec.TxStatus == TxStatusAborted {
					continue
				}
			}
			out = append(out, rec)
			if len(out) >= maxRecords {
				return out, nil
			}
		}
	}
	return out, nil
}

// CommitOffset commits nextOffset (typically lastProcessedOffset + 1) for a partition owned by memberID.
func (b *Broker) CommitOffset(groupID, memberID string, generationID uint64, partition int, nextOffset int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	cg, ok := b.groups[groupID]
	if !ok {
		return errors.New("stream: consumer group not found")
	}
	if generationID > 0 && cg.generationID != generationID {
		return ErrIllegalGeneration
	}
	if owner := cg.partitionOwners[partition]; owner != memberID {
		return ErrNotPartitionOwner
	}
	if nextOffset > cg.committedOffsets[partition] {
		cg.committedOffsets[partition] = nextOffset
	}
	cg.updatedAt = time.Now().UTC()
	return nil
}

// NackRecord records a failed delivery attempt for (partition, offset) in groupID.
// When attempts reach MaxDeliveryAttempts, the record is automatically routed to `<topic>.dlq` and the offset advances.
func (b *Broker) NackRecord(groupID, memberID string, partition int, offset int64, reason string) (bool, *Record, error) {
	b.mu.Lock()
	cg, ok := b.groups[groupID]
	if !ok {
		b.mu.Unlock()
		return false, nil, errors.New("stream: consumer group not found")
	}
	if owner := cg.partitionOwners[partition]; owner != memberID {
		b.mu.Unlock()
		return false, nil, ErrNotPartitionOwner
	}
	t, ok := b.topics[cg.topic]
	if !ok || partition < 0 || partition >= len(t.Partitions) {
		b.mu.Unlock()
		return false, nil, ErrPartitionOutOfRange
	}
	p := t.Partitions[partition]
	if offset < 0 || int(offset) >= len(p.records) {
		b.mu.Unlock()
		return false, nil, errors.New("stream: offset out of range")
	}

	key := fmt.Sprintf("%d:%d", partition, offset)
	cg.deliveryAttempts[key]++
	attempts := cg.deliveryAttempts[key]
	if attempts < b.opts.MaxDeliveryAttempts {
		b.mu.Unlock()
		return false, nil, nil
	}

	orig := p.records[offset]
	dlqTopicName := cg.topic + ".dlq"
	dlqTopic := b.ensureTopicLocked(dlqTopicName, 1)
	dlqPart := dlqTopic.Partitions[0]
	dlqHeaders := make(map[string]string, len(orig.Headers)+5)
	for k, v := range orig.Headers {
		dlqHeaders[k] = v
	}
	dlqHeaders["dlq.original_topic"] = orig.Topic
	dlqHeaders["dlq.original_partition"] = fmt.Sprintf("%d", orig.Partition)
	dlqHeaders["dlq.original_offset"] = fmt.Sprintf("%d", orig.Offset)
	dlqHeaders["dlq.group_id"] = groupID
	dlqHeaders["dlq.reason"] = reason

	dlqRec := Record{
		Topic:     dlqTopicName,
		Partition: 0,
		Offset:    int64(len(dlqPart.records)),
		Key:       orig.Key,
		Value:     append([]byte(nil), orig.Value...),
		Headers:   dlqHeaders,
		Timestamp: time.Now().UTC(),
	}
	dlqPart.records = append(dlqPart.records, dlqRec)
	if offset+1 > cg.committedOffsets[partition] {
		cg.committedOffsets[partition] = offset + 1
	}
	b.mu.Unlock()
	return true, &dlqRec, nil
}

// ReplayDeadLetter republishes a dead-letter record from `<topic>.dlq` back into its original topic.
func (b *Broker) ReplayDeadLetter(topic string, dlqOffset int64) (PublishAck, error) {
	dlqTopicName := strings.TrimSpace(topic)
	if !strings.HasSuffix(dlqTopicName, ".dlq") {
		dlqTopicName += ".dlq"
	}
	b.mu.RLock()
	dlqTopic, ok := b.topics[dlqTopicName]
	if !ok || len(dlqTopic.Partitions) == 0 || dlqOffset < 0 || int(dlqOffset) >= len(dlqTopic.Partitions[0].records) {
		b.mu.RUnlock()
		return PublishAck{}, errors.New("stream: dead-letter record not found")
	}
	dlqRec := dlqTopic.Partitions[0].records[dlqOffset]
	origTopic := dlqRec.Headers["dlq.original_topic"]
	if origTopic == "" {
		origTopic = strings.TrimSuffix(dlqTopicName, ".dlq")
	}
	b.mu.RUnlock()

	return b.Publish(PublishRequest{
		Topic:   origTopic,
		Key:     dlqRec.Key,
		Value:   dlqRec.Value,
		Headers: dlqRec.Headers,
	})
}

// ReadPartition reads records directly from (topic, partition) starting at startOffset.
func (b *Broker) ReadPartition(topic string, partition int, startOffset int64, limit int, isolation IsolationLevel) ([]Record, error) {
	if limit <= 0 {
		limit = 50
	}
	if isolation == "" {
		isolation = IsolationReadCommitted
	}
	b.mu.RLock()
	defer b.mu.RUnlock()

	t, ok := b.topics[strings.TrimSpace(topic)]
	if !ok {
		return nil, ErrTopicNotFound
	}
	if partition < 0 || partition >= len(t.Partitions) {
		return nil, ErrPartitionOutOfRange
	}
	p := t.Partitions[partition]
	if startOffset < 0 {
		startOffset = 0
	}
	var out []Record
	for off := startOffset; off < int64(len(p.records)); off++ {
		rec := p.records[off]
		if isolation == IsolationReadCommitted && (rec.TxStatus == TxStatusInFlight || rec.TxStatus == TxStatusAborted) {
			continue
		}
		out = append(out, rec)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}
