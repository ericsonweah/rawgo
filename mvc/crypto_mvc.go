package mvc

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/crypto"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// mvcCryptoCipherBridge adapts *crypto.KeyRing (from standalone github.com/ericsonweah/rawgo/primitives/crypto)
// to store.FieldCipherProvider so app.DB and app.Crypto share one unified KeyRing for
// AES-256-GCM / ChaCha20-Poly1305 / XChaCha20-Poly1305 column encryption and HMAC-SHA256 blind indexing.
type mvcCryptoCipherBridge struct {
	ring *crypto.KeyRing
}

func (b *mvcCryptoCipherBridge) PrimaryKeyID() string {
	if b == nil || b.ring == nil {
		return "k1"
	}
	return b.ring.PrimaryKeyID()
}

func (b *mvcCryptoCipherBridge) PrimaryAlgorithmName() string {
	if b == nil || b.ring == nil {
		return string(crypto.AES256GCM)
	}
	return string(b.ring.PrimaryAlgorithm())
}

func (b *mvcCryptoCipherBridge) EncryptField(alg string, plaintext, aad []byte) (string, error) {
	return b.ring.EncryptWithAlgorithm(crypto.Algorithm(alg), plaintext, aad)
}

func (b *mvcCryptoCipherBridge) DecryptField(envelope string, aad []byte) ([]byte, string, string, error) {
	plain, keyID, alg, err := b.ring.Decrypt(envelope, aad)
	return plain, keyID, string(alg), err
}

func (b *mvcCryptoCipherBridge) NeedsFieldRotation(envelope string, targetAlg string) bool {
	return b.ring.NeedsRotation(envelope, crypto.Algorithm(targetAlg))
}

func (b *mvcCryptoCipherBridge) ComputeBlindIndex(indexName, plaintext string) string {
	return b.ring.ComputeBlindIndex(indexName, plaintext)
}

func (b *mvcCryptoCipherBridge) ComputeBlindIndexCandidates(indexName, plaintext string) []string {
	return b.ring.ComputeBlindIndexCandidates(indexName, plaintext)
}

func (b *mvcCryptoCipherBridge) RotateTenantKey(tenantID, newKeyID string, newKey []byte, alg ...string) error {
	if b == nil || b.ring == nil {
		return nil
	}
	var cAlg []crypto.Algorithm
	if len(alg) > 0 && strings.TrimSpace(alg[0]) != "" {
		cAlg = []crypto.Algorithm{crypto.Algorithm(strings.TrimSpace(alg[0]))}
	}
	return b.ring.RotateTenantKey(tenantID, newKeyID, newKey, cAlg...)
}

func (b *mvcCryptoCipherBridge) TenantPrimaryKeyID(tenantID string) string {
	if b == nil || b.ring == nil {
		return "k1"
	}
	tRing, err := b.ring.TenantKeyRing(tenantID)
	if err != nil || tRing == nil {
		return b.ring.PrimaryKeyID()
	}
	return tRing.PrimaryKeyID()
}

func (b *mvcCryptoCipherBridge) TenantPrimaryAlgorithmName(tenantID string) string {
	if b == nil || b.ring == nil {
		return string(crypto.AES256GCM)
	}
	tRing, err := b.ring.TenantKeyRing(tenantID)
	if err != nil || tRing == nil {
		return string(b.ring.PrimaryAlgorithm())
	}
	return string(tRing.PrimaryAlgorithm())
}

func (b *mvcCryptoCipherBridge) EncryptFieldForTenant(tenantID, alg string, plaintext, aad []byte) (string, error) {
	return b.ring.EncryptForTenantWithAlgorithm(tenantID, crypto.Algorithm(alg), plaintext, aad)
}

func (b *mvcCryptoCipherBridge) DecryptFieldForTenant(tenantID, envelope string, aad []byte) ([]byte, string, string, error) {
	plain, keyID, alg, err := b.ring.DecryptForTenant(tenantID, envelope, aad)
	return plain, keyID, string(alg), err
}

