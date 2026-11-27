package access

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type persistedAccessSnapshot struct {
	Version      int                        `json:"version"`
	Epoch        uint64                     `json:"epoch"`
	Tenants      map[string]*TenantSnapshot `json:"tenants"`
	SHA256Digest string                     `json:"sha256_digest"`
}

// FileStore is an atomic, crash-safe durable implementation of Store backed by a local file (`0600`).
type FileStore struct {
	filePath string
	diskMu   sync.Mutex
	mem      *MemoryStore
}

// OpenFileStore opens or initializes a durable FileStore at filePath.
func OpenFileStore(filePath string) (*FileStore, error) {
	filePath = filepath.Clean(strings.TrimSpace(filePath))
	if filePath == "" {
		return nil, ErrInvalidInput
	}
	if err := os.MkdirAll(filepath.Dir(filePath), 0o700); err != nil {
		return nil, err
	}
	fs := &FileStore{
		filePath: filePath,
		mem:      NewMemoryStore(),
	}
	if err := fs.loadFromDisk(); err != nil {
		return nil, err
	}
	return fs, nil
}

func computeAccessSnapshotDigest(snap persistedAccessSnapshot) string {
	snap.SHA256Digest = ""
	b, _ := json.Marshal(snap)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (s *FileStore) loadFromDisk() error {
	raw, err := os.ReadFile(s.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var snap persistedAccessSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return fmt.Errorf("%w: corrupt access store %q: %v", ErrPolicyMalformed, s.filePath, err)
	}
	if snap.SHA256Digest == "" || snap.SHA256Digest != computeAccessSnapshotDigest(snap) {
		return fmt.Errorf("%w: access store %q failed SHA-256 digest verification", ErrPolicyMalformed, s.filePath)
	}

	s.mem.mu.Lock()
	defer s.mem.mu.Unlock()
	if snap.Epoch > 0 {
		s.mem.epoch = snap.Epoch
	}
	s.mem.tenants = make(map[string]*TenantSnapshot, len(snap.Tenants))
	for k, ts := range snap.Tenants {
		if ts == nil {
			continue
		}
		norm := NormalizeTenant(k)
		if ts.Roles == nil {
			ts.Roles = make(map[string]RoleDefinition)
		}
		if ts.Assignments == nil {
			ts.Assignments = make(map[string][]RoleAssignment)
		}
		if ts.Grants == nil {
			ts.Grants = make(map[string][]PermissionGrant)
		}
		if ts.Schemas == nil {
			ts.Schemas = make(map[string]RelationSchema)
		}
		if ts.TuplesByObj == nil {
			ts.TuplesByObj = make(map[string][]RelationshipTuple)
		}
		if ts.Delegations == nil {
			ts.Delegations = make(map[string][]DelegationGrant)
		}
		if ts.Caveats == nil {
			ts.Caveats = make(map[string]CaveatDefinition)
		} else {
			for cname, cdef := range ts.Caveats {
				if compiled, err := cdef.Compile(); err == nil {
					ts.Caveats[cname] = compiled
				}
			}
		}
		s.mem.tenants[norm] = ts
	}
	return nil
}

func (s *FileStore) persistToDisk() error {
	s.diskMu.Lock()
	defer s.diskMu.Unlock()

	s.mem.mu.RLock()
	snap := persistedAccessSnapshot{
		Version: 1,
		Epoch:   s.mem.epoch,
		Tenants: make(map[string]*TenantSnapshot, len(s.mem.tenants)),
	}
	for k, v := range s.mem.tenants {
		snap.Tenants[k] = cloneTenantSnapshot(v, v.Epoch)
	}
	s.mem.mu.RUnlock()

	snap.SHA256Digest = computeAccessSnapshotDigest(snap)
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	var suffix [6]byte
	_, _ = rand.Read(suffix[:])
	tmpPath := s.filePath + ".tmp." + hex.EncodeToString(suffix[:])
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, s.filePath)
}

// Epoch returns the current monotonic policy epoch.
func (s *FileStore) Epoch(ctx context.Context) (uint64, error) {
	return s.mem.Epoch(ctx)
}

// Snapshot returns an immutable point-in-time TenantSnapshot for tenantID.
func (s *FileStore) Snapshot(ctx context.Context, tenantID string) (*TenantSnapshot, uint64, error) {
	return s.mem.Snapshot(ctx, tenantID)
}

// Update executes fn atomically on the in-memory store and syncs the updated snapshot to disk.
func (s *FileStore) Update(ctx context.Context, fn func(tx *MutationTx) error) (uint64, error) {
	ep, err := s.mem.Update(ctx, fn)
	if err != nil {
		return 0, err
	}
	if err := s.persistToDisk(); err != nil {
		return 0, err
	}
	return ep, nil
}

// DeleteTenant purges all roles, assignments, grants, tuples, delegations, and documents for tenantID.
func (s *FileStore) DeleteTenant(ctx context.Context, tenantID string) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	norm := NormalizeTenant(tenantID)
	s.mem.mu.Lock()
	delete(s.mem.tenants, norm)
	s.mem.epoch++
	ep := s.mem.epoch
	s.mem.mu.Unlock()
	if err := s.persistToDisk(); err != nil {
		return 0, err
	}
	return ep, nil
}
