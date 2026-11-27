package rawmongo

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DatabaseSpecification describes a database returned by Client.ListDatabases.
type DatabaseSpecification struct {
	Name       string `bson:"name" json:"name"`
	SizeOnDisk int64  `bson:"sizeOnDisk" json:"size_on_disk"`
	Empty      bool   `bson:"empty" json:"empty"`
}

// CollectionSpecification describes a collection returned by Database.ListCollections.
type CollectionSpecification struct {
	Name    string `bson:"name" json:"name"`
	Type    string `bson:"type" json:"type"`
	Options Raw    `bson:"options,omitempty" json:"-"`
}

// Client is a concurrency-safe MongoDB client managing topology discovery, connection pools,
// logical sessions, retryable operations, and observability hooks.
// Constructing a Client via NewClient never opens network connections or starts goroutines;
// call Connect(ctx) or execute an operation to establish connections.
type Client struct {
	opts     *ClientOptions
	topo     *topology
	sessions *sessionPool
	metrics  clientMetrics

	clusterTimeMu sync.Mutex
	clusterTime   Raw

	observersMu sync.RWMutex
	observers   map[string][]any

	partialMu   sync.RWMutex
	partialKeys map[string]struct{}

	closed atomic.Bool
}

const maxTrackedPartialProjectionKeys = 16384

func partialProjectionKey(dbName, collName string, pk any) string {
	return fmt.Sprintf("%s\x00%s\x00%T:%v", dbName, collName, pk, pk)
}

func (c *Client) markPartialProjected(dbName, collName string, pk any) {
	if c == nil || pk == nil {
		return
	}
	key := partialProjectionKey(dbName, collName, pk)
	c.partialMu.Lock()
	if c.partialKeys == nil {
		c.partialKeys = make(map[string]struct{})
	}
	if len(c.partialKeys) >= maxTrackedPartialProjectionKeys {
		// Evict one arbitrary key to keep memory bounded without clearing recent entries.
		for k := range c.partialKeys {
			delete(c.partialKeys, k)
			break
		}
	}
	c.partialKeys[key] = struct{}{}
	c.partialMu.Unlock()
}

func (c *Client) clearPartialProjected(dbName, collName string, pk any) {
	if c == nil || pk == nil {
		return
	}
	key := partialProjectionKey(dbName, collName, pk)
	c.partialMu.Lock()
	if c.partialKeys != nil {
		delete(c.partialKeys, key)
	}
	c.partialMu.Unlock()
}

func (c *Client) isPartialProjected(dbName, collName string, pk any) bool {
	if c == nil || pk == nil {
		return false
	}
	key := partialProjectionKey(dbName, collName, pk)
	c.partialMu.RLock()
	_, ok := c.partialKeys[key]
	c.partialMu.RUnlock()
	return ok
}

// NewClient constructs a new Client with the supplied options without opening network sockets.
func NewClient(opts ...*ClientOptions) (*Client, error) {
	resolved := NewClientOptions()
	for _, o := range opts {
		if o != nil {
			resolved = o
		}
	}
	if !resolved.IsSRV && len(resolved.Hosts) == 0 {
		if resolved.URI != "" {
			if err := resolved.ApplyURI(resolved.URI); err != nil {
				return nil, err
			}
		} else {
			resolved.Hosts = []string{"127.0.0.1:27017"}
		}
	}
	return &Client{
		opts:      resolved,
		topo:      newTopology(resolved),
		sessions:  newSessionPool(),
		observers: make(map[string][]any),
	}, nil
}

// Connect creates a Client from a URI string or *ClientOptions, resolves SRV records
// if applicable, and verifies initial connectivity.
func Connect(ctx context.Context, uriOrOpts ...any) (*Client, error) {
	opts := NewClientOptions()
	for _, arg := range uriOrOpts {
		switch v := arg.(type) {
		case string:
			if err := opts.ApplyURI(v); err != nil {
				return nil, err
			}
		case *ClientOptions:
			if v != nil {
				opts = v
			}
		case ClientOptions:
			cp := v
			opts = &cp
		default:
			return nil, fmt.Errorf("%w: unsupported Connect argument type %T", ErrInvalidURI, arg)
		}
	}
	client, err := NewClient(opts)
	if err != nil {
		return nil, err
	}
	if err := client.Connect(ctx); err != nil {
		_ = client.Close(ctx)
		return nil, err
	}
	return client, nil
}

