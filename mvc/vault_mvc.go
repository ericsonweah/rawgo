package mvc

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/vault"
)

// VaultManager integrates primitives/vault (GF(2^8) Shamir secret sharing, hardware/enclave-style
// envelope encryption KMS with automated DEK/KEK key-rotation epochs, dynamic short-lived leases,
// Pedersen homomorphic commitments, and tamper-evident audit logging) into mvc.App.
type VaultManager struct {
	app             *App
	Engine          *vault.Vault
	BootstrapShares []vault.Share
}

func (app *App) configureVaultIntegration() error {
	var v *vault.Vault
	var shares []vault.Share
	var err error

	if strings.TrimSpace(app.DataDir) != "" {
		vaultDir := filepath.Join(app.DataDir, "vault")
		v, err = vault.Open(vaultDir)
		if err != nil {
			return err
		}
		autoSealPath := filepath.Join(vaultDir, "auto_unseal.enc")
		st := v.Status()
		if !st.Initialized {
			shares, err = v.Initialize(3, 5)
			if err != nil {
				return err
			}
			if _, err := v.CreateKey("default-app-kek"); err != nil {
				return err
			}
			if !app.disableAutoVaultUnseal && app.AESCipher != nil {
				if rawShares, merr := json.Marshal(shares[:3]); merr == nil {
					if enc, serr := app.AESCipher.Seal(rawShares, []byte("mvc:vault:auto-unseal:v1")); serr == nil {
						_ = os.WriteFile(autoSealPath, []byte(enc), 0o600)
					}
				}
			}
		} else if st.Sealed && !app.disableAutoVaultUnseal && app.AESCipher != nil {
			if rawEnc, rerr := os.ReadFile(autoSealPath); rerr == nil {
				if pt, oerr := app.AESCipher.Open(strings.TrimSpace(string(rawEnc)), []byte("mvc:vault:auto-unseal:v1")); oerr == nil {
					var savedShares []vault.Share
					if json.Unmarshal(pt, &savedShares) == nil {
						for _, sh := range savedShares {
							if unsealed, _, uerr := v.SubmitUnsealShare(sh); uerr == nil && unsealed {
								break
							}
						}
						shares = savedShares
					}
				}
			}
		}
	} else {
		v = vault.New()
		shares, err = v.Initialize(3, 5)
		if err != nil {
			return err
		}
		if _, err := v.CreateKey("default-app-kek"); err != nil {
			return err
		}
	}

	vm := &VaultManager{
		app:             app,
		Engine:          v,
		BootstrapShares: shares,
	}
	app.Vault = vm
	app.registerVaultRoutes()
	return nil
}

// InjectSecretIntoConfig reads a secret map from the Vault, logs the injection event,
// and injects key-value pairs into app.Config for audit-logged runtime secret consumption.
func (vm *VaultManager) InjectSecretIntoConfig(secretPath, configPrefix string) (map[string]string, error) {
	sec, err := vm.Engine.GetSecret(secretPath)
	if err != nil {
		return nil, err
	}
	if vm.app != nil && vm.app.Config != nil {
		for k, val := range sec {
			vm.app.Config.Set(configPrefix+"."+k, val)
		}
	}
	if vm.app != nil {
		ctx := context.Background()
		payload := map[string]any{
			"secret_path":   secretPath,
			"config_prefix": configPrefix,
			"keys_injected": len(sec),
		}
		if vm.app.Events != nil {
			_ = vm.app.Events.Publish(ctx, event.Event{
				Name:    "vault.secret_injected",
				Payload: payload,
			})
		}
		vm.app.PublishLiveEnvelope(ctx, "vault", "vault.secret_injected", "vault", payload)
	}
	return sec, nil
}

func (app *App) registerVaultRoutes() {
	if app == nil || app.Router == nil || app.Vault == nil {
		return
	}

	statusHandler := func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"status":      app.Vault.Engine.Status(),
			"audit_valid": app.Vault.Engine.VerifyAuditChain(),
		})
	}

	encryptHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			KeyName   string `json:"key_name"`
			Plaintext string `json:"plaintext"`
			AAD       string `json:"aad"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if req.KeyName == "" {
			req.KeyName = "default-app-kek"
		}
		_, _ = app.Vault.Engine.CreateKey(req.KeyName)
		env, err := app.Vault.Engine.EncryptEnvelope(req.KeyName, []byte(req.Plaintext), []byte(req.AAD))
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "envelope": env})
	}

	decryptHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Envelope vault.EnvelopeCiphertext `json:"envelope"`
			AAD      string                   `json:"aad"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		pt, err := app.Vault.Engine.DecryptEnvelope(req.Envelope, []byte(req.AAD))
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "plaintext": string(pt)})
	}

	rotateHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			KeyName string `json:"key_name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		info, err := app.Vault.Engine.RotateKey(req.KeyName)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "key": info})
	}

	leaseHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Path        string `json:"path"`
			ClientID    string `json:"client_id"`
			TTLSeconds  int    `json:"ttl_seconds"`
			MaxRenewals int    `json:"max_renewals"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		ttl := time.Duration(req.TTLSeconds) * time.Second
		if ttl <= 0 {
			ttl = 60 * time.Second
		}
		lease, err := app.Vault.Engine.IssueSecretLease(req.Path, req.ClientID, ttl, req.MaxRenewals)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "lease": lease})
	}

	auditHandler := func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"valid":   app.Vault.Engine.VerifyAuditChain(),
			"entries": app.Vault.Engine.AuditLog(),
		})
	}

	for _, prefix := range []string{"/_rawgo/vault", "/api/vault"} {
		app.Router.Get(prefix+"/status", statusHandler)
		app.Router.Post(prefix+"/encrypt", encryptHandler)
		app.Router.Post(prefix+"/decrypt", decryptHandler)
		app.Router.Post(prefix+"/rotate", rotateHandler)
		app.Router.Post(prefix+"/lease", leaseHandler)
		app.Router.Get(prefix+"/audit", auditHandler)
	}

	if app.UnifiedServer != nil {
		app.UnifiedServer.WS().On("vault.status", func(c *rawunified.WSContext) error {
			return c.Reply(200, map[string]any{
				"ok":          true,
				"status":      app.Vault.Engine.Status(),
				"audit_valid": app.Vault.Engine.VerifyAuditChain(),
			})
		})
	}
}
