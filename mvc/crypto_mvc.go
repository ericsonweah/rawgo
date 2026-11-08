package mvc

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"rawgo.local/primitives/crypto"
	"rawgo.local/primitives/event"
	"rawgo.local/primitives/store"
	rawunified "rawgo.local/primitives/unified"
)

// mvcCryptoCipherBridge adapts *crypto.KeyRing (from standalone rawgo.local/primitives/crypto)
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
	if strings.TrimSpace(req.KeyID) != "" && strings.TrimSpace(req.KeySecret) != "" {
		var alg []crypto.Algorithm
		if strings.TrimSpace(req.Algorithm) != "" {
			alg = []crypto.Algorithm{crypto.Algorithm(strings.TrimSpace(req.Algorithm))}
		}
		if err := app.RotateEncryptionKey(req.KeyID, []byte(req.KeySecret), alg...); err != nil {
			return nil, err
		}
	}
	var reports []store.KeyRotationReport
	for _, tbl := range req.Tables {
		clean := strings.TrimSpace(tbl)
		if clean == "" {
			continue
		}
		rep, err := app.RotateTableEncryption(ctx, clean)
		if err != nil {
			return nil, err
		}
		reports = append(reports, rep)
	}
	res := app.CryptoStatusSnapshot()
	res["reports"] = reports
	return res, nil
}

type cryptoBlindIndexRequest struct {
	Table     string `json:"table"`
	Column    string `json:"column"`
	Plaintext string `json:"plaintext"`
}

func (app *App) handleCryptoBlindIndexPayload(rawJSON []byte) (map[string]any, error) {
	var req cryptoBlindIndexRequest
	if err := json.Unmarshal(rawJSON, &req); err != nil {
		return nil, err
	}
	col := strings.TrimSpace(req.Column)
	if col == "" {
		col = "value_bidx"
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
			res, err := app.handleCryptoBlindIndexPayload(body)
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
		res, err := app.handleCryptoBlindIndexPayload(raw)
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
		res, err := app.handleCryptoBlindIndexPayload(c.Envelope.Payload)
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
		res, err := app.handleCryptoBlindIndexPayload(c.Payload)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, res)
	})
}
