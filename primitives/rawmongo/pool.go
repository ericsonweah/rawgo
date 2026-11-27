package rawmongo

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// MinSupportedWireVersion is wire version 6 (MongoDB 3.6+, which introduced OP_MSG).
	MinSupportedWireVersion int32 = 6
	// MaxSupportedWireVersion is wire version 25 (MongoDB 8.0+).
	MaxSupportedWireVersion int32 = 25
)

var globalConnID atomic.Uint64

// ServerKind classifies a MongoDB node's role in a topology.
type ServerKind string

const (
	ServerUnknown     ServerKind = "Unknown"
	ServerStandalone  ServerKind = "Standalone"
	ServerRSPrimary   ServerKind = "RSPrimary"
	ServerRSSecondary ServerKind = "RSSecondary"
	ServerRSArbiter   ServerKind = "RSArbiter"
	ServerRSOther     ServerKind = "RSOther"
	ServerMongos      ServerKind = "Mongos"
)

// ServerDescription captures the state of a single MongoDB server reported by hello/isMaster.
type ServerDescription struct {
	Address                     string            `json:"address"`
	Kind                        ServerKind        `json:"kind"`
	SetName                     string            `json:"set_name,omitempty"`
	Primary                     string            `json:"primary,omitempty"`
	Hosts                       []string          `json:"hosts,omitempty"`
	Passives                    []string          `json:"passives,omitempty"`
	Arbiters                    []string          `json:"arbiters,omitempty"`
	Tags                        map[string]string `json:"tags,omitempty"`
	MinWireVersion              int32             `json:"min_wire_version"`
	MaxWireVersion              int32             `json:"max_wire_version"`
	MaxBSONObjectSize           int               `json:"max_bson_object_size"`
	MaxMessageSizeBytes         int               `json:"max_message_size_bytes"`
	MaxWriteBatchSize           int               `json:"max_write_batch_size"`
	LogicalSessionTimeoutMin    int               `json:"logical_session_timeout_min"`
	Compression                 []string          `json:"compression,omitempty"`
	SASLSupportedMechs          []string          `json:"sasl_supported_mechs,omitempty"`
	ReadOnly                    bool              `json:"read_only"`
	RTT                         time.Duration     `json:"rtt"`
	LastWriteDate               time.Time         `json:"last_write_date,omitempty"`
	LastUpdateTime              time.Time         `json:"last_update_time"`
	LastError                   error             `json:"-"`
}

// IsWritable reports whether the server can accept write commands.
func (d ServerDescription) IsWritable() bool {
	switch d.Kind {
	case ServerStandalone, ServerRSPrimary, ServerMongos:
		return !d.ReadOnly
	default:
		return false
	}
}

// wireConn represents a single authenticated, pooled TCP/TLS connection to a MongoDB server.
type wireConn struct {
	id             uint64
	addr           string
	nc             net.Conn
	generation     uint64
	createdAt      time.Time
	lastUsedAt     time.Time
	desc           ServerDescription
	compressorID   byte
	useCompression bool
	zlibLevel      int
	maxMsgBytes    int
	socketTimeout  time.Duration
	broken         bool
	closed         atomic.Bool
}

func (c *wireConn) closeNet() {
	if c.closed.CompareAndSwap(false, true) {
		_ = c.nc.Close()
	}
}

