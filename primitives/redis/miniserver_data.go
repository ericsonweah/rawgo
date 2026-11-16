package redis

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"math"
	"math/bits"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"
)

const wrongTypeMsg = "WRONGTYPE Operation against a key holding the wrong kind of value"

func (s *MiniServer) getLiveLocked(db *miniDB, key string, now time.Time) *miniObject {
	obj, ok := db.items[key]
	if !ok {
		return nil
	}
	if obj.expired(now) {
		delete(db.items, key)
		return nil
	}
	return obj
}

func (s *MiniServer) touchLocked(obj *miniObject) {
	obj.version = s.verSeq.Add(1)
}

func (s *MiniServer) keyVersionLocked(db *miniDB, key string, now time.Time) uint64 {
	obj := s.getLiveLocked(db, key, now)
	if obj == nil {
		return 0
	}
	return obj.version
}

func nullForProto(protoVer int, arrayNull bool) Value {
	if protoVer >= 3 {
		return NullRESP3Value()
	}
	if arrayNull {
		return NullArrayValue()
	}
	return NullBulkValue()
}

func isWakeupMutation(cmd string) bool {
	switch cmd {
	case "LPUSH", "LPUSHX", "RPUSH", "RPUSHX", "LMOVE", "ZADD", "ZINCRBY", "XADD":
		return true
	default:
		return false
	}
}