// Connect resolves SRV records (when IsSRV is true) and probes the topology.
func (c *Client) Connect(ctx context.Context) error {
	if c.closed.Load() {
		return ErrClientClosed
	}
	if c.opts.IsSRV && len(c.opts.Hosts) == 0 {
		if err := c.opts.ResolveSRV(ctx); err != nil {
			return err
		}
		c.topo.mu.Lock()
		if c.opts.ReplicaSet != "" && c.topo.setName == "" {
			c.topo.setName = c.opts.ReplicaSet
		}
		for _, h := range c.opts.Hosts {
			addr := normalizeAddr(h)
			if _, ok := c.topo.servers[addr]; !ok {
				c.topo.servers[addr] = ServerDescription{Address: addr, Kind: ServerUnknown}
				c.topo.pools[addr] = newServerPool(addr, c.opts, c.topo.updateServerDescription)
			}
		}
		c.topo.mu.Unlock()
	}
	_, _, err := c.topo.selectPool(ctx, false, c.opts.ReadPreference)
	return err
}

// Ping verifies that the client can communicate with a server matching rp (or Primary by default).
func (c *Client) Ping(ctx context.Context, rp ...ReadPreference) error {
	pref := c.opts.ReadPreference
	if len(rp) > 0 {
		pref = rp[0]
	}
	_, err := c.executeCommand(ctx, commandSpec{
		db:          "admin",
		cmd:         D{{Key: "ping", Value: int32(1)}},
		writable:    pref.Mode == "" || pref.Mode == ReadPrefPrimary,
		readPref:    pref,
		retryableRd: true,
	})
	return err
}

// Options returns a copy of the client's configuration options.
func (c *Client) Options() *ClientOptions {
	cp := *c.opts
	return &cp
}

// RedactedURI returns the client's connection URI with any password replaced by "[REDACTED]".
func (c *Client) RedactedURI() string {
	return c.opts.RedactedURI()
}

// TopologyDescription returns a snapshot of all known servers in the topology.
func (c *Client) TopologyDescription() TopologyDescription {
	return c.topo.description()
}

// Metrics returns a point-in-time snapshot of client command, retry, transaction, and pool metrics.
func (c *Client) Metrics() ClientMetricsSnapshot {
	return ClientMetricsSnapshot{
		CommandsStarted:        c.metrics.commandsStarted.Load(),
		CommandsSucceeded:      c.metrics.commandsSucceeded.Load(),
		CommandsFailed:         c.metrics.commandsFailed.Load(),
		SlowQueries:            c.metrics.slowQueries.Load(),
		RetriesTotal:           c.metrics.retriesTotal.Load(),
		TransactionsStarted:    c.metrics.transactionsStarted.Load(),
		TransactionsCommitted:  c.metrics.transactionsCommitted.Load(),
		TransactionsAborted:    c.metrics.transactionsAborted.Load(),
		TotalCommandDurationNs: c.metrics.totalCommandDurationNs.Load(),
		Pools:                  c.topo.poolStats(),
	}
}

// Database returns a handle to the named MongoDB database.
func (c *Client) Database(name string, opts ...DatabaseOptions) *Database {
	if strings.TrimSpace(name) == "" {
		name = c.opts.DefaultDatabase
		if name == "" {
			name = "test"
		}
	}
	db := &Database{
		client:         c,
		name:           name,
		readPreference: c.opts.ReadPreference,
		readConcern:    c.opts.ReadConcern,
		writeConcern:   c.opts.WriteConcern,
	}
	if len(opts) > 0 {
		o := opts[0]
		if o.ReadPreference != nil {
			db.readPreference = *o.ReadPreference
		}
		if o.ReadConcern != nil {
			db.readConcern = *o.ReadConcern
		}
		if o.WriteConcern != nil {
			db.writeConcern = *o.WriteConcern
		}
	}
	return db
}