func (c *wireConn) roundTrip(ctx context.Context, pkt *OpMsgPacket, cmdName string) (Raw, *OpMsgPacket, error) {
	if c.broken || c.closed.Load() {
		return nil, nil, net.ErrClosed
	}

	reqID := NextRequestID()
	var frame []byte
	var err error
	if c.useCompression && !isSensitiveCommand(cmdName, pkt.Body) {
		frame, err = pkt.EncodeCompressed(reqID, 0, c.compressorID, c.zlibLevel)
	} else {
		frame, err = pkt.Encode(reqID, 0)
	}
	if err != nil {
		return nil, nil, err
	}

	// Calculate effective socket deadline from ctx and socketTimeout.
	var deadline time.Time
	if c.socketTimeout > 0 {
		deadline = time.Now().Add(c.socketTimeout)
	}
	if ctxDL, ok := ctx.Deadline(); ok {
		if deadline.IsZero() || ctxDL.Before(deadline) {
			deadline = ctxDL
		}
	}
	_ = c.nc.SetDeadline(deadline)

	// Watch context cancellation while performing blocking network I/O.
	doneIO := make(chan struct{})
	defer close(doneIO)
	if ctx.Done() != nil {
		go func() {
			select {
			case <-ctx.Done():
				_ = c.nc.SetDeadline(time.Now())
			case <-doneIO:
			}
		}()
	}

	if _, err := c.nc.Write(frame); err != nil {
		c.broken = true
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, err
	}

	// If MoreToCome is set on request (unacknowledged write w:0), server sends no reply.
	if (pkt.FlagBits & OpMsgFlagMoreToCome) != 0 {
		c.lastUsedAt = time.Now()
		_ = c.nc.SetDeadline(time.Time{})
		okDoc, _ := Marshal(D{{Key: "ok", Value: int32(1)}})
		return Raw(okDoc), &OpMsgPacket{Body: Raw(okDoc)}, nil
	}

	_, replyPkt, err := ReadWireMessage(c.nc, c.maxMsgBytes)
	_ = c.nc.SetDeadline(time.Time{})
	if err != nil {
		c.broken = true
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, err
	}
	c.lastUsedAt = time.Now()
	return replyPkt.Body, replyPkt, nil
}

// serverPool manages pooled connections to a single MongoDB server address.
type serverPool struct {
	addr       string
	opts       *ClientOptions
	onDesc     func(ServerDescription)
	permits    chan struct{}
	connecting chan struct{}

	mu         sync.Mutex
	idle       []*wireConn
	inUse      int
	closed     bool
	generation atomic.Uint64

	createdTotal       atomic.Uint64
	closedTotal        atomic.Uint64
	checkedOutTotal    atomic.Uint64
	waitCountTotal     atomic.Uint64
	waitDurationNs     atomic.Int64
	poolExhaustedTotal atomic.Uint64
}

func newServerPool(addr string, opts *ClientOptions, onDesc func(ServerDescription)) *serverPool {
	maxSize := opts.MaxPoolSize
	if maxSize <= 0 {
		maxSize = 100
	}
	maxConn := opts.MaxConnecting
	if maxConn <= 0 {
		maxConn = 2
	}
	p := &serverPool{
		addr:       addr,
		opts:       opts,
		onDesc:     onDesc,
		permits:    make(chan struct{}, maxSize),
		connecting: make(chan struct{}, maxConn),
	}
	p.emitEvent(PoolCreated, 0, "", 0)
	return p
}

func (p *serverPool) emitEvent(t PoolEventType, connID uint64, reason string, dur time.Duration) {
	if p.opts.PoolMonitor != nil && p.opts.PoolMonitor.Event != nil {
		p.opts.PoolMonitor.Event(PoolEvent{
			Type:         t,
			Address:      p.addr,
			ConnectionID: connID,
			Reason:       reason,
			Duration:     dur,
		})
	}
}

func (p *serverPool) stats() PoolStats {
	p.mu.Lock()
	idleCount := len(p.idle)
	inUseCount := p.inUse
	p.mu.Unlock()
	return PoolStats{
		Address:            p.addr,
		TotalConnections:   idleCount + inUseCount,
		IdleConnections:    idleCount,
		InUseConnections:   inUseCount,
		MaxPoolSize:        cap(p.permits),
		Generation:         p.generation.Load(),
		CreatedTotal:       p.createdTotal.Load(),
		ClosedTotal:        p.closedTotal.Load(),
		CheckedOutTotal:    p.checkedOutTotal.Load(),
		WaitCountTotal:     p.waitCountTotal.Load(),
		WaitDurationNs:     p.waitDurationNs.Load(),
		PoolExhaustedTotal: p.poolExhaustedTotal.Load(),
	}
}

