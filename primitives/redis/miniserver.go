package redis

import (
	"bufio"
	"crypto/sha1"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// MiniServerOptions configures an in-process wire-compatible RESP2/RESP3 Redis server
// suitable for deterministic offline tests, fault injection, and local development.
type MiniServerOptions struct {
	Addr      string // Defaults to "127.0.0.1:0"
	TLSConfig *tls.Config
	Username  string // Optional required ACL username (when Password is set; empty allows legacy or "default")
	Password  string
	ACLUsers  map[string]string // Optional username -> password map
	Databases int               // Defaults to 16
	AOFPath   string            // Optional Append-Only File path for local durability
}

// EvalHandlerFunc allows registering custom Go implementations for Lua scripts or Functions on MiniServer.
type EvalHandlerFunc func(keys []string, args []string) (Value, error)

type miniStreamGroup struct {
	name            string
	lastDeliveredID string
	lastIndex       int // index into stream entries
	pending         map[string]*miniPendingEntry
	consumers       map[string]time.Time
}

type miniPendingEntry struct {
	id            string
	consumer      string
	deliveredAt   time.Time
	deliveryCount int64
}

type miniObject struct {
	kind      string // "string", "hash", "list", "set", "zset", "hll", "stream"
	version   uint64
	hasExpiry bool
	expiresAt time.Time

	strVal       []byte
	hashVal      map[string]string
	listVal      []string
	setVal       map[string]struct{}
	zsetVal      map[string]float64
	geoCoords    map[string][2]float64 // member -> [lon, lat]
	streamVal    []StreamMessage
	streamGroups map[string]*miniStreamGroup
	lastSeqMS    int64
	lastSeqNo    int64
}

func (o *miniObject) expired(now time.Time) bool {
	return o.hasExpiry && !now.Before(o.expiresAt)
}

type miniDB struct {
	items map[string]*miniObject
}

type miniPubSubClient struct {
	id       uint64
	wr       *Writer
	writeMu  sync.Mutex
	protoVer int
	channels map[string]struct{}
	patterns map[string]struct{}
	shards   map[string]struct{}
}

type miniSentinelMaster struct {
	primaryAddr  string
	replicaAddrs []string
}

// MiniServer is a zero-dependency TCP/TLS RESP2 & RESP3 server supporting data structures,
// Streams & Consumer Groups, Pub/Sub, Transactions, Lua/Functions, Sentinel, and Cluster simulation.
type MiniServer struct {
	opts      MiniServerOptions
	ln        net.Listener
	mu        sync.RWMutex
	dbs       []*miniDB
	verSeq    atomic.Uint64
	cmdsTotal atomic.Uint64

	aofFile   *os.File
	aofWr     *Writer
	replaying bool

	// Wakeup broadcast for BLPOP / BRPOP / XREAD BLOCK / XREADGROUP BLOCK
	notifyMu sync.Mutex
	notifyCh chan struct{}

	// Active client connections (for clean Close and fault injection)
	connsMu sync.Mutex
	conns   map[net.Conn]struct{}

	// Wire Pub/Sub subscribers
	psMu    sync.RWMutex
	nextPS  atomic.Uint64
	psConns map[uint64]*miniPubSubClient

	// Registered Lua scripts (sha1 -> source) and custom handlers
	scriptMu  sync.RWMutex
	scripts   map[string]string
	evalHooks map[string]EvalHandlerFunc // sha1 -> handler
	funcHooks map[string]EvalHandlerFunc // fnName -> handler

	// Role / Sentinel / Cluster simulation state
	role        string // "master" (default), "slave", "sentinel"
	masterHost  string
	masterPort  int
	replicaList [][2]string

	sentinelMasters map[string]*miniSentinelMaster

	clusterEnabled bool
	clusterSlots   []ClusterSlotRange
	slotOwner      map[int]string // slot -> owner host:port (if != selfAddr, return -MOVED)
	migratingSlots map[int]string // slot -> target host:port (if key missing, return -ASK)
	importingSlots map[int]bool   // slot -> requires ASKING flag

	// Hot credential rotation with optional overlap grace window
	credVersion   uint64
	graceUsername string
	gracePassword string
	graceUntil    time.Time

	// Fault injection hooks
	dropNextReads  atomic.Int32
	slowDelayNanos atomic.Int64
	closed         chan struct{}
	closeOnce      sync.Once
	wg             sync.WaitGroup
}

// NewMiniServer starts a MiniServer on opts.Addr (default "127.0.0.1:0").
func NewMiniServer(opts ...MiniServerOptions) (*MiniServer, error) {
	var o MiniServerOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	if strings.TrimSpace(o.Addr) == "" {
		o.Addr = "127.0.0.1:0"
	}
	if o.Databases <= 0 {
		o.Databases = 16
	}

	var ln net.Listener
	var err error
	if o.TLSConfig != nil {
		tlsCfg := o.TLSConfig.Clone()
		if tlsCfg.MinVersion == 0 {
			tlsCfg.MinVersion = tls.VersionTLS12
		}
		ln, err = tls.Listen("tcp", o.Addr, tlsCfg)
	} else {
		ln, err = net.Listen("tcp", o.Addr)
	}
	if err != nil {
		return nil, err
	}

	dbs := make([]*miniDB, o.Databases)
	for i := range dbs {
		dbs[i] = &miniDB{items: make(map[string]*miniObject)}
	}

	s := &MiniServer{
		opts:            o,
		ln:              ln,
		dbs:             dbs,
		notifyCh:        make(chan struct{}),
		conns:           make(map[net.Conn]struct{}),
		psConns:         make(map[uint64]*miniPubSubClient),
		scripts:         make(map[string]string),
		evalHooks:       make(map[string]EvalHandlerFunc),
		funcHooks:       make(map[string]EvalHandlerFunc),
		role:            "master",
		sentinelMasters: make(map[string]*miniSentinelMaster),
		slotOwner:       make(map[int]string),
		migratingSlots:  make(map[int]string),
		importingSlots:  make(map[int]bool),
		closed:          make(chan struct{}),
	}
	s.registerBuiltinCoordinationScripts()

	if strings.TrimSpace(o.AOFPath) != "" {
		if err := os.MkdirAll(filepath.Dir(o.AOFPath), 0o700); err != nil {
			_ = ln.Close()
			return nil, err
		}
		if err := s.replayAOF(o.AOFPath); err != nil {
			_ = ln.Close()
			return nil, err
		}
		f, err := os.OpenFile(o.AOFPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			_ = ln.Close()
			return nil, err
		}
		s.aofFile = f
		s.aofWr = NewWriterSize(f, 4096)
	}

	s.wg.Add(1)
	go s.acceptLoop()
	return s, nil
}

// Addr returns the listening TCP host:port address.
func (s *MiniServer) Addr() string {
	return s.ln.Addr().String()
}

// Close stops accepting connections, closes active client sockets, flushes AOF, and waits for goroutines.
func (s *MiniServer) Close() error {
	var closeErr error
	s.closeOnce.Do(func() {
		close(s.closed)
		closeErr = s.ln.Close()

		s.connsMu.Lock()
		for c := range s.conns {
			_ = c.Close()
		}
		s.connsMu.Unlock()

		s.wg.Wait()

		s.mu.Lock()
		if s.aofWr != nil {
			_ = s.aofWr.Flush()
			s.aofWr = nil
		}
		if s.aofFile != nil {
			_ = s.aofFile.Sync()
			_ = s.aofFile.Close()
			s.aofFile = nil
		}
		s.mu.Unlock()
	})
	return closeErr
}

// CloseClientConns forcibly drops all currently open client sockets (simulating network reset / server restart).
func (s *MiniServer) CloseClientConns() {
	s.connsMu.Lock()
	toClose := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		toClose = append(toClose, c)
	}
	s.connsMu.Unlock()

	for _, c := range toClose {
		_ = c.Close()
	}

	if len(toClose) == 0 {
		return
	}

	deadline := time.Now().Add(100 * time.Millisecond)
	for time.Now().Before(deadline) {
		s.connsMu.Lock()
		remaining := 0
		for _, c := range toClose {
			if _, stillOpen := s.conns[c]; stillOpen {
				remaining++
			}
		}
		s.connsMu.Unlock()
		if remaining == 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	// Allow kernel loopback TCP FIN / TLS close_notify delivery to peer receive buffers.
	time.Sleep(5 * time.Millisecond)
}

// InjectDropNextCommands causes the next n incoming commands to abruptly close the TCP connection AFTER reading the command.
func (s *MiniServer) InjectDropNextCommands(n int32) {
	s.dropNextReads.Store(n)
}

// SetResponseDelay injects artificial per-command latency for timeout/cancellation testing.
func (s *MiniServer) SetResponseDelay(d time.Duration) {
	s.slowDelayNanos.Store(d.Nanoseconds())
}

// SetPassword dynamically rotates the server's required password (for testing live credential rotation).
func (s *MiniServer) SetPassword(username, password string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opts.Username = username
	s.opts.Password = password
}

// SetRole configures replication role ("master" or "slave") for Sentinel / read-only failover testing.
func (s *MiniServer) SetRole(role, masterHost string, masterPort int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.role = role
	s.masterHost = masterHost
	s.masterPort = masterPort
}

// ConfigureSentinel configures s to answer SENTINEL discovery commands for masterName.
func (s *MiniServer) ConfigureSentinel(masterName, primaryAddr string, replicaAddrs []string) {
	s.mu.Lock()
	s.role = "sentinel"
	s.sentinelMasters[masterName] = &miniSentinelMaster{
		primaryAddr:  primaryAddr,
		replicaAddrs: append([]string(nil), replicaAddrs...),
	}
	s.mu.Unlock()
}

// SwitchSentinelMaster updates the primary address for masterName and broadcasts +switch-master over Pub/Sub.
func (s *MiniServer) SwitchSentinelMaster(masterName, newPrimaryAddr string, replicaAddrs []string) {
	s.mu.Lock()
	oldAddr := "127.0.0.1:0"
	if prev, ok := s.sentinelMasters[masterName]; ok {
		oldAddr = prev.primaryAddr
	}
	s.sentinelMasters[masterName] = &miniSentinelMaster{
		primaryAddr:  newPrimaryAddr,
		replicaAddrs: append([]string(nil), replicaAddrs...),
	}
	s.mu.Unlock()

	oldHost, oldPort, _ := net.SplitHostPort(oldAddr)
	newHost, newPort, _ := net.SplitHostPort(newPrimaryAddr)
	payload := fmt.Sprintf("%s %s %s %s %s", masterName, oldHost, oldPort, newHost, newPort)
	s.publishWire("+switch-master", payload, false)
}

// ConfigureCluster enables Cluster slot ownership and optional live migration (MOVED/ASK) rules on s.
func (s *MiniServer) ConfigureCluster(ranges []ClusterSlotRange, migrating map[int]string, importing map[int]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clusterEnabled = true
	s.clusterSlots = append([]ClusterSlotRange(nil), ranges...)
	s.slotOwner = make(map[int]string, NumClusterSlots)
	for _, r := range ranges {
		for slot := r.StartSlot; slot <= r.EndSlot; slot++ {
			s.slotOwner[slot] = r.PrimaryAddr
		}
	}
	s.migratingSlots = make(map[int]string)
	for k, v := range migrating {
		s.migratingSlots[k] = v
	}
	s.importingSlots = make(map[int]bool)
	for k, v := range importing {
		s.importingSlots[k] = v
	}
}

// RegisterEvalHandler registers a Go function to execute when EVAL/EVALSHA runs scriptSrc.
func (s *MiniServer) RegisterEvalHandler(scriptSrc string, fn EvalHandlerFunc) string {
	sum := sha1.Sum([]byte(scriptSrc))
	h := hex.EncodeToString(sum[:])
	s.scriptMu.Lock()
	s.evalHooks[h] = fn
	s.scriptMu.Unlock()
	return h
}

// RegisterFunction registers a named Redis 7+ function handler for FCALL / FCALL_RO.
func (s *MiniServer) RegisterFunction(fnName string, fn EvalHandlerFunc) {
	s.scriptMu.Lock()
	s.funcHooks[fnName] = fn
	s.scriptMu.Unlock()
}

func (s *MiniServer) signalWaiters() {
	s.notifyMu.Lock()
	close(s.notifyCh)
	s.notifyCh = make(chan struct{})
	s.notifyMu.Unlock()
}

func (s *MiniServer) currentNotifyCh() <-chan struct{} {
	s.notifyMu.Lock()
	ch := s.notifyCh
	s.notifyMu.Unlock()
	return ch
}

func (s *MiniServer) replayAOF(aofPath string) error {
	f, err := os.Open(aofPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer f.Close()

	s.replaying = true
	defer func() { s.replaying = false }()

	rd := NewReader(bufio.NewReader(f))
	dbIdx := 0
	for {
		args, err := rd.ReadCommand()
		if err != nil {
			break
		}
		if len(args) == 0 {
			continue
		}
		if strings.EqualFold(args[0], "SELECT") && len(args) >= 2 {
			if idx, e := strconv.Atoi(args[1]); e == nil && idx >= 0 && idx < len(s.dbs) {
				dbIdx = idx
			}
			continue
		}
		s.mu.Lock()
		_ = s.execDataLocked(dbIdx, 2, time.Now(), args)
		s.mu.Unlock()
	}
	return nil
}

func (s *MiniServer) appendAOFLocked(dbIdx int, args []string) {
	if s.replaying || s.aofFile == nil || len(args) == 0 {
		return
	}
	if s.aofWr == nil {
		s.aofWr = NewWriterSize(s.aofFile, 4096)
	}
	if dbIdx != 0 {
		var selectArgs [2]string
		selectArgs[0] = "SELECT"
		selectArgs[1] = strconv.Itoa(dbIdx)
		_ = s.aofWr.WriteStringsCommand(selectArgs[:])
	}
	_ = s.aofWr.WriteStringsCommand(args)
	_ = s.aofWr.Flush()
}

func (s *MiniServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			select {
			case <-s.closed:
				return
			default:
				continue
			}
		}
		s.connsMu.Lock()
		s.conns[conn] = struct{}{}
		s.connsMu.Unlock()

		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			defer func() {
				s.connsMu.Lock()
				delete(s.conns, c)
				s.connsMu.Unlock()
				_ = c.Close()
			}()
			s.serveConn(c)
		}(conn)
	}
}

