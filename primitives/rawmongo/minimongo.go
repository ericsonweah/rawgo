package rawmongo

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"math"
	"net"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// MiniMongoServer is a self-contained, in-process MongoDB wire-protocol (OP_MSG / OP_COMPRESSED / OP_QUERY)
// server for isolated unit, protocol, auth, CRUD, ORM, aggregation, transaction, and fault-injection testing
// without requiring an external mongod daemon.
type MiniMongoServer struct {
	listener    net.Listener
	addr        string
	setName     string
	requireAuth bool

	mu          sync.RWMutex
	users       map[string]string // username -> password
	dbs         map[string]*miniDB
	cursors     map[int64]*miniCursor
	nextCurID   int64
	txSnapshots map[string]map[string]*miniDB // sessionKey -> deep snapshot of dbs
	faults      map[string]*miniFault
	changeSubs  map[int64]*miniChangeSub
	nextChange  uint64
	closed      atomic.Bool
	wg          sync.WaitGroup
}

type miniFault struct {
	err       *ServerError
	remaining int
}

type miniDB struct {
	name  string
	colls map[string]*miniColl
}

type miniColl struct {
	name      string
	docs      []D
	indexes   []IndexSpecification
	validator D
}

type miniCursor struct {
	id         int64
	ns         string
	docs       []Raw
	pos        int
	isChange   bool
	changeSub  *miniChangeSub
}

type miniChangeUpdate struct {
	UpdatedFields D
	RemovedFields []string
}

type miniChangeSub struct {
	id       int64
	dbName   string
	collName string
	pipeline []D
	ch       chan Raw
	closed   bool
}

type miniSASLConv struct {
	id          int32
	mechanism   string
	username    string
	password    string
	clientFirst string
	serverFirst string
	salt        []byte
	iterations  int
	authMessage string
}

// StartMiniMongo starts a new in-process MongoDB wire-protocol server listening on 127.0.0.1:0.
func StartMiniMongo() (*MiniMongoServer, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &MiniMongoServer{
		listener:    ln,
		addr:        ln.Addr().String(),
		setName:     "rs0",
		users:       make(map[string]string),
		dbs:         make(map[string]*miniDB),
		cursors:     make(map[int64]*miniCursor),
		nextCurID:   100,
		txSnapshots: make(map[string]map[string]*miniDB),
		faults:      make(map[string]*miniFault),
		changeSubs:  make(map[int64]*miniChangeSub),
	}
	s.wg.Add(1)
	go s.acceptLoop()
	return s, nil
}

// URI returns the standard mongodb:// connection string for this server.
func (s *MiniMongoServer) URI() string {
	return "mongodb://" + s.addr + "/testdb?directConnection=true"
}

// Addr returns the host:port address of the server.
func (s *MiniMongoServer) Addr() string {
	return s.addr
}

// AddUser registers a user credential for SCRAM-SHA-256, SCRAM-SHA-1, or PLAIN authentication
// and enables authentication enforcement.
func (s *MiniMongoServer) AddUser(username, password string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users[username] = password
	s.requireAuth = true
}

// InjectFault configures the server to return se for the next count invocations of cmdName.
func (s *MiniMongoServer) InjectFault(cmdName string, se *ServerError, count int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.faults[strings.ToLower(cmdName)] = &miniFault{err: se, remaining: count}
}

// Close shuts down the listener and active client connections.
func (s *MiniMongoServer) Close() error {
	if !s.closed.CompareAndSwap(false, true) {
		return nil
	}
	err := s.listener.Close()
	s.mu.Lock()
	for _, sub := range s.changeSubs {
		if !sub.closed {
			sub.closed = true
			close(sub.ch)
		}
	}
	s.mu.Unlock()
	s.wg.Wait()
	return err
}

func (s *MiniMongoServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go s.serveConn(conn)
	}
}

func (s *MiniMongoServer) serveConn(conn net.Conn) {
	defer s.wg.Done()
	defer func() { _ = conn.Close() }()

	authenticated := false
	convs := make(map[int32]*miniSASLConv)
	var nextConvID int32 = 1

	for !s.closed.Load() {
		hdr, pkt, err := ReadWireMessage(conn, DefaultMaxMessageSizeBytes)
		if err != nil {
			return
		}

		mergedRaw, err := pkt.AllSectionDocuments()
		if err != nil {
			return
		}
		var cmdDoc D
		if err := Unmarshal(mergedRaw, &cmdDoc); err != nil {
			return
		}

		replyDoc := s.handleCommand(cmdDoc, &authenticated, convs, &nextConvID)
		replyRaw, err := Marshal(replyDoc)
		if err != nil {
			return
		}
		respID := NextRequestID()
		if hdr.OpCode == OpQuery {
			wireOut, err := EncodeOpReply(respID, hdr.RequestID, Raw(replyRaw))
			if err != nil {
				return
			}
			if _, err := conn.Write(wireOut); err != nil {
				return
			}
			continue
		}

		replyPkt := &OpMsgPacket{
			Body:        Raw(replyRaw),
			HasChecksum: pkt.HasChecksum,
		}
		var wireOut []byte
		if hdr.OpCode == OpCompressed {
			wireOut, err = replyPkt.EncodeCompressed(respID, hdr.RequestID, CompressorZlib, -1)
		} else {
			wireOut, err = replyPkt.Encode(respID, hdr.RequestID)
		}
		if err != nil {
			return
		}
		if _, err := conn.Write(wireOut); err != nil {
			return
		}
	}
}