func (b *mvcCryptoCipherBridge) NeedsFieldRotationForTenant(tenantID, envelope, targetAlg string) bool {
	return b.ring.NeedsRotationForTenant(tenantID, envelope, crypto.Algorithm(targetAlg))
}

func (b *mvcCryptoCipherBridge) ComputeTenantBlindIndex(tenantID, indexName, plaintext string) string {
	return b.ring.ComputeTenantBlindIndex(tenantID, indexName, plaintext)
}

func (b *mvcCryptoCipherBridge) ComputeTenantBlindIndexCandidates(tenantID, indexName, plaintext string) []string {
	return b.ring.ComputeTenantBlindIndexCandidates(tenantID, indexName, plaintext)
}

// ErrTenantRequired is returned when an operation on a `db:"...,rls"` model is executed
// without an active tenant ID in context (or ForTenant) and without WithRLSBypass / WithoutRLS.
var ErrTenantRequired = store.ErrTenantRequired

// ErrCrossTenantAccess is returned when a query, mutation, or cryptographic verification
// attempts to access or modify a record belonging to a different tenant.
var ErrCrossTenantAccess = store.ErrCrossTenantAccess

// WithTenant returns a derived context carrying the active multi-tenant identifier for Eloquent RLS,
// per-tenant HKDF cryptography, LiveQuery, GraphQL, and Hybrid RAG scoping.
func WithTenant(ctx context.Context, tenantID string) context.Context {
	return store.WithTenant(ctx, tenantID)
}

// TenantFromContext extracts the active tenant ID from ctx, if present and non-empty.
func TenantFromContext(ctx context.Context) (string, bool) {
	return store.TenantFromContext(ctx)
}

// CurrentTenantID returns the active tenant ID from ctx or "" if none is bound.
func CurrentTenantID(ctx context.Context) string {
	return store.CurrentTenantID(ctx)
}

// WithRLSBypass returns a derived context that explicitly bypasses automatic Row-Level Security
// scoping for privileged administrative or background maintenance operations.
func WithRLSBypass(ctx context.Context) context.Context {
	return store.WithRLSBypass(ctx)
}

// IsRLSBypassed reports whether ctx has explicit Row-Level Security bypass enabled.
func IsRLSBypassed(ctx context.Context) bool {
	return store.IsRLSBypassed(ctx)
}

// ForTenant starts a new Eloquent *store.ModelQuery[T] bound to app.DB and explicitly scoped to tenantID.
func ForTenant[T any](app *App, tenantID string) *store.ModelQuery[T] {
	return Model[T](app).ForTenant(tenantID)
}


func (app *App) configureCryptoIntegration(secretBytes []byte, prevSecretBytes [][]byte) error {
	if app == nil {
		return nil
	}
	primaryKey, err := crypto.DeriveSubkey(secretBytes, []byte("rawgo-mvc-crypto-vault"), "rawgo:mvc:crypto:k1", 32)
	if err != nil {
		return err
	}
	ring, err := crypto.NewKeyRing("k1", primaryKey, crypto.AlgAES256GCM)
	if err != nil {
		return err
	}
	for i, prev := range prevSecretBytes {
		if len(prev) == 0 {
			continue
		}
		prevID := "k_prev_" + string(rune('1'+i))
		sub, subErr := crypto.DeriveSubkey(prev, []byte("rawgo-mvc-crypto-vault"), "rawgo:mvc:crypto:"+prevID, 32)
		if subErr == nil {
			_ = ring.AddKey(prevID, sub, crypto.AlgAES256GCM)
		}
	}
	app.Crypto = ring
	if app.DB != nil {
		app.DB.SetCipherProvider(&mvcCryptoCipherBridge{ring: ring})
	}
	return nil
}

// AddEncryptionKey registers an additional encryption & blind-index key version in app.Crypto (and app.DB).
func (app *App) AddEncryptionKey(keyID string, rawKey []byte, alg ...crypto.Algorithm) error {
	if app == nil || app.Crypto == nil {
		return nil
	}
	if err := app.Crypto.AddKey(keyID, rawKey, alg...); err != nil {
		return err
	}
	if app.DB != nil {
		var algStr []string
		if len(alg) > 0 {
			algStr = []string{string(alg[0])}
		}
		_ = app.DB.AddEncryptionKey(keyID, rawKey, algStr...)
	}
	return nil
}