type miniConnState struct {
	conn          net.Conn
	rd            *Reader
	wr            *Writer
	protoVer      int
	dbIdx         int
	authenticated bool
	clientName    string
	readOnly      bool
	asking        bool
	connID        int64

	inMulti        bool
	multiSyntaxErr bool
	multiQueue     [][]string
	watchedVers    map[string]uint64

	ps *miniPubSubClient
}

var globalMiniConnSeq atomic.Int64

func upperRedisVerbMini(s string) string {
	switch s {
	case "GET", "get":
		return "GET"
	case "SET", "set":
		return "SET"
	case "DEL", "del":
		return "DEL"
	case "PING", "ping":
		return "PING"
	case "INCR", "incr":
		return "INCR"
	case "HGET", "hget":
		return "HGET"
	case "HSET", "hset":
		return "HSET"
	case "XADD", "xadd":
		return "XADD"
	case "EXEC", "exec":
		return "EXEC"
	case "MULTI", "multi":
		return "MULTI"
	case "LPUSH", "lpush":
		return "LPUSH"
	case "RPOP", "rpop":
		return "RPOP"
	case "PUBLISH", "publish":
		return "PUBLISH"
	case "HGETALL", "hgetall":
		return "HGETALL"
	default:
		return strings.ToUpper(s)
	}
}