func (p *serverPool) checkout(ctx context.Context) (*wireConn, error) {
	waitStart := time.Now()
	p.waitCountTotal.Add(1)

	waitCtx := ctx
	var cancel context.CancelFunc
	if p.opts.WaitQueueTimeout > 0 {
		waitCtx, cancel = context.WithTimeout(ctx, p.opts.WaitQueueTimeout)
		defer cancel()
	}

	select {
	case p.permits <- struct{}{}:
		p.waitDurationNs.Add(time.Since(waitStart).Nanoseconds())
	case <-waitCtx.Done():
		p.waitDurationNs.Add(time.Since(waitStart).Nanoseconds())
		p.poolExhaustedTotal.Add(1)
		p.emitEvent(ConnectionCheckoutErr, 0, waitCtx.Err().Error(), time.Since(waitStart))
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w (%s): waited %v", ErrPoolExhausted, p.addr, time.Since(waitStart))
	}

	now := time.Now()
	curGen := p.generation.Load()

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		<-p.permits
		return nil, ErrClientClosed
	}

	// Pop from LIFO idle list, discarding stale-generation or idle-expired connections.
	var stale []*wireConn
	var chosen *wireConn
	for len(p.idle) > 0 {
		idx := len(p.idle) - 1
		cand := p.idle[idx]
		p.idle = p.idle[:idx]
		if cand.broken || cand.closed.Load() || cand.generation < curGen ||
			(p.opts.MaxIdleTime > 0 && now.Sub(cand.lastUsedAt) > p.opts.MaxIdleTime) {
			stale = append(stale, cand)
			continue
		}
		chosen = cand
		break
	}
	if chosen != nil {
		p.inUse++
	}
	p.mu.Unlock()

	for _, s := range stale {
		s.closeNet()
		p.closedTotal.Add(1)
		p.emitEvent(ConnectionClosed, s.id, "stale_or_idle_expired", 0)
	}

	if chosen != nil {
		p.checkedOutTotal.Add(1)
		p.emitEvent(ConnectionCheckedOut, chosen.id, "reused", time.Since(waitStart))
		return chosen, nil
	}

	// Dial a new connection under maxConnecting limit.
	select {
	case p.connecting <- struct{}{}:
	case <-waitCtx.Done():
		<-p.permits
		p.poolExhaustedTotal.Add(1)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w (%s): maxConnecting wait timeout", ErrPoolExhausted, p.addr)
	}

	conn, err := p.dialAndHandshake(ctx, curGen)
	<-p.connecting
	if err != nil {
		<-p.permits
		p.emitEvent(ConnectionCheckoutErr, 0, err.Error(), time.Since(waitStart))
		return nil, err
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		conn.closeNet()
		p.closedTotal.Add(1)
		<-p.permits
		return nil, ErrClientClosed
	}
	p.inUse++
	p.mu.Unlock()

	p.checkedOutTotal.Add(1)
	p.emitEvent(ConnectionCheckedOut, conn.id, "created", time.Since(waitStart))
	return conn, nil
}

func (p *serverPool) checkin(c *wireConn) {
	if c == nil {
		return
	}
	curGen := p.generation.Load()
	discard := c.broken || c.closed.Load() || c.generation < curGen

	p.mu.Lock()
	if p.inUse > 0 {
		p.inUse--
	}
	if p.closed || discard {
		p.mu.Unlock()
		c.closeNet()
		p.closedTotal.Add(1)
		p.emitEvent(ConnectionClosed, c.id, "discarded_on_checkin", 0)
		<-p.permits
		return
	}
	p.idle = append(p.idle, c)
	p.mu.Unlock()

	p.emitEvent(ConnectionCheckedIn, c.id, "", 0)
	<-p.permits
}

func (p *serverPool) clear() {
	newGen := p.generation.Add(1)
	_ = newGen
	p.mu.Lock()
	evicted := p.idle
	p.idle = nil
	p.mu.Unlock()
	for _, c := range evicted {
		c.closeNet()
		p.closedTotal.Add(1)
		p.emitEvent(ConnectionClosed, c.id, "pool_cleared", 0)
	}
	p.emitEvent(PoolCleared, 0, "topology_error", 0)
}

func (p *serverPool) close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	evicted := p.idle
	p.idle = nil
	p.mu.Unlock()
	for _, c := range evicted {
		c.closeNet()
		p.closedTotal.Add(1)
		p.emitEvent(ConnectionClosed, c.id, "pool_closed", 0)
	}
	p.emitEvent(PoolClosed, 0, "", 0)
}