// RotateEncryptionKey adds newKeyID to app.Crypto, promotes it to the active primary key for all new
// column encryptions and blind-index computations, and retains previous keys for zero-downtime decryption and search.
func (app *App) RotateEncryptionKey(newKeyID string, newKey []byte, alg ...crypto.Algorithm) error {
	if app == nil || app.Crypto == nil {
		return nil
	}
	if err := app.Crypto.RotateKey(newKeyID, newKey, alg...); err != nil {
		return err
	}
	if app.DB != nil {
		var algStr []string
		if len(alg) > 0 {
			algStr = []string{string(alg[0])}
		}
		_ = app.DB.RotateEncryptionKey(newKeyID, newKey, algStr...)
	}
	if app.Metrics != nil {
		app.Metrics.Counter("rawgo_crypto_key_rotations_total").Inc()
	}
	if app.Events != nil {
		_ = app.Events.Publish(context.Background(), event.Event{
			Name:   "crypto.key.rotated",
			Source: "crypto",
			Payload: map[string]any{
				"primary_key_id":    app.Crypto.PrimaryKeyID(),
				"primary_algorithm": string(app.Crypto.PrimaryAlgorithm()),
				"key_ids":           app.Crypto.KeyIDs(),
			},
		})
	}
	return nil
}

// RotateModelEncryption re-encrypts all encrypted columns and updates all blind_index columns
// for model T in app.DB under app.Crypto's active primary key and cipher algorithm.
func RotateModelEncryption[T any](ctx context.Context, app *App) (store.KeyRotationReport, error) {
	if app == nil || app.DB == nil {
		return store.KeyRotationReport{}, store.ErrClosed
	}
	report, err := store.RotateModelEncryption[T](ctx, app.DB)
	if err == nil && app.Metrics != nil {
		app.Metrics.Counter("rawgo_crypto_records_rotated_total").Add(int64(report.RecordsRotated))
	}
	return report, err
}

// RotateTableEncryption re-encrypts all encrypted columns and updates all blind_index columns
// for tableName in app.DB under app.Crypto's active primary key and cipher algorithm.
func (app *App) RotateTableEncryption(ctx context.Context, tableName string) (store.KeyRotationReport, error) {
	if app == nil || app.DB == nil {
		return store.KeyRotationReport{}, store.ErrClosed
	}
	report, err := app.DB.RotateTableEncryption(ctx, tableName)
	if err == nil && app.Metrics != nil {
		app.Metrics.Counter("rawgo_crypto_records_rotated_total").Add(int64(report.RecordsRotated))
	}
	return report, err
}

// TenantKeyRing returns the HKDF-derived per-tenant *crypto.KeyRing for tenantID from app.Crypto.
func (app *App) TenantKeyRing(tenantID string) (*crypto.KeyRing, error) {
	if app == nil || app.Crypto == nil {
		return nil, store.ErrClosed
	}
	return app.Crypto.TenantKeyRing(tenantID)
}