type miniFlushBeforeRead struct {
	r  io.Reader
	st *miniConnState
}

func (f *miniFlushBeforeRead) Read(p []byte) (int, error) {
	if f.st.ps == nil && f.st.wr.Buffered() > 0 {
		_ = f.st.wr.Flush()
	}
	return f.r.Read(p)
}

func (s *MiniServer) serveConn(conn net.Conn) {
	s.mu.RLock()
	needAuth := s.opts.Password != "" || len(s.opts.ACLUsers) > 0
	s.mu.RUnlock()

	st := &miniConnState{
		conn:          conn,
		wr:            NewWriter(conn),
		protoVer:      2,
		authenticated: !needAuth,
		connID:        globalMiniConnSeq.Add(1),
		watchedVers:   make(map[string]uint64),
	}
	st.rd = NewReader(&miniFlushBeforeRead{r: conn, st: st})
	defer func() {
		if st.ps == nil && st.wr.Buffered() > 0 {
			_ = st.wr.Flush()
		}
		if st.ps != nil {
			s.psMu.Lock()
			delete(s.psConns, st.ps.id)
			s.psMu.Unlock()
		}
	}()

	cmdBuf := make([]string, 0, 8)
	for {
		args, err := st.rd.ReadCommandInto(cmdBuf[:0])
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return
			}
			return
		}
		if cap(args) > cap(cmdBuf) && cap(args) <= 64 {
			cmdBuf = args[:0]
		}
		if len(args) == 0 {
			continue
		}

		// Fault injection: drop socket after reading command
		if rem := s.dropNextReads.Load(); rem > 0 {
			if s.dropNextReads.CompareAndSwap(rem, rem-1) {
				return
			}
		}
		if delay := s.slowDelayNanos.Load(); delay > 0 {
			select {
			case <-time.After(time.Duration(delay)):
			case <-s.closed:
				return
			}
		}

		cmd := upperRedisVerbMini(args[0])
		if cmd == "QUIT" {
			_ = st.writeReply(SimpleStringValue("OK"))
			_ = st.wr.Flush()
			return
		}

		// HELLO and AUTH are permitted before authentication
		if cmd == "HELLO" {
			reply := s.handleHello(st, args)
			if err := st.writeReply(reply); err != nil {
				return
			}
			continue
		}
		if cmd == "AUTH" {
			reply := s.handleAuth(st, args)
			if err := st.writeReply(reply); err != nil {
				return
			}
			continue
		}

		if !st.authenticated {
			if err := st.writeReply(SimpleErrorValue("NOAUTH Authentication required.")); err != nil {
				return
			}
			continue
		}

		// Pub/Sub mode handling
		if st.ps != nil || isPubSubSubscribeCmd(cmd) {
			if err := s.handlePubSubCmd(st, cmd, args); err != nil {
				return
			}
			continue
		}

		// Connection state commands
		switch cmd {
		case "SELECT":
			if len(args) < 2 {
				_ = st.writeReply(SimpleErrorValue("ERR wrong number of arguments for 'select' command"))
				continue
			}
			idx, err := strconv.Atoi(args[1])
			if err != nil || idx < 0 || idx >= len(s.dbs) {
				_ = st.writeReply(SimpleErrorValue("ERR DB index is out of range"))
				continue
			}
			st.dbIdx = idx
			_ = st.writeReply(SimpleStringValue("OK"))
			continue

		case "READONLY":
			st.readOnly = true
			_ = st.writeReply(SimpleStringValue("OK"))
			continue

		case "READWRITE":
			st.readOnly = false
			_ = st.writeReply(SimpleStringValue("OK"))
			continue

		case "ASKING":
			st.asking = true
			_ = st.writeReply(SimpleStringValue("OK"))
			continue

		case "WATCH":
			if st.inMulti {
				_ = st.writeReply(SimpleErrorValue("ERR WATCH inside MULTI is not allowed"))
				continue
			}
			now := time.Now()
			s.mu.RLock()
			for _, k := range args[1:] {
				st.watchedVers[k] = s.keyVersionLocked(s.dbs[st.dbIdx], k, now)
			}
			s.mu.RUnlock()
			_ = st.writeReply(SimpleStringValue("OK"))
			continue

		case "UNWATCH":
			st.watchedVers = make(map[string]uint64)
			_ = st.writeReply(SimpleStringValue("OK"))
			continue

		case "MULTI":
			if st.inMulti {
				_ = st.writeReply(SimpleErrorValue("ERR MULTI calls can not be nested"))
				continue
			}
			st.inMulti = true
			st.multiSyntaxErr = false
			st.multiQueue = nil
			_ = st.writeReply(SimpleStringValue("OK"))
			continue

		case "DISCARD":
			if !st.inMulti {
				_ = st.writeReply(SimpleErrorValue("ERR DISCARD without MULTI"))
				continue
			}
			st.inMulti = false
			st.multiQueue = nil
			st.watchedVers = make(map[string]uint64)
			_ = st.writeReply(SimpleStringValue("OK"))
			continue

		case "EXEC":
			if !st.inMulti {
				_ = st.writeReply(SimpleErrorValue("ERR EXEC without MULTI"))
				continue
			}
			st.inMulti = false
			queued := st.multiQueue
			st.multiQueue = nil
			if st.multiSyntaxErr {
				st.watchedVers = make(map[string]uint64)
				_ = st.writeReply(SimpleErrorValue("EXECABORT Transaction discarded because of previous errors."))
				continue
			}

			now := time.Now()
			s.mu.Lock()
			conflict := false
			for k, expected := range st.watchedVers {
				if s.keyVersionLocked(s.dbs[st.dbIdx], k, now) != expected {
					conflict = true
					break
				}
			}
			st.watchedVers = make(map[string]uint64)
			if conflict {
				s.mu.Unlock()
				if st.protoVer >= 3 {
					_ = st.writeReply(NullRESP3Value())
				} else {
					_ = st.writeReply(NullArrayValue())
				}
				continue
			}
			replies := make([]Value, len(queued))
			for i, qArgs := range queued {
				replies[i] = s.execCommandLocked(st, now, qArgs)
			}
			s.mu.Unlock()
			s.signalWaiters()
			_ = st.writeReply(ArrayValue(replies...))
			continue
		}

		// Cluster slot routing & MOVED / ASK simulation check before queueing or executing
		if redirErr := s.checkClusterSlotRedirect(st, cmd, args); redirErr != nil {
			st.asking = false
			if st.inMulti {
				st.multiSyntaxErr = true
			}
			_ = st.writeReply(*redirErr)
			continue
		}
		st.asking = false

		// Replica write protection
		s.mu.RLock()
		isSlave := s.role == "slave" || s.role == "replica"
		s.mu.RUnlock()
		if isSlave && !isReadOnlyIdempotentCommand(cmd) {
			_ = st.writeReply(SimpleErrorValue("READONLY You can't write against a read only replica."))
			continue
		}

		if st.inMulti {
			st.multiQueue = append(st.multiQueue, append([]string(nil), args...))
			_ = st.writeReply(SimpleStringValue("QUEUED"))
			continue
		}

		// Blocking commands (BLPOP, BRPOP, BLMOVE, BZPOPMIN, BZPOPMAX, XREAD BLOCK, XREADGROUP BLOCK)
		if isBlockingInvoke(cmd, args) {
			if st.wr.Buffered() > 0 {
				_ = st.wr.Flush()
			}
			reply, connClosed := s.execBlocking(st, cmd, args)
			if connClosed {
				return
			}
			if err := st.writeReply(reply); err != nil {
				return
			}
			continue
		}

		now := time.Now()
		s.mu.Lock()
		reply := s.execCommandLocked(st, now, args)
		s.mu.Unlock()
		s.cmdsTotal.Add(1)

		if isWakeupMutation(cmd) {
			s.signalWaiters()
		}
		if err := st.writeReply(reply); err != nil {
			return
		}
	}
}