// DefaultDatabase returns a handle to the default database configured in the client's URI/options.
func (c *Client) DefaultDatabase(opts ...DatabaseOptions) *Database {
	return c.Database(c.opts.DefaultDatabase, opts...)
}

// ListDatabases executes listDatabases on the admin database.
func (c *Client) ListDatabases(ctx context.Context, filter any) ([]DatabaseSpecification, error) {
	cmd := D{{Key: "listDatabases", Value: int32(1)}}
	if filter != nil {
		fDoc, err := toBSONDoc(filter, c.opts.Limits, c.opts.Registry)
		if err != nil {
			return nil, err
		}
		if len(fDoc) > 5 {
			cmd = append(cmd, E{Key: "filter", Value: fDoc})
		}
	}
	reply, err := c.executeCommand(ctx, commandSpec{
		db:          "admin",
		cmd:         cmd,
		writable:    true,
		retryableRd: true,
	})
	if err != nil {
		return nil, err
	}
	var res struct {
		Databases []DatabaseSpecification `bson:"databases"`
	}
	if err := UnmarshalWithOptions(reply, &res, c.opts.Limits, c.opts.Registry); err != nil {
		return nil, err
	}
	return res.Databases, nil
}

// ListDatabaseNames returns the names of all databases matching filter.
func (c *Client) ListDatabaseNames(ctx context.Context, filter any) ([]string, error) {
	specs, err := c.ListDatabases(ctx, filter)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(specs))
	for i, s := range specs {
		names[i] = s.Name
	}
	return names, nil
}

// StartSession starts a new logical client Session.
func (c *Client) StartSession(opts ...SessionOptions) (*Session, error) {
	if c.closed.Load() {
		return nil, ErrClientClosed
	}
	ss, err := c.sessions.acquire(30)
	if err != nil {
		return nil, err
	}
	var resolved SessionOptions
	if len(opts) > 0 {
		resolved = opts[0]
	}
	causal := true
	if resolved.CausalConsistency != nil {
		causal = *resolved.CausalConsistency
	}
	return &Session{
		client:   c,
		opts:     resolved,
		ss:       ss,
		causal:   causal,
		txnState: TxnNone,
	}, nil
}

// UseSession starts a Session, binds it to a SessionContext passed to fn, and ends the session when fn returns.
func (c *Client) UseSession(ctx context.Context, fn func(SessionContext) error, opts ...SessionOptions) error {
	sess, err := c.StartSession(opts...)
	if err != nil {
		return err
	}
	defer sess.EndSession(ctx)
	return fn(WithSession(ctx, sess))
}

// WithTransaction starts a Session, executes fn inside a retryable multi-document transaction,
// and ends the session when complete.
func (c *Client) WithTransaction(
	ctx context.Context,
	fn func(SessionContext) (any, error),
	txnOpts ...TransactionOptions,
) (any, error) {
	sess, err := c.StartSession()
	if err != nil {
		return nil, err
	}
	defer sess.EndSession(ctx)
	return sess.WithTransaction(ctx, fn, txnOpts...)
}

// Close ends pooled logical sessions and closes all server connection pools.
func (c *Client) Close(ctx context.Context) error {
	if !c.closed.CompareAndSwap(false, true) {
		return nil
	}
	lsids := c.sessions.drainIDs()
	if len(lsids) > 0 {
		endCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		if pool, _, ok := c.topo.trySelectKnown(false, PrimaryPreferred()); ok {
			if conn, err := pool.checkout(endCtx); err == nil {
				cmd := D{
					{Key: "endSessions", Value: lsids},
					{Key: "$db", Value: "admin"},
				}
				if body, err := Marshal(cmd); err == nil {
					_, _, _ = conn.roundTrip(endCtx, &OpMsgPacket{Body: Raw(body)}, "endSessions")
				}
				pool.checkin(conn)
			}
		}
		cancel()
	}
	c.topo.close()
	return nil
}