// RotateTenantEncryptionKey rotates the active encryption and blind-index key specifically for tenantID
// without modifying other tenants' keys.
func (app *App) RotateTenantEncryptionKey(tenantID, newKeyID string, newKey []byte, alg ...crypto.Algorithm) error {
	if app == nil || app.Crypto == nil {
		return nil
	}
	if err := app.Crypto.RotateTenantKey(tenantID, newKeyID, newKey, alg...); err != nil {
		return err
	}
	if app.DB != nil {
		var algStr []string
		if len(alg) > 0 {
			algStr = []string{string(alg[0])}
		}
		_ = app.DB.RotateTenantEncryptionKey(tenantID, newKeyID, newKey, algStr...)
	}
	if app.Metrics != nil {
		app.Metrics.Counter("rawgo_crypto_key_rotations_total").Inc()
	}
	if app.Events != nil {
		tRing, _ := app.Crypto.TenantKeyRing(tenantID)
		var keyIDs []string
		var primaryID, primaryAlg string
		if tRing != nil {
			keyIDs = tRing.KeyIDs()
			primaryID = tRing.PrimaryKeyID()
			primaryAlg = string(tRing.PrimaryAlgorithm())
		}
		_ = app.Events.Publish(context.Background(), event.Event{
			Name:   "crypto.tenant_key.rotated",
			Source: "crypto",
			Payload: map[string]any{
				"tenant_id":         strings.TrimSpace(tenantID),
				"primary_key_id":    primaryID,
				"primary_algorithm": primaryAlg,
				"key_ids":           keyIDs,
			},
		})
	}
	return nil
}

// RotateTenantModelEncryption re-encrypts all encrypted columns and recomputes all blind_index columns
// belonging to tenantID on model T in app.DB using tenantID's active primary key and algorithm.
func RotateTenantModelEncryption[T any](ctx context.Context, app *App, tenantID string) (store.KeyRotationReport, error) {
	if app == nil || app.DB == nil {
		return store.KeyRotationReport{}, store.ErrClosed
	}
	report, err := store.RotateTenantModelEncryption[T](ctx, app.DB, tenantID)
	if err == nil && app.Metrics != nil {
		app.Metrics.Counter("rawgo_crypto_records_rotated_total").Add(int64(report.RecordsRotated))
	}
	return report, err
}

// RotateTenantTableEncryption re-encrypts all encrypted columns and recomputes all blind_index columns
// belonging to tenantID on tableName in app.DB using tenantID's active primary key and algorithm.
func (app *App) RotateTenantTableEncryption(ctx context.Context, tenantID, tableName string) (store.KeyRotationReport, error) {
	if app == nil || app.DB == nil {
		return store.KeyRotationReport{}, store.ErrClosed
	}
	report, err := app.DB.RotateTenantTableEncryption(ctx, tenantID, tableName)
	if err == nil && app.Metrics != nil {
		app.Metrics.Counter("rawgo_crypto_records_rotated_total").Add(int64(report.RecordsRotated))
	}
	return report, err
}

// ComputeBlindIndex computes the active primary-key blind index token for (tableName, blindCol, plaintext).
func (app *App) ComputeBlindIndex(tableName, blindCol, plaintext string) string {
	if app == nil || app.DB == nil {
		return ""
	}
	return app.DB.ComputeBlindIndex(tableName, blindCol, plaintext)
}

// ComputeBlindIndexCandidates returns all candidate blind index tokens across active and historical keys in app.Crypto.
func (app *App) ComputeBlindIndexCandidates(tableName, blindCol, plaintext string) []string {
	if app == nil || app.DB == nil {
		return nil
	}
	return app.DB.ComputeBlindIndexCandidates(tableName, blindCol, plaintext)
}

// ComputeTenantBlindIndex computes the active primary-key blind index token isolated to tenantID's HKDF subkey.
func (app *App) ComputeTenantBlindIndex(tenantID, tableName, blindCol, plaintext string) string {
	if app == nil || app.DB == nil {
		return ""
	}
	return app.DB.ComputeBlindIndexForTenant(tenantID, tableName, blindCol, plaintext)
}

// ComputeTenantBlindIndexCandidates returns all candidate blind index tokens across active and historical keys for tenantID.
func (app *App) ComputeTenantBlindIndexCandidates(tenantID, tableName, blindCol, plaintext string) []string {
	if app == nil || app.DB == nil {
		return nil
	}
	return app.DB.ComputeBlindIndexCandidatesForTenant(tenantID, tableName, blindCol, plaintext)
}