func (st *miniConnState) writeReply(v Value) error {
	if st.ps != nil {
		st.ps.writeMu.Lock()
		defer st.ps.writeMu.Unlock()
	}
	if err := st.wr.WriteValue(v, st.protoVer); err != nil {
		return err
	}
	if st.ps == nil && st.rd.Buffered() > 0 {
		return nil
	}
	return st.wr.Flush()
}

func (s *MiniServer) handleHello(st *miniConnState, args []string) Value {
	ver := st.protoVer
	if len(args) >= 2 && args[1] != "" {
		v, err := strconv.Atoi(args[1])
		if err != nil || (v != 2 && v != 3) {
			return SimpleErrorValue("NOPROTO unsupported protocol version")
		}
		ver = v
	}

	idx := 2
	for idx < len(args) {
		opt := strings.ToUpper(args[idx])
		switch opt {
		case "AUTH":
			if idx+2 >= len(args) {
				return SimpleErrorValue("ERR Syntax error in HELLO option 'AUTH'")
			}
			user, pass := args[idx+1], args[idx+2]
			if !s.verifyCredentials(user, pass) {
				st.authenticated = false
				return SimpleErrorValue("WRONGPASS invalid username-password pair or user is disabled.")
			}
			st.authenticated = true
			idx += 3
		case "SETNAME":
			if idx+1 >= len(args) {
				return SimpleErrorValue("ERR Syntax error in HELLO option 'SETNAME'")
			}
			st.clientName = args[idx+1]
			idx += 2
		default:
			return SimpleErrorValue("ERR Syntax error in HELLO option '" + args[idx] + "'")
		}
	}

	if !st.authenticated {
		return SimpleErrorValue("NOAUTH HELLO must be called with the client already authenticated, otherwise the HELLO AUTH <user> <pass> option can be used to authenticate the client and select the RESP protocol version at the same time.")
	}

	st.protoVer = ver
	if st.ps != nil {
		st.ps.protoVer = ver
	}
	return MapValue(
		MapEntry{Key: BulkStringValue("server"), Value: BulkStringValue("redis")},
		MapEntry{Key: BulkStringValue("version"), Value: BulkStringValue("8.0.0-rawgo")},
		MapEntry{Key: BulkStringValue("proto"), Value: IntValue(int64(ver))},
		MapEntry{Key: BulkStringValue("id"), Value: IntValue(st.connID)},
		MapEntry{Key: BulkStringValue("mode"), Value: BulkStringValue("standalone")},
		MapEntry{Key: BulkStringValue("role"), Value: BulkStringValue("master")},
	)
}

