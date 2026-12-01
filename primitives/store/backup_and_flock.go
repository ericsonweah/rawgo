package store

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
	"time"
)

var activeExclusiveDirs sync.Map // canonical dir -> bool

// OpenExclusive opens or initializes a durable DB rooted at dir while acquiring an exclusive
// in-process and OS flock (`store.lock`) so concurrent writers fail fast with ErrStoreLocked.
func OpenExclusive(dir string) (*DB, error) {
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	if err := os.MkdirAll(cleanDir, 0o700); err != nil {
		return nil, fmt.Errorf("store: create dir %q: %w", cleanDir, err)
	}
	if _, loaded := activeExclusiveDirs.LoadOrStore(cleanDir, true); loaded {
		return nil, fmt.Errorf("%w: %q", ErrStoreLocked, cleanDir)
	}
	lockPath := filepath.Join(cleanDir, "store.lock")
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		activeExclusiveDirs.Delete(cleanDir)
		return nil, err
	}
	if err := acquireStoreFlock(lf); err != nil {
		_ = lf.Close()
		activeExclusiveDirs.Delete(cleanDir)
		return nil, err
	}

	db, err := Open(cleanDir)
	if err != nil {
		releaseStoreFlock(lf)
		_ = lf.Close()
		activeExclusiveDirs.Delete(cleanDir)
		return nil, err
	}
	db.lockFile = lf
	return db, nil
}

func (db *DB) releaseDirLockLocked() {
	if db.lockFile != nil {
		releaseStoreFlock(db.lockFile)
		_ = db.lockFile.Close()
		db.lockFile = nil
		if db.dir != "" {
			activeExclusiveDirs.Delete(filepath.Clean(db.dir))
		}
	}
}

// BackupManifest summarizes a consistent online database backup archive.
type BackupManifest struct {
	FormatVersion  int            `json:"format_version"`
	CreatedAt      time.Time      `json:"created_at"`
	LastTxID       uint64         `json:"last_tx_id"`
	TableRowCounts map[string]int `json:"table_row_counts"`
	SnapshotSHA256 string         `json:"snapshot_sha256"`
	MVCCSHA256     string         `json:"mvcc_sha256,omitempty"`
}

type backupBundle struct {
	Manifest    BackupManifest  `json:"manifest"`
	SnapshotRaw json.RawMessage `json:"snapshot_raw"`
	MVCCRaw     []byte          `json:"mvcc_raw,omitempty"`
	BundleHash  string          `json:"bundle_hash"`
}