func (p *serverPool) dialAndHandshake(ctx context.Context, gen uint64) (*wireConn, error) {
	dialTimeout := p.opts.ConnectTimeout
	if dialTimeout <= 0 {
		dialTimeout = 10 * time.Second
	}
	dialCtx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()

	network := "tcp"
	if strings.HasPrefix(p.addr, "/") || strings.HasSuffix(p.addr, ".sock") {
		network = "unix"
	}

	var nc net.Conn
	var err error
	if p.opts.Dialer != nil {
		nc, err = p.opts.Dialer(dialCtx, network, p.addr)
	} else {
		var d net.Dialer
		nc, err = d.DialContext(dialCtx, network, p.addr)
	}
	if err != nil {
		return nil, err
	}

	if p.opts.TLSEnabled || p.opts.TLSConfig != nil {
		tlsCfg, err := p.opts.BuildTLSConfig(p.addr)
		if err != nil {
			_ = nc.Close()
			return nil, err
		}
		tlsConn := tls.Client(nc, tlsCfg)
		if err := tlsConn.HandshakeContext(dialCtx); err != nil {
			_ = nc.Close()
			return nil, fmt.Errorf("rawmongo: TLS handshake with %s failed: %w", p.addr, err)
		}
		nc = tlsConn
	}

	connID := globalConnID.Add(1)
	now := time.Now()
	c := &wireConn{
		id:            connID,
		addr:          p.addr,
		nc:            nc,
		generation:    gen,
		createdAt:     now,
		lastUsedAt:    now,
		zlibLevel:     p.opts.ZlibLevel,
		maxMsgBytes:   DefaultMaxMessageSizeBytes,
		socketTimeout: p.opts.SocketTimeout,
	}
	p.createdTotal.Add(1)
	p.emitEvent(ConnectionCreated, connID, "", 0)

	desc, err := c.performHandshakeAndAuth(dialCtx, p.opts)
	if err != nil {
		c.closeNet()
		p.closedTotal.Add(1)
		p.emitEvent(ConnectionClosed, connID, "handshake_or_auth_failed", time.Since(now))
		return nil, err
	}
	c.desc = desc
	if desc.MaxMessageSizeBytes > 0 {
		c.maxMsgBytes = desc.MaxMessageSizeBytes
	}
	p.emitEvent(ConnectionReady, connID, "", time.Since(now))
	if p.onDesc != nil {
		p.onDesc(desc)
	}
	return c, nil
}

func (c *wireConn) performHandshakeAndAuth(ctx context.Context, opts *ClientOptions) (ServerDescription, error) {
	start := time.Now()
	desc, err := c.sendHello(ctx, opts, "hello")
	if err != nil {
		var se *ServerError
		if errors.As(err, &se) && (se.Code == 59 || strings.Contains(strings.ToLower(se.Message), "commandnotfound")) {
			desc, err = c.sendHello(ctx, opts, "isMaster")
		}
		if err != nil {
			return ServerDescription{Address: c.addr, Kind: ServerUnknown, LastError: err, LastUpdateTime: time.Now()}, err
		}
	}
	desc.RTT = time.Since(start)

	if desc.MaxWireVersion > 0 && desc.MaxWireVersion < MinSupportedWireVersion {
		return desc, fmt.Errorf("%w: server %s maxWireVersion=%d < required %d",
			ErrIncompatibleServer, c.addr, desc.MaxWireVersion, MinSupportedWireVersion)
	}
	if desc.MinWireVersion > MaxSupportedWireVersion {
		return desc, fmt.Errorf("%w: server %s minWireVersion=%d > supported %d",
			ErrIncompatibleServer, c.addr, desc.MinWireVersion, MaxSupportedWireVersion)
	}

	// Negotiate wire compression if both client and server agree on zlib or noop.
	if len(opts.Compressors) > 0 && len(desc.Compression) > 0 {
		for _, clientComp := range opts.Compressors {
			matched := false
			for _, srvComp := range desc.Compression {
				if strings.EqualFold(clientComp, srvComp) {
					switch strings.ToLower(clientComp) {
					case "zlib":
						c.compressorID = CompressorZlib
						c.useCompression = true
						matched = true
					case "noop":
						c.compressorID = CompressorNoop
						c.useCompression = true
						matched = true
					}
					break
				}
			}
			if matched {
				break
			}
		}
	}

	// Authenticate unless server is an arbiter.
	if opts.Credential != nil && desc.Kind != ServerRSArbiter {
		rt := func(db string, cmd D) (Raw, error) {
			cmdWithDB := append(D(nil), cmd...)
			cmdWithDB = append(cmdWithDB, E{Key: "$db", Value: db})
			body, err := Marshal(cmdWithDB)
			if err != nil {
				return nil, err
			}
			reply, _, err := c.roundTrip(ctx, &OpMsgPacket{Body: Raw(body)}, cmd[0].Key)
			if err != nil {
				return nil, err
			}
			if err := parseCommandReplyError(reply); err != nil {
				return nil, err
			}
			return reply, nil
		}
		if err := authenticateConnection(opts.Credential, desc.SASLSupportedMechs, rt); err != nil {
			return desc, err
		}
	}
	return desc, nil
}