func (s *MiniServer) handleAuth(st *miniConnState, args []string) Value {
	if len(args) < 2 || len(args) > 3 {
		return SimpleErrorValue("ERR wrong number of arguments for 'auth' command")
	}
	user := ""
	pass := args[1]
	if len(args) == 3 {
		user = args[1]
		pass = args[2]
	}
	if !s.verifyCredentials(user, pass) {
		st.authenticated = false
		return SimpleErrorValue("WRONGPASS invalid username-password pair or user is disabled.")
	}
	st.authenticated = true
	return SimpleStringValue("OK")
}

func (s *MiniServer) verifyCredentials(user, pass string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.opts.ACLUsers) > 0 {
		u := user
		if u == "" {
			u = "default"
		}
		expected, ok := s.opts.ACLUsers[u]
		if ok && subtle.ConstantTimeCompare([]byte(expected), []byte(pass)) == 1 {
			return true
		}
	}
	if s.gracePassword != "" && time.Now().Before(s.graceUntil) {
		if s.graceUsername == "" || user == "" || user == s.graceUsername {
			if subtle.ConstantTimeCompare([]byte(s.gracePassword), []byte(pass)) == 1 {
				return true
			}
		}
	}
	if s.opts.Password == "" {
		return true
	}
	if s.opts.Username != "" && user != "" && user != s.opts.Username {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(s.opts.Password), []byte(pass)) == 1
}

