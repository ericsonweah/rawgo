package agent

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/redis"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

type persistedBackingSpec struct {
	BackingID         string `json:"backing_id"`
	Engine            string `json:"engine"`
	ListenAddr        string `json:"listen_addr,omitempty"`
	DBPath            string `json:"db_path,omitempty"`
	Username          string `json:"username,omitempty"`
	Secret            string `json:"secret"`
	CredentialVersion int    `json:"credential_version"`
}

type managedBackingRuntime struct {
	spec       persistedBackingSpec
	miniServer *redis.MiniServer
}

func (ha *HostAgent) backingSealingKey() ([32]byte, error) {
	keyFile := filepath.Join(ha.HostDir, "agent_key.pem")
	raw, err := os.ReadFile(keyFile)
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(append([]byte("rawxforge-agent-backing-seal/v1:"), raw...)), nil
}

func (ha *HostAgent) saveBackingSpec(spec persistedBackingSpec) error {
	dir := filepath.Join(ha.HostDir, "backing", spec.BackingID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	key, err := ha.backingSealingKey()
	if err != nil {
		return err
	}
	plain, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	blk, err := aes.NewCipher(key[:])
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	sealed := gcm.Seal(nonce, nonce, plain, []byte(spec.BackingID))
	tmp := filepath.Join(dir, "spec.enc.tmp")
	dst := filepath.Join(dir, "spec.enc")
	if err := os.WriteFile(tmp, sealed, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func (ha *HostAgent) loadBackingSpec(backingID string) (persistedBackingSpec, error) {
	key, err := ha.backingSealingKey()
	if err != nil {
		return persistedBackingSpec{}, err
	}
	raw, err := os.ReadFile(filepath.Join(ha.HostDir, "backing", backingID, "spec.enc"))
	if err != nil {
		return persistedBackingSpec{}, err
	}
	blk, err := aes.NewCipher(key[:])
	if err != nil {
		return persistedBackingSpec{}, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return persistedBackingSpec{}, err
	}
	if len(raw) < gcm.NonceSize() {
		return persistedBackingSpec{}, fmt.Errorf("corrupt backing spec for %s", backingID)
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte(backingID))
	if err != nil {
		return persistedBackingSpec{}, err
	}
	var spec persistedBackingSpec
	if err := json.Unmarshal(plain, &spec); err != nil {
		return persistedBackingSpec{}, err
	}
	return spec, nil
}

func (ha *HostAgent) recoverPersistedBackingServices() {
	root := filepath.Join(ha.HostDir, "backing")
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		spec, err := ha.loadBackingSpec(ent.Name())
		if err != nil {
			continue
		}
		rt := &managedBackingRuntime{spec: spec}
		if spec.Engine == "redis" {
			aofPath := filepath.Join(root, spec.BackingID, "appendonly.aof")
			ms, merr := redis.NewMiniServer(redis.MiniServerOptions{
				Addr:     defaultIfEmpty(spec.ListenAddr, "127.0.0.1:0"),
				Username: spec.Username,
				Password: spec.Secret,
				AOFPath:  aofPath,
			})
			if merr != nil {
				// Fallback to dynamic local port if previous port is occupied
				ms, merr = redis.NewMiniServer(redis.MiniServerOptions{
					Addr:     "127.0.0.1:0",
					Username: spec.Username,
					Password: spec.Secret,
					AOFPath:  aofPath,
				})
			}
			if merr != nil {
				continue
			}
			spec.ListenAddr = ms.Addr()
			rt.spec = spec
			rt.miniServer = ms
		}
		ha.backingServices[spec.BackingID] = rt
	}
}

func (ha *HostAgent) closeBackingServices() {
	ha.mu.Lock()
	defer ha.mu.Unlock()
	for _, rt := range ha.backingServices {
		if rt != nil && rt.miniServer != nil {
			_ = rt.miniServer.Close()
		}
	}
}

func (ha *HostAgent) rpcProvisionBackingService(ctx context.Context, req ProvisionBackingServiceReq) (ProvisionBackingServiceResp, error) {
	if err := validateSafeAgentID(req.BackingID, "backing_id"); err != nil {
		return ProvisionBackingServiceResp{}, err
	}
	engine := strings.ToLower(strings.TrimSpace(req.Engine))
	secret := strings.TrimSpace(req.Secret)
	if secret == "" {
		return ProvisionBackingServiceResp{}, rpc.NewError(rpc.CodeInvalidArgument, "backing service secret is required")
	}

	ha.mu.Lock()
	defer ha.mu.Unlock()

	if existing, ok := ha.backingServices[req.BackingID]; ok && existing != nil {
		ep := existing.spec.ListenAddr
		if existing.spec.Engine == "sqlite" {
			ep = existing.spec.DBPath
		}
		return ProvisionBackingServiceResp{
			BackingID:    req.BackingID,
			Engine:       existing.spec.Engine,
			Status:       "running",
			EndpointAddr: ep,
			CreatedAt:    time.Now().UTC(),
		}, nil
	}

	dir := filepath.Join(ha.HostDir, "backing", req.BackingID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ProvisionBackingServiceResp{}, rpc.WrapError(rpc.CodeInternal, "failed to create backing directory", err)
	}

	switch engine {
	case "redis":
		user := defaultIfEmpty(req.Username, "default")
		aofPath := filepath.Join(dir, "appendonly.aof")
		ms, err := redis.NewMiniServer(redis.MiniServerOptions{
			Addr:     "127.0.0.1:0",
			Username: user,
			Password: secret,
			AOFPath:  aofPath,
		})
		if err != nil {
			return ProvisionBackingServiceResp{}, rpc.WrapError(rpc.CodeInternal, "failed to start managed Redis MiniServer", err)
		}
		spec := persistedBackingSpec{
			BackingID:         req.BackingID,
			Engine:            "redis",
			ListenAddr:        ms.Addr(),
			Username:          user,
			Secret:            secret,
			CredentialVersion: 1,
		}
		if err := ha.saveBackingSpec(spec); err != nil {
			_ = ms.Close()
			return ProvisionBackingServiceResp{}, rpc.WrapError(rpc.CodeInternal, "failed to persist backing spec", err)
		}
		ha.backingServices[req.BackingID] = &managedBackingRuntime{
			spec:       spec,
			miniServer: ms,
		}
		return ProvisionBackingServiceResp{
			BackingID:    req.BackingID,
			Engine:       "redis",
			Status:       "running",
			EndpointAddr: ms.Addr(),
			CreatedAt:    time.Now().UTC(),
		}, nil

	case "sqlite":
		rawKey, err := hex.DecodeString(secret)
		if err != nil || len(rawKey) != sqlite.CipherKeySize {
			return ProvisionBackingServiceResp{}, rpc.NewError(rpc.CodeInvalidArgument, "sqlite backing service requires a 64-char hex AES-256-GCM key")
		}
		dbPath := filepath.Join(dir, "data.sqlite")
		eng, err := sqlite.OpenEncrypted(dbPath, rawKey)
		if err != nil {
			return ProvisionBackingServiceResp{}, rpc.WrapError(rpc.CodeInternal, "failed to initialize encrypted SQLite backing database", err)
		}
		_, initErr := eng.Exec(ctx, `CREATE TABLE IF NOT EXISTS _rawxforge_backing_meta (k TEXT PRIMARY KEY, v TEXT NOT NULL);
			INSERT OR REPLACE INTO _rawxforge_backing_meta (k, v) VALUES ('backing_id', ?), ('provisioned_at', ?);`,
			req.BackingID, time.Now().UTC().Format(time.RFC3339))
		_ = eng.Close()
		if initErr != nil {
			return ProvisionBackingServiceResp{}, rpc.WrapError(rpc.CodeInternal, "failed to initialize SQLite metadata table", initErr)
		}
		spec := persistedBackingSpec{
			BackingID:         req.BackingID,
			Engine:            "sqlite",
			DBPath:            dbPath,
			Secret:            secret,
			CredentialVersion: 1,
		}
		if err := ha.saveBackingSpec(spec); err != nil {
			return ProvisionBackingServiceResp{}, rpc.WrapError(rpc.CodeInternal, "failed to persist backing spec", err)
		}
		ha.backingServices[req.BackingID] = &managedBackingRuntime{spec: spec}
		return ProvisionBackingServiceResp{
			BackingID:    req.BackingID,
			Engine:       "sqlite",
			Status:       "running",
			EndpointAddr: dbPath,
			CreatedAt:    time.Now().UTC(),
		}, nil

	default:
		return ProvisionBackingServiceResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "unsupported backing engine %q (expected redis or sqlite)", engine)
	}
}

func (ha *HostAgent) rpcSnapshotBackingService(ctx context.Context, req SnapshotBackingServiceReq) (SnapshotBackingServiceResp, error) {
	if err := validateSafeAgentID(req.BackingID, "backing_id"); err != nil {
		return SnapshotBackingServiceResp{}, err
	}
	ha.mu.Lock()
	rt, ok := ha.backingServices[req.BackingID]
	ha.mu.Unlock()
	if !ok || rt == nil {
		return SnapshotBackingServiceResp{}, rpc.NewErrorf(rpc.CodeNotFound, "backing service %q not found on host", req.BackingID)
	}

	switch rt.spec.Engine {
	case "redis":
		if rt.miniServer == nil {
			return SnapshotBackingServiceResp{}, rpc.NewError(rpc.CodeConflict, "managed Redis MiniServer is not running")
		}
		snapBytes, shaHex, err := rt.miniServer.ExportSnapshot()
		if err != nil {
			return SnapshotBackingServiceResp{}, rpc.WrapError(rpc.CodeInternal, "failed to export MiniServer snapshot", err)
		}
		return SnapshotBackingServiceResp{
			BackingID:     req.BackingID,
			Engine:        "redis",
			SnapshotBytes: snapBytes,
			SHA256:        shaHex,
			SizeBytes:     int64(len(snapBytes)),
			CapturedAt:    time.Now().UTC(),
		}, nil

	case "sqlite":
		hexKey := defaultIfEmpty(req.Secret, rt.spec.Secret)
		rawKey, err := hex.DecodeString(hexKey)
		if err != nil || len(rawKey) != sqlite.CipherKeySize {
			return SnapshotBackingServiceResp{}, rpc.NewError(rpc.CodeInvalidArgument, "invalid SQLite cipher key for snapshot")
		}
		eng, err := sqlite.OpenEncrypted(rt.spec.DBPath, rawKey)
		if err != nil {
			return SnapshotBackingServiceResp{}, rpc.WrapError(rpc.CodeInternal, "failed to open encrypted SQLite for checkpoint", err)
		}
		_, _ = eng.Exec(ctx, "PRAGMA wal_checkpoint(TRUNCATE);")
		_ = eng.Close()

		snapBytes, err := os.ReadFile(rt.spec.DBPath)
		if err != nil {
			return SnapshotBackingServiceResp{}, rpc.WrapError(rpc.CodeInternal, "failed to read SQLite database file", err)
		}
		sum := sha256.Sum256(snapBytes)
		return SnapshotBackingServiceResp{
			BackingID:     req.BackingID,
			Engine:        "sqlite",
			SnapshotBytes: snapBytes,
			SHA256:        hex.EncodeToString(sum[:]),
			SizeBytes:     int64(len(snapBytes)),
			CapturedAt:    time.Now().UTC(),
		}, nil

	default:
		return SnapshotBackingServiceResp{}, rpc.NewErrorf(rpc.CodeInternal, "unknown backing engine %q", rt.spec.Engine)
	}
}

func (ha *HostAgent) rpcRotateBackingCredentials(ctx context.Context, req RotateBackingCredentialsReq) (RotateBackingCredentialsResp, error) {
	if err := validateSafeAgentID(req.BackingID, "backing_id"); err != nil {
		return RotateBackingCredentialsResp{}, err
	}
	newSecret := strings.TrimSpace(req.NewSecret)
	if newSecret == "" {
		return RotateBackingCredentialsResp{}, rpc.NewError(rpc.CodeInvalidArgument, "new_secret is required")
	}

	ha.mu.Lock()
	defer ha.mu.Unlock()
	rt, ok := ha.backingServices[req.BackingID]
	if !ok || rt == nil {
		return RotateBackingCredentialsResp{}, rpc.NewErrorf(rpc.CodeNotFound, "backing service %q not found on host", req.BackingID)
	}

	switch rt.spec.Engine {
	case "redis":
		if rt.miniServer == nil {
			return RotateBackingCredentialsResp{}, rpc.NewError(rpc.CodeConflict, "managed Redis MiniServer is not running")
		}
		graceDur := time.Duration(req.GraceSeconds) * time.Second
		if graceDur <= 0 {
			graceDur = 5 * time.Minute
		}
		user := defaultIfEmpty(req.Username, rt.spec.Username)
		prevSecret := defaultIfEmpty(req.PrevSecret, rt.spec.Secret)
		_ = rt.miniServer.RotateCredentials(user, newSecret, prevSecret, graceDur)
		rt.spec.Username = user
		rt.spec.Secret = newSecret
		rt.spec.CredentialVersion++
		if err := ha.saveBackingSpec(rt.spec); err != nil {
			return RotateBackingCredentialsResp{}, rpc.WrapError(rpc.CodeInternal, "failed to persist rotated Redis spec", err)
		}
		return RotateBackingCredentialsResp{
			BackingID:         req.BackingID,
			CredentialVersion: rt.spec.CredentialVersion,
			GraceActive:       true,
			RotatedAt:         time.Now().UTC(),
		}, nil

	case "sqlite":
		prevHex := defaultIfEmpty(req.PrevSecret, rt.spec.Secret)
		prevKey, err := hex.DecodeString(prevHex)
		if err != nil || len(prevKey) != sqlite.CipherKeySize {
			return RotateBackingCredentialsResp{}, rpc.NewError(rpc.CodeInvalidArgument, "invalid previous SQLite hex key")
		}
		newKey, err := hex.DecodeString(newSecret)
		if err != nil || len(newKey) != sqlite.CipherKeySize {
			return RotateBackingCredentialsResp{}, rpc.NewError(rpc.CodeInvalidArgument, "new SQLite secret must be a 64-char hex AES-256-GCM key")
		}
		eng, err := sqlite.OpenEncrypted(rt.spec.DBPath, prevKey)
		if err != nil {
			return RotateBackingCredentialsResp{}, rpc.WrapError(rpc.CodeInternal, "failed to open encrypted SQLite database with current key", err)
		}
		_, rekeyErr := eng.Exec(ctx, fmt.Sprintf("PRAGMA rekey = '%s';", strings.ToLower(newSecret)))
		_ = eng.Close()
		if rekeyErr != nil {
			return RotateBackingCredentialsResp{}, rpc.WrapError(rpc.CodeInternal, "online PRAGMA rekey failed", rekeyErr)
		}
		rt.spec.Secret = strings.ToLower(newSecret)
		rt.spec.CredentialVersion++
		if err := ha.saveBackingSpec(rt.spec); err != nil {
			return RotateBackingCredentialsResp{}, rpc.WrapError(rpc.CodeInternal, "failed to persist rotated SQLite spec", err)
		}
		return RotateBackingCredentialsResp{
			BackingID:         req.BackingID,
			CredentialVersion: rt.spec.CredentialVersion,
			GraceActive:       false,
			RotatedAt:         time.Now().UTC(),
		}, nil

	default:
		return RotateBackingCredentialsResp{}, rpc.NewErrorf(rpc.CodeInternal, "unknown backing engine %q", rt.spec.Engine)
	}
}

func (ha *HostAgent) rpcTeardownBackingService(_ context.Context, req TeardownBackingServiceReq) (TeardownBackingServiceResp, error) {
	if err := validateSafeAgentID(req.BackingID, "backing_id"); err != nil {
		return TeardownBackingServiceResp{}, err
	}
	ha.mu.Lock()
	rt, ok := ha.backingServices[req.BackingID]
	if ok {
		delete(ha.backingServices, req.BackingID)
	}
	ha.mu.Unlock()
	if rt != nil && rt.miniServer != nil {
		_ = rt.miniServer.Close()
	}
	_ = os.RemoveAll(filepath.Join(ha.HostDir, "backing", req.BackingID))
	return TeardownBackingServiceResp{
		BackingID: req.BackingID,
		StoppedAt: time.Now().UTC(),
	}, nil
}

func (ha *HostAgent) rpcRestoreBackingServiceSnapshot(ctx context.Context, req RestoreBackingServiceSnapshotReq) (RestoreBackingServiceSnapshotResp, error) {
	if err := validateSafeAgentID(req.BackingID, "backing_id"); err != nil {
		return RestoreBackingServiceSnapshotResp{}, err
	}
	if len(req.SnapshotBytes) == 0 {
		return RestoreBackingServiceSnapshotResp{}, rpc.NewError(rpc.CodeInvalidArgument, "snapshot_bytes is required")
	}
	sum := sha256.Sum256(req.SnapshotBytes)
	actualSHA := hex.EncodeToString(sum[:])
	if want := strings.ToLower(strings.TrimSpace(req.ExpectedSHA256)); want != "" && want != actualSHA {
		return RestoreBackingServiceSnapshotResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "snapshot SHA-256 mismatch (got %s, want %s)", actualSHA, want)
	}

	ha.mu.Lock()
	defer ha.mu.Unlock()
	rt, ok := ha.backingServices[req.BackingID]
	if !ok || rt == nil {
		return RestoreBackingServiceSnapshotResp{}, rpc.NewErrorf(rpc.CodeNotFound, "backing service %q not found on host", req.BackingID)
	}

	switch rt.spec.Engine {
	case "redis":
		if rt.miniServer == nil {
			return RestoreBackingServiceSnapshotResp{}, rpc.NewError(rpc.CodeConflict, "managed Redis MiniServer is not running")
		}
		if err := rt.miniServer.RestoreSnapshot(req.SnapshotBytes); err != nil {
			return RestoreBackingServiceSnapshotResp{}, rpc.WrapError(rpc.CodeInternal, "failed to restore MiniServer snapshot", err)
		}
		return RestoreBackingServiceSnapshotResp{
			BackingID:     req.BackingID,
			Engine:        "redis",
			RestoredBytes: int64(len(req.SnapshotBytes)),
			KeysRestored:  int(rt.miniServer.Stats().KeysTotal),
			RestoredAt:    time.Now().UTC(),
		}, nil

	case "sqlite":
		snapHex := strings.ToLower(strings.TrimSpace(defaultIfEmpty(req.SnapshotSecret, rt.spec.Secret)))
		snapKey, err := hex.DecodeString(snapHex)
		if err != nil || len(snapKey) != sqlite.CipherKeySize {
			return RestoreBackingServiceSnapshotResp{}, rpc.NewError(rpc.CodeInvalidArgument, "invalid SQLite snapshot hex key")
		}
		tmpPath := rt.spec.DBPath + ".pitr_restore.tmp"
		if err := os.WriteFile(tmpPath, req.SnapshotBytes, 0o600); err != nil {
			return RestoreBackingServiceSnapshotResp{}, rpc.WrapError(rpc.CodeInternal, "failed to stage SQLite PITR snapshot", err)
		}
		// Verify cipher integrity & rekey to current active rt.spec.Secret if credentials rotated since snapshot!
		eng, err := sqlite.OpenEncrypted(tmpPath, snapKey)
		if err != nil {
			_ = os.Remove(tmpPath)
			return RestoreBackingServiceSnapshotResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "failed to open staged SQLite snapshot with snapshot key", err)
		}
		if curHex := strings.ToLower(strings.TrimSpace(rt.spec.Secret)); curHex != "" && curHex != snapHex {
			if _, rErr := eng.Exec(ctx, fmt.Sprintf("PRAGMA rekey = '%s';", curHex)); rErr != nil {
				_ = eng.Close()
				_ = os.Remove(tmpPath)
				return RestoreBackingServiceSnapshotResp{}, rpc.WrapError(rpc.CodeInternal, "failed to rekey restored SQLite snapshot to active key", rErr)
			}
		}
		_ = eng.Close()
		_ = os.Remove(rt.spec.DBPath + "-wal")
		_ = os.Remove(rt.spec.DBPath + "-shm")
		if err := os.Rename(tmpPath, rt.spec.DBPath); err != nil {
			_ = os.Remove(tmpPath)
			return RestoreBackingServiceSnapshotResp{}, rpc.WrapError(rpc.CodeInternal, "failed to swap SQLite PITR snapshot into place", err)
		}
		if rt.spec.DBPath != "" {
			_ = os.Chmod(rt.spec.DBPath, 0o660)
		}
		return RestoreBackingServiceSnapshotResp{
			BackingID:     req.BackingID,
			Engine:        "sqlite",
			RestoredBytes: int64(len(req.SnapshotBytes)),
			RestoredAt:    time.Now().UTC(),
		}, nil

	default:
		return RestoreBackingServiceSnapshotResp{}, rpc.NewErrorf(rpc.CodeInternal, "unknown backing engine %q", rt.spec.Engine)
	}
}