func (c *wireConn) sendHello(ctx context.Context, opts *ClientOptions, cmdName string) (ServerDescription, error) {
	appName := opts.AppName
	if appName == "" {
		appName = "rawgo-rawmongo"
	}
	if len(appName) > 128 {
		appName = appName[:128]
	}
	clientMeta := D{
		{Key: "application", Value: D{{Key: "name", Value: appName}}},
		{Key: "driver", Value: D{
			{Key: "name", Value: "rawgo-rawmongo"},
			{Key: "version", Value: "0.1.0"},
		}},
		{Key: "os", Value: D{
			{Key: "type", Value: runtime.GOOS},
			{Key: "architecture", Value: runtime.GOARCH},
		}},
		{Key: "platform", Value: runtime.Version()},
	}

	cmd := D{
		{Key: cmdName, Value: int32(1)},
		{Key: "helloOk", Value: true},
		{Key: "client", Value: clientMeta},
	}
	if len(opts.Compressors) > 0 {
		comps := make(A, len(opts.Compressors))
		for i, comp := range opts.Compressors {
			comps[i] = comp
		}
		cmd = append(cmd, E{Key: "compression", Value: comps})
	}
	if opts.Credential != nil && opts.Credential.Username != "" && opts.Credential.AuthMechanism == "" {
		authSource := opts.Credential.AuthSource
		if authSource == "" {
			authSource = "admin"
		}
		cmd = append(cmd, E{Key: "saslSupportedMechs", Value: authSource + "." + opts.Credential.Username})
	}
	cmd = append(cmd, E{Key: "$db", Value: "admin"})

	body, err := Marshal(cmd)
	if err != nil {
		return ServerDescription{}, err
	}
	reply, _, err := c.roundTrip(ctx, &OpMsgPacket{Body: Raw(body)}, cmdName)
	if err != nil {
		return ServerDescription{}, err
	}
	if err := parseCommandReplyError(reply); err != nil {
		return ServerDescription{}, err
	}
	return parseHelloReply(c.addr, reply), nil
}