func isPubSubSubscribeCmd(cmd string) bool {
	switch cmd {
	case "SUBSCRIBE", "PSUBSCRIBE", "SSUBSCRIBE":
		return true
	default:
		return false
	}
}

func (s *MiniServer) handlePubSubCmd(st *miniConnState, cmd string, args []string) error {
	if st.ps == nil {
		ps := &miniPubSubClient{
			id:       s.nextPS.Add(1),
			wr:       st.wr,
			protoVer: st.protoVer,
			channels: make(map[string]struct{}),
			patterns: make(map[string]struct{}),
			shards:   make(map[string]struct{}),
		}
		st.ps = ps
		s.psMu.Lock()
		s.psConns[ps.id] = ps
		s.psMu.Unlock()
	}
	ps := st.ps

	wrapPush := func(items ...Value) Value {
		if ps.protoVer >= 3 {
			return PushValue(items...)
		}
		return ArrayValue(items...)
	}

	totalCount := func() int64 {
		return int64(len(ps.channels) + len(ps.patterns) + len(ps.shards))
	}

	s.psMu.Lock()
	var frames []Value
	switch cmd {
	case "SUBSCRIBE":
		for _, ch := range args[1:] {
			ps.channels[ch] = struct{}{}
			frames = append(frames, wrapPush(BulkStringValue("subscribe"), BulkStringValue(ch), IntValue(totalCount())))
		}
	case "PSUBSCRIBE":
		for _, pat := range args[1:] {
			ps.patterns[pat] = struct{}{}
			frames = append(frames, wrapPush(BulkStringValue("psubscribe"), BulkStringValue(pat), IntValue(totalCount())))
		}
	case "SSUBSCRIBE":
		for _, sh := range args[1:] {
			ps.shards[sh] = struct{}{}
			frames = append(frames, wrapPush(BulkStringValue("ssubscribe"), BulkStringValue(sh), IntValue(totalCount())))
		}
	case "UNSUBSCRIBE":
		targets := args[1:]
		if len(targets) == 0 {
			targets = mapKeys(ps.channels)
		}
		for _, ch := range targets {
			delete(ps.channels, ch)
			frames = append(frames, wrapPush(BulkStringValue("unsubscribe"), BulkStringValue(ch), IntValue(totalCount())))
		}
	case "PUNSUBSCRIBE":
		targets := args[1:]
		if len(targets) == 0 {
			targets = mapKeys(ps.patterns)
		}
		for _, pat := range targets {
			delete(ps.patterns, pat)
			frames = append(frames, wrapPush(BulkStringValue("punsubscribe"), BulkStringValue(pat), IntValue(totalCount())))
		}
	case "SUNSUBSCRIBE":
		targets := args[1:]
		if len(targets) == 0 {
			targets = mapKeys(ps.shards)
		}
		for _, sh := range targets {
			delete(ps.shards, sh)
			frames = append(frames, wrapPush(BulkStringValue("sunsubscribe"), BulkStringValue(sh), IntValue(totalCount())))
		}
	case "PING":
		msg := ""
		if len(args) >= 2 {
			msg = args[1]
		}
		if ps.protoVer >= 3 {
			if msg == "" {
				frames = append(frames, SimpleStringValue("PONG"))
			} else {
				frames = append(frames, BulkStringValue(msg))
			}
		} else {
			frames = append(frames, ArrayValue(BulkStringValue("pong"), BulkStringValue(msg)))
		}
	default:
		frames = append(frames, SimpleErrorValue("ERR Can't execute '"+strings.ToLower(cmd)+"': only (P|S)SUBSCRIBE / (P|S)UNSUBSCRIBE / PING / QUIT are allowed in this context"))
	}
	emptyAfter := totalCount() == 0
	if emptyAfter {
		delete(s.psConns, ps.id)
	}
	s.psMu.Unlock()

	ps.writeMu.Lock()
	for _, f := range frames {
		if err := ps.wr.WriteValue(f, ps.protoVer); err != nil {
			ps.writeMu.Unlock()
			return err
		}
	}
	err := ps.wr.Flush()
	ps.writeMu.Unlock()

	if emptyAfter {
		st.ps = nil
	}
	return err
}