func (c *Client) advanceClusterTime(ct Raw) {
	if len(ct) == 0 {
		return
	}
	newTS, ok := extractClusterTimestamp(ct)
	if !ok {
		return
	}
	c.clusterTimeMu.Lock()
	defer c.clusterTimeMu.Unlock()
	if len(c.clusterTime) == 0 {
		c.clusterTime = ct.Clone()
		return
	}
	if curTS, ok := extractClusterTimestamp(c.clusterTime); !ok || newTS.Compare(curTS) > 0 {
		c.clusterTime = ct.Clone()
	}
}

func (c *Client) highestClusterTime(sess *Session) Raw {
	c.clusterTimeMu.Lock()
	clientCT := c.clusterTime
	c.clusterTimeMu.Unlock()
	if sess == nil {
		return clientCT
	}
	sessCT := sess.ClusterTime()
	if len(sessCT) == 0 {
		return clientCT
	}
	if len(clientCT) == 0 {
		return sessCT
	}
	cTS, _ := extractClusterTimestamp(clientCT)
	sTS, _ := extractClusterTimestamp(sessCT)
	if sTS.Compare(cTS) > 0 {
		return sessCT
	}
	return clientCT
}

type commandSpec struct {
	db             string
	cmd            D
	sequences      []DocumentSequence
	writable       bool
	readPref       ReadPreference
	readConcern    ReadConcern
	writeConcern   WriteConcern
	hasWriteConcern bool
	retryableWr    bool
	retryableRd    bool
	pinnedAddr     string
	unacknowledged bool
}

func (c *Client) executeRawAdminCommand(ctx context.Context, cmd D, writable bool) (Raw, error) {
	return c.executeCommand(ctx, commandSpec{
		db:          "admin",
		cmd:         cmd,
		writable:    writable,
		retryableWr: writable,
	})
}