// CryptoStatusSnapshot returns the current state of app.Crypto's KeyRing.
func (app *App) CryptoStatusSnapshot() map[string]any {
	if app == nil || app.Crypto == nil {
		return map[string]any{"ok": false}
	}
	return map[string]any{
		"ok":                true,
		"primary_key_id":    app.Crypto.PrimaryKeyID(),
		"primary_algorithm": string(app.Crypto.PrimaryAlgorithm()),
		"key_ids":           app.Crypto.KeyIDs(),
		"supported_ciphers": []string{
			string(crypto.AES256GCM),
			string(crypto.ChaCha20Poly1305),
			string(crypto.XChaCha20Poly1305),
		},
	}
}

type cryptoRotateRequest struct {
	TenantID  string   `json:"tenant_id,omitempty"`
	KeyID     string   `json:"key_id"`
	KeySecret string   `json:"key_secret"`
	Algorithm string   `json:"algorithm,omitempty"`
	Tables    []string `json:"tables,omitempty"`
}

func (app *App) handleCryptoRotatePayload(ctx context.Context, rawJSON []byte) (map[string]any, error) {
	var req cryptoRotateRequest
	if len(rawJSON) > 0 {
		if err := json.Unmarshal(rawJSON, &req); err != nil {
			return nil, err
		}
	}
	tenantID := strings.TrimSpace(req.TenantID)
	if tenantID == "" {
		tenantID = store.CurrentTenantID(ctx)
	}
	if strings.TrimSpace(req.KeyID) != "" && strings.TrimSpace(req.KeySecret) != "" {
		var alg []crypto.Algorithm
		if strings.TrimSpace(req.Algorithm) != "" {
			alg = []crypto.Algorithm{crypto.Algorithm(strings.TrimSpace(req.Algorithm))}
		}
		if tenantID != "" {
			if err := app.RotateTenantEncryptionKey(tenantID, req.KeyID, []byte(req.KeySecret), alg...); err != nil {
				return nil, err
			}
		} else {
			if err := app.RotateEncryptionKey(req.KeyID, []byte(req.KeySecret), alg...); err != nil {
				return nil, err
			}
		}
	}
	var reports []store.KeyRotationReport
	for _, tbl := range req.Tables {
		clean := strings.TrimSpace(tbl)
		if clean == "" {
			continue
		}
		var rep store.KeyRotationReport
		var err error
		if tenantID != "" {
			rep, err = app.RotateTenantTableEncryption(ctx, tenantID, clean)
		} else {
			rep, err = app.RotateTableEncryption(ctx, clean)
		}
		if err != nil {
			return nil, err
		}
		reports = append(reports, rep)
	}
	res := app.CryptoStatusSnapshot()
	if tenantID != "" {
		res["tenant_id"] = tenantID
		if tRing, err := app.TenantKeyRing(tenantID); err == nil && tRing != nil {
			res["primary_key_id"] = tRing.PrimaryKeyID()
			res["primary_algorithm"] = string(tRing.PrimaryAlgorithm())
			res["key_ids"] = tRing.KeyIDs()
		}
	}
	res["reports"] = reports
	return res, nil
}

type cryptoBlindIndexRequest struct {
	TenantID  string `json:"tenant_id,omitempty"`
	Table     string `json:"table"`
	Column    string `json:"column"`
	Plaintext string `json:"plaintext"`
}

func (app *App) handleCryptoBlindIndexPayload(ctx context.Context, rawJSON []byte) (map[string]any, error) {
	var req cryptoBlindIndexRequest
	if err := json.Unmarshal(rawJSON, &req); err != nil {
		return nil, err
	}
	col := strings.TrimSpace(req.Column)
	if col == "" {
		col = "value_bidx"
	}
	tenantID := strings.TrimSpace(req.TenantID)
	if tenantID == "" {
		tenantID = store.CurrentTenantID(ctx)
	}
	if tenantID != "" {
		primaryKeyID := app.Crypto.PrimaryKeyID()
		if tRing, err := app.TenantKeyRing(tenantID); err == nil && tRing != nil {
			primaryKeyID = tRing.PrimaryKeyID()
		}
		return map[string]any{
			"ok":             true,
			"tenant_id":      tenantID,
			"table":          strings.TrimSpace(req.Table),
			"column":         col,
			"primary_key_id": primaryKeyID,
			"blind_index":    app.ComputeTenantBlindIndex(tenantID, req.Table, col, req.Plaintext),
			"candidates":     app.ComputeTenantBlindIndexCandidates(tenantID, req.Table, col, req.Plaintext),
		}, nil
	}
	return map[string]any{
		"ok":             true,
		"table":          strings.TrimSpace(req.Table),
		"column":         col,
		"primary_key_id": app.Crypto.PrimaryKeyID(),
		"blind_index":    app.ComputeBlindIndex(req.Table, col, req.Plaintext),
		"candidates":     app.ComputeBlindIndexCandidates(req.Table, col, req.Plaintext),
	}, nil
}