func (s *MiniServer) publishWire(channel, payload string, sharded bool) int64 {
	s.psMu.RLock()
	subs := make([]*miniPubSubClient, 0, len(s.psConns))
	for _, sub := range s.psConns {
		subs = append(subs, sub)
	}
	s.psMu.RUnlock()

	var delivered int64
	for _, sub := range subs {
		var frames []Value
		s.psMu.RLock()
		if sharded {
			if _, ok := sub.shards[channel]; ok {
				f := ArrayValue(BulkStringValue("smessage"), BulkStringValue(channel), BulkStringValue(payload))
				if sub.protoVer >= 3 {
					f.Type = TypePush
				}
				frames = append(frames, f)
			}
		} else {
			if _, ok := sub.channels[channel]; ok {
				f := ArrayValue(BulkStringValue("message"), BulkStringValue(channel), BulkStringValue(payload))
				if sub.protoVer >= 3 {
					f.Type = TypePush
				}
				frames = append(frames, f)
			}
			for pat := range sub.patterns {
				if matchGlob(pat, channel) {
					f := ArrayValue(BulkStringValue("pmessage"), BulkStringValue(pat), BulkStringValue(channel), BulkStringValue(payload))
					if sub.protoVer >= 3 {
						f.Type = TypePush
					}
					frames = append(frames, f)
				}
			}
		}
		s.psMu.RUnlock()

		if len(frames) > 0 {
			sub.writeMu.Lock()
			okWrite := true
			for _, f := range frames {
				if err := sub.wr.WriteValue(f, sub.protoVer); err != nil {
					okWrite = false
					break
				}
			}
			if okWrite {
				if err := sub.wr.Flush(); err == nil {
					delivered += int64(len(frames))
				}
			}
			sub.writeMu.Unlock()
		}
	}
	return delivered
}

func (s *MiniServer) checkClusterSlotRedirect(st *miniConnState, cmd string, args []string) *Value {
	s.mu.RLock()
	if !s.clusterEnabled {
		s.mu.RUnlock()
		return nil
	}
	anyArgs := make([]any, len(args))
	for i, a := range args {
		anyArgs[i] = a
	}
	keys := extractCommandKeys(cmd, anyArgs)
	if len(keys) == 0 {
		s.mu.RUnlock()
		return nil
	}
	slot, same := SameSlot(keys...)
	if !same {
		s.mu.RUnlock()
		v := SimpleErrorValue(ErrCrossSlot.Error())
		return &v
	}

	selfAddr := s.Addr()
	slotInt := int(slot)

	// Importing slot check: requires ASKING unless permanently owned
	if s.importingSlots[slotInt] && s.slotOwner[slotInt] != selfAddr {
		if !st.asking {
			owner := s.slotOwner[slotInt]
			s.mu.RUnlock()
			v := SimpleErrorValue(fmt.Sprintf("MOVED %d %s", slotInt, owner))
			return &v
		}
		s.mu.RUnlock()
		return nil
	}

	owner := s.slotOwner[slotInt]
	if owner != "" && owner != selfAddr {
		s.mu.RUnlock()
		v := SimpleErrorValue(fmt.Sprintf("MOVED %d %s", slotInt, owner))
		return &v
	}

	// Migrating slot check: if key not locally present, emit ASK <slot> <target>
	if askTarget, mig := s.migratingSlots[slotInt]; mig && askTarget != "" {
		db := s.dbs[st.dbIdx]
		now := time.Now()
		allExist := true
		for _, k := range keys {
			if s.getLiveLocked(db, k, now) == nil {
				allExist = false
				break
			}
		}
		if !allExist {
			s.mu.RUnlock()
			v := SimpleErrorValue(fmt.Sprintf("ASK %d %s", slotInt, askTarget))
			return &v
		}
	}
	s.mu.RUnlock()
	return nil
}