func (s *MiniMongoServer) handleCommand(cmd D, authenticated *bool, convs map[int32]*miniSASLConv, nextConvID *int32) D {
	if len(cmd) == 0 {
		return s.errReply(2, "BadValue", "empty command")
	}
	cmdName := cmd[0].Key
	cmdLower := strings.ToLower(cmdName)
	dbName := "test"
	if dbVal, ok := cmd.Lookup("$db"); ok {
		dbName = fmt.Sprint(dbVal)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// Check fault injection first
	if f, ok := s.faults[cmdLower]; ok && f.remaining > 0 {
		f.remaining--
		return s.serverErrorReply(f.err)
	}

	// Handle transactions snapshot on startTransaction
	if startTx, ok := cmd.Lookup("startTransaction"); ok && toBool(startTx) {
		txKey := extractTxKey(cmd)
		if txKey != "" {
			s.txSnapshots[txKey] = s.cloneAllDBsLocked()
		}
	}

	switch cmdLower {
	case "hello", "ismaster":
		return D{
			{Key: "ismaster", Value: true},
			{Key: "isWritablePrimary", Value: true},
			{Key: "minWireVersion", Value: int32(0)},
			{Key: "maxWireVersion", Value: int32(21)},
			{Key: "maxBsonObjectSize", Value: int32(DefaultMaxBSONObjectSize)},
			{Key: "maxMessageSizeBytes", Value: int32(DefaultMaxMessageSizeBytes)},
			{Key: "maxWriteBatchSize", Value: int32(DefaultMaxWriteBatchSize)},
			{Key: "logicalSessionTimeoutMinutes", Value: int32(30)},
			{Key: "setName", Value: s.setName},
			{Key: "hosts", Value: A{s.addr}},
			{Key: "primary", Value: s.addr},
			{Key: "me", Value: s.addr},
			{Key: "compression", Value: A{"zlib", "noop"}},
			{Key: "saslSupportedMechs", Value: A{"SCRAM-SHA-256", "SCRAM-SHA-1", "PLAIN"}},
			{Key: "operationTime", Value: Timestamp{T: uint32(time.Now().Unix()), I: 1}},
			{Key: "$clusterTime", Value: D{
				{Key: "clusterTime", Value: Timestamp{T: uint32(time.Now().Unix()), I: 1}},
			}},
			{Key: "ok", Value: float64(1)},
		}

	case "ping", "endsessions":
		return s.okReply(D{})

	case "saslstart":
		return s.handleSASLStartLocked(cmd, authenticated, convs, nextConvID)

	case "saslcontinue":
		return s.handleSASLContinueLocked(cmd, authenticated, convs)

	case "authenticate":
		*authenticated = true
		return s.okReply(D{})
	}

	if s.requireAuth && !*authenticated {
		return s.errReply(13, "Unauthorized", fmt.Sprintf("command %s requires authentication", cmdName))
	}

	switch cmdLower {
	case "committransaction":
		txKey := extractTxKey(cmd)
		delete(s.txSnapshots, txKey)
		return s.okReply(D{})

	case "aborttransaction":
		txKey := extractTxKey(cmd)
		if snap, ok := s.txSnapshots[txKey]; ok {
			s.dbs = snap
			delete(s.txSnapshots, txKey)
		}
		return s.okReply(D{})

	case "listdatabases":
		var dbs A
		var totalSize int64
		for name, mdb := range s.dbs {
			size := int64(len(mdb.colls) * 4096)
			totalSize += size
			dbs = append(dbs, D{
				{Key: "name", Value: name},
				{Key: "sizeOnDisk", Value: size},
				{Key: "empty", Value: len(mdb.colls) == 0},
			})
		}
		return s.okReply(D{
			{Key: "databases", Value: dbs},
			{Key: "totalSize", Value: totalSize},
		})

	case "dropdatabase":
		delete(s.dbs, dbName)
		return s.okReply(D{{Key: "dropped", Value: dbName}})

	case "create":
		collName := fmt.Sprint(cmd[0].Value)
		mdb := s.ensureDBLocked(dbName)
		if _, exists := mdb.colls[collName]; exists {
			return s.errReply(48, "NamespaceExists", "collection already exists")
		}
		mc := s.ensureCollLocked(dbName, collName)
		if v, ok := cmd.Lookup("validator"); ok {
			if vd, ok := toD(v); ok {
				mc.validator = vd
			}
		}
		return s.okReply(D{})

	case "collmod":
		collName := fmt.Sprint(cmd[0].Value)
		mc := s.ensureCollLocked(dbName, collName)
		if v, ok := cmd.Lookup("validator"); ok {
			if vd, ok := toD(v); ok {
				mc.validator = vd
			}
		}
		return s.okReply(D{})

	case "drop":
		collName := fmt.Sprint(cmd[0].Value)
		if mdb, ok := s.dbs[dbName]; ok {
			delete(mdb.colls, collName)
		}
		return s.okReply(D{{Key: "ns", Value: dbName + "." + collName}})

	case "listcollections":
		filterD, _ := toD( lookupOrNil(cmd, "filter") )
		mdb := s.ensureDBLocked(dbName)
		var batch A
		for name := range mdb.colls {
			entry := D{
				{Key: "name", Value: name},
				{Key: "type", Value: "collection"},
			}
			if matchFilterDoc(entry, filterD) {
				batch = append(batch, entry)
			}
		}
		return s.cursorReply(dbName+".$cmd.listCollections", 0, batch)

	case "createindexes":
		collName := fmt.Sprint(cmd[0].Value)
		mc := s.ensureCollLocked(dbName, collName)
		idxList := toSliceD(lookupOrNil(cmd, "indexes"))
		created := 0
		for _, idxDoc := range idxList {
			name, _ := idxDoc.Lookup("name")
			keyD, _ := toD(lookupOrNil(idxDoc, "key"))
			unique := toBool(lookupOrNil(idxDoc, "unique"))
			sparse := toBool(lookupOrNil(idxDoc, "sparse"))
			var expirePtr *int32
			if expVal, ok := idxDoc.Lookup("expireAfterSeconds"); ok {
				v := int32(toInt64(expVal))
				expirePtr = &v
			}
			partial, _ := toD(lookupOrNil(idxDoc, "partialFilterExpression"))
			nameStr := fmt.Sprint(name)
			exists := false
			for _, ex := range mc.indexes {
				if ex.Name == nameStr {
					exists = true
					break
				}
			}
			if !exists {
				var partialRaw Raw
				if len(partial) > 0 {
					if b, err := Marshal(partial); err == nil {
						partialRaw = Raw(b)
					}
				}
				mc.indexes = append(mc.indexes, IndexSpecification{
					Name:                    nameStr,
					Namespace:               dbName + "." + collName,
					Keys:                    keyD,
					Unique:                  unique,
					Sparse:                  sparse,
					ExpireAfterSeconds:      expirePtr,
					PartialFilterExpression: partialRaw,
				})
				created++
			}
		}
		return s.okReply(D{
			{Key: "numIndexesBefore", Value: int32(len(mc.indexes) - created)},
			{Key: "numIndexesAfter", Value: int32(len(mc.indexes))},
		})

	case "listindexes":
		collName := fmt.Sprint(cmd[0].Value)
		mdb, ok := s.dbs[dbName]
		if !ok || mdb.colls[collName] == nil {
			return s.errReply(26, "NamespaceNotFound", "ns not found")
		}
		mc := mdb.colls[collName]
		var batch A
		for _, idx := range mc.indexes {
			doc := D{
				{Key: "v", Value: int32(2)},
				{Key: "key", Value: idx.Keys},
				{Key: "name", Value: idx.Name},
				{Key: "ns", Value: dbName + "." + collName},
			}
			if idx.Unique {
				doc = append(doc, E{Key: "unique", Value: true})
			}
			if idx.Sparse {
				doc = append(doc, E{Key: "sparse", Value: true})
			}
			if idx.ExpireAfterSeconds != nil {
				doc = append(doc, E{Key: "expireAfterSeconds", Value: *idx.ExpireAfterSeconds})
			}
			if len(idx.PartialFilterExpression) > 0 {
				doc = append(doc, E{Key: "partialFilterExpression", Value: idx.PartialFilterExpression})
			}
			batch = append(batch, doc)
		}
		return s.cursorReply(dbName+"."+collName, 0, batch)

	case "dropindexes":
		collName := fmt.Sprint(cmd[0].Value)
		mc := s.ensureCollLocked(dbName, collName)
		target := fmt.Sprint(lookupOrNil(cmd, "index"))
		var kept []IndexSpecification
		for _, idx := range mc.indexes {
			if idx.Name == "_id_" || (target != "*" && idx.Name != target) {
				kept = append(kept, idx)
			}
		}
		mc.indexes = kept
		return s.okReply(D{})

	case "insert":
		return s.handleInsertLocked(dbName, cmd)

	case "find":
		return s.handleFindLocked(dbName, cmd)

	case "getmore":
		return s.handleGetMoreLocked(dbName, cmd)

	case "killcursors":
		curSlice := toSliceAny(lookupOrNil(cmd, "cursors"))
		var killed A
		for _, item := range curSlice {
			cid := toInt64(item)
			if cur, ok := s.cursors[cid]; ok {
				if cur.changeSub != nil && !cur.changeSub.closed {
					cur.changeSub.closed = true
					close(cur.changeSub.ch)
					delete(s.changeSubs, cur.changeSub.id)
				}
				delete(s.cursors, cid)
				killed = append(killed, cid)
			}
		}
		return s.okReply(D{{Key: "cursorsKilled", Value: killed}})

	case "update":
		return s.handleUpdateLocked(dbName, cmd)

	case "delete":
		return s.handleDeleteLocked(dbName, cmd)

	case "findandmodify":
		return s.handleFindAndModifyLocked(dbName, cmd)

	case "count":
		collName := fmt.Sprint(cmd[0].Value)
		mc := s.ensureCollLocked(dbName, collName)
		return s.okReply(D{{Key: "n", Value: int64(len(mc.docs))}})

	case "distinct":
		collName := fmt.Sprint(cmd[0].Value)
		key := fmt.Sprint(lookupOrNil(cmd, "key"))
		queryD, _ := toD(lookupOrNil(cmd, "query"))
		mc := s.ensureCollLocked(dbName, collName)
		var values A
		var seen []any
		for _, doc := range mc.docs {
			if !matchFilterDoc(doc, queryD) {
				continue
			}
			val, ok := lookupNestedPath(doc, key)
			if !ok {
				continue
			}
			if arr, isArr := toSliceIfArray(val); isArr {
				for _, item := range arr {
					if !containsBSONEqual(seen, item) {
						seen = append(seen, item)
						values = append(values, item)
					}
				}
			} else if !containsBSONEqual(seen, val) {
				seen = append(seen, val)
				values = append(values, val)
			}
		}
		return s.okReply(D{{Key: "values", Value: values}})

	case "aggregate":
		return s.handleAggregateLocked(dbName, cmd)

	case "explain":
		return s.handleExplainLocked(dbName, cmd)

	default:
		return s.okReply(D{})
	}
}

func (s *MiniMongoServer) handleExplainLocked(dbName string, cmd D) D {
	innerD, ok := toD(cmd[0].Value)
	if !ok || len(innerD) == 0 {
		return s.errReply(2, "BadValue", "explain requires a command document")
	}
	innerCmd := strings.ToLower(innerD[0].Key)
	collName := fmt.Sprint(innerD[0].Value)
	mc := s.ensureCollLocked(dbName, collName)
	ns := dbName + "." + collName

	var filterD D
	var hintVal any
	limit := 0
	skip := 0

	switch innerCmd {
	case "find":
		filterD, _ = toD(lookupOrNil(innerD, "filter"))
		hintVal = lookupOrNil(innerD, "hint")
		limit = int(toInt64(lookupOrNil(innerD, "limit")))
		skip = int(toInt64(lookupOrNil(innerD, "skip")))
	case "count":
		filterD, _ = toD(lookupOrNil(innerD, "query"))
		hintVal = lookupOrNil(innerD, "hint")
	case "distinct":
		filterD, _ = toD(lookupOrNil(innerD, "query"))
	case "aggregate":
		stages := toSliceD(lookupOrNil(innerD, "pipeline"))
		hintVal = lookupOrNil(innerD, "hint")
		if len(stages) > 0 && len(stages[0]) > 0 && stages[0][0].Key == "$match" {
			filterD, _ = toD(stages[0][0].Value)
		}
	default:
		return s.errReply(2, "BadValue", fmt.Sprintf("explain unsupported for command %q", innerCmd))
	}

	// Select index if hint or filter prefix matches _id or a secondary index on mc.
	selectedStage := "COLLSCAN"
	selectedIdxName := ""
	var selectedKeyPattern D

	filterFields := extractExplainFilterFields(filterD)

	if hintVal != nil {
		if hStr, isStr := hintVal.(string); isStr && hStr != "" {
			if hStr == "_id_" {
				selectedStage = "IXSCAN"
				selectedIdxName = "_id_"
				selectedKeyPattern = D{{Key: "_id", Value: int32(1)}}
			} else {
				for _, idx := range mc.indexes {
					if idx.Name == hStr {
						selectedStage = "IXSCAN"
						selectedIdxName = idx.Name
						selectedKeyPattern = cloneDocD(idx.Keys)
						break
					}
				}
			}
		} else if hDoc, isDoc := toD(hintVal); isDoc && len(hDoc) > 0 {
			for _, idx := range mc.indexes {
				if len(idx.Keys) == len(hDoc) && idx.Keys[0].Key == hDoc[0].Key {
					selectedStage = "IXSCAN"
					selectedIdxName = idx.Name
					selectedKeyPattern = cloneDocD(idx.Keys)
					break
				}
			}
		}
	}

	if selectedIdxName == "" && len(filterFields) > 0 {
		if filterFields["_id"] && len(filterD) == 1 {
			selectedStage = "IDHACK"
			selectedIdxName = "_id_"
			selectedKeyPattern = D{{Key: "_id", Value: int32(1)}}
		} else if filterFields["_id"] {
			selectedStage = "IXSCAN"
			selectedIdxName = "_id_"
			selectedKeyPattern = D{{Key: "_id", Value: int32(1)}}
		} else {
			bestPrefixLen := 0
			for _, idx := range mc.indexes {
				if len(idx.Keys) == 0 {
					continue
				}
				prefixLen := 0
				for _, k := range idx.Keys {
					if filterFields[k.Key] {
						prefixLen++
					} else {
						break
					}
				}
				if prefixLen > bestPrefixLen {
					bestPrefixLen = prefixLen
					selectedStage = "IXSCAN"
					selectedIdxName = idx.Name
					selectedKeyPattern = cloneDocD(idx.Keys)
				}
			}
		}
	}

	var matched int64
	for _, doc := range mc.docs {
		if matchFilterDoc(doc, filterD) {
			matched++
		}
	}
	nReturned := matched
	if skip > 0 {
		if int64(skip) >= nReturned {
			nReturned = 0
		} else {
			nReturned -= int64(skip)
		}
	}
	if limit > 0 && int64(limit) < nReturned {
		nReturned = int64(limit)
	}

	var totalKeysExamined, totalDocsExamined int64
	var winningPlan D
	if selectedStage == "COLLSCAN" {
		totalKeysExamined = 0
		totalDocsExamined = int64(len(mc.docs))
		winningPlan = D{
			{Key: "stage", Value: "COLLSCAN"},
			{Key: "filter", Value: filterD},
			{Key: "direction", Value: "forward"},
		}
	} else if selectedStage == "IDHACK" {
		totalKeysExamined = matched
		totalDocsExamined = matched
		winningPlan = D{
			{Key: "stage", Value: "IDHACK"},
			{Key: "indexName", Value: "_id_"},
			{Key: "keyPattern", Value: selectedKeyPattern},
		}
	} else {
		totalKeysExamined = matched
		totalDocsExamined = matched
		winningPlan = D{
			{Key: "stage", Value: "FETCH"},
			{Key: "inputStage", Value: D{
				{Key: "stage", Value: "IXSCAN"},
				{Key: "indexName", Value: selectedIdxName},
				{Key: "keyPattern", Value: selectedKeyPattern},
				{Key: "direction", Value: "forward"},
			}},
		}
	}

	return s.okReply(D{
		{Key: "queryPlanner", Value: D{
			{Key: "namespace", Value: ns},
			{Key: "indexFilterSet", Value: false},
			{Key: "parsedQuery", Value: filterD},
			{Key: "winningPlan", Value: winningPlan},
			{Key: "rejectedPlans", Value: A{}},
		}},
		{Key: "executionStats", Value: D{
			{Key: "executionSuccess", Value: true},
			{Key: "nReturned", Value: nReturned},
			{Key: "executionTimeMillis", Value: int64(0)},
			{Key: "totalKeysExamined", Value: totalKeysExamined},
			{Key: "totalDocsExamined", Value: totalDocsExamined},
		}},
	})
}

func extractExplainFilterFields(filterD D) map[string]bool {
	out := make(map[string]bool)
	for _, el := range filterD {
		if el.Key == "$and" {
			for _, sub := range toSliceD(el.Value) {
				for k := range extractExplainFilterFields(sub) {
					out[k] = true
				}
			}
			continue
		}
		if strings.HasPrefix(el.Key, "$") {
			continue
		}
		out[el.Key] = true
	}
	return out
}

func (s *MiniMongoServer) handleSASLStartLocked(cmd D, authenticated *bool, convs map[int32]*miniSASLConv, nextConvID *int32) D {
	mech := fmt.Sprint(lookupOrNil(cmd, "mechanism"))
	payVal := lookupOrNil(cmd, "payload")
	var payload []byte
	switch p := payVal.(type) {
	case Binary:
		payload = p.Data
	case []byte:
		payload = p
	case string:
		payload = []byte(p)
	}

	if mech == "PLAIN" {
		parts := bytes.Split(payload, []byte{0})
		if len(parts) == 3 {
			user := string(parts[1])
			pass := string(parts[2])
			if expected, ok := s.users[user]; ok && expected == pass {
				*authenticated = true
				return s.okReply(D{
					{Key: "conversationId", Value: int32(1)},
					{Key: "done", Value: true},
					{Key: "payload", Value: Binary{Subtype: SubtypeGeneric, Data: []byte{}}},
				})
			}
		}
		return s.errReply(18, "AuthenticationFailed", "PLAIN authentication failed")
	}

	// SCRAM-SHA-256 or SCRAM-SHA-1
	msgStr := string(payload)
	if !strings.HasPrefix(msgStr, "n,,") {
		return s.errReply(18, "AuthenticationFailed", "invalid SCRAM GS2 header")
	}
	clientFirstBare := msgStr[3:]
	var user, clientNonce string
	for _, part := range strings.Split(clientFirstBare, ",") {
		if strings.HasPrefix(part, "n=") {
			user = part[2:]
		} else if strings.HasPrefix(part, "r=") {
			clientNonce = part[2:]
		}
	}
	pass, ok := s.users[user]
	if !ok {
		return s.errReply(18, "AuthenticationFailed", "unknown user")
	}

	var srvNonceBytes [12]byte
	_, _ = rand.Read(srvNonceBytes[:])
	fullNonce := clientNonce + base64.StdEncoding.EncodeToString(srvNonceBytes[:])
	salt := []byte("rawgo-scram-salt")
	iterations := 4096
	serverFirst := fmt.Sprintf("r=%s,s=%s,i=%d", fullNonce, base64.StdEncoding.EncodeToString(salt), iterations)

	cid := *nextConvID
	*nextConvID++
	convs[cid] = &miniSASLConv{
		id:          cid,
		mechanism:   mech,
		username:    user,
		password:    pass,
		clientFirst: clientFirstBare,
		serverFirst: serverFirst,
		salt:        salt,
		iterations:  iterations,
	}

	return s.okReply(D{
		{Key: "conversationId", Value: cid},
		{Key: "done", Value: false},
		{Key: "payload", Value: Binary{Subtype: SubtypeGeneric, Data: []byte(serverFirst)}},
	})
}

func (s *MiniMongoServer) handleSASLContinueLocked(cmd D, authenticated *bool, convs map[int32]*miniSASLConv) D {
	cid := int32(toInt64(lookupOrNil(cmd, "conversationId")))
	conv, ok := convs[cid]
	if !ok {
		return s.errReply(18, "AuthenticationFailed", "unknown SASL conversationId")
	}
	payVal := lookupOrNil(cmd, "payload")
	var payload []byte
	switch p := payVal.(type) {
	case Binary:
		payload = p.Data
	case []byte:
		payload = p
	case string:
		payload = []byte(p)
	}

	if len(payload) == 0 {
		*authenticated = true
		return s.okReply(D{
			{Key: "conversationId", Value: cid},
			{Key: "done", Value: true},
			{Key: "payload", Value: Binary{Subtype: SubtypeGeneric, Data: []byte{}}},
		})
	}

	msg := string(payload)
	idxP := strings.LastIndex(msg, ",p=")
	if idxP < 0 {
		return s.errReply(18, "AuthenticationFailed", "missing proof in client-final-message")
	}
	withoutProof := msg[:idxP]
	proofB64 := msg[idxP+3:]
	clientProof, err := base64.StdEncoding.DecodeString(proofB64)
	if err != nil {
		return s.errReply(18, "AuthenticationFailed", "invalid base64 client proof")
	}

	var hashFn func() hash.Hash
	var digestFn func([]byte) []byte
	var secret string
	if conv.mechanism == "SCRAM-SHA-1" {
		hashFn = sha1.New
		digestFn = func(b []byte) []byte { sum := sha1.Sum(b); return sum[:] }
		secret = mongoSCRAMSHA1PasswordDigest(conv.username, conv.password)
	} else {
		hashFn = sha256.New
		digestFn = func(b []byte) []byte { sum := sha256.Sum256(b); return sum[:] }
		secret = conv.password
	}

	saltedPassword := pbkdf2Key([]byte(secret), conv.salt, conv.iterations, hashFn().Size(), hashFn)
	clientKey := computeHMAC(hashFn, saltedPassword, []byte("Client Key"))
	storedKey := digestFn(clientKey)
	authMessage := conv.clientFirst + "," + conv.serverFirst + "," + withoutProof
	clientSig := computeHMAC(hashFn, storedKey, []byte(authMessage))
	expectedProof := xorBytes(clientKey, clientSig)
	if !hmac.Equal(clientProof, expectedProof) {
		return s.errReply(18, "AuthenticationFailed", "SCRAM client proof mismatch")
	}

	serverKey := computeHMAC(hashFn, saltedPassword, []byte("Server Key"))
	serverSig := computeHMAC(hashFn, serverKey, []byte(authMessage))
	serverFinal := "v=" + base64.StdEncoding.EncodeToString(serverSig)
	*authenticated = true

	return s.okReply(D{
		{Key: "conversationId", Value: cid},
		{Key: "done", Value: true},
		{Key: "payload", Value: Binary{Subtype: SubtypeGeneric, Data: []byte(serverFinal)}},
	})
}

func (s *MiniMongoServer) handleInsertLocked(dbName string, cmd D) D {
	collName := fmt.Sprint(cmd[0].Value)
	mc := s.ensureCollLocked(dbName, collName)
	ordered := true
	if ordVal, ok := cmd.Lookup("ordered"); ok {
		ordered = toBool(ordVal)
	}
	docs := toSliceD(lookupOrNil(cmd, "documents"))
	var writeErrors A
	inserted := 0

	for i, doc := range docs {
		if _, hasID := doc.Lookup("_id"); !hasID {
			doc = append(D{{Key: "_id", Value: NewObjectID()}}, doc...)
		}
		if dupErr := mc.checkUniqueIndexes(doc, -1); dupErr != nil {
			writeErrors = append(writeErrors, D{
				{Key: "index", Value: int32(i)},
				{Key: "code", Value: int32(11000)},
				{Key: "codeName", Value: "DuplicateKey"},
				{Key: "errmsg", Value: dupErr.Error()},
			})
			if ordered {
				break
			}
			continue
		}
		cloned := cloneDocD(doc)
		mc.docs = append(mc.docs, cloned)
		inserted++
		s.publishChangeEventLocked(dbName, collName, "insert", cloned, nil)
	}

	reply := D{{Key: "n", Value: int32(inserted)}}
	if len(writeErrors) > 0 {
		reply = append(reply, E{Key: "writeErrors", Value: writeErrors})
	}
	return s.okReply(reply)
}

func (s *MiniMongoServer) handleFindLocked(dbName string, cmd D) D {
	collName := fmt.Sprint(cmd[0].Value)
	mc := s.ensureCollLocked(dbName, collName)
	filterD, _ := toD(lookupOrNil(cmd, "filter"))
	sortD, _ := toD(lookupOrNil(cmd, "sort"))
	projD, _ := toD(lookupOrNil(cmd, "projection"))
	skip := int(toInt64(lookupOrNil(cmd, "skip")))
	limit := int(toInt64(lookupOrNil(cmd, "limit")))
	batchSize := int(toInt64(lookupOrNil(cmd, "batchSize")))

	var matched []D
	for _, doc := range mc.docs {
		if matchFilterDoc(doc, filterD) {
			matched = append(matched, cloneDocD(doc))
		}
	}
	if len(sortD) > 0 {
		sortDocsD(matched, sortD)
	}
	if skip > 0 {
		if skip >= len(matched) {
			matched = nil
		} else {
			matched = matched[skip:]
		}
	}
	if limit > 0 && limit < len(matched) {
		matched = matched[:limit]
	}
	if len(projD) > 0 {
		for i := range matched {
			matched[i] = applyProjectionD(matched[i], projD)
		}
	}

	ns := dbName + "." + collName
	if batchSize > 0 && len(matched) > batchSize {
		first := matched[:batchSize]
		rest := matched[batchSize:]
		var restRaw []Raw
		for _, d := range rest {
			if raw, err := Marshal(d); err == nil {
				restRaw = append(restRaw, Raw(raw))
			}
		}
		cid := s.nextCurID
		s.nextCurID++
		s.cursors[cid] = &miniCursor{
			id:   cid,
			ns:   ns,
			docs: restRaw,
		}
		var batch A
		for _, d := range first {
			batch = append(batch, d)
		}
		return s.cursorReply(ns, cid, batch)
	}

	var batch A
	for _, d := range matched {
		batch = append(batch, d)
	}
	return s.cursorReply(ns, 0, batch)
}

func (s *MiniMongoServer) handleGetMoreLocked(dbName string, cmd D) D {
	cid := toInt64( cmd[0].Value )
	collName := fmt.Sprint(lookupOrNil(cmd, "collection"))
	batchSize := int(toInt64(lookupOrNil(cmd, "batchSize")))
	if batchSize <= 0 {
		batchSize = 100
	}

	cur, ok := s.cursors[cid]
	if !ok {
		return s.errReply(43, "CursorNotFound", "cursor id not found")
	}

	if cur.isChange && cur.changeSub != nil {
		var nextBatch A
		// Drain available change events up to batchSize (or wait up to 25ms)
		select {
		case ev, ok := <-cur.changeSub.ch:
			if !ok {
				delete(s.cursors, cid)
				return s.errReply(43, "CursorNotFound", "change stream closed")
			}
			var d D
			_ = Unmarshal(ev, &d)
			nextBatch = append(nextBatch, d)
		case <-time.After(15 * time.Millisecond):
		}
		for len(nextBatch) < batchSize {
			select {
			case ev, ok := <-cur.changeSub.ch:
				if !ok {
					break
				}
				var d D
				_ = Unmarshal(ev, &d)
				nextBatch = append(nextBatch, d)
			default:
				goto doneChangeDrain
			}
		}
	doneChangeDrain:
		return s.okReply(D{
			{Key: "cursor", Value: D{
				{Key: "id", Value: cid},
				{Key: "ns", Value: cur.ns},
				{Key: "nextBatch", Value: nextBatch},
			}},
		})
	}

	rem := cur.docs[cur.pos:]
	take := len(rem)
	if take > batchSize {
		take = batchSize
	}
	chunk := rem[:take]
	cur.pos += take
	var nextBatch A
	for _, r := range chunk {
		var d D
		_ = Unmarshal(r, &d)
		nextBatch = append(nextBatch, d)
	}
	retID := cid
	if cur.pos >= len(cur.docs) {
		delete(s.cursors, cid)
		retID = 0
	}
	ns := cur.ns
	if ns == "" {
		ns = dbName + "." + collName
	}
	return s.okReply(D{
		{Key: "cursor", Value: D{
			{Key: "id", Value: retID},
			{Key: "ns", Value: ns},
			{Key: "nextBatch", Value: nextBatch},
		}},
	})
}

func (s *MiniMongoServer) handleUpdateLocked(dbName string, cmd D) D {
	collName := fmt.Sprint(cmd[0].Value)
	mc := s.ensureCollLocked(dbName, collName)
	ordered := true
	if ordVal, ok := cmd.Lookup("ordered"); ok {
		ordered = toBool(ordVal)
	}
	updates := toSliceD(lookupOrNil(cmd, "updates"))

	var matchedCount, modifiedCount int32
	var upserted A
	var writeErrors A

	for uIdx, spec := range updates {
		q, _ := toD(lookupOrNil(spec, "q"))
		u, _ := toD(lookupOrNil(spec, "u"))
		upsert := toBool(lookupOrNil(spec, "upsert"))
		multi := toBool(lookupOrNil(spec, "multi"))
		arrFilters := toSliceD(lookupOrNil(spec, "arrayFilters"))

		matchedInSpec := 0
		for docIdx := range mc.docs {
			if !matchFilterDoc(mc.docs[docIdx], q) {
				continue
			}
			matchedInSpec++
			updatedDoc, changed, updatedFields, removedFields := applyUpdateSpec(mc.docs[docIdx], u, false, arrFilters)
			if dupErr := mc.checkUniqueIndexes(updatedDoc, docIdx); dupErr != nil {
				writeErrors = append(writeErrors, D{
					{Key: "index", Value: int32(uIdx)},
					{Key: "code", Value: int32(11000)},
					{Key: "codeName", Value: "DuplicateKey"},
					{Key: "errmsg", Value: dupErr.Error()},
				})
				matchedInSpec = -1
				break
			}
			matchedCount++
			if changed {
				mc.docs[docIdx] = updatedDoc
				modifiedCount++
				s.publishChangeEventLocked(dbName, collName, "update", updatedDoc, &miniChangeUpdate{
					UpdatedFields: updatedFields,
					RemovedFields: removedFields,
				})
			}
			if !multi {
				break
			}
		}

		if matchedInSpec == -1 && ordered {
			break
		}
		if matchedInSpec == 0 && upsert {
			baseDoc := seedUpsertBase(q)
			newDoc, _, _, _ := applyUpdateSpec(baseDoc, u, true, arrFilters)
			if _, hasID := newDoc.Lookup("_id"); !hasID {
				newDoc = append(D{{Key: "_id", Value: NewObjectID()}}, newDoc...)
			}
			if dupErr := mc.checkUniqueIndexes(newDoc, -1); dupErr != nil {
				writeErrors = append(writeErrors, D{
					{Key: "index", Value: int32(uIdx)},
					{Key: "code", Value: int32(11000)},
					{Key: "codeName", Value: "DuplicateKey"},
					{Key: "errmsg", Value: dupErr.Error()},
				})
				if ordered {
					break
				}
				continue
			}
			mc.docs = append(mc.docs, newDoc)
			matchedCount++
			idVal, _ := newDoc.Lookup("_id")
			upserted = append(upserted, D{
				{Key: "index", Value: int32(uIdx)},
				{Key: "_id", Value: idVal},
			})
			s.publishChangeEventLocked(dbName, collName, "insert", newDoc, nil)
		}
	}

	reply := D{
		{Key: "n", Value: matchedCount},
		{Key: "nModified", Value: modifiedCount},
	}
	if len(upserted) > 0 {
		reply = append(reply, E{Key: "upserted", Value: upserted})
	}
	if len(writeErrors) > 0 {
		reply = append(reply, E{Key: "writeErrors", Value: writeErrors})
	}
	return s.okReply(reply)
}

func (s *MiniMongoServer) handleDeleteLocked(dbName string, cmd D) D {
	collName := fmt.Sprint(cmd[0].Value)
	mc := s.ensureCollLocked(dbName, collName)
	deletes := toSliceD(lookupOrNil(cmd, "deletes"))
	var deleted int32

	for _, spec := range deletes {
		q, _ := toD(lookupOrNil(spec, "q"))
		limit := int(toInt64(lookupOrNil(spec, "limit")))
		var kept []D
		removedThis := 0
		for _, doc := range mc.docs {
			if (limit == 0 || removedThis < limit) && matchFilterDoc(doc, q) {
				removedThis++
				deleted++
				s.publishChangeEventLocked(dbName, collName, "delete", doc, nil)
				continue
			}
			kept = append(kept, doc)
		}
		mc.docs = kept
	}
	return s.okReply(D{{Key: "n", Value: deleted}})
}

func (s *MiniMongoServer) handleFindAndModifyLocked(dbName string, cmd D) D {
	collName := fmt.Sprint(cmd[0].Value)
	mc := s.ensureCollLocked(dbName, collName)
	queryD, _ := toD(lookupOrNil(cmd, "query"))
	sortD, _ := toD(lookupOrNil(cmd, "sort"))
	updateD, _ := toD(lookupOrNil(cmd, "update"))
	remove := toBool(lookupOrNil(cmd, "remove"))
	returnNew := toBool(lookupOrNil(cmd, "new"))
	upsert := toBool(lookupOrNil(cmd, "upsert"))
	fieldsD, _ := toD(lookupOrNil(cmd, "fields"))
	arrFilters := toSliceD(lookupOrNil(cmd, "arrayFilters"))

	type candidate struct {
		idx int
		doc D
	}
	var cands []candidate
	for i, doc := range mc.docs {
		if matchFilterDoc(doc, queryD) {
			cands = append(cands, candidate{idx: i, doc: doc})
		}
	}
	if len(cands) > 1 && len(sortD) > 0 {
		slices.SortFunc(cands, func(a, b candidate) int {
			return compareDocsBySort(a.doc, b.doc, sortD)
		})
	}

	if len(cands) == 0 {
		if !upsert || remove {
			return s.okReply(D{{Key: "value", Value: Null{}}})
		}
		baseDoc := seedUpsertBase(queryD)
		newDoc, _, _, _ := applyUpdateSpec(baseDoc, updateD, true, arrFilters)
		if _, hasID := newDoc.Lookup("_id"); !hasID {
			newDoc = append(D{{Key: "_id", Value: NewObjectID()}}, newDoc...)
		}
		if dupErr := mc.checkUniqueIndexes(newDoc, -1); dupErr != nil {
			return s.errReply(11000, "DuplicateKey", dupErr.Error())
		}
		mc.docs = append(mc.docs, newDoc)
		s.publishChangeEventLocked(dbName, collName, "insert", newDoc, nil)
		if returnNew {
			out := cloneDocD(newDoc)
			if len(fieldsD) > 0 {
				out = applyProjectionD(out, fieldsD)
			}
			return s.okReply(D{{Key: "value", Value: out}})
		}
		return s.okReply(D{{Key: "value", Value: Null{}}})
	}

	targetIdx := cands[0].idx
	beforeDoc := cloneDocD(mc.docs[targetIdx])
	if remove {
		mc.docs = append(mc.docs[:targetIdx], mc.docs[targetIdx+1:]...)
		s.publishChangeEventLocked(dbName, collName, "delete", beforeDoc, nil)
		if len(fieldsD) > 0 {
			beforeDoc = applyProjectionD(beforeDoc, fieldsD)
		}
		return s.okReply(D{{Key: "value", Value: beforeDoc}})
	}

	afterDoc, _, updatedFields, removedFields := applyUpdateSpec(beforeDoc, updateD, false, arrFilters)
	if dupErr := mc.checkUniqueIndexes(afterDoc, targetIdx); dupErr != nil {
		return s.errReply(11000, "DuplicateKey", dupErr.Error())
	}
	mc.docs[targetIdx] = afterDoc
	s.publishChangeEventLocked(dbName, collName, "update", afterDoc, &miniChangeUpdate{
		UpdatedFields: updatedFields,
		RemovedFields: removedFields,
	})
	retDoc := beforeDoc
	if returnNew {
		retDoc = cloneDocD(afterDoc)
	}
	if len(fieldsD) > 0 {
		retDoc = applyProjectionD(retDoc, fieldsD)
	}
	return s.okReply(D{{Key: "value", Value: retDoc}})
}

func (s *MiniMongoServer) handleAggregateLocked(dbName string, cmd D) D {
	collName := fmt.Sprint(cmd[0].Value)
	stages := toSliceD(lookupOrNil(cmd, "pipeline"))

	// Check if pipeline starts with $changeStream
	if len(stages) > 0 && len(stages[0]) > 0 && stages[0][0].Key == "$changeStream" {
		cid := s.nextCurID
		s.nextCurID++
		sub := &miniChangeSub{
			id:       cid,
			dbName:   dbName,
			collName: collName,
			pipeline: stages[1:],
			ch:       make(chan Raw, 128),
		}
		s.changeSubs[cid] = sub
		ns := dbName + "." + collName
		s.cursors[cid] = &miniCursor{
			id:        cid,
			ns:        ns,
			isChange:  true,
			changeSub: sub,
		}
		return s.cursorReply(ns, cid, A{})
	}

	mc := s.ensureCollLocked(dbName, collName)
	docs := make([]D, len(mc.docs))
	for i, d := range mc.docs {
		docs[i] = cloneDocD(d)
	}

	docs = s.evaluatePipelineLocked(dbName, docs, stages)
	var batch A
	for _, d := range docs {
		batch = append(batch, d)
	}
	return s.cursorReply(dbName+"."+collName, 0, batch)
}

func (s *MiniMongoServer) evaluatePipelineLocked(dbName string, docs []D, stages []D) []D {
	cur := docs
	for _, st := range stages {
		if len(st) == 0 {
			continue
		}
		op := st[0].Key
		spec := st[0].Value

		switch op {
		case "$match":
			fD, _ := toD(spec)
			var next []D
			for _, d := range cur {
				if matchFilterDoc(d, fD) {
					next = append(next, d)
				}
			}
			cur = next

		case "$sort":
			sD, _ := toD(spec)
			sortDocsD(cur, sD)

		case "$skip":
			n := int(toInt64(spec))
			if n >= len(cur) {
				cur = nil
			} else if n > 0 {
				cur = cur[n:]
			}

		case "$limit":
			n := int(toInt64(spec))
			if n >= 0 && n < len(cur) {
				cur = cur[:n]
			}

		case "$count":
			field := fmt.Sprint(spec)
			if len(cur) == 0 {
				cur = nil
			} else {
				cur = []D{{{Key: field, Value: int32(len(cur))}}}
			}

		case "$addFields", "$set":
			specD, _ := toD(spec)
			for i := range cur {
				for _, el := range specD {
					cur[i].Set(el.Key, evalAggExpr(cur[i], el.Value))
				}
			}

		case "$unset":
			var fields []string
			switch v := spec.(type) {
			case string:
				fields = []string{v}
			default:
				for _, item := range toSliceAny(v) {
					fields = append(fields, fmt.Sprint(item))
				}
			}
			for i := range cur {
				for _, f := range fields {
					deleteNestedPath(&cur[i], f)
				}
			}

		case "$project":
			projD, _ := toD(spec)
			for i := range cur {
				cur[i] = evalProjectStage(cur[i], projD)
			}

		case "$unwind":
			var path string
			preserveNull := false
			includeIdx := ""
			if sStr, ok := spec.(string); ok {
				path = strings.TrimPrefix(sStr, "$")
			} else if specD, ok := toD(spec); ok {
				path = strings.TrimPrefix(fmt.Sprint(lookupOrNil(specD, "path")), "$")
				preserveNull = toBool(lookupOrNil(specD, "preserveNullAndEmptyArrays"))
				if idxVal, ok := specD.Lookup("includeArrayIndex"); ok {
					includeIdx = fmt.Sprint(idxVal)
				}
			}
			var next []D
			for _, d := range cur {
				val, exists := lookupNestedPath(d, path)
				if !exists || val == nil || isNullValue(val) {
					if preserveNull {
						cp := cloneDocD(d)
						deleteNestedPath(&cp, path)
						if includeIdx != "" {
							cp.Set(includeIdx, Null{})
						}
						next = append(next, cp)
					}
					continue
				}
				if arr, isArr := toSliceIfArray(val); isArr {
					if len(arr) == 0 {
						if preserveNull {
							cp := cloneDocD(d)
							deleteNestedPath(&cp, path)
							if includeIdx != "" {
								cp.Set(includeIdx, Null{})
							}
							next = append(next, cp)
						}
						continue
					}
					for idx, elem := range arr {
						cp := cloneDocD(d)
						setNestedPath(&cp, path, elem)
						if includeIdx != "" {
							cp.Set(includeIdx, int64(idx))
						}
						next = append(next, cp)
					}
				} else {
					cp := cloneDocD(d)
					if includeIdx != "" {
						cp.Set(includeIdx, int64(0))
					}
					next = append(next, cp)
				}
			}
			cur = next

		case "$lookup":
			lkD, _ := toD(spec)
			fromColl := fmt.Sprint(lookupOrNil(lkD, "from"))
			localField := fmt.Sprint(lookupOrNil(lkD, "localField"))
			foreignField := fmt.Sprint(lookupOrNil(lkD, "foreignField"))
			asField := fmt.Sprint(lookupOrNil(lkD, "as"))
			subPipe := toSliceD(lookupOrNil(lkD, "pipeline"))
			foreignMC := s.ensureCollLocked(dbName, fromColl)

			for i := range cur {
				var joined A
				if localField != "" && localField != "<nil>" {
					lVal, lExists := lookupNestedPath(cur[i], localField)
					for _, fDoc := range foreignMC.docs {
						fVal, fExists := lookupNestedPath(fDoc, foreignField)
						if lExists && fExists && matchLookupValues(lVal, fVal) {
							joined = append(joined, cloneDocD(fDoc))
						}
					}
				} else {
					for _, fDoc := range foreignMC.docs {
						joined = append(joined, cloneDocD(fDoc))
					}
				}
				if len(subPipe) > 0 {
					var subDocs []D
					for _, jd := range joined {
						if d, ok := toD(jd); ok {
							subDocs = append(subDocs, d)
						}
					}
					subDocs = s.evaluatePipelineLocked(dbName, subDocs, subPipe)
					joined = make(A, len(subDocs))
					for k, sd := range subDocs {
						joined[k] = sd
					}
				}
				cur[i].Set(asField, joined)
			}

		case "$group":
			grpD, _ := toD(spec)
			cur = evalGroupStage(cur, grpD)

		case "$facet":
			facetD, _ := toD(spec)
			outDoc := D{}
			for _, el := range facetD {
				subStages := toSliceD(el.Value)
				baseCopy := make([]D, len(cur))
				for i, d := range cur {
					baseCopy[i] = cloneDocD(d)
				}
				subOut := s.evaluatePipelineLocked(dbName, baseCopy, subStages)
				arr := make(A, len(subOut))
				for i, sd := range subOut {
					arr[i] = sd
				}
				outDoc = append(outDoc, E{Key: el.Key, Value: arr})
			}
			cur = []D{outDoc}

		case "$replaceRoot", "$replaceWith":
			for i := range cur {
				expr := spec
				if d, ok := toD(spec); ok {
					if nr, ok := d.Lookup("newRoot"); ok {
						expr = nr
					}
				}
				val := evalAggExpr(cur[i], expr)
				if newD, ok := toD(val); ok {
					cur[i] = newD
				}
			}

		case "$unionWith":
			var targetColl string
			var subPipe []D
			if sStr, ok := spec.(string); ok {
				targetColl = sStr
			} else if uD, ok := toD(spec); ok {
				targetColl = fmt.Sprint(lookupOrNil(uD, "coll"))
				subPipe = toSliceD(lookupOrNil(uD, "pipeline"))
			}
			otherMC := s.ensureCollLocked(dbName, targetColl)
			otherDocs := make([]D, len(otherMC.docs))
			for i, d := range otherMC.docs {
				otherDocs[i] = cloneDocD(d)
			}
			if len(subPipe) > 0 {
				otherDocs = s.evaluatePipelineLocked(dbName, otherDocs, subPipe)
			}
			cur = append(cur, otherDocs...)

		case "$out":
			targetColl := fmt.Sprint(spec)
			outMC := s.ensureCollLocked(dbName, targetColl)
			outMC.docs = make([]D, len(cur))
			for i, d := range cur {
				outMC.docs[i] = cloneDocD(d)
			}
			cur = nil
		}
	}
	return cur
}

func evalProjectStage(doc D, proj D) D {
	hasInclusion := false
	includeID := true
	for _, el := range proj {
		if el.Key == "_id" {
			if b, ok := el.Value.(bool); ok && !b {
				includeID = false
			} else if toInt64(el.Value) == 0 {
				includeID = false
			}
			continue
		}
		if b, ok := el.Value.(bool); ok && b {
			hasInclusion = true
		} else if toInt64(el.Value) == 1 {
			hasInclusion = true
		} else if _, isStr := el.Value.(string); isStr {
			hasInclusion = true
		} else if _, isDoc := toD(el.Value); isDoc {
			hasInclusion = true
		}
	}

	if !hasInclusion {
		out := cloneDocD(doc)
		if !includeID {
			out.Delete("_id")
		}
		for _, el := range proj {
			if el.Key != "_id" {
				deleteNestedPath(&out, el.Key)
			}
		}
		return out
	}

	var out D
	if includeID {
		if idVal, ok := doc.Lookup("_id"); ok {
			out = append(out, E{Key: "_id", Value: idVal})
		}
	}
	for _, el := range proj {
		if el.Key == "_id" {
			continue
		}
		if b, ok := el.Value.(bool); ok && b {
			if v, ok := lookupNestedPath(doc, el.Key); ok {
				out.Set(el.Key, v)
			}
		} else if i := toInt64(el.Value); i == 1 {
			if v, ok := lookupNestedPath(doc, el.Key); ok {
				out.Set(el.Key, v)
			}
		} else {
			out.Set(el.Key, evalAggExpr(doc, el.Value))
		}
	}
	return out
}

func evalGroupStage(docs []D, grpD D) []D {
	idExpr := lookupOrNil(grpD, "_id")
	type bucket struct {
		id   any
		docs []D
	}
	var order []string
	buckets := make(map[string]*bucket)

	for _, doc := range docs {
		idVal := evalAggExpr(doc, idExpr)
		k := fmt.Sprintf("%T:%v", idVal, idVal)
		b, ok := buckets[k]
		if !ok {
			b = &bucket{id: idVal}
			buckets[k] = b
			order = append(order, k)
		}
		b.docs = append(b.docs, doc)
	}

	var out []D
	for _, k := range order {
		b := buckets[k]
		row := D{{Key: "_id", Value: b.id}}
		for _, el := range grpD {
			if el.Key == "_id" {
				continue
			}
			accD, ok := toD(el.Value)
			if !ok || len(accD) == 0 {
				continue
			}
			accOp := accD[0].Key
			accArg := accD[0].Value
			switch accOp {
			case "$sum":
				var sumFloat float64
				isFloat := false
				var sumInt int64
				for _, d := range b.docs {
					v := evalAggExpr(d, accArg)
					if f, ok := v.(float64); ok {
						isFloat = true
						sumFloat += f
					} else {
						n := toInt64(v)
						sumInt += n
						sumFloat += float64(n)
					}
				}
				if isFloat {
					row = append(row, E{Key: el.Key, Value: sumFloat})
				} else {
					row = append(row, E{Key: el.Key, Value: sumInt})
				}
			case "$count":
				row = append(row, E{Key: el.Key, Value: int64(len(b.docs))})
			case "$avg":
				if len(b.docs) == 0 {
					row = append(row, E{Key: el.Key, Value: Null{}})
				} else {
					var sum float64
					for _, d := range b.docs {
						sum += toFloat64(evalAggExpr(d, accArg))
					}
					row = append(row, E{Key: el.Key, Value: sum / float64(len(b.docs))})
				}
			case "$min":
				var minVal any
				for i, d := range b.docs {
					v := evalAggExpr(d, accArg)
					if i == 0 || compareBSONValues(v, minVal) < 0 {
						minVal = v
					}
				}
				row = append(row, E{Key: el.Key, Value: minVal})
			case "$max":
				var maxVal any
				for i, d := range b.docs {
					v := evalAggExpr(d, accArg)
					if i == 0 || compareBSONValues(v, maxVal) > 0 {
						maxVal = v
					}
				}
				row = append(row, E{Key: el.Key, Value: maxVal})
			case "$first":
				if len(b.docs) > 0 {
					row = append(row, E{Key: el.Key, Value: evalAggExpr(b.docs[0], accArg)})
				}
			case "$last":
				if len(b.docs) > 0 {
					row = append(row, E{Key: el.Key, Value: evalAggExpr(b.docs[len(b.docs)-1], accArg)})
				}
			case "$push":
				var arr A
				for _, d := range b.docs {
					arr = append(arr, evalAggExpr(d, accArg))
				}
				row = append(row, E{Key: el.Key, Value: arr})
			case "$addToSet":
				var arr A
				var seen []any
				for _, d := range b.docs {
					v := evalAggExpr(d, accArg)
					if !containsBSONEqual(seen, v) {
						seen = append(seen, v)
						arr = append(arr, v)
					}
				}
				row = append(row, E{Key: el.Key, Value: arr})
			}
		}
		out = append(out, row)
	}
	return out
}

func evalAggExpr(doc D, expr any) any {
	if expr == nil {
		return Null{}
	}
	if s, ok := expr.(string); ok {
		if strings.HasPrefix(s, "$") {
			if v, ok := lookupNestedPath(doc, strings.TrimPrefix(s, "$")); ok {
				return v
			}
			return Null{}
		}
		return s
	}
	if d, ok := toD(expr); ok {
		if len(d) == 1 && strings.HasPrefix(d[0].Key, "$") {
			op := d[0].Key
			arg := d[0].Value
			switch op {
			case "$concat":
				var sb strings.Builder
				for _, item := range toSliceAny(arg) {
					sb.WriteString(fmt.Sprint(evalAggExpr(doc, item)))
				}
				return sb.String()
			case "$toLower":
				return strings.ToLower(fmt.Sprint(evalAggExpr(doc, arg)))
			case "$toUpper":
				return strings.ToUpper(fmt.Sprint(evalAggExpr(doc, arg)))
			case "$ifNull":
				items := toSliceAny(arg)
				if len(items) >= 2 {
					v := evalAggExpr(doc, items[0])
					if v == nil || isNullValue(v) {
						return evalAggExpr(doc, items[1])
					}
					return v
				}
			case "$size":
				v := evalAggExpr(doc, arg)
				if arr, ok := toSliceIfArray(v); ok {
					return int32(len(arr))
				}
				return int32(0)
			case "$add":
				var sum float64
				for _, item := range toSliceAny(arg) {
					sum += toFloat64(evalAggExpr(doc, item))
				}
				return sum
			case "$subtract":
				items := toSliceAny(arg)
				if len(items) == 2 {
					return toFloat64(evalAggExpr(doc, items[0])) - toFloat64(evalAggExpr(doc, items[1]))
				}
			case "$multiply":
				prod := 1.0
				for _, item := range toSliceAny(arg) {
					prod *= toFloat64(evalAggExpr(doc, item))
				}
				return prod
			case "$divide":
				items := toSliceAny(arg)
				if len(items) == 2 {
					denom := toFloat64(evalAggExpr(doc, items[1]))
					if denom != 0 {
						return toFloat64(evalAggExpr(doc, items[0])) / denom
					}
				}
			}
		}
		out := make(D, 0, len(d))
		for _, el := range d {
			out = append(out, E{Key: el.Key, Value: evalAggExpr(doc, el.Value)})
		}
		return out
	}
	return expr
}

func (s *MiniMongoServer) publishChangeEventLocked(dbName, collName, opType string, doc D, upd *miniChangeUpdate) {
	if len(s.changeSubs) == 0 {
		return
	}
	s.nextChange++
	tokenDoc := D{{Key: "_data", Value: fmt.Sprintf("82%016x", s.nextChange)}}
	idVal, _ := doc.Lookup("_id")
	evtDoc := D{
		{Key: "_id", Value: tokenDoc},
		{Key: "operationType", Value: opType},
		{Key: "ns", Value: D{
			{Key: "db", Value: dbName},
			{Key: "coll", Value: collName},
		}},
		{Key: "documentKey", Value: D{{Key: "_id", Value: idVal}}},
		{Key: "clusterTime", Value: Timestamp{T: uint32(time.Now().Unix()), I: uint32(s.nextChange)}},
	}
	if opType != "delete" {
		evtDoc = append(evtDoc, E{Key: "fullDocument", Value: cloneDocD(doc)})
	}
	if upd != nil {
		evtDoc = append(evtDoc, E{Key: "updateDescription", Value: D{
			{Key: "updatedFields", Value: upd.UpdatedFields},
			{Key: "removedFields", Value: upd.RemovedFields},
		}})
	}
	raw, err := Marshal(evtDoc)
	if err != nil {
		return
	}
	for _, sub := range s.changeSubs {
		if sub.closed {
			continue
		}
		if sub.dbName != "" && sub.dbName != dbName {
			continue
		}
		if sub.collName != "" && sub.collName != "1" && sub.collName != collName {
			continue
		}
		select {
		case sub.ch <- Raw(raw).Clone():
		default:
		}
	}
}

func (mc *miniColl) checkUniqueIndexes(candidate D, selfIdx int) error {
	for _, idx := range mc.indexes {
		if !idx.Unique && idx.Name != "_id_" {
			continue
		}
		var candVals []any
		allNull := true
		for _, kEl := range idx.Keys {
			v, exists := lookupNestedPath(candidate, kEl.Key)
			if exists && !isNullValue(v) {
				allNull = false
			}
			candVals = append(candVals, v)
		}
		if idx.Sparse && allNull {
			continue
		}
		for i, existing := range mc.docs {
			if i == selfIdx {
				continue
			}
			same := true
			for kIdx, kEl := range idx.Keys {
				ev, _ := lookupNestedPath(existing, kEl.Key)
				if !bsonValuesEqual(candVals[kIdx], ev) {
					same = false
					break
				}
			}
			if same {
				return fmt.Errorf("E11000 duplicate key error collection: %s index: %s", idx.Namespace, idx.Name)
			}
		}
	}
	return nil
}

func matchFilterDoc(doc D, filter D) bool {
	if len(filter) == 0 {
		return true
	}
	for _, el := range filter {
		switch el.Key {
		case "$and":
			for _, sub := range toSliceD(el.Value) {
				if !matchFilterDoc(doc, sub) {
					return false
				}
			}
		case "$or":
			subs := toSliceD(el.Value)
			matchedAny := false
			for _, sub := range subs {
				if matchFilterDoc(doc, sub) {
					matchedAny = true
					break
				}
			}
			if !matchedAny {
				return false
			}
		case "$nor":
			for _, sub := range toSliceD(el.Value) {
				if matchFilterDoc(doc, sub) {
					return false
				}
			}
		default:
			if !matchFieldCondition(doc, el.Key, el.Value) {
				return false
			}
		}
	}
	return true
}

func matchFieldCondition(doc D, field string, cond any) bool {
	val, exists := lookupNestedPath(doc, field)

	if condD, ok := toD(cond); ok && isOperatorDoc(condD) {
		for _, opEl := range condD {
			if !evalOperatorOnValue(val, exists, opEl.Key, opEl.Value) {
				return false
			}
		}
		return true
	}

	if rx, ok := cond.(Regex); ok {
		return matchRegexValue(val, rx.Pattern, rx.Options)
	}

	if isNullValue(cond) {
		return !exists || isNullValue(val)
	}

	if !exists {
		return false
	}

	// If doc value is an array and cond is scalar, MongoDB matches if any array element equals cond.
	if arr, isArr := toSliceIfArray(val); isArr {
		if _, condIsArr := toSliceIfArray(cond); !condIsArr {
			for _, elem := range arr {
				if bsonValuesEqual(elem, cond) {
					return true
				}
			}
		}
	}

	return bsonValuesEqual(val, cond)
}

func isOperatorDoc(d D) bool {
	if len(d) == 0 {
		return false
	}
	for _, el := range d {
		if !strings.HasPrefix(el.Key, "$") {
			return false
		}
	}
	return true
}

func evalOperatorOnValue(val any, exists bool, op string, arg any) bool {
	switch op {
	case "$eq":
		if isNullValue(arg) {
			return !exists || isNullValue(val)
		}
		if !exists {
			return false
		}
		if arr, isArr := toSliceIfArray(val); isArr {
			for _, item := range arr {
				if bsonValuesEqual(item, arg) {
					return true
				}
			}
		}
		return bsonValuesEqual(val, arg)

	case "$ne":
		return !evalOperatorOnValue(val, exists, "$eq", arg)

	case "$gt":
		return exists && !isNullValue(val) && compareBSONValues(val, arg) > 0

	case "$gte":
		return exists && !isNullValue(val) && compareBSONValues(val, arg) >= 0

	case "$lt":
		return exists && !isNullValue(val) && compareBSONValues(val, arg) < 0

	case "$lte":
		return exists && !isNullValue(val) && compareBSONValues(val, arg) <= 0

	case "$in":
		list := toSliceAny(arg)
		if !exists {
			for _, item := range list {
				if isNullValue(item) {
					return true
				}
			}
			return false
		}
		if arr, isArr := toSliceIfArray(val); isArr {
			for _, el := range arr {
				for _, item := range list {
					if bsonValuesEqual(el, item) {
						return true
					}
				}
			}
		}
		for _, item := range list {
			if (isNullValue(item) && isNullValue(val)) || bsonValuesEqual(val, item) {
				return true
			}
		}
		return false

	case "$nin":
		return !evalOperatorOnValue(val, exists, "$in", arg)

	case "$exists":
		want := toBool(arg)
		return exists == want

	case "$not":
		if subD, ok := toD(arg); ok {
			for _, el := range subD {
				if evalOperatorOnValue(val, exists, el.Key, el.Value) {
					return false
				}
			}
			return true
		}
		return false

	case "$regex":
		return matchRegexValue(val, fmt.Sprint(arg), "")

	case "$options":
		return true

	case "$all":
		arr, isArr := toSliceIfArray(val)
		if !isArr {
			return false
		}
		for _, req := range toSliceAny(arg) {
			found := false
			for _, el := range arr {
				if bsonValuesEqual(el, req) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		return true

	case "$size":
		arr, isArr := toSliceIfArray(val)
		if !isArr {
			return false
		}
		return int64(len(arr)) == toInt64(arg)

	case "$elemMatch":
		arr, isArr := toSliceIfArray(val)
		if !isArr {
			return false
		}
		subD, _ := toD(arg)
		for _, el := range arr {
			if elD, ok := toD(el); ok {
				if matchFilterDoc(elD, subD) {
					return true
				}
			} else if isOperatorDoc(subD) {
				okAll := true
				for _, opEl := range subD {
					if !evalOperatorOnValue(el, true, opEl.Key, opEl.Value) {
						okAll = false
						break
					}
				}
				if okAll {
					return true
				}
			}
		}
		return false

	case "$mod":
		items := toSliceAny(arg)
		if len(items) == 2 && exists {
			div := toInt64(items[0])
			rem := toInt64(items[1])
			if div != 0 {
				return toInt64(val)%div == rem
			}
		}
		return false
	}
	return true
}

func matchRegexValue(val any, pattern, options string) bool {
	if arr, isArr := toSliceIfArray(val); isArr {
		for _, item := range arr {
			if matchRegexValue(item, pattern, options) {
				return true
			}
		}
		return false
	}
	s, ok := val.(string)
	if !ok {
		return false
	}
	prefix := ""
	if strings.Contains(options, "i") {
		prefix += "(?i)"
	}
	re, err := regexp.Compile(prefix + pattern)
	if err != nil {
		return false
	}
	return re.MatchString(s)
}

func applyUpdateSpec(doc D, update D, isInsert bool, _ []D) (D, bool, D, []string) {
	out := cloneDocD(doc)
	if len(update) == 0 {
		return out, false, nil, nil
	}
	// Replacement document (no $-prefixed keys)
	if !strings.HasPrefix(update[0].Key, "$") {
		newDoc := cloneDocD(update)
		if idVal, hasID := out.Lookup("_id"); hasID {
			if _, newHasID := newDoc.Lookup("_id"); !newHasID {
				newDoc = append(D{{Key: "_id", Value: idVal}}, newDoc...)
			}
		}
		return newDoc, true, newDoc, nil
	}

	changed := false
	var updatedFields D
	var removedFields []string

	for _, opEl := range update {
		specD, _ := toD(opEl.Value)
		switch opEl.Key {
		case "$set":
			for _, fEl := range specD {
				setNestedPath(&out, fEl.Key, fEl.Value)
				updatedFields.Set(fEl.Key, fEl.Value)
				changed = true
			}
		case "$setOnInsert":
			if isInsert {
				for _, fEl := range specD {
					setNestedPath(&out, fEl.Key, fEl.Value)
					updatedFields.Set(fEl.Key, fEl.Value)
					changed = true
				}
			}
		case "$unset":
			for _, fEl := range specD {
				if deleteNestedPath(&out, fEl.Key) {
					removedFields = append(removedFields, fEl.Key)
					changed = true
				}
			}
		case "$inc":
			for _, fEl := range specD {
				curVal, _ := lookupNestedPath(out, fEl.Key)
				newVal := addBSONNumbers(curVal, fEl.Value)
				setNestedPath(&out, fEl.Key, newVal)
				updatedFields.Set(fEl.Key, newVal)
				changed = true
			}
		case "$mul":
			for _, fEl := range specD {
				curVal, _ := lookupNestedPath(out, fEl.Key)
				newVal := toFloat64(curVal) * toFloat64(fEl.Value)
				setNestedPath(&out, fEl.Key, newVal)
				updatedFields.Set(fEl.Key, newVal)
				changed = true
			}
		case "$min":
			for _, fEl := range specD {
				curVal, exists := lookupNestedPath(out, fEl.Key)
				if !exists || compareBSONValues(fEl.Value, curVal) < 0 {
					setNestedPath(&out, fEl.Key, fEl.Value)
					updatedFields.Set(fEl.Key, fEl.Value)
					changed = true
				}
			}
		case "$max":
			for _, fEl := range specD {
				curVal, exists := lookupNestedPath(out, fEl.Key)
				if !exists || compareBSONValues(fEl.Value, curVal) > 0 {
					setNestedPath(&out, fEl.Key, fEl.Value)
					updatedFields.Set(fEl.Key, fEl.Value)
					changed = true
				}
			}
		case "$rename":
			for _, fEl := range specD {
				targetField := fmt.Sprint(fEl.Value)
				if curVal, exists := lookupNestedPath(out, fEl.Key); exists {
					deleteNestedPath(&out, fEl.Key)
					setNestedPath(&out, targetField, curVal)
					removedFields = append(removedFields, fEl.Key)
					updatedFields.Set(targetField, curVal)
					changed = true
				}
			}
		case "$currentDate":
			now := DateTime(time.Now().UTC().UnixMilli())
			for _, fEl := range specD {
				setNestedPath(&out, fEl.Key, now)
				updatedFields.Set(fEl.Key, now)
				changed = true
			}
		case "$push":
			for _, fEl := range specD {
				curVal, _ := lookupNestedPath(out, fEl.Key)
				arr, _ := toSliceIfArray(curVal)
				if subD, ok := toD(fEl.Value); ok {
					if eachVal, hasEach := subD.Lookup("$each"); hasEach {
						arr = append(arr, toSliceAny(eachVal)...)
					} else {
						arr = append(arr, fEl.Value)
					}
				} else {
					arr = append(arr, fEl.Value)
				}
				setNestedPath(&out, fEl.Key, A(arr))
				updatedFields.Set(fEl.Key, A(arr))
				changed = true
			}
		case "$addToSet":
			for _, fEl := range specD {
				curVal, _ := lookupNestedPath(out, fEl.Key)
				arr, _ := toSliceIfArray(curVal)
				var toAdd []any
				if subD, ok := toD(fEl.Value); ok {
					if eachVal, hasEach := subD.Lookup("$each"); hasEach {
						toAdd = toSliceAny(eachVal)
					} else {
						toAdd = []any{fEl.Value}
					}
				} else {
					toAdd = []any{fEl.Value}
				}
				for _, item := range toAdd {
					if !containsBSONEqual(arr, item) {
						arr = append(arr, item)
						changed = true
					}
				}
				setNestedPath(&out, fEl.Key, A(arr))
				updatedFields.Set(fEl.Key, A(arr))
			}
		case "$pull":
			for _, fEl := range specD {
				curVal, _ := lookupNestedPath(out, fEl.Key)
				arr, _ := toSliceIfArray(curVal)
				var kept A
				for _, item := range arr {
					if !bsonValuesEqual(item, fEl.Value) {
						kept = append(kept, item)
					} else {
						changed = true
					}
				}
				setNestedPath(&out, fEl.Key, kept)
				updatedFields.Set(fEl.Key, kept)
			}
		case "$pullAll":
			for _, fEl := range specD {
				curVal, _ := lookupNestedPath(out, fEl.Key)
				arr, _ := toSliceIfArray(curVal)
				rmList := toSliceAny(fEl.Value)
				var kept A
				for _, item := range arr {
					if !containsBSONEqual(rmList, item) {
						kept = append(kept, item)
					} else {
						changed = true
					}
				}
				setNestedPath(&out, fEl.Key, kept)
				updatedFields.Set(fEl.Key, kept)
			}
		case "$pop":
			for _, fEl := range specD {
				curVal, _ := lookupNestedPath(out, fEl.Key)
				arr, _ := toSliceIfArray(curVal)
				if len(arr) > 0 {
					dir := toInt64(fEl.Value)
					if dir < 0 {
						arr = arr[1:]
					} else {
						arr = arr[:len(arr)-1]
					}
					setNestedPath(&out, fEl.Key, A(arr))
					updatedFields.Set(fEl.Key, A(arr))
					changed = true
				}
			}
		}
	}
	return out, changed, updatedFields, removedFields
}

func seedUpsertBase(q D) D {
	var base D
	for _, el := range q {
		if strings.HasPrefix(el.Key, "$") {
			continue
		}
		if subD, ok := toD(el.Value); ok && isOperatorDoc(subD) {
			if eqVal, hasEq := subD.Lookup("$eq"); hasEq {
				setNestedPath(&base, el.Key, eqVal)
			}
			continue
		}
		setNestedPath(&base, el.Key, el.Value)
	}
	return base
}

func (s *MiniMongoServer) ensureDBLocked(name string) *miniDB {
	mdb, ok := s.dbs[name]
	if !ok {
		mdb = &miniDB{name: name, colls: make(map[string]*miniColl)}
		s.dbs[name] = mdb
	}
	return mdb
}

func (s *MiniMongoServer) ensureCollLocked(dbName, collName string) *miniColl {
	mdb := s.ensureDBLocked(dbName)
	mc, ok := mdb.colls[collName]
	if !ok {
		mc = &miniColl{
			name: collName,
			indexes: []IndexSpecification{
				{
					Name:      "_id_",
					Namespace: dbName + "." + collName,
					Keys:      D{{Key: "_id", Value: int32(1)}},
				},
			},
		}
		mdb.colls[collName] = mc
	}
	return mc
}

func (s *MiniMongoServer) cloneAllDBsLocked() map[string]*miniDB {
	snap := make(map[string]*miniDB, len(s.dbs))
	for dbName, mdb := range s.dbs {
		cDB := &miniDB{name: dbName, colls: make(map[string]*miniColl, len(mdb.colls))}
		for cName, mc := range mdb.colls {
			cMC := &miniColl{
				name:      cName,
				docs:      make([]D, len(mc.docs)),
				indexes:   slices.Clone(mc.indexes),
				validator: cloneDocD(mc.validator),
			}
			for i, d := range mc.docs {
				cMC.docs[i] = cloneDocD(d)
			}
			cDB.colls[cName] = cMC
		}
		snap[dbName] = cDB
	}
	return snap
}

func extractTxKey(cmd D) string {
	lsidVal, ok := cmd.Lookup("lsid")
	if !ok {
		return ""
	}
	txnVal, _ := cmd.Lookup("txnNumber")
	raw, _ := Marshal(D{{Key: "lsid", Value: lsidVal}})
	return hex.EncodeToString(raw) + ":" + fmt.Sprint(txnVal)
}

func (s *MiniMongoServer) okReply(extra D) D {
	now := uint32(time.Now().Unix())
	out := make(D, 0, len(extra)+3)
	out = append(out, extra...)
	out = append(out,
		E{Key: "operationTime", Value: Timestamp{T: now, I: 1}},
		E{Key: "$clusterTime", Value: D{{Key: "clusterTime", Value: Timestamp{T: now, I: 1}}}},
		E{Key: "ok", Value: float64(1)},
	)
	return out
}

func (s *MiniMongoServer) cursorReply(ns string, cid int64, firstBatch A) D {
	if firstBatch == nil {
		firstBatch = A{}
	}
	return s.okReply(D{
		{Key: "cursor", Value: D{
			{Key: "id", Value: cid},
			{Key: "ns", Value: ns},
			{Key: "firstBatch", Value: firstBatch},
		}},
	})
}

func (s *MiniMongoServer) errReply(code int32, codeName, msg string) D {
	return D{
		{Key: "ok", Value: float64(0)},
		{Key: "code", Value: code},
		{Key: "codeName", Value: codeName},
		{Key: "errmsg", Value: msg},
	}
}

func (s *MiniMongoServer) serverErrorReply(se *ServerError) D {
	d := D{
		{Key: "ok", Value: float64(0)},
		{Key: "code", Value: se.Code},
		{Key: "codeName", Value: se.CodeName},
		{Key: "errmsg", Value: se.Message},
	}
	if len(se.Labels) > 0 {
		arr := make(A, len(se.Labels))
		for i, l := range se.Labels {
			arr[i] = l
		}
		d = append(d, E{Key: "errorLabels", Value: arr})
	}
	return d
}

// Helper utilities for BSON document inspection and comparison in MiniMongoServer.

func lookupOrNil(d D, key string) any {
	v, _ := d.Lookup(key)
	return v
}

func toD(v any) (D, bool) {
	if v == nil {
		return nil, false
	}
	switch d := v.(type) {
	case D:
		return d, true
	case *D:
		if d != nil {
			return *d, true
		}
	case M:
		return d.ToD(), true
	case Raw:
		var out D
		if err := Unmarshal(d, &out); err == nil {
			return out, true
		}
	}
	return nil, false
}

func toSliceD(v any) []D {
	items := toSliceAny(v)
	out := make([]D, 0, len(items))
	for _, it := range items {
		if d, ok := toD(it); ok {
			out = append(out, d)
		}
	}
	return out
}

func toSliceAny(v any) []any {
	if v == nil {
		return nil
	}
	switch s := v.(type) {
	case A:
		return []any(s)
	case []any:
		return s
	default:
		rv := reflect.ValueOf(v)
		if rv.Kind() == reflect.Slice {
			out := make([]any, rv.Len())
			for i := 0; i < rv.Len(); i++ {
				out[i] = rv.Index(i).Interface()
			}
			return out
		}
	}
	return nil
}

func toSliceIfArray(v any) ([]any, bool) {
	if v == nil {
		return nil, false
	}
	switch s := v.(type) {
	case A:
		return []any(s), true
	case []any:
		return s, true
	default:
		rv := reflect.ValueOf(v)
		if rv.Kind() == reflect.Slice && rv.Type().Elem().Kind() != reflect.Uint8 {
			out := make([]any, rv.Len())
			for i := 0; i < rv.Len(); i++ {
				out[i] = rv.Index(i).Interface()
			}
			return out, true
		}
	}
	return nil, false
}

func toBool(v any) bool {
	switch b := v.(type) {
	case bool:
		return b
	case int, int32, int64, float64:
		return toInt64(v) != 0
	default:
		return false
	}
}

func toInt64(v any) int64 {
	switch n := v.(type) {
	case int:
		return int64(n)
	case int32:
		return int64(n)
	case int64:
		return n
	case uint32:
		return int64(n)
	case uint64:
		return int64(n)
	case float64:
		return int64(n)
	case DateTime:
		return int64(n)
	case string:
		i, _ := strconv.ParseInt(n, 10, 64)
		return i
	default:
		return 0
	}
}

func toFloat64(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int32:
		return float64(n)
	case int64:
		return float64(n)
	case Decimal128:
		f, _ := strconv.ParseFloat(n.String(), 64)
		return f
	default:
		return 0
	}
}

func isNullValue(v any) bool {
	if v == nil {
		return true
	}
	_, isNull := v.(Null)
	_, isUndef := v.(Undefined)
	return isNull || isUndef
}

func addBSONNumbers(a, b any) any {
	if _, ok := a.(float64); ok {
		return toFloat64(a) + toFloat64(b)
	}
	if _, ok := b.(float64); ok {
		return toFloat64(a) + toFloat64(b)
	}
	return toInt64(a) + toInt64(b)
}

func bsonValuesEqual(a, b any) bool {
	if isNullValue(a) && isNullValue(b) {
		return true
	}
	if isNullValue(a) || isNullValue(b) {
		return false
	}
	if isNumericAny(a) && isNumericAny(b) {
		return toFloat64(a) == toFloat64(b)
	}
	if da, okA := toTimeMillis(a); okA {
		if db, okB := toTimeMillis(b); okB {
			return da == db
		}
	}
	return reflect.DeepEqual(a, b)
}

func containsBSONEqual(slice []any, target any) bool {
	for _, item := range slice {
		if bsonValuesEqual(item, target) {
			return true
		}
	}
	return false
}

func matchLookupValues(localVal, foreignVal any) bool {
	if lArr, ok := toSliceIfArray(localVal); ok {
		for _, lItem := range lArr {
			if matchLookupValues(lItem, foreignVal) {
				return true
			}
		}
		return false
	}
	if fArr, ok := toSliceIfArray(foreignVal); ok {
		for _, fItem := range fArr {
			if bsonValuesEqual(localVal, fItem) {
				return true
			}
		}
		return false
	}
	return bsonValuesEqual(localVal, foreignVal)
}

func isNumericAny(v any) bool {
	switch v.(type) {
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64, Decimal128:
		return true
	default:
		return false
	}
}

func toTimeMillis(v any) (int64, bool) {
	switch t := v.(type) {
	case DateTime:
		return int64(t), true
	case time.Time:
		return t.UTC().UnixMilli(), true
	default:
		return 0, false
	}
}

func compareBSONValues(a, b any) int {
	if bsonValuesEqual(a, b) {
		return 0
	}
	if isNullValue(a) {
		return -1
	}
	if isNullValue(b) {
		return 1
	}
	if isNumericAny(a) && isNumericAny(b) {
		fa, fb := toFloat64(a), toFloat64(b)
		if fa < fb {
			return -1
		}
		if fa > fb {
			return 1
		}
		return 0
	}
	if ta, okA := toTimeMillis(a); okA {
		if tb, okB := toTimeMillis(b); okB {
			if ta < tb {
				return -1
			}
			if ta > tb {
				return 1
			}
			return 0
		}
	}
	if oidA, okA := a.(ObjectID); okA {
		if oidB, okB := b.(ObjectID); okB {
			return bytes.Compare(oidA[:], oidB[:])
		}
	}
	sa, sb := fmt.Sprint(a), fmt.Sprint(b)
	return strings.Compare(sa, sb)
}

func sortDocsD(docs []D, sortSpec D) {
	slices.SortFunc(docs, func(a, b D) int {
		return compareDocsBySort(a, b, sortSpec)
	})
}

func compareDocsBySort(a, b D, sortSpec D) int {
	for _, el := range sortSpec {
		dir := 1
		if toInt64(el.Value) < 0 {
			dir = -1
		}
		va, _ := lookupNestedPath(a, el.Key)
		vb, _ := lookupNestedPath(b, el.Key)
		cmp := compareBSONValues(va, vb)
		if cmp != 0 {
			return cmp * dir
		}
	}
	return 0
}

func applyProjectionD(doc D, proj D) D {
	return evalProjectStage(doc, proj)
}

func lookupNestedPath(doc D, path string) (any, bool) {
	if v, ok := doc.Lookup(path); ok {
		return v, true
	}
	parts := strings.Split(path, ".")
	if len(parts) <= 1 {
		return nil, false
	}
	cur := any(doc)
	for _, p := range parts {
		if d, ok := toD(cur); ok {
			v, exists := d.Lookup(p)
			if !exists {
				return nil, false
			}
			cur = v
		} else {
			return nil, false
		}
	}
	return cur, true
}

func setNestedPath(doc *D, path string, val any) {
	parts := strings.Split(path, ".")
	if len(parts) <= 1 {
		doc.Set(path, val)
		return
	}
	subVal, ok := doc.Lookup(parts[0])
	var subD D
	if ok {
		subD, _ = toD(subVal)
	}
	setNestedPath(&subD, strings.Join(parts[1:], "."), val)
	doc.Set(parts[0], subD)
}

func deleteNestedPath(doc *D, path string) bool {
	parts := strings.Split(path, ".")
	if len(parts) <= 1 {
		return doc.Delete(path)
	}
	subVal, ok := doc.Lookup(parts[0])
	if !ok {
		return false
	}
	subD, ok := toD(subVal)
	if !ok {
		return false
	}
	if deleteNestedPath(&subD, strings.Join(parts[1:], ".")) {
		doc.Set(parts[0], subD)
		return true
	}
	return false
}

func cloneDocD(doc D) D {
	if doc == nil {
		return nil
	}
	raw, err := Marshal(doc)
	if err != nil {
		return slices.Clone(doc)
	}
	var out D
	_ = Unmarshal(raw, &out)
	return out
}

var (
	_ = context.Background
	_ = io.EOF
	_ = math.MaxFloat64
)