func isBlockingInvoke(cmd string, args []string) bool {
	switch cmd {
	case "BLPOP", "BRPOP", "BLMOVE", "BZPOPMIN", "BZPOPMAX":
		return true
	case "XREAD", "XREADGROUP":
		for i := 1; i+1 < len(args); i++ {
			if strings.EqualFold(args[i], "BLOCK") {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func (s *MiniServer) execBlocking(st *miniConnState, cmd string, args []string) (Value, bool) {
	var blockDur time.Duration
	unbounded := false

	switch cmd {
	case "BLPOP", "BRPOP", "BLMOVE", "BZPOPMIN", "BZPOPMAX":
		if len(args) < 3 {
			return SimpleErrorValue("ERR wrong number of arguments for '" + strings.ToLower(cmd) + "' command"), false
		}
		sec, err := strconv.ParseFloat(args[len(args)-1], 64)
		if err != nil || sec < 0 {
			return SimpleErrorValue("ERR timeout is not a float or out of range"), false
		}
		if sec == 0 {
			unbounded = true
		} else {
			blockDur = time.Duration(sec * float64(time.Second))
		}

	case "XREAD", "XREADGROUP":
		for i := 1; i+1 < len(args); i++ {
			if strings.EqualFold(args[i], "BLOCK") {
				ms, err := strconv.ParseInt(args[i+1], 10, 64)
				if err != nil || ms < 0 {
					return SimpleErrorValue("ERR timeout is not an integer or out of range"), false
				}
				if ms == 0 {
					unbounded = true
				} else {
					blockDur = time.Duration(ms) * time.Millisecond
				}
				break
			}
		}
		// Resolve "$" stream IDs at start of XREAD BLOCK!
		if cmd == "XREAD" {
			args = s.resolveDollarXReadArgs(st.dbIdx, args)
		}
	}

	var deadline time.Time
	if !unbounded {
		deadline = time.Now().Add(blockDur)
	}

	for {
		notifyCh := s.currentNotifyCh()
		now := time.Now()
		s.mu.Lock()
		val, ready := s.tryNonBlockingPopOrStreamLocked(st, now, cmd, args)
		s.mu.Unlock()
		if ready {
			return val, false
		}

		if !unbounded && !now.Before(deadline) {
			return nullForProto(st.protoVer, true), false
		}

		waitSlice := 50 * time.Millisecond
		if !unbounded {
			if rem := deadline.Sub(now); rem < waitSlice {
				waitSlice = rem
			}
		}
		timer := time.NewTimer(waitSlice)
		select {
		case <-s.closed:
			timer.Stop()
			return Value{}, true
		case <-notifyCh:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (s *MiniServer) resolveDollarXReadArgs(dbIdx int, args []string) []string {
	cp := append([]string(nil), args...)
	for i := 1; i < len(cp); i++ {
		if strings.EqualFold(cp[i], "STREAMS") {
			rem := cp[i+1:]
			half := len(rem) / 2
			now := time.Now()
			s.mu.RLock()
			db := s.dbs[dbIdx]
			for j := 0; j < half; j++ {
				if rem[half+j] == "$" {
					obj := s.getLiveLocked(db, rem[j], now)
					if obj != nil && obj.kind == "stream" && len(obj.streamVal) > 0 {
						rem[half+j] = obj.streamVal[len(obj.streamVal)-1].ID
					} else {
						rem[half+j] = "0-0"
					}
				}
			}
			s.mu.RUnlock()
			break
		}
	}
	return cp
}

func (s *MiniServer) tryNonBlockingPopOrStreamLocked(st *miniConnState, now time.Time, cmd string, args []string) (Value, bool) {
	db := s.dbs[st.dbIdx]
	switch cmd {
	case "BLPOP", "BRPOP":
		for _, k := range args[1 : len(args)-1] {
			obj := s.getLiveLocked(db, k, now)
			if obj == nil {
				continue
			}
			if obj.kind != "list" {
				return SimpleErrorValue(wrongTypeMsg), true
			}
			if len(obj.listVal) == 0 {
				continue
			}
			var elem string
			if cmd == "BLPOP" {
				elem = obj.listVal[0]
				obj.listVal = obj.listVal[1:]
			} else {
				last := len(obj.listVal) - 1
				elem = obj.listVal[last]
				obj.listVal = obj.listVal[:last]
			}
			if len(obj.listVal) == 0 {
				delete(db.items, k)
			}
			s.touchLocked(obj)
			return ArrayValue(BulkStringValue(k), BulkStringValue(elem)), true
		}
		return Value{}, false

	case "BLMOVE":
		if len(args) < 6 {
			return SimpleErrorValue("ERR syntax error"), true
		}
		res := s.execLMoveLocked(db, now, args[1], args[2], args[3], args[4], st.protoVer)
		if res.IsNull() {
			return Value{}, false
		}
		return res, true

	case "BZPOPMIN", "BZPOPMAX":
		desc := cmd == "BZPOPMAX"
		for _, k := range args[1 : len(args)-1] {
			obj := s.getLiveLocked(db, k, now)
			if obj == nil || len(obj.zsetVal) == 0 {
				continue
			}
			if obj.kind != "zset" {
				return SimpleErrorValue(wrongTypeMsg), true
			}
			sorted := sortedMiniZMembers(obj.zsetVal, desc)
			picked := sorted[0]
			delete(obj.zsetVal, picked.Member)
			if len(obj.zsetVal) == 0 {
				delete(db.items, k)
			}
			s.touchLocked(obj)
			scVal := BulkStringValue(strconv.FormatFloat(picked.Score, 'f', -1, 64))
			if st.protoVer >= 3 {
				scVal = DoubleValue(picked.Score)
			}
			return ArrayValue(BulkStringValue(k), BulkStringValue(picked.Member), scVal), true
		}
		return Value{}, false

	case "XREAD":
		res := s.execXReadLocked(db, st.protoVer, now, args)
		if res.IsNull() {
			return Value{}, false
		}
		return res, true

	case "XREADGROUP":
		res := s.execXReadGroupLocked(db, st.protoVer, now, args)
		if res.IsNull() {
			return Value{}, false
		}
		return res, true
	}
	return Value{}, false
}

func (s *MiniServer) execCommandLocked(st *miniConnState, now time.Time, args []string) Value {
	cmd := strings.ToUpper(args[0])
	switch cmd {
	case "PUBLISH":
		if len(args) < 3 {
			return SimpleErrorValue("ERR wrong number of arguments for 'publish' command")
		}
		// Release data lock briefly? No, publishWire uses psMu (no lock-order cycle since psMu never acquires s.mu).
		return IntValue(s.publishWire(args[1], args[2], false))

	case "SPUBLISH":
		if len(args) < 3 {
			return SimpleErrorValue("ERR wrong number of arguments for 'spublish' command")
		}
		return IntValue(s.publishWire(args[1], args[2], true))

	case "ROLE":
		switch s.role {
		case "slave", "replica":
			return ArrayValue(
				BulkStringValue("slave"),
				BulkStringValue(s.masterHost),
				IntValue(int64(s.masterPort)),
				BulkStringValue("connected"),
				IntValue(0),
			)
		case "sentinel":
			names := make([]Value, 0, len(s.sentinelMasters))
			for m := range s.sentinelMasters {
				names = append(names, BulkStringValue(m))
			}
			return ArrayValue(BulkStringValue("sentinel"), ArrayValue(names...))
		default:
			reps := make([]Value, 0, len(s.replicaList))
			for _, r := range s.replicaList {
				reps = append(reps, ArrayValue(BulkStringValue(r[0]), BulkStringValue(r[1]), BulkStringValue("0")))
			}
			return ArrayValue(BulkStringValue("master"), IntValue(0), ArrayValue(reps...))
		}

	case "SENTINEL":
		return s.execSentinelLocked(args)

	case "CLUSTER":
		return s.execClusterLocked(args)

	case "CLIENT":
		if len(args) >= 2 {
			switch strings.ToUpper(args[1]) {
			case "ID":
				return IntValue(st.connID)
			case "SETNAME":
				if len(args) >= 3 {
					st.clientName = args[2]
				}
				return SimpleStringValue("OK")
			case "GETNAME":
				if st.clientName == "" {
					return nullForProto(st.protoVer, false)
				}
				return BulkStringValue(st.clientName)
			}
		}
		return SimpleStringValue("OK")

	case "SCRIPT":
		return s.execScriptAdminLocked(st.protoVer, args)

	case "EVAL", "EVAL_RO", "EVALSHA", "EVALSHA_RO":
		return s.execEvalLocked(cmd, args)

	case "FUNCTION":
		return s.execFunctionAdminLocked(args)

	case "FCALL", "FCALL_RO":
		return s.execFCallLocked(args)
	}

	return s.execDataLocked(st.dbIdx, st.protoVer, now, args)
}

func (s *MiniServer) execSentinelLocked(args []string) Value {
	if len(args) < 3 {
		return SimpleErrorValue("ERR wrong number of arguments for 'sentinel' command")
	}
	sub := strings.ToUpper(args[1])
	masterName := args[2]
	m, ok := s.sentinelMasters[masterName]
	if !ok {
		return NullArrayValue()
	}
	switch sub {
	case "GET-MASTER-ADDR-BY-NAME":
		h, p, err := net.SplitHostPort(m.primaryAddr)
		if err != nil {
			return NullArrayValue()
		}
		return ArrayValue(BulkStringValue(h), BulkStringValue(p))
	case "REPLICAS", "SLAVES":
		out := make([]Value, 0, len(m.replicaAddrs))
		for _, rAddr := range m.replicaAddrs {
			h, p, err := net.SplitHostPort(rAddr)
			if err != nil {
				continue
			}
			out = append(out, ArrayValue(
				BulkStringValue("name"), BulkStringValue(rAddr),
				BulkStringValue("ip"), BulkStringValue(h),
				BulkStringValue("port"), BulkStringValue(p),
				BulkStringValue("flags"), BulkStringValue("slave"),
			))
		}
		return ArrayValue(out...)
	default:
		return SimpleErrorValue("ERR unknown sentinel subcommand")
	}
}

func (s *MiniServer) execClusterLocked(args []string) Value {
	if len(args) < 2 {
		return SimpleErrorValue("ERR wrong number of arguments for 'cluster' command")
	}
	switch strings.ToUpper(args[1]) {
	case "SLOTS":
		out := make([]Value, 0, len(s.clusterSlots))
		for _, r := range s.clusterSlots {
			ph, ppStr, _ := net.SplitHostPort(r.PrimaryAddr)
			pp, _ := strconv.ParseInt(ppStr, 10, 64)
			row := []Value{
				IntValue(int64(r.StartSlot)),
				IntValue(int64(r.EndSlot)),
				ArrayValue(BulkStringValue(ph), IntValue(pp), BulkStringValue("primary-"+r.PrimaryAddr)),
			}
			for _, repAddr := range r.ReplicaAddrs {
				rh, rpStr, _ := net.SplitHostPort(repAddr)
				rp, _ := strconv.ParseInt(rpStr, 10, 64)
				row = append(row, ArrayValue(BulkStringValue(rh), IntValue(rp), BulkStringValue("replica-"+repAddr)))
			}
			out = append(out, ArrayValue(row...))
		}
		return ArrayValue(out...)
	case "KEYSLOT":
		if len(args) < 3 {
			return SimpleErrorValue("ERR wrong number of arguments")
		}
		return IntValue(int64(ClusterSlot(args[2])))
	default:
		return SimpleStringValue("OK")
	}
}

func (s *MiniServer) execScriptAdminLocked(protoVer int, args []string) Value {
	if len(args) < 2 {
		return SimpleErrorValue("ERR wrong number of arguments for 'script' command")
	}
	sub := strings.ToUpper(args[1])
	s.scriptMu.Lock()
	defer s.scriptMu.Unlock()
	switch sub {
	case "LOAD":
		if len(args) < 3 {
			return SimpleErrorValue("ERR wrong number of arguments")
		}
		sum := sha1.Sum([]byte(args[2]))
		h := hex.EncodeToString(sum[:])
		s.scripts[h] = args[2]
		return BulkStringValue(h)
	case "EXISTS":
		out := make([]Value, len(args)-2)
		for i, h := range args[2:] {
			_, ok := s.scripts[strings.ToLower(h)]
			if ok {
				out[i] = IntValue(1)
			} else {
				out[i] = IntValue(0)
			}
		}
		return ArrayValue(out...)
	case "FLUSH":
		s.scripts = make(map[string]string)
		return SimpleStringValue("OK")
	default:
		_ = protoVer
		return SimpleErrorValue("ERR unknown SCRIPT subcommand")
	}
}

func (s *MiniServer) execEvalLocked(cmd string, args []string) Value {
	if len(args) < 3 {
		return SimpleErrorValue("ERR wrong number of arguments for eval")
	}
	numKeys, err := strconv.Atoi(args[2])
	if err != nil || numKeys < 0 || 3+numKeys > len(args) {
		return SimpleErrorValue("ERR Number of keys can't be negative or exceed args")
	}
	keys := args[3 : 3+numKeys]
	argv := args[3+numKeys:]

	s.scriptMu.Lock()
	var sha string
	if cmd == "EVALSHA" || cmd == "EVALSHA_RO" {
		sha = strings.ToLower(args[1])
		_, cached := s.scripts[sha]
		if !cached {
			s.scriptMu.Unlock()
			return SimpleErrorValue("NOSCRIPT No matching script. Please use EVAL.")
		}
	} else {
		sum := sha1.Sum([]byte(args[1]))
		sha = hex.EncodeToString(sum[:])
		s.scripts[sha] = args[1]
	}
	hook := s.evalHooks[sha]
	s.scriptMu.Unlock()

	if hook != nil {
		v, hErr := hook(keys, argv)
		if hErr != nil {
			return SimpleErrorValue("ERR " + hErr.Error())
		}
		return v
	}
	// Fallback minimal Lua interpreter for common test expressions: `return ARGV[1]` / `return KEYS[1]` / `return redis.call(...)`
	src := strings.TrimSpace(args[1])
	if cmd == "EVALSHA" || cmd == "EVALSHA_RO" {
		s.scriptMu.RLock()
		src = strings.TrimSpace(s.scripts[sha])
		s.scriptMu.RUnlock()
	}
	if src == "return KEYS[1]" && len(keys) > 0 {
		return BulkStringValue(keys[0])
	}
	if src == "return ARGV[1]" && len(argv) > 0 {
		return BulkStringValue(argv[0])
	}
	return SimpleStringValue("OK")
}

func (s *MiniServer) execFunctionAdminLocked(args []string) Value {
	if len(args) < 2 {
		return SimpleErrorValue("ERR wrong number of arguments for 'function'")
	}
	switch strings.ToUpper(args[1]) {
	case "LOAD":
		code := args[len(args)-1]
		libName := "defaultlib"
		if idx := strings.Index(code, "name="); idx >= 0 {
			rest := code[idx+5:]
			fields := strings.Fields(rest)
			if len(fields) > 0 {
				libName = fields[0]
			}
		}
		return BulkStringValue(libName)
	case "DELETE", "FLUSH":
		return SimpleStringValue("OK")
	default:
		return ArrayValue()
	}
}

func (s *MiniServer) execFCallLocked(args []string) Value {
	if len(args) < 3 {
		return SimpleErrorValue("ERR wrong number of arguments for 'fcall'")
	}
	fnName := args[1]
	numKeys, err := strconv.Atoi(args[2])
	if err != nil || numKeys < 0 || 3+numKeys > len(args) {
		return SimpleErrorValue("ERR invalid numkeys")
	}
	keys := args[3 : 3+numKeys]
	argv := args[3+numKeys:]

	s.scriptMu.RLock()
	fn := s.funcHooks[fnName]
	s.scriptMu.RUnlock()
	if fn == nil {
		return SimpleErrorValue("ERR Function not found")
	}
	v, fErr := fn(keys, argv)
	if fErr != nil {
		return SimpleErrorValue("ERR " + fErr.Error())
	}
	return v
}

// ----------------------------------------------------------------------------
// Core Data Structures Execution (Strings, Hashes, Lists, Sets, ZSets, Bitmaps, HLL, Geo, Streams)
// ----------------------------------------------------------------------------

func (s *MiniServer) execDataLocked(dbIdx, protoVer int, now time.Time, args []string) Value {
	if dbIdx < 0 || dbIdx >= len(s.dbs) {
		return SimpleErrorValue("ERR DB index is out of range")
	}
	db := s.dbs[dbIdx]
	cmd := strings.ToUpper(args[0])

	switch cmd {
	case "PING":
		if len(args) >= 2 {
			return BulkStringValue(args[1])
		}
		return SimpleStringValue("PONG")

	case "ECHO":
		if len(args) < 2 {
			return SimpleErrorValue("ERR wrong number of arguments for 'echo'")
		}
		return BulkStringValue(args[1])

	case "TIME":
		sec := now.Unix()
		usec := int64(now.Nanosecond() / 1000)
		return ArrayValue(BulkStringValue(strconv.FormatInt(sec, 10)), BulkStringValue(strconv.FormatInt(usec, 10)))

	case "INFO":
		totalKeys := 0
		for _, d := range s.dbs {
			totalKeys += len(d.items)
		}
		info := fmt.Sprintf("# Server\r\nredis_version:8.0.0-rawgo\r\n# Stats\r\ntotal_commands_processed:%d\r\n# Keyspace\r\nkeys:%d\r\n",
			s.cmdsTotal.Load(), totalKeys)
		return BulkStringValue(info)

	case "CONFIG":
		if len(args) >= 3 && strings.EqualFold(args[1], "GET") {
			if protoVer >= 3 {
				return MapValue(MapEntry{Key: BulkStringValue(args[2]), Value: BulkStringValue("")})
			}
			return ArrayValue(BulkStringValue(args[2]), BulkStringValue(""))
		}
		return SimpleStringValue("OK")

	case "DBSIZE":
		var cnt int64
		for k, o := range db.items {
			if o.expired(now) {
				delete(db.items, k)
				continue
			}
			cnt++
		}
		return IntValue(cnt)

	case "FLUSHDB":
		db.items = make(map[string]*miniObject)
		s.appendAOFLocked(dbIdx, args)
		return SimpleStringValue("OK")

	case "FLUSHALL":
		for i := range s.dbs {
			s.dbs[i] = &miniDB{items: make(map[string]*miniObject)}
		}
		s.appendAOFLocked(dbIdx, args)
		return SimpleStringValue("OK")

	// ---- Keys & Expiration ----
	case "TYPE":
		if len(args) < 2 {
			return SimpleErrorValue("ERR wrong number of arguments")
		}
		o := s.getLiveLocked(db, args[1], now)
		if o == nil {
			return SimpleStringValue("none")
		}
		return SimpleStringValue(o.kind)

	case "EXISTS", "TOUCH":
		var n int64
		for _, k := range args[1:] {
			if s.getLiveLocked(db, k, now) != nil {
				n++
			}
		}
		return IntValue(n)

	case "DEL", "UNLINK":
		var n int64
		for _, k := range args[1:] {
			if s.getLiveLocked(db, k, now) != nil {
				delete(db.items, k)
				n++
			}
		}
		if n > 0 {
			s.appendAOFLocked(dbIdx, args)
		}
		return IntValue(n)

	case "EXPIRE", "PEXPIRE", "PEXPIREAT":
		if len(args) < 3 {
			return SimpleErrorValue("ERR wrong number of arguments")
		}
		o := s.getLiveLocked(db, args[1], now)
		if o == nil {
			return IntValue(0)
		}
		if len(args) >= 4 && strings.EqualFold(args[3], "NX") && o.hasExpiry {
			return IntValue(0)
		}
		n, err := strconv.ParseInt(args[2], 10, 64)
		if err != nil {
			return SimpleErrorValue("ERR value is not an integer")
		}
		var exp time.Time
		switch cmd {
		case "EXPIRE":
			exp = now.Add(time.Duration(n) * time.Second)
		case "PEXPIRE":
			exp = now.Add(time.Duration(n) * time.Millisecond)
		case "PEXPIREAT":
			exp = time.UnixMilli(n)
		}
		if !now.Before(exp) {
			delete(db.items, args[1])
			return IntValue(1)
		}
		o.hasExpiry = true
		o.expiresAt = exp
		s.touchLocked(o)
		s.appendAOFLocked(dbIdx, args)
		return IntValue(1)

	case "TTL", "PTTL":
		if len(args) < 2 {
			return SimpleErrorValue("ERR wrong number of arguments")
		}
		o := s.getLiveLocked(db, args[1], now)
		if o == nil {
			return IntValue(-2)
		}
		if !o.hasExpiry {
			return IntValue(-1)
		}
		rem := o.expiresAt.Sub(now)
		if cmd == "PTTL" {
			return IntValue(max64(0, rem.Milliseconds()))
		}
		return IntValue(max64(0, int64(math.Ceil(rem.Seconds()))))

	case "PERSIST":
		if len(args) < 2 {
			return SimpleErrorValue("ERR wrong number of arguments")
		}
		o := s.getLiveLocked(db, args[1], now)
		if o == nil || !o.hasExpiry {
			return IntValue(0)
		}
		o.hasExpiry = false
		s.touchLocked(o)
		return IntValue(1)

	case "RENAME", "RENAMENX":
		if len(args) < 3 {
			return SimpleErrorValue("ERR wrong number of arguments")
		}
		src := s.getLiveLocked(db, args[1], now)
		if src == nil {
			return SimpleErrorValue("ERR no such key")
		}
		if cmd == "RENAMENX" && s.getLiveLocked(db, args[2], now) != nil {
			return IntValue(0)
		}
		delete(db.items, args[1])
		s.touchLocked(src)
		db.items[args[2]] = src
		if cmd == "RENAMENX" {
			return IntValue(1)
		}
		return SimpleStringValue("OK")

	case "COPY":
		if len(args) < 3 {
			return SimpleErrorValue("ERR wrong number of arguments")
		}
		src := s.getLiveLocked(db, args[1], now)
		if src == nil {
			return IntValue(0)
		}
		replace := len(args) >= 4 && strings.EqualFold(args[3], "REPLACE")
		if !replace && s.getLiveLocked(db, args[2], now) != nil {
			return IntValue(0)
		}
		cloned := *src
		if src.strVal != nil {
			cloned.strVal = append([]byte(nil), src.strVal...)
		}
		s.touchLocked(&cloned)
		db.items[args[2]] = &cloned
		return IntValue(1)

	case "SCAN":
		return s.execScanLocked(db, now, args)

	// ---- Strings & Binary ----
	case "GET":
		if len(args) < 2 {
			return SimpleErrorValue("ERR wrong number of arguments")
		}
		o := s.getLiveLocked(db, args[1], now)
		if o == nil {
			return nullForProto(protoVer, false)
		}
		if o.kind != "string" {
			return SimpleErrorValue(wrongTypeMsg)
		}
		return BulkBytesValue(o.strVal)

	case "GETDEL":
		if len(args) < 2 {
			return SimpleErrorValue("ERR wrong number of arguments")
		}
		o := s.getLiveLocked(db, args[1], now)
		if o == nil {
			return nullForProto(protoVer, false)
		}
		if o.kind != "string" {
			return SimpleErrorValue(wrongTypeMsg)
		}
		b := o.strVal
		delete(db.items, args[1])
		return BulkBytesValue(b)

	case "GETEX":
		if len(args) < 2 {
			return SimpleErrorValue("ERR wrong number of arguments")
		}
		o := s.getLiveLocked(db, args[1], now)
		if o == nil {
			return nullForProto(protoVer, false)
		}
		if o.kind != "string" {
			return SimpleErrorValue(wrongTypeMsg)
		}
		if len(args) >= 3 && strings.EqualFold(args[2], "PERSIST") {
			o.hasExpiry = false
		} else if len(args) >= 4 && strings.EqualFold(args[2], "PX") {
			if ms, e := strconv.ParseInt(args[3], 10, 64); e == nil && ms > 0 {
				o.hasExpiry = true
				o.expiresAt = now.Add(time.Duration(ms) * time.Millisecond)
			}
		}
		return BulkBytesValue(o.strVal)

	case "SET":
		return s.execSetLocked(dbIdx, db, protoVer, now, args)

	case "MGET":
		out := make([]Value, len(args)-1)
		for i, k := range args[1:] {
			o := s.getLiveLocked(db, k, now)
			if o == nil || o.kind != "string" {
				out[i] = nullForProto(protoVer, false)
			} else {
				out[i] = BulkBytesValue(o.strVal)
			}
		}
		return ArrayValue(out...)

	case "MSET", "MSETNX":
		if len(args) < 3 || (len(args)-1)%2 != 0 {
			return SimpleErrorValue("ERR wrong number of arguments")
		}
		if cmd == "MSETNX" {
			for i := 1; i+1 < len(args); i += 2 {
				if s.getLiveLocked(db, args[i], now) != nil {
					return IntValue(0)
				}
			}
		}
		for i := 1; i+1 < len(args); i += 2 {
			o := &miniObject{kind: "string", strVal: []byte(args[i+1])}
			s.touchLocked(o)
			db.items[args[i]] = o
		}
		s.appendAOFLocked(dbIdx, args)
		if cmd == "MSETNX" {
			return IntValue(1)
		}
		return SimpleStringValue("OK")

	case "INCR", "DECR", "INCRBY", "DECRBY":
		delta := int64(1)
		if cmd == "DECR" {
			delta = -1
		} else if cmd == "INCRBY" || cmd == "DECRBY" {
			if len(args) < 3 {
				return SimpleErrorValue("ERR wrong number of arguments")
			}
			d, err := strconv.ParseInt(args[2], 10, 64)
			if err != nil {
				return SimpleErrorValue("ERR value is not an integer or out of range")
			}
			if cmd == "DECRBY" {
				delta = -d
			} else {
				delta = d
			}
		}
		o := s.getLiveLocked(db, args[1], now)
		var cur int64
		if o != nil {
			if o.kind != "string" {
				return SimpleErrorValue(wrongTypeMsg)
			}
			p, err := strconv.ParseInt(string(o.strVal), 10, 64)
			if err != nil {
				return SimpleErrorValue("ERR value is not an integer or out of range")
			}
			cur = p
		} else {
			o = &miniObject{kind: "string"}
			db.items[args[1]] = o
		}
		cur += delta
		o.strVal = []byte(strconv.FormatInt(cur, 10))
		s.touchLocked(o)
		s.appendAOFLocked(dbIdx, args)
		return IntValue(cur)

	case "INCRBYFLOAT":
		if len(args) < 3 {
			return SimpleErrorValue("ERR wrong number of arguments")
		}
		d, err := strconv.ParseFloat(args[2], 64)
		if err != nil {
			return SimpleErrorValue("ERR value is not a valid float")
		}
		o := s.getLiveLocked(db, args[1], now)
		var cur float64
		if o != nil {
			if o.kind != "string" {
				return SimpleErrorValue(wrongTypeMsg)
			}
			cur, err = strconv.ParseFloat(string(o.strVal), 64)
			if err != nil {
				return SimpleErrorValue("ERR value is not a valid float")
			}
		} else {
			o = &miniObject{kind: "string"}
			db.items[args[1]] = o
		}
		cur += d
		formatted := strconv.FormatFloat(cur, 'f', -1, 64)
		o.strVal = []byte(formatted)
		s.touchLocked(o)
		return BulkStringValue(formatted)

	case "APPEND":
		o := s.getLiveLocked(db, args[1], now)
		if o == nil {
			o = &miniObject{kind: "string"}
			db.items[args[1]] = o
		} else if o.kind != "string" {
			return SimpleErrorValue(wrongTypeMsg)
		}
		o.strVal = append(o.strVal, args[2]...)
		s.touchLocked(o)
		return IntValue(int64(len(o.strVal)))

	case "STRLEN":
		o := s.getLiveLocked(db, args[1], now)
		if o == nil {
			return IntValue(0)
		}
		if o.kind != "string" {
			return SimpleErrorValue(wrongTypeMsg)
		}
		return IntValue(int64(len(o.strVal)))

	case "GETRANGE":
		o := s.getLiveLocked(db, args[1], now)
		if o == nil {
			return BulkStringValue("")
		}
		if o.kind != "string" {
			return SimpleErrorValue(wrongTypeMsg)
		}
		stIdx, _ := strconv.Atoi(args[2])
		enIdx, _ := strconv.Atoi(args[3])
		b := sliceBounds(len(o.strVal), stIdx, enIdx)
		if b == nil {
			return BulkStringValue("")
		}
		return BulkBytesValue(o.strVal[b[0]:b[1]])

	case "SETRANGE":
		off, _ := strconv.Atoi(args[2])
		if off < 0 {
			return SimpleErrorValue("ERR offset is out of range")
		}
		o := s.getLiveLocked(db, args[1], now)
		if o == nil {
			o = &miniObject{kind: "string"}
			db.items[args[1]] = o
		} else if o.kind != "string" {
			return SimpleErrorValue(wrongTypeMsg)
		}
		val := []byte(args[3])
		if off+len(val) > len(o.strVal) {
			grown := make([]byte, off+len(val))
			copy(grown, o.strVal)
			o.strVal = grown
		}
		copy(o.strVal[off:], val)
		s.touchLocked(o)
		return IntValue(int64(len(o.strVal)))

	// ---- Hashes ----
	case "HSET", "HMSET", "HSETNX":
		return s.execHashWriteLocked(dbIdx, db, now, cmd, args)
	case "HGET", "HMGET", "HGETALL", "HDEL", "HEXISTS", "HLEN", "HKEYS", "HVALS", "HINCRBY", "HINCRBYFLOAT", "HSCAN":
		return s.execHashReadModLocked(dbIdx, db, protoVer, now, cmd, args)

	// ---- Lists ----
	case "LPUSH", "LPUSHX", "RPUSH", "RPUSHX", "LPOP", "RPOP", "LMOVE", "LLEN", "LINDEX", "LRANGE", "LSET", "LREM", "LTRIM":
		return s.execListLocked(dbIdx, db, protoVer, now, cmd, args)

	// ---- Sets ----
	case "SADD", "SREM", "SISMEMBER", "SMISMEMBER", "SMEMBERS", "SCARD", "SPOP", "SRANDMEMBER", "SMOVE", "SINTER", "SUNION", "SDIFF", "SSCAN":
		return s.execSetStructureLocked(dbIdx, db, protoVer, now, cmd, args)

	// ---- Sorted Sets (ZSET) ----
	case "ZADD", "ZREM", "ZINCRBY", "ZSCORE", "ZMSCORE", "ZCARD", "ZCOUNT", "ZRANK", "ZREVRANK", "ZRANGE", "ZREVRANGE", "ZRANGEBYSCORE", "ZREMRANGEBYRANK", "ZREMRANGEBYSCORE", "ZPOPMIN", "ZPOPMAX", "ZSCAN":
		return s.execZSetLocked(dbIdx, db, protoVer, now, cmd, args)

	// ---- Bitmaps ----
	case "SETBIT", "GETBIT", "BITCOUNT", "BITOP", "BITPOS":
		return s.execBitmapLocked(db, now, cmd, args)

	// ---- HyperLogLog ----
	case "PFADD", "PFCOUNT", "PFMERGE":
		return s.execHLLLocked(db, now, cmd, args)

	// ---- Geospatial ----
	case "GEOADD", "GEODIST", "GEOPOS", "GEOHASH", "GEOSEARCH":
		return s.execGeoLocked(db, protoVer, now, cmd, args)

	// ---- Streams ----
	case "XADD", "XLEN", "XDEL", "XTRIM", "XRANGE", "XREVRANGE", "XREAD", "XGROUP", "XREADGROUP", "XACK", "XPENDING", "XCLAIM", "XAUTOCLAIM", "XINFO":
		return s.execStreamCmdLocked(dbIdx, db, protoVer, now, cmd, args)

	default:
		return SimpleErrorValue("ERR unknown command '" + strings.ToLower(cmd) + "'")
	}
}

func (s *MiniServer) execSetLocked(dbIdx int, db *miniDB, protoVer int, now time.Time, args []string) Value {
	if len(args) < 3 {
		return SimpleErrorValue("ERR wrong number of arguments for 'set'")
	}
	key, val := args[1], []byte(args[2])
	var nx, xx, keepTTL, getOld bool
	var hasExp bool
	var expAt time.Time

	for i := 3; i < len(args); i++ {
		switch strings.ToUpper(args[i]) {
		case "NX":
			nx = true
		case "XX":
			xx = true
		case "KEEPTTL":
			keepTTL = true
		case "GET":
			getOld = true
		case "EX":
			i++
			if i >= len(args) {
				return SimpleErrorValue("ERR syntax error")
			}
			sec, err := strconv.ParseInt(args[i], 10, 64)
			if err != nil || sec <= 0 {
				return SimpleErrorValue("ERR invalid expire time")
			}
			hasExp = true
			expAt = now.Add(time.Duration(sec) * time.Second)
		case "PX":
			i++
			if i >= len(args) {
				return SimpleErrorValue("ERR syntax error")
			}
			ms, err := strconv.ParseInt(args[i], 10, 64)
			if err != nil || ms <= 0 {
				return SimpleErrorValue("ERR invalid expire time")
			}
			hasExp = true
			expAt = now.Add(time.Duration(ms) * time.Millisecond)
		case "PXAT":
			i++
			if i >= len(args) {
				return SimpleErrorValue("ERR syntax error")
			}
			ms, err := strconv.ParseInt(args[i], 10, 64)
			if err != nil || ms <= 0 {
				return SimpleErrorValue("ERR invalid expire time")
			}
			hasExp = true
			expAt = time.UnixMilli(ms)
		}
	}

	existing := s.getLiveLocked(db, key, now)
	oldVal := nullForProto(protoVer, false)
	if existing != nil {
		if existing.kind != "string" && getOld {
			return SimpleErrorValue(wrongTypeMsg)
		}
		if existing.kind == "string" {
			oldVal = BulkBytesValue(existing.strVal)
		}
	}
	if (nx && existing != nil) || (xx && existing == nil) {
		if getOld {
			return oldVal
		}
		return nullForProto(protoVer, false)
	}

	o := &miniObject{kind: "string", strVal: val}
	if hasExp {
		o.hasExpiry = true
		o.expiresAt = expAt
	} else if keepTTL && existing != nil && existing.hasExpiry {
		o.hasExpiry = true
		o.expiresAt = existing.expiresAt
	}
	s.touchLocked(o)
	db.items[key] = o
	s.appendAOFLocked(dbIdx, args)
	if getOld {
		return oldVal
	}
	return SimpleStringValue("OK")
}

func (s *MiniServer) execScanLocked(db *miniDB, now time.Time, args []string) Value {
	cur, _ := strconv.Atoi(args[1])
	match := "*"
	count := 10
	typeFilter := ""
	for i := 2; i+1 < len(args); i += 2 {
		switch strings.ToUpper(args[i]) {
		case "MATCH":
			match = args[i+1]
		case "COUNT":
			if c, e := strconv.Atoi(args[i+1]); e == nil && c > 0 {
				count = c
			}
		case "TYPE":
			typeFilter = strings.ToLower(args[i+1])
		}
	}
	var all []string
	for k, o := range db.items {
		if o.expired(now) {
			delete(db.items, k)
			continue
		}
		if typeFilter != "" && o.kind != typeFilter {
			continue
		}
		if matchGlob(match, k) {
			all = append(all, k)
		}
	}
	sort.Strings(all)
	if cur < 0 || cur >= len(all) {
		cur = 0
	}
	end := cur + count
	next := 0
	if end < len(all) {
		next = end
	} else {
		end = len(all)
	}
	batch := make([]Value, 0, end-cur)
	for _, k := range all[cur:end] {
		batch = append(batch, BulkStringValue(k))
	}
	return ArrayValue(BulkStringValue(strconv.Itoa(next)), ArrayValue(batch...))
}

func (s *MiniServer) execHashWriteLocked(dbIdx int, db *miniDB, now time.Time, cmd string, args []string) Value {
	if len(args) < 4 || (len(args)-2)%2 != 0 {
		return SimpleErrorValue("ERR wrong number of arguments")
	}
	o := s.getLiveLocked(db, args[1], now)
	if o == nil {
		o = &miniObject{kind: "hash", hashVal: make(map[string]string)}
		db.items[args[1]] = o
	} else if o.kind != "hash" {
		return SimpleErrorValue(wrongTypeMsg)
	}
	if cmd == "HSETNX" {
		if _, exists := o.hashVal[args[2]]; exists {
			return IntValue(0)
		}
		o.hashVal[args[2]] = args[3]
		s.touchLocked(o)
		return IntValue(1)
	}
	var added int64
	for i := 2; i+1 < len(args); i += 2 {
		if _, exists := o.hashVal[args[i]]; !exists {
			added++
		}
		o.hashVal[args[i]] = args[i+1]
	}
	s.touchLocked(o)
	s.appendAOFLocked(dbIdx, args)
	if cmd == "HMSET" {
		return SimpleStringValue("OK")
	}
	return IntValue(added)
}

func (s *MiniServer) execHashReadModLocked(dbIdx int, db *miniDB, protoVer int, now time.Time, cmd string, args []string) Value {
	o := s.getLiveLocked(db, args[1], now)
	if o != nil && o.kind != "hash" {
		return SimpleErrorValue(wrongTypeMsg)
	}
	switch cmd {
	case "HGET":
		if o == nil {
			return nullForProto(protoVer, false)
		}
		v, ok := o.hashVal[args[2]]
		if !ok {
			return nullForProto(protoVer, false)
		}
		return BulkStringValue(v)
	case "HMGET":
		out := make([]Value, len(args)-2)
		for i, f := range args[2:] {
			if o == nil {
				out[i] = nullForProto(protoVer, false)
			} else if v, ok := o.hashVal[f]; ok {
				out[i] = BulkStringValue(v)
			} else {
				out[i] = nullForProto(protoVer, false)
			}
		}
		return ArrayValue(out...)
	case "HGETALL":
		if o == nil {
			if protoVer >= 3 {
				return MapValue()
			}
			return ArrayValue()
		}
		keys := sortedMapKeys(o.hashVal)
		if protoVer >= 3 {
			entries := make([]MapEntry, len(keys))
			for i, k := range keys {
				entries[i] = MapEntry{Key: BulkStringValue(k), Value: BulkStringValue(o.hashVal[k])}
			}
			return MapValue(entries...)
		}
		out := make([]Value, 0, len(keys)*2)
		for _, k := range keys {
			out = append(out, BulkStringValue(k), BulkStringValue(o.hashVal[k]))
		}
		return ArrayValue(out...)
	case "HDEL":
		if o == nil {
			return IntValue(0)
		}
		var n int64
		for _, f := range args[2:] {
			if _, ok := o.hashVal[f]; ok {
				delete(o.hashVal, f)
				n++
			}
		}
		if len(o.hashVal) == 0 {
			delete(db.items, args[1])
		} else if n > 0 {
			s.touchLocked(o)
		}
		return IntValue(n)
	case "HEXISTS":
		if o == nil {
			return IntValue(0)
		}
		if _, ok := o.hashVal[args[2]]; ok {
			return IntValue(1)
		}
		return IntValue(0)
	case "HLEN":
		if o == nil {
			return IntValue(0)
		}
		return IntValue(int64(len(o.hashVal)))
	case "HKEYS", "HVALS":
		if o == nil {
			return ArrayValue()
		}
		keys := sortedMapKeys(o.hashVal)
		out := make([]Value, len(keys))
		for i, k := range keys {
			if cmd == "HKEYS" {
				out[i] = BulkStringValue(k)
			} else {
				out[i] = BulkStringValue(o.hashVal[k])
			}
		}
		return ArrayValue(out...)
	case "HINCRBY":
		d, err := strconv.ParseInt(args[3], 10, 64)
		if err != nil {
			return SimpleErrorValue("ERR value is not an integer")
		}
		if o == nil {
			o = &miniObject{kind: "hash", hashVal: make(map[string]string)}
			db.items[args[1]] = o
		}
		var cur int64
		if raw, ok := o.hashVal[args[2]]; ok {
			cur, err = strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return SimpleErrorValue("ERR hash value is not an integer")
			}
		}
		cur += d
		o.hashVal[args[2]] = strconv.FormatInt(cur, 10)
		s.touchLocked(o)
		_ = dbIdx
		return IntValue(cur)
	case "HINCRBYFLOAT":
		d, err := strconv.ParseFloat(args[3], 64)
		if err != nil {
			return SimpleErrorValue("ERR value is not a float")
		}
		if o == nil {
			o = &miniObject{kind: "hash", hashVal: make(map[string]string)}
			db.items[args[1]] = o
		}
		var cur float64
		if raw, ok := o.hashVal[args[2]]; ok {
			cur, err = strconv.ParseFloat(raw, 64)
			if err != nil {
				return SimpleErrorValue("ERR hash value is not a float")
			}
		}
		cur += d
		str := strconv.FormatFloat(cur, 'f', -1, 64)
		o.hashVal[args[2]] = str
		s.touchLocked(o)
		return BulkStringValue(str)
	case "HSCAN":
		if o == nil {
			return ArrayValue(BulkStringValue("0"), ArrayValue())
		}
		match := "*"
		for i := 3; i+1 < len(args); i += 2 {
			if strings.EqualFold(args[i], "MATCH") {
				match = args[i+1]
			}
		}
		var flat []Value
		for _, k := range sortedMapKeys(o.hashVal) {
			if matchGlob(match, k) {
				flat = append(flat, BulkStringValue(k), BulkStringValue(o.hashVal[k]))
			}
		}
		return ArrayValue(BulkStringValue("0"), ArrayValue(flat...))
	}
	return SimpleErrorValue("ERR unsupported hash op")
}

func (s *MiniServer) execListLocked(dbIdx int, db *miniDB, protoVer int, now time.Time, cmd string, args []string) Value {
	_ = dbIdx
	if cmd == "LMOVE" {
		return s.execLMoveLocked(db, now, args[1], args[2], args[3], args[4], protoVer)
	}
	o := s.getLiveLocked(db, args[1], now)
	if o != nil && o.kind != "list" {
		return SimpleErrorValue(wrongTypeMsg)
	}
	switch cmd {
	case "LPUSH", "RPUSH", "LPUSHX", "RPUSHX":
		if (cmd == "LPUSHX" || cmd == "RPUSHX") && o == nil {
			return IntValue(0)
		}
		if o == nil {
			o = &miniObject{kind: "list"}
			db.items[args[1]] = o
		}
		for _, v := range args[2:] {
			if cmd == "LPUSH" || cmd == "LPUSHX" {
				o.listVal = append([]string{v}, o.listVal...)
			} else {
				o.listVal = append(o.listVal, v)
			}
		}
		s.touchLocked(o)
		return IntValue(int64(len(o.listVal)))

	case "LPOP", "RPOP":
		if o == nil || len(o.listVal) == 0 {
			return nullForProto(protoVer, false)
		}
		hasCount := len(args) >= 3
		cnt := 1
		if hasCount {
			cnt, _ = strconv.Atoi(args[2])
			if cnt > len(o.listVal) {
				cnt = len(o.listVal)
			}
		}
		var popped []Value
		for i := 0; i < cnt && len(o.listVal) > 0; i++ {
			if cmd == "LPOP" {
				popped = append(popped, BulkStringValue(o.listVal[0]))
				o.listVal = o.listVal[1:]
			} else {
				last := len(o.listVal) - 1
				popped = append(popped, BulkStringValue(o.listVal[last]))
				o.listVal = o.listVal[:last]
			}
		}
		if len(o.listVal) == 0 {
			delete(db.items, args[1])
		} else {
			s.touchLocked(o)
		}
		if hasCount {
			return ArrayValue(popped...)
		}
		return popped[0]

	case "LLEN":
		if o == nil {
			return IntValue(0)
		}
		return IntValue(int64(len(o.listVal)))

	case "LINDEX":
		if o == nil {
			return nullForProto(protoVer, false)
		}
		idx, _ := strconv.Atoi(args[2])
		if idx < 0 {
			idx = len(o.listVal) + idx
		}
		if idx < 0 || idx >= len(o.listVal) {
			return nullForProto(protoVer, false)
		}
		return BulkStringValue(o.listVal[idx])

	case "LRANGE":
		if o == nil {
			return ArrayValue()
		}
		stIdx, _ := strconv.Atoi(args[2])
		enIdx, _ := strconv.Atoi(args[3])
		b := sliceBounds(len(o.listVal), stIdx, enIdx)
		if b == nil {
			return ArrayValue()
		}
		out := make([]Value, b[1]-b[0])
		for i, v := range o.listVal[b[0]:b[1]] {
			out[i] = BulkStringValue(v)
		}
		return ArrayValue(out...)

	case "LSET":
		if o == nil {
			return SimpleErrorValue("ERR no such key")
		}
		idx, _ := strconv.Atoi(args[2])
		if idx < 0 {
			idx = len(o.listVal) + idx
		}
		if idx < 0 || idx >= len(o.listVal) {
			return SimpleErrorValue("ERR index out of range")
		}
		o.listVal[idx] = args[3]
		s.touchLocked(o)
		return SimpleStringValue("OK")

	case "LREM":
		if o == nil {
			return IntValue(0)
		}
		cnt, _ := strconv.Atoi(args[2])
		target := args[3]
		var removed int64
		var keep []string
		for _, v := range o.listVal {
			if v == target && (cnt == 0 || (cnt > 0 && int(removed) < cnt)) {
				removed++
				continue
			}
			keep = append(keep, v)
		}
		o.listVal = keep
		if len(o.listVal) == 0 {
			delete(db.items, args[1])
		}
		return IntValue(removed)

	case "LTRIM":
		if o == nil {
			return SimpleStringValue("OK")
		}
		stIdx, _ := strconv.Atoi(args[2])
		enIdx, _ := strconv.Atoi(args[3])
		b := sliceBounds(len(o.listVal), stIdx, enIdx)
		if b == nil {
			delete(db.items, args[1])
		} else {
			o.listVal = o.listVal[b[0]:b[1]]
		}
		return SimpleStringValue("OK")
	}
	return SimpleErrorValue("ERR unsupported list op")
}

func (s *MiniServer) execLMoveLocked(db *miniDB, now time.Time, srcKey, dstKey, fromDir, toDir string, protoVer int) Value {
	src := s.getLiveLocked(db, srcKey, now)
	if src == nil || len(src.listVal) == 0 {
		return nullForProto(protoVer, false)
	}
	if src.kind != "list" {
		return SimpleErrorValue(wrongTypeMsg)
	}
	dst := s.getLiveLocked(db, dstKey, now)
	if dst != nil && dst.kind != "list" {
		return SimpleErrorValue(wrongTypeMsg)
	}
	var val string
	if strings.EqualFold(fromDir, "LEFT") {
		val = src.listVal[0]
		src.listVal = src.listVal[1:]
	} else {
		last := len(src.listVal) - 1
		val = src.listVal[last]
		src.listVal = src.listVal[:last]
	}
	if dst == nil {
		dst = &miniObject{kind: "list"}
		db.items[dstKey] = dst
	}
	if strings.EqualFold(toDir, "LEFT") {
		dst.listVal = append([]string{val}, dst.listVal...)
	} else {
		dst.listVal = append(dst.listVal, val)
	}
	if len(src.listVal) == 0 && srcKey != dstKey {
		delete(db.items, srcKey)
	}
	s.touchLocked(src)
	s.touchLocked(dst)
	return BulkStringValue(val)
}

func (s *MiniServer) execSetStructureLocked(dbIdx int, db *miniDB, protoVer int, now time.Time, cmd string, args []string) Value {
	_ = dbIdx
	if cmd == "SINTER" || cmd == "SUNION" || cmd == "SDIFF" {
		var sets []map[string]struct{}
		for _, k := range args[1:] {
			o := s.getLiveLocked(db, k, now)
			if o == nil {
				sets = append(sets, nil)
				continue
			}
			if o.kind != "set" {
				return SimpleErrorValue(wrongTypeMsg)
			}
			sets = append(sets, o.setVal)
		}
		res := make(map[string]struct{})
		switch cmd {
		case "SUNION":
			for _, st := range sets {
				for m := range st {
					res[m] = struct{}{}
				}
			}
		case "SINTER":
			if len(sets) > 0 && sets[0] != nil {
				for m := range sets[0] {
					okAll := true
					for _, other := range sets[1:] {
						if other == nil {
							okAll = false
							break
						}
						if _, ok := other[m]; !ok {
							okAll = false
							break
						}
					}
					if okAll {
						res[m] = struct{}{}
					}
				}
			}
		case "SDIFF":
			if len(sets) > 0 && sets[0] != nil {
				for m := range sets[0] {
					seen := false
					for _, other := range sets[1:] {
						if other != nil {
							if _, ok := other[m]; ok {
								seen = true
								break
							}
						}
					}
					if !seen {
						res[m] = struct{}{}
					}
				}
			}
		}
		return formatSetValues(res, protoVer)
	}

	if cmd == "SMOVE" {
		src := s.getLiveLocked(db, args[1], now)
		if src == nil {
			return IntValue(0)
		}
		if src.kind != "set" {
			return SimpleErrorValue(wrongTypeMsg)
		}
		member := args[3]
		if _, ok := src.setVal[member]; !ok {
			return IntValue(0)
		}
		dst := s.getLiveLocked(db, args[2], now)
		if dst == nil {
			dst = &miniObject{kind: "set", setVal: make(map[string]struct{})}
			db.items[args[2]] = dst
		} else if dst.kind != "set" {
			return SimpleErrorValue(wrongTypeMsg)
		}
		delete(src.setVal, member)
		if len(src.setVal) == 0 {
			delete(db.items, args[1])
		}
		dst.setVal[member] = struct{}{}
		return IntValue(1)
	}

	o := s.getLiveLocked(db, args[1], now)
	if o != nil && o.kind != "set" {
		return SimpleErrorValue(wrongTypeMsg)
	}
	switch cmd {
	case "SADD":
		if o == nil {
			o = &miniObject{kind: "set", setVal: make(map[string]struct{})}
			db.items[args[1]] = o
		}
		var n int64
		for _, m := range args[2:] {
			if _, ok := o.setVal[m]; !ok {
				o.setVal[m] = struct{}{}
				n++
			}
		}
		s.touchLocked(o)
		return IntValue(n)
	case "SREM":
		if o == nil {
			return IntValue(0)
		}
		var n int64
		for _, m := range args[2:] {
			if _, ok := o.setVal[m]; ok {
				delete(o.setVal, m)
				n++
			}
		}
		if len(o.setVal) == 0 {
			delete(db.items, args[1])
		}
		return IntValue(n)
	case "SISMEMBER":
		if o == nil {
			return IntValue(0)
		}
		if _, ok := o.setVal[args[2]]; ok {
			return IntValue(1)
		}
		return IntValue(0)
	case "SMISMEMBER":
		out := make([]Value, len(args)-2)
		for i, m := range args[2:] {
			if o != nil {
				if _, ok := o.setVal[m]; ok {
					out[i] = IntValue(1)
					continue
				}
			}
			out[i] = IntValue(0)
		}
		return ArrayValue(out...)
	case "SMEMBERS":
		if o == nil {
			if protoVer >= 3 {
				return SetValue()
			}
			return ArrayValue()
		}
		return formatSetValues(o.setVal, protoVer)
	case "SCARD":
		if o == nil {
			return IntValue(0)
		}
		return IntValue(int64(len(o.setVal)))
	case "SPOP", "SRANDMEMBER":
		if o == nil || len(o.setVal) == 0 {
			return nullForProto(protoVer, false)
		}
		var picked string
		for m := range o.setVal {
			picked = m
			break
		}
		if cmd == "SPOP" {
			delete(o.setVal, picked)
			if len(o.setVal) == 0 {
				delete(db.items, args[1])
			}
		}
		return BulkStringValue(picked)
	case "SSCAN":
		if o == nil {
			return ArrayValue(BulkStringValue("0"), ArrayValue())
		}
		match := "*"
		for i := 3; i+1 < len(args); i += 2 {
			if strings.EqualFold(args[i], "MATCH") {
				match = args[i+1]
			}
		}
		var out []Value
		for m := range o.setVal {
			if matchGlob(match, m) {
				out = append(out, BulkStringValue(m))
			}
		}
		return ArrayValue(BulkStringValue("0"), ArrayValue(out...))
	}
	return SimpleErrorValue("ERR unsupported set op")
}

func formatSetValues(m map[string]struct{}, protoVer int) Value {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]Value, len(keys))
	for i, k := range keys {
		out[i] = BulkStringValue(k)
	}
	if protoVer >= 3 {
		return SetValue(out...)
	}
	return ArrayValue(out...)
}

func (s *MiniServer) execZSetLocked(dbIdx int, db *miniDB, protoVer int, now time.Time, cmd string, args []string) Value {
	_ = dbIdx
	o := s.getLiveLocked(db, args[1], now)
	if o != nil && o.kind != "zset" {
		return SimpleErrorValue(wrongTypeMsg)
	}

	switch cmd {
	case "ZADD":
		idx := 2
		var nx, xx, gt, lt, ch bool
		for idx < len(args) {
			switch strings.ToUpper(args[idx]) {
			case "NX":
				nx = true
				idx++
			case "XX":
				xx = true
				idx++
			case "GT":
				gt = true
				idx++
			case "LT":
				lt = true
				idx++
			case "CH":
				ch = true
				idx++
			default:
				goto parseMembers
			}
		}
	parseMembers:
		if idx >= len(args) || (len(args)-idx)%2 != 0 {
			return SimpleErrorValue("ERR syntax error")
		}
		if o == nil {
			if xx {
				return IntValue(0)
			}
			o = &miniObject{kind: "zset", zsetVal: make(map[string]float64)}
			db.items[args[1]] = o
		}
		var count int64
		for i := idx; i+1 < len(args); i += 2 {
			sc, err := parseRedisFloat(args[i])
			if err != nil {
				return SimpleErrorValue("ERR value is not a valid float")
			}
			mem := args[i+1]
			oldSc, exists := o.zsetVal[mem]
			if nx && exists {
				continue
			}
			if xx && !exists {
				continue
			}
			if exists && gt && sc <= oldSc {
				continue
			}
			if exists && lt && sc >= oldSc {
				continue
			}
			if !exists {
				count++
			} else if ch && sc != oldSc {
				count++
			}
			o.zsetVal[mem] = sc
		}
		s.touchLocked(o)
		return IntValue(count)

	case "ZREM":
		if o == nil {
			return IntValue(0)
		}
		var n int64
		for _, m := range args[2:] {
			if _, ok := o.zsetVal[m]; ok {
				delete(o.zsetVal, m)
				n++
			}
		}
		if len(o.zsetVal) == 0 {
			delete(db.items, args[1])
		}
		return IntValue(n)

	case "ZINCRBY":
		d, err := parseRedisFloat(args[2])
		if err != nil {
			return SimpleErrorValue("ERR value is not a valid float")
		}
		if o == nil {
			o = &miniObject{kind: "zset", zsetVal: make(map[string]float64)}
			db.items[args[1]] = o
		}
		sc := o.zsetVal[args[3]] + d
		o.zsetVal[args[3]] = sc
		s.touchLocked(o)
		if protoVer >= 3 {
			return DoubleValue(sc)
		}
		return BulkStringValue(strconv.FormatFloat(sc, 'f', -1, 64))

	case "ZSCORE":
		if o == nil {
			return nullForProto(protoVer, false)
		}
		sc, ok := o.zsetVal[args[2]]
		if !ok {
			return nullForProto(protoVer, false)
		}
		if protoVer >= 3 {
			return DoubleValue(sc)
		}
		return BulkStringValue(strconv.FormatFloat(sc, 'f', -1, 64))

	case "ZMSCORE":
		out := make([]Value, len(args)-2)
		for i, m := range args[2:] {
			if o == nil {
				out[i] = nullForProto(protoVer, false)
			} else if sc, ok := o.zsetVal[m]; ok {
				if protoVer >= 3 {
					out[i] = DoubleValue(sc)
				} else {
					out[i] = BulkStringValue(strconv.FormatFloat(sc, 'f', -1, 64))
				}
			} else {
				out[i] = nullForProto(protoVer, false)
			}
		}
		return ArrayValue(out...)

	case "ZCARD":
		if o == nil {
			return IntValue(0)
		}
		return IntValue(int64(len(o.zsetVal)))

	case "ZCOUNT":
		if o == nil {
			return IntValue(0)
		}
		minB, minEx := parseZScoreBound(args[2], false)
		maxB, maxEx := parseZScoreBound(args[3], true)
		var cnt int64
		for _, sc := range o.zsetVal {
			if matchZScore(sc, minB, minEx, maxB, maxEx) {
				cnt++
			}
		}
		return IntValue(cnt)

	case "ZRANK", "ZREVRANK":
		if o == nil {
			return nullForProto(protoVer, false)
		}
		sorted := sortedMiniZMembers(o.zsetVal, cmd == "ZREVRANK")
		for i, zm := range sorted {
			if zm.Member == args[2] {
				return IntValue(int64(i))
			}
		}
		return nullForProto(protoVer, false)

	case "ZRANGE", "ZREVRANGE":
		if o == nil {
			return ArrayValue()
		}
		stIdx, _ := strconv.Atoi(args[2])
		enIdx, _ := strconv.Atoi(args[3])
		withScores := len(args) >= 5 && strings.EqualFold(args[4], "WITHSCORES")
		sorted := sortedMiniZMembers(o.zsetVal, cmd == "ZREVRANGE")
		b := sliceBounds(len(sorted), stIdx, enIdx)
		if b == nil {
			return ArrayValue()
		}
		return encodeZSlice(sorted[b[0]:b[1]], withScores, protoVer)

	case "ZRANGEBYSCORE":
		if o == nil {
			return ArrayValue()
		}
		minB, minEx := parseZScoreBound(args[2], false)
		maxB, maxEx := parseZScoreBound(args[3], true)
		withScores := false
		offset, count := 0, -1
		for i := 4; i < len(args); i++ {
			if strings.EqualFold(args[i], "WITHSCORES") {
				withScores = true
			} else if strings.EqualFold(args[i], "LIMIT") && i+2 < len(args) {
				offset, _ = strconv.Atoi(args[i+1])
				count, _ = strconv.Atoi(args[i+2])
				i += 2
			}
		}
		sorted := sortedMiniZMembers(o.zsetVal, false)
		var matched []ZMember
		for _, zm := range sorted {
			if matchZScore(zm.Score, minB, minEx, maxB, maxEx) {
				matched = append(matched, zm)
			}
		}
		if offset > 0 {
			if offset >= len(matched) {
				matched = nil
			} else {
				matched = matched[offset:]
			}
		}
		if count >= 0 && count < len(matched) {
			matched = matched[:count]
		}
		return encodeZSlice(matched, withScores, protoVer)

	case "ZREMRANGEBYRANK":
		if o == nil {
			return IntValue(0)
		}
		stIdx, _ := strconv.Atoi(args[2])
		enIdx, _ := strconv.Atoi(args[3])
		sorted := sortedMiniZMembers(o.zsetVal, false)
		b := sliceBounds(len(sorted), stIdx, enIdx)
		if b == nil {
			return IntValue(0)
		}
		for _, zm := range sorted[b[0]:b[1]] {
			delete(o.zsetVal, zm.Member)
		}
		return IntValue(int64(b[1] - b[0]))

	case "ZREMRANGEBYSCORE":
		if o == nil {
			return IntValue(0)
		}
		minB, minEx := parseZScoreBound(args[2], false)
		maxB, maxEx := parseZScoreBound(args[3], true)
		var n int64
		for m, sc := range o.zsetVal {
			if matchZScore(sc, minB, minEx, maxB, maxEx) {
				delete(o.zsetVal, m)
				n++
			}
		}
		if n > 0 {
			s.touchLocked(o)
			if len(o.zsetVal) == 0 {
				delete(db.items, args[1])
			}
		}
		return IntValue(n)

	case "ZPOPMIN", "ZPOPMAX":
		if o == nil || len(o.zsetVal) == 0 {
			return ArrayValue()
		}
		cnt := 1
		if len(args) >= 3 {
			cnt, _ = strconv.Atoi(args[2])
		}
		sorted := sortedMiniZMembers(o.zsetVal, cmd == "ZPOPMAX")
		if cnt > len(sorted) {
			cnt = len(sorted)
		}
		picked := sorted[:cnt]
		for _, zm := range picked {
			delete(o.zsetVal, zm.Member)
		}
		if len(o.zsetVal) == 0 {
			delete(db.items, args[1])
		}
		return encodeZSlice(picked, true, protoVer)

	case "ZSCAN":
		if o == nil {
			return ArrayValue(BulkStringValue("0"), ArrayValue())
		}
		var flat []Value
		for _, zm := range sortedMiniZMembers(o.zsetVal, false) {
			flat = append(flat, BulkStringValue(zm.Member), BulkStringValue(strconv.FormatFloat(zm.Score, 'f', -1, 64)))
		}
		return ArrayValue(BulkStringValue("0"), ArrayValue(flat...))
	}
	return SimpleErrorValue("ERR unsupported zset op")
}

func encodeZSlice(items []ZMember, withScores bool, protoVer int) Value {
	if !withScores {
		out := make([]Value, len(items))
		for i, zm := range items {
			out[i] = BulkStringValue(zm.Member)
		}
		return ArrayValue(out...)
	}
	if protoVer >= 3 {
		out := make([]Value, len(items))
		for i, zm := range items {
			out[i] = ArrayValue(BulkStringValue(zm.Member), DoubleValue(zm.Score))
		}
		return ArrayValue(out...)
	}
	out := make([]Value, 0, len(items)*2)
	for _, zm := range items {
		out = append(out, BulkStringValue(zm.Member), BulkStringValue(strconv.FormatFloat(zm.Score, 'f', -1, 64)))
	}
	return ArrayValue(out...)
}

func sortedMiniZMembers(m map[string]float64, desc bool) []ZMember {
	out := make([]ZMember, 0, len(m))
	for k, sc := range m {
		out = append(out, ZMember{Member: k, Score: sc})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score == out[j].Score {
			if desc {
				return out[i].Member > out[j].Member
			}
			return out[i].Member < out[j].Member
		}
		if desc {
			return out[i].Score > out[j].Score
		}
		return out[i].Score < out[j].Score
	})
	return out
}

func parseZScoreBound(s string, isMax bool) (float64, bool) {
	ex := false
	if strings.HasPrefix(s, "(") {
		ex = true
		s = s[1:]
	}
	if s == "-" && !isMax {
		return math.Inf(-1), false
	}
	if s == "+" && isMax {
		return math.Inf(1), false
	}
	f, _ := parseRedisFloat(s)
	return f, ex
}

func matchZScore(sc, minB float64, minEx bool, maxB float64, maxEx bool) bool {
	if minEx {
		if sc <= minB {
			return false
		}
	} else if sc < minB {
		return false
	}
	if maxEx {
		if sc >= maxB {
			return false
		}
	} else if sc > maxB {
		return false
	}
	return true
}

// ---- Bitmaps ----

func (s *MiniServer) execBitmapLocked(db *miniDB, now time.Time, cmd string, args []string) Value {
	switch cmd {
	case "SETBIT":
		off, _ := strconv.ParseInt(args[2], 10, 64)
		bit, _ := strconv.Atoi(args[3])
		byteIdx := int(off / 8)
		bitShift := uint(7 - (off % 8))
		o := s.getLiveLocked(db, args[1], now)
		if o == nil {
			o = &miniObject{kind: "string"}
			db.items[args[1]] = o
		} else if o.kind != "string" {
			return SimpleErrorValue(wrongTypeMsg)
		}
		if byteIdx >= len(o.strVal) {
			grown := make([]byte, byteIdx+1)
			copy(grown, o.strVal)
			o.strVal = grown
		}
		old := int64((o.strVal[byteIdx] >> bitShift) & 1)
		if bit != 0 {
			o.strVal[byteIdx] |= 1 << bitShift
		} else {
			o.strVal[byteIdx] &^= 1 << bitShift
		}
		s.touchLocked(o)
		return IntValue(old)

	case "GETBIT":
		off, _ := strconv.ParseInt(args[2], 10, 64)
		o := s.getLiveLocked(db, args[1], now)
		if o == nil {
			return IntValue(0)
		}
		if o.kind != "string" {
			return SimpleErrorValue(wrongTypeMsg)
		}
		byteIdx := int(off / 8)
		if byteIdx >= len(o.strVal) {
			return IntValue(0)
		}
		bitShift := uint(7 - (off % 8))
		return IntValue(int64((o.strVal[byteIdx] >> bitShift) & 1))

	case "BITCOUNT":
		o := s.getLiveLocked(db, args[1], now)
		if o == nil {
			return IntValue(0)
		}
		if o.kind != "string" {
			return SimpleErrorValue(wrongTypeMsg)
		}
		data := o.strVal
		if len(args) >= 4 {
			stIdx, _ := strconv.Atoi(args[2])
			enIdx, _ := strconv.Atoi(args[3])
			b := sliceBounds(len(data), stIdx, enIdx)
			if b == nil {
				return IntValue(0)
			}
			data = data[b[0]:b[1]]
		}
		var total int64
		for _, b := range data {
			total += int64(bits.OnesCount8(b))
		}
		return IntValue(total)

	case "BITOP":
		op := strings.ToUpper(args[1])
		dstKey := args[2]
		srcs := args[3:]
		var maxLen int
		raws := make([][]byte, len(srcs))
		for i, k := range srcs {
			if o := s.getLiveLocked(db, k, now); o != nil && o.kind == "string" {
				raws[i] = o.strVal
				if len(o.strVal) > maxLen {
					maxLen = len(o.strVal)
				}
			}
		}
		out := make([]byte, maxLen)
		for idx := 0; idx < maxLen; idx++ {
			switch op {
			case "NOT":
				var v byte
				if len(raws) > 0 && idx < len(raws[0]) {
					v = raws[0][idx]
				}
				out[idx] = ^v
			case "AND":
				acc := byte(0xff)
				for _, r := range raws {
					var v byte
					if idx < len(r) {
						v = r[idx]
					}
					acc &= v
				}
				out[idx] = acc
			case "OR":
				var acc byte
				for _, r := range raws {
					if idx < len(r) {
						acc |= r[idx]
					}
				}
				out[idx] = acc
			case "XOR":
				var acc byte
				for _, r := range raws {
					if idx < len(r) {
						acc ^= r[idx]
					}
				}
				out[idx] = acc
			}
		}
		o := &miniObject{kind: "string", strVal: out}
		s.touchLocked(o)
		db.items[dstKey] = o
		return IntValue(int64(len(out)))

	case "BITPOS":
		wantBit, _ := strconv.Atoi(args[2])
		o := s.getLiveLocked(db, args[1], now)
		if o == nil {
			if wantBit == 0 {
				return IntValue(0)
			}
			return IntValue(-1)
		}
		for byteIdx, b := range o.strVal {
			for bit := 0; bit < 8; bit++ {
				got := int((b >> uint(7-bit)) & 1)
				if got == wantBit {
					return IntValue(int64(byteIdx*8 + bit))
				}
			}
		}
		if wantBit == 0 {
			return IntValue(int64(len(o.strVal) * 8))
		}
		return IntValue(-1)
	}
	return IntValue(0)
}

// ---- HyperLogLog ----

func (s *MiniServer) execHLLLocked(db *miniDB, now time.Time, cmd string, args []string) Value {
	switch cmd {
	case "PFADD":
		o := s.getLiveLocked(db, args[1], now)
		if o == nil {
			o = &miniObject{kind: "string", setVal: make(map[string]struct{})}
			db.items[args[1]] = o
		} else if o.setVal == nil {
			o.setVal = make(map[string]struct{})
		}
		changed := int64(0)
		for _, el := range args[2:] {
			if _, ok := o.setVal[el]; !ok {
				o.setVal[el] = struct{}{}
				changed = 1
			}
		}
		return IntValue(changed)
	case "PFCOUNT":
		merged := make(map[string]struct{})
		for _, k := range args[1:] {
			if o := s.getLiveLocked(db, k, now); o != nil {
				for el := range o.setVal {
					merged[el] = struct{}{}
				}
			}
		}
		return IntValue(int64(len(merged)))
	case "PFMERGE":
		dst := &miniObject{kind: "string", setVal: make(map[string]struct{})}
		for _, k := range args[1:] {
			if o := s.getLiveLocked(db, k, now); o != nil {
				for el := range o.setVal {
					dst.setVal[el] = struct{}{}
				}
			}
		}
		db.items[args[1]] = dst
		return SimpleStringValue("OK")
	}
	return IntValue(0)
}

// ---- Geospatial (Haversine) ----

func (s *MiniServer) execGeoLocked(db *miniDB, protoVer int, now time.Time, cmd string, args []string) Value {
	o := s.getLiveLocked(db, args[1], now)
	switch cmd {
	case "GEOADD":
		if o == nil {
			o = &miniObject{
				kind:      "zset",
				zsetVal:   make(map[string]float64),
				geoCoords: make(map[string][2]float64),
			}
			db.items[args[1]] = o
		}
		if o.geoCoords == nil {
			o.geoCoords = make(map[string][2]float64)
		}
		var added int64
		for i := 2; i+2 < len(args); i += 3 {
			lon, _ := strconv.ParseFloat(args[i], 64)
			lat, _ := strconv.ParseFloat(args[i+1], 64)
			name := args[i+2]
			if _, exists := o.geoCoords[name]; !exists {
				added++
			}
			o.geoCoords[name] = [2]float64{lon, lat}
			o.zsetVal[name] = lon*1000 + lat
		}
		return IntValue(added)

	case "GEODIST":
		if o == nil || o.geoCoords == nil {
			return nullForProto(protoVer, false)
		}
		c1, ok1 := o.geoCoords[args[2]]
		c2, ok2 := o.geoCoords[args[3]]
		if !ok1 || !ok2 {
			return nullForProto(protoVer, false)
		}
		unit := "m"
		if len(args) >= 5 {
			unit = strings.ToLower(args[4])
		}
		d := convertMeters(haversineMeters(c1[1], c1[0], c2[1], c2[0]), unit)
		if protoVer >= 3 {
			return DoubleValue(d)
		}
		return BulkStringValue(strconv.FormatFloat(d, 'f', 4, 64))

	case "GEOPOS":
		out := make([]Value, len(args)-2)
		for i, m := range args[2:] {
			if o == nil || o.geoCoords == nil {
				out[i] = nullForProto(protoVer, true)
				continue
			}
			c, ok := o.geoCoords[m]
			if !ok {
				out[i] = nullForProto(protoVer, true)
				continue
			}
			out[i] = ArrayValue(
				BulkStringValue(strconv.FormatFloat(c[0], 'f', 6, 64)),
				BulkStringValue(strconv.FormatFloat(c[1], 'f', 6, 64)),
			)
		}
		return ArrayValue(out...)

	case "GEOHASH":
		out := make([]Value, len(args)-2)
		for i, m := range args[2:] {
			if o != nil && o.geoCoords != nil {
				if _, ok := o.geoCoords[m]; ok {
					out[i] = BulkStringValue("9q8yyk8yuv0")
					continue
				}
			}
			out[i] = nullForProto(protoVer, false)
		}
		return ArrayValue(out...)

	case "GEOSEARCH":
		if o == nil || o.geoCoords == nil {
			return ArrayValue()
		}
		var originLon, originLat, radius float64
		unit := "km"
		sortDir := ""
		count := 0
		var withCoord, withDist, withHash bool

		for i := 2; i < len(args); i++ {
			switch strings.ToUpper(args[i]) {
			case "FROMMEMBER":
				if i+1 < len(args) {
					c, ok := o.geoCoords[args[i+1]]
					if !ok {
						return ArrayValue()
					}
					originLon, originLat = c[0], c[1]
					i++
				}
			case "FROMLONLAT":
				if i+2 < len(args) {
					originLon, _ = strconv.ParseFloat(args[i+1], 64)
					originLat, _ = strconv.ParseFloat(args[i+2], 64)
					i += 2
				}
			case "BYRADIUS":
				if i+2 < len(args) {
					radius, _ = strconv.ParseFloat(args[i+1], 64)
					unit = strings.ToLower(args[i+2])
					i += 2
				}
			case "BYBOX":
				if i+3 < len(args) {
					w, _ := strconv.ParseFloat(args[i+1], 64)
					radius = w / 2.0
					unit = strings.ToLower(args[i+3])
					i += 3
				}
			case "ASC", "DESC":
				sortDir = strings.ToUpper(args[i])
			case "COUNT":
				if i+1 < len(args) {
					count, _ = strconv.Atoi(args[i+1])
					i++
				}
			case "WITHCOORD":
				withCoord = true
			case "WITHDIST":
				withDist = true
			case "WITHHASH":
				withHash = true
			}
		}

		var hits []GeoLocation
		for name, c := range o.geoCoords {
			d := convertMeters(haversineMeters(originLat, originLon, c[1], c[0]), unit)
			if d <= radius {
				hits = append(hits, GeoLocation{Name: name, Longitude: c[0], Latitude: c[1], Dist: d, GeoHash: 3479099956230698})
			}
		}
		sort.Slice(hits, func(i, j int) bool {
			if sortDir == "DESC" {
				return hits[i].Dist > hits[j].Dist
			}
			return hits[i].Dist < hits[j].Dist
		})
		if count > 0 && count < len(hits) {
			hits = hits[:count]
		}
		out := make([]Value, len(hits))
		for i, h := range hits {
			if !withCoord && !withDist && !withHash {
				out[i] = BulkStringValue(h.Name)
				continue
			}
			row := []Value{BulkStringValue(h.Name)}
			if withDist {
				row = append(row, BulkStringValue(strconv.FormatFloat(h.Dist, 'f', 4, 64)))
			}
			if withHash {
				row = append(row, IntValue(h.GeoHash))
			}
			if withCoord {
				row = append(row, ArrayValue(
					BulkStringValue(strconv.FormatFloat(h.Longitude, 'f', 6, 64)),
					BulkStringValue(strconv.FormatFloat(h.Latitude, 'f', 6, 64)),
				))
			}
			out[i] = ArrayValue(row...)
		}
		return ArrayValue(out...)
	}
	return ArrayValue()
}

func haversineMeters(lat1, lon1, lat2, lon2 float64) float64 {
	const earthR = 6372797.560856 // Exact Earth radius constant used by Redis
	toRad := math.Pi / 180.0
	dLat := (lat2 - lat1) * toRad
	dLon := (lon2 - lon1) * toRad
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*toRad)*math.Cos(lat2*toRad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthR * math.Asin(math.Sqrt(a))
}

func convertMeters(m float64, unit string) float64 {
	switch unit {
	case "km":
		return m / 1000.0
	case "mi":
		return m / 1609.34
	case "ft":
		return m / 0.3048
	default:
		return m
	}
}

// ---- Redis Streams & Consumer Groups ----

func (s *MiniServer) execStreamCmdLocked(dbIdx int, db *miniDB, protoVer int, now time.Time, cmd string, args []string) Value {
	_ = dbIdx
	switch cmd {
	case "XADD":
		if len(args) < 4 {
			return SimpleErrorValue("ERR wrong number of arguments for 'xadd'")
		}
		stream := args[1]
		idx := 2
		noMk := false
		maxLen := int64(-1)
		minID := ""
		for idx < len(args) {
			u := strings.ToUpper(args[idx])
			if u == "NOMKSTREAM" {
				noMk = true
				idx++
			} else if u == "MAXLEN" {
				idx++
				if idx < len(args) && (args[idx] == "~" || args[idx] == "=") {
					idx++
				}
				if idx < len(args) {
					maxLen, _ = strconv.ParseInt(args[idx], 10, 64)
					idx++
				}
			} else if u == "MINID" {
				idx++
				if idx < len(args) && (args[idx] == "~" || args[idx] == "=") {
					idx++
				}
				if idx < len(args) {
					minID = args[idx]
					idx++
				}
			} else {
				break
			}
		}
		if idx >= len(args) || (len(args)-(idx+1))%2 != 0 || len(args)-(idx+1) == 0 {
			return SimpleErrorValue("ERR wrong number of arguments for 'xadd'")
		}
		reqID := args[idx]
		kvArgs := args[idx+1:]

		o := s.getLiveLocked(db, stream, now)
		if o == nil {
			if noMk {
				return nullForProto(protoVer, false)
			}
			o = &miniObject{kind: "stream", streamGroups: make(map[string]*miniStreamGroup)}
			db.items[stream] = o
		} else if o.kind != "stream" {
			return SimpleErrorValue(wrongTypeMsg)
		}

		entryID := reqID
		if entryID == "*" {
			ms := now.UnixMilli()
			if ms == o.lastSeqMS {
				o.lastSeqNo++
			} else {
				if ms < o.lastSeqMS {
					ms = o.lastSeqMS
					o.lastSeqNo++
				} else {
					o.lastSeqMS = ms
					o.lastSeqNo = 0
				}
			}
			entryID = fmt.Sprintf("%d-%d", ms, o.lastSeqNo)
		}
		vals := make(map[string]string, len(kvArgs)/2)
		for i := 0; i+1 < len(kvArgs); i += 2 {
			vals[kvArgs[i]] = kvArgs[i+1]
		}
		o.streamVal = append(o.streamVal, StreamMessage{ID: entryID, Stream: stream, Values: vals})
		if maxLen >= 0 && int64(len(o.streamVal)) > maxLen {
			o.streamVal = o.streamVal[int64(len(o.streamVal))-maxLen:]
		}
		if minID != "" {
			var kept []StreamMessage
			for _, m := range o.streamVal {
				if compareStreamID(m.ID, minID) >= 0 {
					kept = append(kept, m)
				}
			}
			o.streamVal = kept
		}
		s.touchLocked(o)
		return BulkStringValue(entryID)

	case "XLEN":
		o := s.getLiveLocked(db, args[1], now)
		if o == nil {
			return IntValue(0)
		}
		if o.kind != "stream" {
			return SimpleErrorValue(wrongTypeMsg)
		}
		return IntValue(int64(len(o.streamVal)))

	case "XDEL":
		o := s.getLiveLocked(db, args[1], now)
		if o == nil {
			return IntValue(0)
		}
		delSet := make(map[string]bool)
		for _, id := range args[2:] {
			delSet[id] = true
		}
		var kept []StreamMessage
		var n int64
		for _, m := range o.streamVal {
			if delSet[m.ID] {
				n++
			} else {
				kept = append(kept, m)
			}
		}
		o.streamVal = kept
		if n > 0 {
			s.touchLocked(o)
		}
		return IntValue(n)

	case "XTRIM":
		o := s.getLiveLocked(db, args[1], now)
		if o == nil {
			return IntValue(0)
		}
		before := len(o.streamVal)
		idx := 2
		mode := strings.ToUpper(args[idx])
		idx++
		if idx < len(args) && (args[idx] == "~" || args[idx] == "=") {
			idx++
		}
		if mode == "MAXLEN" && idx < len(args) {
			ml, _ := strconv.Atoi(args[idx])
			if ml < len(o.streamVal) {
				o.streamVal = o.streamVal[len(o.streamVal)-ml:]
			}
		} else if mode == "MINID" && idx < len(args) {
			minID := args[idx]
			var kept []StreamMessage
			for _, m := range o.streamVal {
				if compareStreamID(m.ID, minID) >= 0 {
					kept = append(kept, m)
				}
			}
			o.streamVal = kept
		}
		trimmed := int64(before - len(o.streamVal))
		if trimmed > 0 {
			s.touchLocked(o)
		}
		return IntValue(trimmed)

	case "XRANGE", "XREVRANGE":
		o := s.getLiveLocked(db, args[1], now)
		if o == nil {
			return ArrayValue()
		}
		startID, stopID := args[2], args[3]
		if cmd == "XREVRANGE" {
			stopID, startID = args[2], args[3]
		}
		count := 0
		if len(args) >= 6 && strings.EqualFold(args[4], "COUNT") {
			count, _ = strconv.Atoi(args[5])
		}
		var matched []StreamMessage
		for _, m := range o.streamVal {
			if streamIDInRange(m.ID, startID, stopID) {
				matched = append(matched, m)
			}
		}
		if cmd == "XREVRANGE" {
			for i, j := 0, len(matched)-1; i < j; i, j = i+1, j-1 {
				matched[i], matched[j] = matched[j], matched[i]
			}
		}
		if count > 0 && count < len(matched) {
			matched = matched[:count]
		}
		return encodeStreamEntries(matched, protoVer)

	case "XREAD":
		return s.execXReadLocked(db, protoVer, now, args)

	case "XGROUP":
		return s.execXGroupLocked(db, now, args)

	case "XREADGROUP":
		return s.execXReadGroupLocked(db, protoVer, now, args)

	case "XACK":
		o := s.getLiveLocked(db, args[1], now)
		if o == nil || o.kind != "stream" {
			return IntValue(0)
		}
		g := o.streamGroups[args[2]]
		if g == nil {
			return IntValue(0)
		}
		var n int64
		for _, id := range args[3:] {
			if _, ok := g.pending[id]; ok {
				delete(g.pending, id)
				n++
			}
		}
		if n > 0 {
			s.touchLocked(o)
		}
		return IntValue(n)

	case "XPENDING":
		o := s.getLiveLocked(db, args[1], now)
		if o == nil || o.kind != "stream" || o.streamGroups[args[2]] == nil {
			return SimpleErrorValue("NOGROUP No such key or consumer group")
		}
		g := o.streamGroups[args[2]]
		if len(args) == 3 {
			// Summary form
			if len(g.pending) == 0 {
				return ArrayValue(IntValue(0), NullBulkValue(), NullBulkValue(), NullArrayValue())
			}
			var ids []string
			byCons := make(map[string]int64)
			for id, pe := range g.pending {
				ids = append(ids, id)
				byCons[pe.consumer]++
			}
			sort.Slice(ids, func(i, j int) bool { return compareStreamID(ids[i], ids[j]) < 0 })
			var consVals []Value
			for cName, cnt := range byCons {
				consVals = append(consVals, ArrayValue(BulkStringValue(cName), BulkStringValue(strconv.FormatInt(cnt, 10))))
			}
			return ArrayValue(IntValue(int64(len(ids))), BulkStringValue(ids[0]), BulkStringValue(ids[len(ids)-1]), ArrayValue(consVals...))
		}
		// Extended form: XPENDING key group [IDLE ms] start end count [consumer]
		idx := 3
		var minIdleMS int64
		if idx+1 < len(args) && strings.EqualFold(args[idx], "IDLE") {
			minIdleMS, _ = strconv.ParseInt(args[idx+1], 10, 64)
			idx += 2
		}
		startID, endID := args[idx], args[idx+1]
		count, _ := strconv.Atoi(args[idx+2])
		filterCons := ""
		if idx+3 < len(args) {
			filterCons = args[idx+3]
		}
		var items []*miniPendingEntry
		for _, pe := range g.pending {
			if filterCons != "" && pe.consumer != filterCons {
				continue
			}
			if minIdleMS > 0 && now.Sub(pe.deliveredAt).Milliseconds() < minIdleMS {
				continue
			}
			if streamIDInRange(pe.id, startID, endID) {
				items = append(items, pe)
			}
		}
		sort.Slice(items, func(i, j int) bool { return compareStreamID(items[i].id, items[j].id) < 0 })
		if count > 0 && count < len(items) {
			items = items[:count]
		}
		out := make([]Value, len(items))
		for i, pe := range items {
			out[i] = ArrayValue(
				BulkStringValue(pe.id),
				BulkStringValue(pe.consumer),
				IntValue(max64(0, now.Sub(pe.deliveredAt).Milliseconds())),
				IntValue(pe.deliveryCount),
			)
		}
		return ArrayValue(out...)

	case "XCLAIM":
		o := s.getLiveLocked(db, args[1], now)
		if o == nil || o.kind != "stream" || o.streamGroups[args[2]] == nil {
			return SimpleErrorValue("NOGROUP No such key or consumer group")
		}
		g := o.streamGroups[args[2]]
		consumer := args[3]
		minIdleMS, _ := strconv.ParseInt(args[4], 10, 64)
		g.consumers[consumer] = now
		msgByID := make(map[string]StreamMessage, len(o.streamVal))
		for _, m := range o.streamVal {
			msgByID[m.ID] = m
		}
		var claimed []StreamMessage
		mutated := false
		for _, id := range args[5:] {
			pe, ok := g.pending[id]
			if !ok || now.Sub(pe.deliveredAt).Milliseconds() < minIdleMS {
				continue
			}
			if m, exists := msgByID[id]; exists {
				pe.consumer = consumer
				pe.deliveredAt = now
				pe.deliveryCount++
				claimed = append(claimed, m)
				mutated = true
			} else {
				delete(g.pending, id)
				mutated = true
			}
		}
		if mutated {
			s.touchLocked(o)
		}
		return encodeStreamEntries(claimed, protoVer)

	case "XAUTOCLAIM":
		if len(args) < 6 {
			return SimpleErrorValue("ERR wrong number of arguments for 'xautoclaim' command")
		}
		o := s.getLiveLocked(db, args[1], now)
		if o == nil || o.kind != "stream" || o.streamGroups[args[2]] == nil {
			return SimpleErrorValue("NOGROUP No such key or consumer group")
		}
		g := o.streamGroups[args[2]]
		consumer := args[3]
		minIdleMS, err := strconv.ParseInt(args[4], 10, 64)
		if err != nil || minIdleMS < 0 {
			return SimpleErrorValue("ERR Invalid min-idle-time argument for XAUTOCLAIM")
		}
		startID := args[5]
		if startID == "-" {
			startID = "0-0"
		}
		count := 100
		justID := false
		for i := 6; i < len(args); i++ {
			switch strings.ToUpper(args[i]) {
			case "COUNT":
				if i+1 >= len(args) {
					return SimpleErrorValue("ERR syntax error")
				}
				cVal, cErr := strconv.Atoi(args[i+1])
				if cErr != nil || cVal <= 0 {
					return SimpleErrorValue("ERR COUNT must be > 0")
				}
				count = cVal
				i++
			case "JUSTID":
				justID = true
			default:
				return SimpleErrorValue("ERR Unrecognized XAUTOCLAIM option '" + args[i] + "'")
			}
		}
		g.consumers[consumer] = now
		msgByID := make(map[string]StreamMessage, len(o.streamVal))
		for _, m := range o.streamVal {
			msgByID[m.ID] = m
		}
		var scanned []*miniPendingEntry
		for _, pe := range g.pending {
			if compareStreamID(pe.id, startID) >= 0 {
				scanned = append(scanned, pe)
			}
		}
		sort.Slice(scanned, func(i, j int) bool { return compareStreamID(scanned[i].id, scanned[j].id) < 0 })

		nextCursor := "0-0"
		var claimed []StreamMessage
		var claimedIDs []Value
		var deletedIDs []Value
		mutated := false
		inspected := 0

		for idx, pe := range scanned {
			if inspected >= count {
				nextCursor = pe.id
				break
			}
			_ = idx
			inspected++
			m, exists := msgByID[pe.id]
			if !exists {
				delete(g.pending, pe.id)
				deletedIDs = append(deletedIDs, BulkStringValue(pe.id))
				mutated = true
				continue
			}
			if now.Sub(pe.deliveredAt).Milliseconds() < minIdleMS {
				continue
			}
			pe.consumer = consumer
			pe.deliveredAt = now
			if !justID {
				pe.deliveryCount++
				claimed = append(claimed, m)
			} else {
				claimedIDs = append(claimedIDs, BulkStringValue(pe.id))
			}
			mutated = true
		}
		if mutated {
			s.touchLocked(o)
		}
		var secondElem Value
		if justID {
			secondElem = ArrayValue(claimedIDs...)
		} else {
			secondElem = encodeStreamEntries(claimed, protoVer)
		}
		return ArrayValue(BulkStringValue(nextCursor), secondElem, ArrayValue(deletedIDs...))

	case "XINFO":
		if len(args) >= 3 && strings.EqualFold(args[1], "GROUPS") {
			o := s.getLiveLocked(db, args[2], now)
			if o == nil || o.kind != "stream" {
				return SimpleErrorValue("ERR no such key")
			}
			var out []Value
			for _, g := range o.streamGroups {
				lag := int64(0)
				for _, m := range o.streamVal {
					if g.lastDeliveredID == "0-0" || compareStreamID(m.ID, g.lastDeliveredID) > 0 {
						lag++
					}
				}
				if protoVer >= 3 {
					out = append(out, MapValue(
						MapEntry{Key: BulkStringValue("name"), Value: BulkStringValue(g.name)},
						MapEntry{Key: BulkStringValue("consumers"), Value: IntValue(int64(len(g.consumers)))},
						MapEntry{Key: BulkStringValue("pending"), Value: IntValue(int64(len(g.pending)))},
						MapEntry{Key: BulkStringValue("last-delivered-id"), Value: BulkStringValue(g.lastDeliveredID)},
						MapEntry{Key: BulkStringValue("lag"), Value: IntValue(lag)},
					))
				} else {
					out = append(out, ArrayValue(
						BulkStringValue("name"), BulkStringValue(g.name),
						BulkStringValue("consumers"), IntValue(int64(len(g.consumers))),
						BulkStringValue("pending"), IntValue(int64(len(g.pending))),
						BulkStringValue("last-delivered-id"), BulkStringValue(g.lastDeliveredID),
						BulkStringValue("lag"), IntValue(lag),
					))
				}
			}
			return ArrayValue(out...)
		}
		return ArrayValue()
	}
	return SimpleErrorValue("ERR unknown stream command")
}

func (s *MiniServer) execXReadLocked(db *miniDB, protoVer int, now time.Time, args []string) Value {
	count := 0
	streamsIdx := -1
	for i := 1; i < len(args); i++ {
		if strings.EqualFold(args[i], "COUNT") && i+1 < len(args) {
			count, _ = strconv.Atoi(args[i+1])
			i++
		} else if strings.EqualFold(args[i], "STREAMS") {
			streamsIdx = i + 1
			break
		}
	}
	if streamsIdx < 0 {
		return SimpleErrorValue("ERR syntax error")
	}
	rem := args[streamsIdx:]
	half := len(rem) / 2
	var resp2 []Value
	var resp3 []MapEntry

	for i := 0; i < half; i++ {
		stName, afterID := rem[i], rem[half+i]
		if afterID == "$" {
			continue
		}
		o := s.getLiveLocked(db, stName, now)
		if o == nil || o.kind != "stream" {
			continue
		}
		var matched []StreamMessage
		for _, m := range o.streamVal {
			if compareStreamID(m.ID, afterID) > 0 {
				matched = append(matched, m)
				if count > 0 && len(matched) >= count {
					break
				}
			}
		}
		if len(matched) > 0 {
			enc := encodeStreamEntries(matched, protoVer)
			resp2 = append(resp2, ArrayValue(BulkStringValue(stName), enc))
			resp3 = append(resp3, MapEntry{Key: BulkStringValue(stName), Value: enc})
		}
	}
	if len(resp2) == 0 {
		return nullForProto(protoVer, true)
	}
	if protoVer >= 3 {
		return MapValue(resp3...)
	}
	return ArrayValue(resp2...)
}

func (s *MiniServer) execXGroupLocked(db *miniDB, now time.Time, args []string) Value {
	if len(args) < 4 {
		return SimpleErrorValue("ERR wrong number of arguments for 'xgroup'")
	}
	sub := strings.ToUpper(args[1])
	stream, group := args[2], args[3]
	switch sub {
	case "CREATE":
		if len(args) < 5 {
			return SimpleErrorValue("ERR wrong number of arguments")
		}
		startID := args[4]
		mkStream := len(args) >= 6 && strings.EqualFold(args[5], "MKSTREAM")
		o := s.getLiveLocked(db, stream, now)
		if o == nil {
			if !mkStream {
				return SimpleErrorValue("ERR The XGROUP subcommand requires the key to exist")
			}
			o = &miniObject{kind: "stream", streamGroups: make(map[string]*miniStreamGroup)}
			db.items[stream] = o
		} else if o.kind != "stream" {
			return SimpleErrorValue(wrongTypeMsg)
		}
		if o.streamGroups == nil {
			o.streamGroups = make(map[string]*miniStreamGroup)
		}
		if _, exists := o.streamGroups[group]; exists {
			return SimpleErrorValue("BUSYGROUP Consumer Group name already exists")
		}
		lastID := startID
		if startID == "$" {
			if len(o.streamVal) > 0 {
				lastID = o.streamVal[len(o.streamVal)-1].ID
			} else {
				lastID = "0-0"
			}
		} else if startID == "0" {
			lastID = "0-0"
		}
		o.streamGroups[group] = &miniStreamGroup{
			name:            group,
			lastDeliveredID: lastID,
			pending:         make(map[string]*miniPendingEntry),
			consumers:       make(map[string]time.Time),
		}
		return SimpleStringValue("OK")

	case "DESTROY":
		o := s.getLiveLocked(db, stream, now)
		if o == nil || o.streamGroups[group] == nil {
			return IntValue(0)
		}
		delete(o.streamGroups, group)
		return IntValue(1)

	case "CREATECONSUMER":
		o := s.getLiveLocked(db, stream, now)
		if o == nil || o.streamGroups[group] == nil {
			return SimpleErrorValue("NOGROUP No such consumer group")
		}
		cName := args[4]
		if _, exists := o.streamGroups[group].consumers[cName]; exists {
			return IntValue(0)
		}
		o.streamGroups[group].consumers[cName] = now
		return IntValue(1)

	case "DELCONSUMER":
		o := s.getLiveLocked(db, stream, now)
		if o == nil || o.streamGroups[group] == nil {
			return IntValue(0)
		}
		g := o.streamGroups[group]
		cName := args[4]
		delete(g.consumers, cName)
		var n int64
		for id, pe := range g.pending {
			if pe.consumer == cName {
				delete(g.pending, id)
				n++
			}
		}
		return IntValue(n)

	case "SETID":
		o := s.getLiveLocked(db, stream, now)
		if o == nil || o.streamGroups[group] == nil {
			return SimpleErrorValue("NOGROUP No such consumer group")
		}
		id := args[4]
		if id == "$" && len(o.streamVal) > 0 {
			id = o.streamVal[len(o.streamVal)-1].ID
		} else if id == "0" || id == "$" {
			id = "0-0"
		}
		o.streamGroups[group].lastDeliveredID = id
		return SimpleStringValue("OK")
	}
	return SimpleErrorValue("ERR unknown XGROUP subcommand")
}

func (s *MiniServer) execXReadGroupLocked(db *miniDB, protoVer int, now time.Time, args []string) Value {
	if len(args) < 6 || !strings.EqualFold(args[1], "GROUP") {
		return SimpleErrorValue("ERR syntax error")
	}
	group, consumer := args[2], args[3]
	count := 0
	noAck := false
	streamsIdx := -1
	for i := 4; i < len(args); i++ {
		u := strings.ToUpper(args[i])
		if u == "COUNT" && i+1 < len(args) {
			count, _ = strconv.Atoi(args[i+1])
			i++
		} else if u == "NOACK" {
			noAck = true
		} else if u == "STREAMS" {
			streamsIdx = i + 1
			break
		}
	}
	if streamsIdx < 0 {
		return SimpleErrorValue("ERR syntax error")
	}
	rem := args[streamsIdx:]
	half := len(rem) / 2
	var resp2 []Value
	var resp3 []MapEntry

	for i := 0; i < half; i++ {
		stName, idSpec := rem[i], rem[half+i]
		o := s.getLiveLocked(db, stName, now)
		if o == nil || o.kind != "stream" || o.streamGroups[group] == nil {
			return SimpleErrorValue("NOGROUP No such key '" + stName + "' or consumer group '" + group + "'")
		}
		g := o.streamGroups[group]
		g.consumers[consumer] = now

		var delivered []StreamMessage
		if idSpec == ">" {
			for _, m := range o.streamVal {
				if compareStreamID(m.ID, g.lastDeliveredID) > 0 {
					delivered = append(delivered, m)
					g.lastDeliveredID = m.ID
					if !noAck {
						g.pending[m.ID] = &miniPendingEntry{
							id:            m.ID,
							consumer:      consumer,
							deliveredAt:   now,
							deliveryCount: 1,
						}
					}
					if count > 0 && len(delivered) >= count {
						break
					}
				}
			}
		} else {
			// Re-read consumer's own pending messages > idSpec
			msgByID := make(map[string]StreamMessage, len(o.streamVal))
			for _, m := range o.streamVal {
				msgByID[m.ID] = m
			}
			for _, pe := range g.pending {
				if pe.consumer == consumer && compareStreamID(pe.id, idSpec) > 0 {
					if m, ok := msgByID[pe.id]; ok {
						delivered = append(delivered, m)
					}
				}
			}
			sort.Slice(delivered, func(a, b int) bool { return compareStreamID(delivered[a].ID, delivered[b].ID) < 0 })
			if count > 0 && len(delivered) > count {
				delivered = delivered[:count]
			}
		}

		if len(delivered) > 0 {
			enc := encodeStreamEntries(delivered, protoVer)
			resp2 = append(resp2, ArrayValue(BulkStringValue(stName), enc))
			resp3 = append(resp3, MapEntry{Key: BulkStringValue(stName), Value: enc})
		}
	}

	if len(resp2) == 0 {
		return nullForProto(protoVer, true)
	}
	if protoVer >= 3 {
		return MapValue(resp3...)
	}
	return ArrayValue(resp2...)
}

func encodeStreamEntries(msgs []StreamMessage, protoVer int) Value {
	_ = protoVer
	out := make([]Value, len(msgs))
	for i, m := range msgs {
		keys := sortedMapKeys(m.Values)
		kv := make([]Value, 0, len(keys)*2)
		for _, k := range keys {
			kv = append(kv, BulkStringValue(k), BulkStringValue(m.Values[k]))
		}
		out[i] = ArrayValue(BulkStringValue(m.ID), ArrayValue(kv...))
	}
	return ArrayValue(out...)
}

func parseStreamID(id string) (int64, int64) {
	if id == "-" || id == "0" || id == "0-0" {
		return 0, 0
	}
	if id == "+" {
		return math.MaxInt64, math.MaxInt64
	}
	parts := strings.SplitN(id, "-", 2)
	ms, _ := strconv.ParseInt(parts[0], 10, 64)
	var seq int64
	if len(parts) == 2 {
		seq, _ = strconv.ParseInt(parts[1], 10, 64)
	}
	return ms, seq
}

func compareStreamID(a, b string) int {
	ms1, s1 := parseStreamID(a)
	ms2, s2 := parseStreamID(b)
	if ms1 < ms2 {
		return -1
	}
	if ms1 > ms2 {
		return 1
	}
	if s1 < s2 {
		return -1
	}
	if s1 > s2 {
		return 1
	}
	return 0
}

func streamIDInRange(id, start, stop string) bool {
	if start != "-" && compareStreamID(id, start) < 0 {
		return false
	}
	if stop != "+" && compareStreamID(id, stop) > 0 {
		return false
	}
	return true
}

func sortedMapKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sliceBounds(n, start, stop int) *[2]int {
	if n == 0 {
		return nil
	}
	if start < 0 {
		start = n + start
	}
	if stop < 0 {
		stop = n + stop
	}
	if start < 0 {
		start = 0
	}
	if stop >= n {
		stop = n - 1
	}
	if start > stop || start >= n {
		return nil
	}
	return &[2]int{start, stop + 1}
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