func (s *MiniServer) registerBuiltinCoordinationScripts() {
	// 1. Unlock script
	s.evalHooks[luaUnlockIfToken.Hash()] = func(keys []string, args []string) (Value, error) {
		if len(keys) < 1 || len(args) < 1 {
			return IntValue(0), nil
		}
		now := time.Now()
		db := s.dbs[0]
		obj := s.getLiveLocked(db, keys[0], now)
		if obj != nil && obj.kind == "string" && string(obj.strVal) == args[0] {
			delete(db.items, keys[0])
			return IntValue(1), nil
		}
		return IntValue(0), nil
	}
	// 2. Extend script
	s.evalHooks[luaExtendIfToken.Hash()] = func(keys []string, args []string) (Value, error) {
		if len(keys) < 1 || len(args) < 2 {
			return IntValue(0), nil
		}
		ms, _ := strconv.ParseInt(args[1], 10, 64)
		now := time.Now()
		db := s.dbs[0]
		obj := s.getLiveLocked(db, keys[0], now)
		if obj != nil && obj.kind == "string" && string(obj.strVal) == args[0] {
			obj.hasExpiry = true
			obj.expiresAt = now.Add(time.Duration(ms) * time.Millisecond)
			s.touchLocked(obj)
			return IntValue(1), nil
		}
		return IntValue(0), nil
	}
	// 3. Compare-and-set script
	s.evalHooks[luaCompareAndSet.Hash()] = func(keys []string, args []string) (Value, error) {
		if len(keys) < 1 || len(args) < 3 {
			return IntValue(0), nil
		}
		now := time.Now()
		db := s.dbs[0]
		obj := s.getLiveLocked(db, keys[0], now)
		if obj == nil || obj.kind != "string" || string(obj.strVal) != args[0] {
			return IntValue(0), nil
		}
		ms, _ := strconv.ParseInt(args[2], 10, 64)
		obj.strVal = []byte(args[1])
		if ms > 0 {
			obj.hasExpiry = true
			obj.expiresAt = now.Add(time.Duration(ms) * time.Millisecond)
		} else {
			obj.hasExpiry = false
		}
		s.touchLocked(obj)
		return IntValue(1), nil
	}
	// 4. Sliding-window rate limit script
	s.evalHooks[luaSlidingWindowRateLimit.Hash()] = func(keys []string, args []string) (Value, error) {
		limit, _ := strconv.ParseInt(args[0], 10, 64)
		winMS, _ := strconv.ParseInt(args[1], 10, 64)
		cost, _ := strconv.ParseInt(args[2], 10, 64)
		uniq := args[3]
		now := time.Now()
		nowMS := float64(now.UnixMilli())
		cutoff := nowMS - float64(winMS)

		db := s.dbs[0]
		obj := s.getLiveLocked(db, keys[0], now)
		if obj == nil || obj.kind != "zset" {
			obj = &miniObject{kind: "zset", zsetVal: make(map[string]float64)}
			db.items[keys[0]] = obj
		}
		minScore := math.MaxFloat64
		for m, sc := range obj.zsetVal {
			if sc <= cutoff {
				delete(obj.zsetVal, m)
			} else if sc < minScore {
				minScore = sc
			}
		}
		cur := int64(len(obj.zsetVal))
		if cur+cost > limit {
			retry := winMS
			if minScore < math.MaxFloat64 {
				retry = int64((minScore + float64(winMS)) - nowMS)
				if retry < 1 {
					retry = 1
				}
			}
			return ArrayValue(IntValue(0), IntValue(limit-cur), IntValue(retry)), nil
		}
		for i := int64(1); i <= cost; i++ {
			obj.zsetVal[fmt.Sprintf("%s:%d", uniq, i)] = nowMS
		}
		obj.hasExpiry = true
		obj.expiresAt = now.Add(time.Duration(winMS) * time.Millisecond)
		s.touchLocked(obj)
		after := cur + cost
		return ArrayValue(IntValue(1), IntValue(limit-after), IntValue(winMS)), nil
	}
	// 5. Token-bucket rate limit script
	s.evalHooks[luaTokenBucketRateLimit.Hash()] = func(keys []string, args []string) (Value, error) {
		rate, _ := strconv.ParseFloat(args[0], 64)
		burst, _ := strconv.ParseFloat(args[1], 64)
		cost, _ := strconv.ParseFloat(args[2], 64)
		now := time.Now()
		nowMS := float64(now.UnixMilli())

		db := s.dbs[0]
		obj := s.getLiveLocked(db, keys[0], now)
		if obj == nil || obj.kind != "hash" {
			obj = &miniObject{kind: "hash", hashVal: make(map[string]string)}
			db.items[keys[0]] = obj
		}
		tokens := burst
		lastTS := nowMS
		if tokStr, ok := obj.hashVal["tokens"]; ok {
			tVal, _ := strconv.ParseFloat(tokStr, 64)
			tsVal, _ := strconv.ParseFloat(obj.hashVal["ts"], 64)
			elapsed := math.Max(0, nowMS-tsVal)
			tokens = math.Min(burst, tVal+(elapsed*rate/1000.0))
			lastTS = nowMS
		}
		allowed := int64(0)
		retryMS := int64(0)
		if tokens >= cost {
			tokens -= cost
			allowed = 1
		} else {
			retryMS = int64(math.Ceil(((cost - tokens) / rate) * 1000.0))
			if retryMS < 1 {
				retryMS = 1
			}
		}
		obj.hashVal["tokens"] = strconv.FormatFloat(tokens, 'f', -1, 64)
		obj.hashVal["ts"] = strconv.FormatFloat(lastTS, 'f', -1, 64)
		obj.hasExpiry = true
		obj.expiresAt = now.Add(time.Duration(math.Max(1000, math.Ceil((burst/rate)*2000.0))) * time.Millisecond)
		return ArrayValue(IntValue(allowed), IntValue(int64(math.Floor(tokens))), IntValue(retryMS)), nil
	}
}

func matchGlob(pattern, target string) bool {
	if pattern == "*" || pattern == "" {
		return true
	}
	if ok, err := path.Match(pattern, target); err == nil {
		return ok
	}
	return pattern == target
}