func (c *Client) executeCommand(ctx context.Context, spec commandSpec) (Raw, error) {
	if c.closed.Load() {
		return nil, ErrClientClosed
	}
	if len(spec.cmd) == 0 {
		return nil, ErrWireFrameInvalid
	}
	cmdName := spec.cmd[0].Key
	if err := checkAndRecordQueryTracker(ctx, cmdName, spec.cmd); err != nil {
		return nil, err
	}

	sess := SessionFromContext(ctx)
	var implicitSS *serverSession
	inTxn := false
	var lsid D
	var txnNum int64
	hasTxnNum := false
	startTxn := false

	if sess != nil {
		sess.mu.Lock()
		if sess.ended {
			sess.mu.Unlock()
			return nil, ErrSessionEnded
		}
		lsid = sess.ss.lsid
		switch sess.txnState {
		case TxnStarting:
			inTxn = true
			startTxn = true
			sess.txnState = TxnInProgress
			txnNum = sess.ss.txnNumber
			hasTxnNum = true
		case TxnInProgress:
			inTxn = true
			txnNum = sess.ss.txnNumber
			hasTxnNum = true
		default:
			if spec.retryableWr && c.opts.RetryWrites && (!spec.hasWriteConcern || spec.writeConcern.IsAcknowledged()) {
				sess.ss.txnNumber++
				txnNum = sess.ss.txnNumber
				hasTxnNum = true
			}
		}
		sess.mu.Unlock()
	} else if !spec.unacknowledged && cmdName != "hello" && cmdName != "isMaster" {
		if ss, err := c.sessions.acquire(30); err == nil {
			implicitSS = ss
			lsid = ss.lsid
			if spec.retryableWr && c.opts.RetryWrites && (!spec.hasWriteConcern || spec.writeConcern.IsAcknowledged()) {
				ss.txnNumber++
				txnNum = ss.txnNumber
				hasTxnNum = true
			}
		}
	}
	if implicitSS != nil {
		defer c.sessions.release(implicitSS)
	}

	maxAttempts := 1
	if !inTxn {
		if (spec.retryableWr && c.opts.RetryWrites && hasTxnNum) || (spec.retryableRd && c.opts.RetryReads) {
			maxAttempts = 2
		}
	}

	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if attempt > 1 {
			c.metrics.retriesTotal.Add(1)
		}
		reply, retryable, err := c.executeOnce(ctx, spec, cmdName, sess, implicitSS, lsid, txnNum, hasTxnNum, inTxn, startTxn)
		if err == nil {
			return reply, nil
		}
		lastErr = err
		if !retryable || attempt == maxAttempts || ctx.Err() != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

func (c *Client) executeOnce(
	ctx context.Context,
	spec commandSpec,
	cmdName string,
	sess *Session,
	implicitSS *serverSession,
	lsid D,
	txnNum int64,
	hasTxnNum bool,
	inTxn bool,
	startTxn bool,
) (Raw, bool, error) {
	writable := spec.writable || inTxn
	rp := spec.readPref
	if inTxn && sess != nil && sess.txnOpts.ReadPreference != nil {
		rp = *sess.txnOpts.ReadPreference
	}

	var pool *serverPool
	var desc ServerDescription
	var err error

	if spec.pinnedAddr != "" {
		c.topo.mu.RLock()
		pool = c.topo.pools[normalizeAddr(spec.pinnedAddr)]
		desc = c.topo.servers[normalizeAddr(spec.pinnedAddr)]
		c.topo.mu.RUnlock()
		if pool == nil {
			pool, desc, err = c.topo.selectPool(ctx, writable, rp)
		}
	} else {
		pool, desc, err = c.topo.selectPool(ctx, writable, rp)
	}
	if err != nil {
		return nil, false, err
	}

	conn, err := pool.checkout(ctx)
	if err != nil {
		c.topo.handleCommandError(pool.addr, err)
		return nil, true, err
	}
	defer pool.checkin(conn)

	// Build final command document with session, transaction, concern, and $db fields.
	fullCmd := make(D, 0, len(spec.cmd)+8)
	fullCmd = append(fullCmd, spec.cmd...)

	// Attach lsid if not already in spec.cmd and server supports sessions.
	if len(lsid) > 0 && !spec.unacknowledged && fullCmd.Index("lsid") < 0 {
		fullCmd = append(fullCmd, E{Key: "lsid", Value: lsid})
	}
	if hasTxnNum && fullCmd.Index("txnNumber") < 0 {
		// Standalone servers do not support retryable-write txnNumber unless in a replica set or mongos,
		// EXCEPT in transactions or when server kind is RS/Mongos (or MiniMongoServer which supports both).
		if inTxn || desc.Kind == ServerRSPrimary || desc.Kind == ServerMongos || desc.SetName != "" {
			fullCmd = append(fullCmd, E{Key: "txnNumber", Value: txnNum})
		}
	}
	if inTxn {
		if startTxn && fullCmd.Index("startTransaction") < 0 {
			fullCmd = append(fullCmd, E{Key: "startTransaction", Value: true})
		}
		if fullCmd.Index("autocommit") < 0 {
			fullCmd = append(fullCmd, E{Key: "autocommit", Value: false})
		}
	}

	// ReadConcern (attached on first statement of transaction or non-transaction read).
	if (!inTxn || startTxn) && fullCmd.Index("readConcern") < 0 {
		rc := spec.readConcern
		if inTxn && sess != nil && sess.txnOpts.ReadConcern != nil {
			rc = *sess.txnOpts.ReadConcern
		}
		if sess != nil && sess.causal {
			opTime := sess.OperationTime()
			if opTime.T > 0 || opTime.I > 0 {
				rc.AfterClusterTime = opTime
			}
		}
		if rcDoc, ok := rc.ToBSON(); ok && isReadConcernApplicable(cmdName) {
			fullCmd = append(fullCmd, E{Key: "readConcern", Value: rcDoc})
		}
	}

	// WriteConcern (MUST NOT be sent on individual statements inside a multi-document transaction).
	if !inTxn && spec.hasWriteConcern && fullCmd.Index("writeConcern") < 0 {
		if wcDoc, ok := spec.writeConcern.ToBSON(); ok {
			fullCmd = append(fullCmd, E{Key: "writeConcern", Value: wcDoc})
		}
	}

	// $readPreference for non-primary reads on ReplicaSet secondaries or mongos.
	if !writable && fullCmd.Index("$readPreference") < 0 {
		if rpDoc, ok := rp.ToBSON(); ok {
			fullCmd = append(fullCmd, E{Key: "$readPreference", Value: rpDoc})
		} else if conn.desc.Kind == ServerRSSecondary {
			fullCmd = append(fullCmd, E{Key: "$readPreference", Value: D{{Key: "mode", Value: string(ReadPrefSecondaryPreferred)}}})
		}
	}

	// Gossip $clusterTime if known.
	if ct := c.highestClusterTime(sess); len(ct) > 0 && fullCmd.Index("$clusterTime") < 0 {
		fullCmd = append(fullCmd, E{Key: "$clusterTime", Value: ct})
	}

	dbName := spec.db
	if dbName == "" {
		dbName = c.opts.DefaultDatabase
		if dbName == "" {
			dbName = "test"
		}
	}
	if fullCmd.Index("$db") < 0 {
		fullCmd = append(fullCmd, E{Key: "$db", Value: dbName})
	}

	bodyBytes, err := MarshalWithOptions(fullCmd, c.opts.Limits, c.opts.Registry)
	if err != nil {
		return nil, false, err
	}

	var flagBits uint32
	if spec.unacknowledged {
		flagBits |= OpMsgFlagMoreToCome
	}
	pkt := &OpMsgPacket{
		FlagBits:  flagBits,
		Body:      Raw(bodyBytes),
		Sequences: spec.sequences,
	}

	reqID := NextRequestID()
	sensitive := isSensitiveCommand(cmdName, pkt.Body)
	evtCmd := pkt.Body
	if sensitive {
		evtCmd = redactedPlaceholderRaw
	}

	c.metrics.commandsStarted.Add(1)
	if c.opts.CommandMonitor != nil && c.opts.CommandMonitor.Started != nil {
		c.opts.CommandMonitor.Started(ctx, CommandEvent{
			CommandName:    cmdName,
			Database:       dbName,
			RequestID:      reqID,
			ConnectionID:   conn.id,
			ConnectionAddr: conn.addr,
			Command:        evtCmd,
			Redacted:       sensitive,
		})
	}

	start := time.Now()
	reply, _, ioErr := conn.roundTrip(ctx, pkt, cmdName)
	dur := time.Since(start)
	c.metrics.totalCommandDurationNs.Add(dur.Nanoseconds())

	if ioErr != nil {
		if sess != nil && sess.ss != nil {
			sess.ss.dirty = true
		}
		if implicitSS != nil {
			implicitSS.dirty = true
		}
		c.topo.handleCommandError(conn.addr, ioErr)
		c.metrics.commandsFailed.Add(1)
		c.emitFailureAndSlow(ctx, cmdName, dbName, reqID, conn, dur, evtCmd, nil, ioErr, sensitive)
		isRetryableNet := !errors.Is(ioErr, context.Canceled) && !errors.Is(ioErr, context.DeadlineExceeded)
		return nil, isRetryableNet, ioErr
	}

	// Update clusterTime and operationTime from reply.
	if ctRV, err := reply.Lookup("$clusterTime"); err == nil && ctRV.Type == TypeEmbeddedDoc {
		ctDoc := ctRV.Document()
		c.advanceClusterTime(ctDoc)
		if sess != nil {
			sess.AdvanceClusterTime(ctDoc)
		}
	}
	if opRV, err := reply.Lookup("operationTime"); err == nil && opRV.Type == TypeTimestamp {
		if ts, err := opRV.Timestamp(); err == nil && sess != nil {
			sess.AdvanceOperationTime(ts)
		}
	}

	cmdErr := parseCommandReplyError(reply)
	if cmdErr != nil {
		c.topo.handleCommandError(conn.addr, cmdErr)
		c.metrics.commandsFailed.Add(1)
		evtReply := reply
		if sensitive {
			evtReply = redactedPlaceholderRaw
		}
		c.emitFailureAndSlow(ctx, cmdName, dbName, reqID, conn, dur, evtCmd, evtReply, cmdErr, sensitive)

		retryable := false
		var se *ServerError
		if errors.As(cmdErr, &se) {
			if spec.retryableWr && se.IsRetryableWriteError() {
				retryable = true
			} else if spec.retryableRd && se.IsRetryableReadError() {
				retryable = true
			}
		}
		return reply, retryable, cmdErr
	}

	c.metrics.commandsSucceeded.Add(1)
	evtReply := reply
	if sensitive {
		evtReply = redactedPlaceholderRaw
	}
	if c.opts.CommandMonitor != nil && c.opts.CommandMonitor.Succeeded != nil {
		c.opts.CommandMonitor.Succeeded(ctx, CommandEvent{
			CommandName:    cmdName,
			Database:       dbName,
			RequestID:      reqID,
			ConnectionID:   conn.id,
			ConnectionAddr: conn.addr,
			Duration:       dur,
			Command:        evtCmd,
			Reply:          evtReply,
			Redacted:       sensitive,
		})
	}
	if c.opts.SlowQueryThreshold > 0 && dur >= c.opts.SlowQueryThreshold {
		c.metrics.slowQueries.Add(1)
		if c.opts.SlowQueryHandler != nil {
			c.opts.SlowQueryHandler(CommandEvent{
				CommandName:    cmdName,
				Database:       dbName,
				RequestID:      reqID,
				ConnectionID:   conn.id,
				ConnectionAddr: conn.addr,
				Duration:       dur,
				Command:        evtCmd,
				Reply:          evtReply,
				Redacted:       sensitive,
			})
		}
	}
	return reply, false, nil
}

func (c *Client) emitFailureAndSlow(
	ctx context.Context,
	cmdName, dbName string,
	reqID int32,
	conn *wireConn,
	dur time.Duration,
	evtCmd, evtReply Raw,
	err error,
	sensitive bool,
) {
	evt := CommandEvent{
		CommandName:    cmdName,
		Database:       dbName,
		RequestID:      reqID,
		ConnectionID:   conn.id,
		ConnectionAddr: conn.addr,
		Duration:       dur,
		Command:        evtCmd,
		Reply:          evtReply,
		Error:          err,
		Redacted:       sensitive,
	}
	if c.opts.CommandMonitor != nil && c.opts.CommandMonitor.Failed != nil {
		c.opts.CommandMonitor.Failed(ctx, evt)
	}
	if c.opts.SlowQueryThreshold > 0 && dur >= c.opts.SlowQueryThreshold {
		c.metrics.slowQueries.Add(1)
		if c.opts.SlowQueryHandler != nil {
			c.opts.SlowQueryHandler(evt)
		}
	}
}

func isReadConcernApplicable(cmdName string) bool {
	switch cmdName {
	case "find", "aggregate", "count", "distinct", "findAndModify", "insert", "update", "delete":
		return true
	default:
		return false
	}
}

// DatabaseOptions configures a Database handle.
type DatabaseOptions struct {
	ReadPreference *ReadPreference
	ReadConcern    *ReadConcern
	WriteConcern   *WriteConcern
}

// Database represents a logical MongoDB database.
type Database struct {
	client         *Client
	name           string
	readPreference ReadPreference
	readConcern    ReadConcern
	writeConcern   WriteConcern
}

// Name returns the database name.
func (db *Database) Name() string { return db.name }

// Client returns the parent *Client.
func (db *Database) Client() *Client { return db.client }

// Collection returns a handle to a named collection in db.
func (db *Database) Collection(name string, opts ...CollectionOptions) *Collection {
	coll := &Collection{
		db:             db,
		name:           name,
		readPreference: db.readPreference,
		readConcern:    db.readConcern,
		writeConcern:   db.writeConcern,
	}
	if len(opts) > 0 {
		o := opts[0]
		if o.ReadPreference != nil {
			coll.readPreference = *o.ReadPreference
		}
		if o.ReadConcern != nil {
			coll.readConcern = *o.ReadConcern
		}
		if o.WriteConcern != nil {
			coll.writeConcern = *o.WriteConcern
		}
	}
	return coll
}

// RunCommand executes an arbitrary command document against db and returns a *SingleResult.
func (db *Database) RunCommand(ctx context.Context, runCmd any, rp ...ReadPreference) *SingleResult {
	doc, err := toOrderedCommandD(runCmd, db.client.opts.Limits, db.client.opts.Registry)
	if err != nil {
		return &SingleResult{err: err, lim: db.client.opts.Limits, reg: db.client.opts.Registry}
	}
	pref := db.readPreference
	if len(rp) > 0 {
		pref = rp[0]
	}
	writable := pref.Mode == "" || pref.Mode == ReadPrefPrimary
	reply, err := db.client.executeCommand(ctx, commandSpec{
		db:       db.name,
		cmd:      doc,
		writable: writable,
		readPref: pref,
	})
	return &SingleResult{
		raw: reply,
		err: err,
		lim: db.client.opts.Limits,
		reg: db.client.opts.Registry,
	}
}

// Drop drops the entire database.
func (db *Database) Drop(ctx context.Context) error {
	_, err := db.client.executeCommand(ctx, commandSpec{
		db:              db.name,
		cmd:             D{{Key: "dropDatabase", Value: int32(1)}},
		writable:        true,
		writeConcern:    db.writeConcern,
		hasWriteConcern: true,
	})
	return err
}

func toBSONDoc(v any, lim Limits, reg *Registry) (Raw, error) {
	if v == nil {
		b, err := Marshal(D{})
		return Raw(b), err
	}
	switch d := v.(type) {
	case Raw:
		if len(d) == 0 {
			b, err := Marshal(D{})
			return Raw(b), err
		}
		if err := d.ValidateWithLimits(lim); err != nil {
			return nil, err
		}
		return d, nil
	case []byte:
		if len(d) == 0 {
			b, err := Marshal(D{})
			return Raw(b), err
		}
		if err := Raw(d).ValidateWithLimits(lim); err != nil {
			return nil, err
		}
		return Raw(d), nil
	case FilterBuilder:
		b, err := MarshalWithOptions(d.Build(), lim, reg)
		return Raw(b), err
	case *FilterBuilder:
		if d == nil {
			b, err := Marshal(D{})
			return Raw(b), err
		}
		b, err := MarshalWithOptions(d.Build(), lim, reg)
		return Raw(b), err
	case UpdateBuilder:
		b, err := MarshalWithOptions(d.Build(), lim, reg)
		return Raw(b), err
	case *UpdateBuilder:
		if d == nil {
			b, err := Marshal(D{})
			return Raw(b), err
		}
		b, err := MarshalWithOptions(d.Build(), lim, reg)
		return Raw(b), err
	default:
		b, err := MarshalWithOptions(v, lim, reg)
		return Raw(b), err
	}
}

func toOrderedCommandD(v any, lim Limits, reg *Registry) (D, error) {
	switch d := v.(type) {
	case D:
		return d, nil
	default:
		raw, err := toBSONDoc(v, lim, reg)
		if err != nil {
			return nil, err
		}
		var out D
		if err := UnmarshalWithOptions(raw, &out, lim, reg); err != nil {
			return nil, err
		}
		return out, nil
	}
}

var _ net.Error // keep net imported for network classification