func extractUnifiedTenantFromMap(meta map[string]string) string {
	if len(meta) == 0 {
		return ""
	}
	for _, k := range []string{"x-tenant-id", "tenant_id", "X-Tenant-ID", "x-rawgo-tenant", "X-RawGo-Tenant"} {
		if v := strings.TrimSpace(meta[k]); v != "" {
			return v
		}
	}
	return ""
}

func (app *App) configureCryptoUnifiedRoutes(srv *rawunified.Server) {
	if app == nil {
		return
	}
	if app.Router != nil {
		statusHandler := func(w http.ResponseWriter, _ *http.Request) {
			_ = rawunified.JSON(w, http.StatusOK, app.CryptoStatusSnapshot())
		}
		rotateHandler := func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if err != nil {
				_ = rawunified.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			res, err := app.handleCryptoRotatePayload(r.Context(), body)
			if err != nil {
				_ = rawunified.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			_ = rawunified.JSON(w, http.StatusOK, res)
		}
		blindIndexHandler := func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if err != nil {
				_ = rawunified.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			res, err := app.handleCryptoBlindIndexPayload(r.Context(), body)
			if err != nil {
				_ = rawunified.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			_ = rawunified.JSON(w, http.StatusOK, res)
		}
		app.Router.Get("/_rawgo/crypto/status", statusHandler)
		app.Router.Post("/_rawgo/crypto/rotate", rotateHandler)
		app.Router.Post("/_rawgo/crypto/blind-index", blindIndexHandler)
		app.Router.Get("/api/crypto/status", statusHandler)
		app.Router.Post("/api/crypto/rotate", rotateHandler)
		app.Router.Post("/api/crypto/blind-index", blindIndexHandler)
	}
	if srv == nil {
		return
	}

	// Install Multiprotocol Tenant Context Extraction Middleware across WebSocket, TCP, and UDP.
	srv.WS().Use(func(next rawunified.WSHandlerFunc) rawunified.WSHandlerFunc {
		return func(c *rawunified.WSContext) error {
			env := c.Envelope()
			tenantID := extractUnifiedTenantFromMap(env.Meta)
			if tenantID == "" && c.Session() != nil {
				tenantID = extractUnifiedTenantFromMap(c.Session().Metadata())
			}
			if tenantID == "" && len(env.Payload) > 0 && env.Payload[0] == '{' {
				var rawMap map[string]any
				if err := json.Unmarshal(env.Payload, &rawMap); err == nil {
					if tid, ok := rawMap["tenant_id"].(string); ok && strings.TrimSpace(tid) != "" {
						tenantID = strings.TrimSpace(tid)
					} else if tid, ok := rawMap["x-tenant-id"].(string); ok && strings.TrimSpace(tid) != "" {
						tenantID = strings.TrimSpace(tid)
					}
				}
			}
			if tenantID != "" {
				c.SetContext(store.WithTenant(c.Context(), tenantID))
				c.SetResponseMeta("x-tenant-id", tenantID)
			}
			return next(c)
		}
	})

	_ = srv.TCP().Use(func(next rawunified.TCPHandler) rawunified.TCPHandler {
		return func(c *rawunified.TCPContext) error {
			var meta map[string]string
			if c.Envelope != nil {
				meta = c.Envelope.Meta
			}
			tenantID := extractUnifiedTenantFromMap(meta)
			if tenantID != "" {
				c.SetContext(store.WithTenant(c.Context(), tenantID))
				c.SetResponseMeta("x-tenant-id", tenantID)
			}
			return next(c)
		}
	})

	srv.UDP().Use(func(next rawunified.UDPHandler) rawunified.UDPHandler {
		return func(c *rawunified.UDPContext) error {
			var meta map[string]string
			if c.Envelope != nil {
				meta = c.Envelope.Metadata
			}
			tenantID := extractUnifiedTenantFromMap(meta)
			if tenantID != "" {
				c.SetContext(store.WithTenant(c.Context(), tenantID))
				c.SetResponseMeta("x-tenant-id", tenantID)
			}
			return next(c)
		}
	})

	srv.WS().On("crypto.status", func(c *rawunified.WSContext) error {
		return c.Reply(200, app.CryptoStatusSnapshot())
	})
	srv.WS().On("crypto.rotate", func(c *rawunified.WSContext) error {
		var req cryptoRotateRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		raw, _ := json.Marshal(req)
		res, err := app.handleCryptoRotatePayload(c.Context(), raw)
		if err != nil {
			return c.ReplyError(400, "CRYPTO_ROTATE_FAILED", err.Error())
		}
		return c.Reply(200, res)
	})
	srv.WS().On("crypto.blind_index", func(c *rawunified.WSContext) error {
		var req cryptoBlindIndexRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		raw, _ := json.Marshal(req)
		res, err := app.handleCryptoBlindIndexPayload(c.Context(), raw)
		if err != nil {
			return c.ReplyError(400, "CRYPTO_BLIND_INDEX_FAILED", err.Error())
		}
		return c.Reply(200, res)
	})

	srv.TCP().Route("CRYPTO.STATUS", func(c *rawunified.TCPContext) error {
		return c.ReplyJSON(200, app.CryptoStatusSnapshot())
	})
	srv.TCP().Route("CRYPTO.ROTATE", func(c *rawunified.TCPContext) error {
		res, err := app.handleCryptoRotatePayload(c.Context(), c.Envelope.Payload)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, res)
	})
	srv.TCP().Route("CRYPTO.BLIND_INDEX", func(c *rawunified.TCPContext) error {
		res, err := app.handleCryptoBlindIndexPayload(c.Context(), c.Envelope.Payload)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, res)
	})

	srv.UDP().Route("CRYPTO.STATUS", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		return c.ReplyJSON(rawunified.UDPStatusOK, app.CryptoStatusSnapshot())
	})
	srv.UDP().Route("CRYPTO.ROTATE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		res, err := app.handleCryptoRotatePayload(c.Context(), c.Payload)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, res)
	})
	srv.UDP().Route("CRYPTO.BLIND_INDEX", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		res, err := app.handleCryptoBlindIndexPayload(c.Context(), c.Payload)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, res)
	})
}

// EncryptStreamAEAD encrypts an unbounded io.Reader stream into dst using authenticated chunked AEAD (crypto v0.2.0).
func (app *App) EncryptStreamAEAD(dst io.Writer, src io.Reader, key, streamAAD []byte, cfg crypto.StreamAEADConfig) (int64, error) {
	return crypto.EncryptStreamAEAD(dst, src, key, streamAAD, cfg)
}

// DecryptStreamAEAD verifies and decrypts an authenticated chunked AEAD stream from src into dst (crypto v0.2.0).
func (app *App) DecryptStreamAEAD(dst io.Writer, src io.Reader, key, streamAAD []byte) (int64, error) {
	return crypto.DecryptStreamAEAD(dst, src, key, streamAAD)
}

// NewCryptoKeyHierarchy derives a tenant-, purpose-, and epoch-scoped HKDF-SHA256 KeyHierarchy (crypto v0.2.0).
func (app *App) NewCryptoKeyHierarchy(masterKey, salt []byte) (*crypto.KeyHierarchy, error) {
	return crypto.NewKeyHierarchy(masterKey, salt)
}

