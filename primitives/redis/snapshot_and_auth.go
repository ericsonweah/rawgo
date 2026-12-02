package redis

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const miniSnapshotMagic = "RGSNAP1\n"

// ErrSnapshotCorrupt indicates a MiniServer snapshot failed header or SHA-256 verification.
var ErrSnapshotCorrupt = errors.New("redis: corrupt or tampered MiniServer snapshot")

// MiniServerStats summarizes live MiniServer state for managed backing-service observability.
type MiniServerStats struct {
	Addr              string `json:"addr"`
	Databases         int    `json:"databases"`
	KeysTotal         int    `json:"keys_total"`
	CommandsTotal     uint64 `json:"commands_total"`
	ActiveConnections int    `json:"active_connections"`
	CredentialVersion uint64 `json:"credential_version"`
	GraceActive       bool   `json:"grace_active"`
}

type snapshotEnvelope struct {
	Version    int                 `json:"version"`
	ExportedAt time.Time           `json:"exported_at"`
	Databases  []snapshotDBPayload `json:"databases"`
}

type snapshotDBPayload struct {
	Index int                   `json:"index"`
	Items []snapshotItemPayload `json:"items,omitempty"`
}

type snapshotItemPayload struct {
	Key            string                `json:"key"`
	Kind           string                `json:"kind"`
	RemainingTTLMS int64                 `json:"remaining_ttl_ms,omitempty"`
	StrBase64      string                `json:"str_base64,omitempty"`
	HashVal        map[string]string     `json:"hash_val,omitempty"`
	ListVal        []string              `json:"list_val,omitempty"`
	SetVal         []string              `json:"set_val,omitempty"`
	ZSetVal        map[string]float64    `json:"zset_val,omitempty"`
	GeoCoords      map[string][2]float64 `json:"geo_coords,omitempty"`
	StreamVal      []StreamMessage       `json:"stream_val,omitempty"`
	LastSeqMS      int64                 `json:"last_seq_ms,omitempty"`
	LastSeqNo      int64                 `json:"last_seq_no,omitempty"`
}

// Stats returns live key counts, command throughput, active connection count, and credential rotation epoch.
func (s *MiniServer) Stats() MiniServerStats {
	now := time.Now()
	s.connsMu.Lock()
	activeConns := len(s.conns)
	s.connsMu.Unlock()

	s.mu.RLock()
	keys := 0
	for _, db := range s.dbs {
		for _, obj := range db.items {
			if !obj.expired(now) {
				keys++
			}
		}
	}
	ver := s.credVersion
	grace := s.gracePassword != "" && now.Before(s.graceUntil)
	dbCount := len(s.dbs)
	s.mu.RUnlock()

	return MiniServerStats{
		Addr:              s.Addr(),
		Databases:         dbCount,
		KeysTotal:         keys,
		CommandsTotal:     s.cmdsTotal.Load(),
		ActiveConnections: activeConns,
		CredentialVersion: ver,
		GraceActive:       grace,
	}
}

// RotateCredentials atomically updates the server's required username/password while optionally
// honoring gracePrevPassword for graceWindow so existing client pools can cut over without downtime.
func (s *MiniServer) RotateCredentials(username, newPassword, gracePrevPassword string, graceWindow time.Duration) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	prevUser := s.opts.Username
	prevPass := s.opts.Password
	if gracePrevPassword == "" && graceWindow > 0 && prevPass != "" && prevPass != newPassword {
		gracePrevPassword = prevPass
	}
	s.opts.Username = username
	s.opts.Password = newPassword
	if s.opts.ACLUsers != nil && username != "" {
		s.opts.ACLUsers[username] = newPassword
	}
	if gracePrevPassword != "" && graceWindow > 0 {
		if prevUser != "" {
			s.graceUsername = prevUser
		} else {
			s.graceUsername = username
		}
		s.gracePassword = gracePrevPassword
		s.graceUntil = time.Now().Add(graceWindow)
	} else {
		s.graceUsername = ""
		s.gracePassword = ""
		s.graceUntil = time.Time{}
	}
	s.credVersion++
	return s.credVersion
}