func parseHelloReply(addr string, reply Raw) ServerDescription {
	desc := ServerDescription{
		Address:                  addr,
		Kind:                     ServerStandalone,
		MaxBSONObjectSize:        DefaultMaxBSONObjectSize,
		MaxMessageSizeBytes:      DefaultMaxMessageSizeBytes,
		MaxWriteBatchSize:        DefaultMaxWriteBatchSize,
		LogicalSessionTimeoutMin: 30,
		LastUpdateTime:           time.Now(),
	}

	isWritable := false
	if rv, err := reply.Lookup("isWritablePrimary"); err == nil {
		if b, err := rv.Boolean(); err == nil {
			isWritable = b
		}
	} else if rv, err := reply.Lookup("ismaster"); err == nil {
		if b, err := rv.Boolean(); err == nil {
			isWritable = b
		}
	}

	isSecondary := false
	if rv, err := reply.Lookup("secondary"); err == nil {
		if b, err := rv.Boolean(); err == nil {
			isSecondary = b
		}
	}

	isArbiter := false
	if rv, err := reply.Lookup("arbiterOnly"); err == nil {
		if b, err := rv.Boolean(); err == nil {
			isArbiter = b
		}
	}

	if rv, err := reply.Lookup("msg"); err == nil {
		if s, ok := rv.StringValueOK(); ok && s == "isdbgrid" {
			desc.Kind = ServerMongos
		}
	}

	if rv, err := reply.Lookup("setName"); err == nil {
		if s, ok := rv.StringValueOK(); ok && s != "" {
			desc.SetName = s
			switch {
			case isWritable:
				desc.Kind = ServerRSPrimary
			case isSecondary:
				desc.Kind = ServerRSSecondary
			case isArbiter:
				desc.Kind = ServerRSArbiter
			default:
				desc.Kind = ServerRSOther
			}
		}
	} else if rv, err := reply.Lookup("isreplicaset"); err == nil {
		if b, err := rv.Boolean(); err == nil && b {
			desc.Kind = ServerRSOther
		}
	}

	if rv, err := reply.Lookup("primary"); err == nil {
		if s, ok := rv.StringValueOK(); ok {
			desc.Primary = strings.ToLower(s)
		}
	}
	desc.Hosts = lookupStringArray(reply, "hosts")
	desc.Passives = lookupStringArray(reply, "passives")
	desc.Arbiters = lookupStringArray(reply, "arbiters")
	desc.Compression = lookupStringArray(reply, "compression")
	desc.SASLSupportedMechs = lookupStringArray(reply, "saslSupportedMechs")

	if rv, err := reply.Lookup("tags"); err == nil && rv.Type == TypeEmbeddedDoc {
		if elems, err := rv.Document().Elements(); err == nil && len(elems) > 0 {
			desc.Tags = make(map[string]string, len(elems))
			for _, el := range elems {
				if s, ok := el.Value().StringValueOK(); ok {
					desc.Tags[el.Key()] = s
				}
			}
		}
	}

	if rv, err := reply.Lookup("minWireVersion"); err == nil {
		if v, err := rv.AsInt64(); err == nil {
			desc.MinWireVersion = int32(v)
		}
	}
	if rv, err := reply.Lookup("maxWireVersion"); err == nil {
		if v, err := rv.AsInt64(); err == nil {
			desc.MaxWireVersion = int32(v)
		}
	}
	if rv, err := reply.Lookup("maxBsonObjectSize"); err == nil {
		if v, err := rv.AsInt64(); err == nil && v > 0 {
			desc.MaxBSONObjectSize = int(v)
		}
	}
	if rv, err := reply.Lookup("maxMessageSizeBytes"); err == nil {
		if v, err := rv.AsInt64(); err == nil && v > 0 {
			desc.MaxMessageSizeBytes = int(v)
		}
	}
	if rv, err := reply.Lookup("maxWriteBatchSize"); err == nil {
		if v, err := rv.AsInt64(); err == nil && v > 0 {
			desc.MaxWriteBatchSize = int(v)
		}
	}
	if rv, err := reply.Lookup("logicalSessionTimeoutMinutes"); err == nil {
		if v, err := rv.AsInt64(); err == nil && v > 0 {
			desc.LogicalSessionTimeoutMin = int(v)
		}
	}
	if rv, err := reply.Lookup("readOnly"); err == nil {
		if b, err := rv.Boolean(); err == nil {
			desc.ReadOnly = b
		}
	}
	if rv, err := reply.Lookup("lastWrite", "lastWriteDate"); err == nil && rv.Type == TypeDateTime {
		if dt, err := rv.DateTime(); err == nil {
			desc.LastWriteDate = dt.Time()
		}
	}
	return desc
}

func lookupStringArray(doc Raw, key string) []string {
	rv, err := doc.Lookup(key)
	if err != nil || rv.Type != TypeArray {
		return nil
	}
	elems, err := rv.Array().Elements()
	if err != nil {
		return nil
	}
	var out []string
	for _, el := range elems {
		if s, ok := el.Value().StringValueOK(); ok {
			out = append(out, s)
		}
	}
	return out
}