func computeBackupBundleHash(b backupBundle) string {
	b.BundleHash = ""
	raw, _ := json.Marshal(b)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Backup captures an online, point-in-time transactionally consistent backup of db to destPath,
// embedding SHA-256 checksums over both the table snapshot and MVCC history.
func (db *DB) Backup(ctx context.Context, destPath string) (BackupManifest, error) {
	if err := ctx.Err(); err != nil {
		return BackupManifest{}, err
	}
	destPath = filepath.Clean(strings.TrimSpace(destPath))
	if destPath == "" {
		return BackupManifest{}, fmt.Errorf("store: destPath is required")
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o700); err != nil {
		return BackupManifest{}, err
	}

	db.mu.RLock()
	if db.closed {
		db.mu.RUnlock()
		return BackupManifest{}, ErrClosed
	}
	srcTables := db.currentReadableTablesLocked()
	clonedTables := make(map[string]*tableData, len(srcTables))
	counts := make(map[string]int, len(srcTables))
	for name, td := range srcTables {
		if td != nil {
			clonedTables[name] = td.clone()
			counts[name] = len(td.Records)
		}
	}
	snapLastTx := db.syncedTxID
	if snapLastTx == 0 {
		snapLastTx = db.lastTxID
	}
	snap := snapshotState{
		LastTxID: snapLastTx,
		Tables:   clonedTables,
	}
	snapBytes, err := json.Marshal(snap)
	var mvccBytes []byte
	if db.dir != "" {
		mvccBytes, _ = os.ReadFile(filepath.Join(db.dir, "mvcc.log"))
	}
	db.mu.RUnlock()
	if err != nil {
		return BackupManifest{}, err
	}

	snapSum := sha256.Sum256(snapBytes)
	var mvccHashHex string
	if len(mvccBytes) > 0 {
		mSum := sha256.Sum256(mvccBytes)
		mvccHashHex = hex.EncodeToString(mSum[:])
	}

	manifest := BackupManifest{
		FormatVersion:  1,
		CreatedAt:      time.Now().UTC(),
		LastTxID:       snap.LastTxID,
		TableRowCounts: counts,
		SnapshotSHA256: hex.EncodeToString(snapSum[:]),
		MVCCSHA256:     mvccHashHex,
	}
	bundle := backupBundle{
		Manifest:    manifest,
		SnapshotRaw: snapBytes,
		MVCCRaw:     mvccBytes,
	}
	bundle.BundleHash = computeBackupBundleHash(bundle)

	encoded, err := json.Marshal(bundle)
	if err != nil {
		return BackupManifest{}, err
	}
	encoded = append(encoded, '\n')
	if err := writeStoreFileAtomic(destPath, encoded); err != nil {
		return BackupManifest{}, err
	}
	return manifest, nil
}

// VerifyBackup validates the envelope and payload SHA-256 digests of backupPath without modifying any directory.
func VerifyBackup(backupPath string) (BackupManifest, error) {
	bundle, err := readAndVerifyBackupBundle(backupPath)
	if err != nil {
		return BackupManifest{}, err
	}
	return bundle.Manifest, nil
}

// Restore verifies backupPath and restores its snapshot and MVCC history into targetDir.
func Restore(ctx context.Context, backupPath, targetDir string) (BackupManifest, error) {
	if err := ctx.Err(); err != nil {
		return BackupManifest{}, err
	}
	targetDir = filepath.Clean(strings.TrimSpace(targetDir))
	if targetDir == "" {
		return BackupManifest{}, fmt.Errorf("store: targetDir is required")
	}
	bundle, err := readAndVerifyBackupBundle(backupPath)
	if err != nil {
		return BackupManifest{}, err
	}
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		return BackupManifest{}, err
	}
	// Remove any stale WAL before writing verified snapshot.json and mvcc.log
	_ = os.Remove(filepath.Join(targetDir, "store.wal"))
	if err := writeStoreFileAtomic(filepath.Join(targetDir, "snapshot.json"), bundle.SnapshotRaw); err != nil {
		return BackupManifest{}, err
	}
	if len(bundle.MVCCRaw) > 0 {
		if err := writeStoreFileAtomic(filepath.Join(targetDir, "mvcc.log"), bundle.MVCCRaw); err != nil {
			return BackupManifest{}, err
		}
	} else {
		_ = os.Remove(filepath.Join(targetDir, "mvcc.log"))
	}
	return bundle.Manifest, nil
}

func readAndVerifyBackupBundle(backupPath string) (backupBundle, error) {
	raw, err := os.ReadFile(filepath.Clean(strings.TrimSpace(backupPath)))
	if err != nil {
		return backupBundle{}, err
	}
	var bundle backupBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return backupBundle{}, fmt.Errorf("%w: malformed JSON: %v", ErrCorruptBackup, err)
	}
	if bundle.Manifest.FormatVersion != 1 || bundle.BundleHash == "" || bundle.BundleHash != computeBackupBundleHash(bundle) {
		return backupBundle{}, fmt.Errorf("%w: bundle digest mismatch", ErrCorruptBackup)
	}
	snapSum := sha256.Sum256(bundle.SnapshotRaw)
	if hex.EncodeToString(snapSum[:]) != bundle.Manifest.SnapshotSHA256 {
		return backupBundle{}, fmt.Errorf("%w: snapshot SHA-256 mismatch", ErrCorruptBackup)
	}
	var snap snapshotState
	if err := json.Unmarshal(bundle.SnapshotRaw, &snap); err != nil {
		return backupBundle{}, fmt.Errorf("%w: corrupt embedded snapshot: %v", ErrCorruptBackup, err)
	}
	if bundle.Manifest.MVCCSHA256 != "" {
		mSum := sha256.Sum256(bundle.MVCCRaw)
		if hex.EncodeToString(mSum[:]) != bundle.Manifest.MVCCSHA256 {
			return backupBundle{}, fmt.Errorf("%w: mvcc SHA-256 mismatch", ErrCorruptBackup)
		}
	}
	return bundle, nil
}

func writeStoreFileAtomic(destPath string, data []byte) error {
	var suffix [6]byte
	_, _ = rand.Read(suffix[:])
	tmpPath := destPath + ".tmp." + hex.EncodeToString(suffix[:])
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
	return os.Rename(tmpPath, destPath)
}