// ExportSnapshot captures an online point-in-time snapshot of all non-expired keys across all databases
// and returns the framed RGSNAP1 bytes alongside the hex SHA-256 digest of the framed snapshot.
func (s *MiniServer) ExportSnapshot() ([]byte, string, error) {
	now := time.Now().UTC()

	s.mu.RLock()
	env := snapshotEnvelope{
		Version:    1,
		ExportedAt: now,
		Databases:  make([]snapshotDBPayload, len(s.dbs)),
	}
	for dbIdx, db := range s.dbs {
		keys := make([]string, 0, len(db.items))
		for k, obj := range db.items {
			if !obj.expired(now) {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		items := make([]snapshotItemPayload, 0, len(keys))
		for _, k := range keys {
			obj := db.items[k]
			item := snapshotItemPayload{
				Key:       k,
				Kind:      obj.kind,
				LastSeqMS: obj.lastSeqMS,
				LastSeqNo: obj.lastSeqNo,
			}
			if obj.hasExpiry {
				rem := obj.expiresAt.Sub(now).Milliseconds()
				if rem <= 0 {
					continue
				}
				item.RemainingTTLMS = rem
			}
			switch obj.kind {
			case "string", "hll":
				item.StrBase64 = base64.StdEncoding.EncodeToString(obj.strVal)
			case "hash":
				item.HashVal = make(map[string]string, len(obj.hashVal))
				for hk, hv := range obj.hashVal {
					item.HashVal[hk] = hv
				}
			case "list":
				item.ListVal = append([]string(nil), obj.listVal...)
			case "set":
				members := make([]string, 0, len(obj.setVal))
				for m := range obj.setVal {
					members = append(members, m)
				}
				sort.Strings(members)
				item.SetVal = members
			case "zset":
				item.ZSetVal = make(map[string]float64, len(obj.zsetVal))
				for m, sc := range obj.zsetVal {
					item.ZSetVal[m] = sc
				}
				if len(obj.geoCoords) > 0 {
					item.GeoCoords = make(map[string][2]float64, len(obj.geoCoords))
					for m, c := range obj.geoCoords {
						item.GeoCoords[m] = c
					}
				}
			case "stream":
				if len(obj.streamVal) > 0 {
					item.StreamVal = make([]StreamMessage, len(obj.streamVal))
					for i, sm := range obj.streamVal {
						valsCopy := make(map[string]string, len(sm.Values))
						for fk, fv := range sm.Values {
							valsCopy[fk] = fv
						}
						item.StreamVal[i] = StreamMessage{ID: sm.ID, Stream: sm.Stream, Values: valsCopy}
					}
				}
			}
			items = append(items, item)
		}
		env.Databases[dbIdx] = snapshotDBPayload{
			Index: dbIdx,
			Items: items,
		}
	}
	s.mu.RUnlock()

	payloadJSON, err := json.Marshal(env)
	if err != nil {
		return nil, "", err
	}
	payloadSum := sha256.Sum256(payloadJSON)
	payloadHex := hex.EncodeToString(payloadSum[:])

	var framed bytes.Buffer
	framed.WriteString(miniSnapshotMagic)
	framed.WriteString(payloadHex)
	framed.WriteByte('\n')
	framed.Write(payloadJSON)

	outBytes := framed.Bytes()
	fullSum := sha256.Sum256(outBytes)
	return outBytes, hex.EncodeToString(fullSum[:]), nil
}

// ExportSnapshotFile atomically writes an online MiniServer snapshot to path and returns its SHA-256 digest and byte size.
func (s *MiniServer) ExportSnapshotFile(path string) (string, int64, error) {
	if strings.TrimSpace(path) == "" {
		return "", 0, errors.New("redis: snapshot output path is required")
	}
	raw, shaHex, err := s.ExportSnapshot()
	if err != nil {
		return "", 0, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", 0, err
	}
	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, raw, 0o600); err != nil {
		return "", 0, err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return "", 0, err
	}
	return shaHex, int64(len(raw)), nil
}

// RestoreSnapshot verifies an RGSNAP1 snapshot's magic header and SHA-256 digest and atomically restores all databases.
func (s *MiniServer) RestoreSnapshot(raw []byte) error {
	if !bytes.HasPrefix(raw, []byte(miniSnapshotMagic)) {
		return fmt.Errorf("%w: missing RGSNAP1 magic header", ErrSnapshotCorrupt)
	}
	rest := raw[len(miniSnapshotMagic):]
	nl := bytes.IndexByte(rest, '\n')
	if nl <= 0 {
		return fmt.Errorf("%w: missing digest line", ErrSnapshotCorrupt)
	}
	expectedHex := strings.TrimSpace(string(rest[:nl]))
	payloadJSON := rest[nl+1:]

	gotSum := sha256.Sum256(payloadJSON)
	if !strings.EqualFold(hex.EncodeToString(gotSum[:]), expectedHex) {
		return fmt.Errorf("%w: payload SHA-256 mismatch", ErrSnapshotCorrupt)
	}

	var env snapshotEnvelope
	if err := json.Unmarshal(payloadJSON, &env); err != nil {
		return fmt.Errorf("%w: invalid JSON payload: %v", ErrSnapshotCorrupt, err)
	}
	if len(env.Databases) == 0 {
		return fmt.Errorf("%w: snapshot contains zero databases", ErrSnapshotCorrupt)
	}

	now := time.Now()
	newDBs := make([]*miniDB, max(len(s.dbs), len(env.Databases)))
	for i := range newDBs {
		newDBs[i] = &miniDB{items: make(map[string]*miniObject)}
	}

	for _, dbSnap := range env.Databases {
		if dbSnap.Index < 0 || dbSnap.Index >= len(newDBs) {
			continue
		}
		target := newDBs[dbSnap.Index]
		for _, it := range dbSnap.Items {
			obj := &miniObject{
				kind:      it.Kind,
				version:   s.verSeq.Add(1),
				lastSeqMS: it.LastSeqMS,
				lastSeqNo: it.LastSeqNo,
			}
			if it.RemainingTTLMS > 0 {
				obj.hasExpiry = true
				obj.expiresAt = now.Add(time.Duration(it.RemainingTTLMS) * time.Millisecond)
			}
			switch it.Kind {
			case "string", "hll":
				dec, err := base64.StdEncoding.DecodeString(it.StrBase64)
				if err != nil {
					return fmt.Errorf("%w: base64 decode key %q: %v", ErrSnapshotCorrupt, it.Key, err)
				}
				obj.strVal = dec
			case "hash":
				obj.hashVal = make(map[string]string, len(it.HashVal))
				for hk, hv := range it.HashVal {
					obj.hashVal[hk] = hv
				}
			case "list":
				obj.listVal = append([]string(nil), it.ListVal...)
			case "set":
				obj.setVal = make(map[string]struct{}, len(it.SetVal))
				for _, m := range it.SetVal {
					obj.setVal[m] = struct{}{}
				}
			case "zset":
				obj.zsetVal = make(map[string]float64, len(it.ZSetVal))
				for m, sc := range it.ZSetVal {
					obj.zsetVal[m] = sc
				}
				if len(it.GeoCoords) > 0 {
					obj.geoCoords = make(map[string][2]float64, len(it.GeoCoords))
					for m, c := range it.GeoCoords {
						obj.geoCoords[m] = c
					}
				}
			case "stream":
				obj.streamVal = append([]StreamMessage(nil), it.StreamVal...)
				obj.streamGroups = make(map[string]*miniStreamGroup)
			default:
				continue
			}
			target.items[it.Key] = obj
		}
	}

	s.mu.Lock()
	s.dbs = newDBs
	s.mu.Unlock()
	return nil
}

// RestoreSnapshotFile reads and verifies an RGSNAP1 snapshot file from path and restores it into s.
func (s *MiniServer) RestoreSnapshotFile(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return s.RestoreSnapshot(raw)
}
