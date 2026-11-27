package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"sort"
	"strings"
	"time"
)

// VersionedEntry describes a single file entry inside a VersionedTreeSnapshot.
type VersionedEntry struct {
	Path        string            `json:"path"`
	ContentType string            `json:"content_type"`
	Size        int64             `json:"size"`
	BlobSHA256  string            `json:"blob_sha256"`
	Attributes  map[string]string `json:"attributes,omitempty"`
}

// VersionedTreeSnapshot captures a content-addressable tree of files and their raw payloads from Storage.
type VersionedTreeSnapshot struct {
	TreeHash  string            `json:"tree_hash"`
	OwnerID   string            `json:"owner_id"`
	Entries   []VersionedEntry  `json:"entries"`
	Blobs     map[string][]byte `json:"blobs"` // path -> file content bytes
	CreatedAt time.Time         `json:"created_at"`
}

// SnapshotFilesForOwner exports all latest files owned by ownerID into a deterministic,
// content-addressable VersionedTreeSnapshot suitable for Git-style VCS commits.
func (s *Storage) SnapshotFilesForOwner(ctx context.Context, ownerID string) (VersionedTreeSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return VersionedTreeSnapshot{}, err
	}
	ownerID = strings.TrimSpace(ownerID)
	metas := s.List(func(fm FileMeta) bool {
		return fm.OwnerID == ownerID
	})
	// List returns newest first; keep the newest version per OriginalName
	seen := make(map[string]bool)
	var latest []FileMeta
	for _, fm := range metas {
		if seen[fm.OriginalName] {
			continue
		}
		seen[fm.OriginalName] = true
		latest = append(latest, fm)
	}
	sort.Slice(latest, func(i, j int) bool { return latest[i].OriginalName < latest[j].OriginalName })

	entries := make([]VersionedEntry, 0, len(latest))
	blobs := make(map[string][]byte, len(latest))
	for _, fm := range latest {
		rc, _, err := s.OpenByID(ctx, fm.ID)
		if err != nil {
			return VersionedTreeSnapshot{}, err
		}
		data, readErr := io.ReadAll(rc)
		_ = rc.Close()
		if readErr != nil {
			return VersionedTreeSnapshot{}, readErr
		}
		blobs[fm.OriginalName] = data
		entries = append(entries, VersionedEntry{
			Path:        fm.OriginalName,
			ContentType: fm.ContentType,
			Size:        fm.Size,
			BlobSHA256:  fm.SHA256,
			Attributes:  fm.Attributes,
		})
	}

	rawTree, err := json.Marshal(entries)
	if err != nil {
		return VersionedTreeSnapshot{}, err
	}
	sum := sha256.Sum256(rawTree)
	return VersionedTreeSnapshot{
		TreeHash:  hex.EncodeToString(sum[:]),
		OwnerID:   ownerID,
		Entries:   entries,
		Blobs:     blobs,
		CreatedAt: time.Now().UTC(),
	}, nil
}

// RestoreVersionedSnapshot writes all files in blobs back into Storage for ownerID.
func (s *Storage) RestoreVersionedSnapshot(ctx context.Context, ownerID string, blobs map[string][]byte) ([]FileMeta, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(blobs))
	for p := range blobs {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	restored := make([]FileMeta, 0, len(paths))
	for _, p := range paths {
		data := blobs[p]
		if len(data) == 0 {
			continue
		}
		fm, err := s.Put(ctx, ownerID, p, bytes.NewReader(data), map[string]string{"restored_from_vcs": "true"})
		if err != nil {
			return nil, err
		}
		restored = append(restored, fm)
	}
	return restored, nil
}
