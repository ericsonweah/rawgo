package auth

import (
	"bytes"
	"context"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

var webAuthnPRFSaltDomainPrefix = []byte("WebAuthn PRF\x00")

// WebAuthnPRFValues holds raw binary salt inputs (`first` and optional `second` for key rotation)
// for the WebAuthn Level 3 `prf` extension (§10.1.4).
type WebAuthnPRFValues struct {
	First  []byte
	Second []byte
}

// WebAuthnPRFValuesJSON is the W3C WebAuthn Level 3 JSON representation (`AuthenticationExtensionsPRFValues`)
// using unpadded Base64URL strings.
type WebAuthnPRFValuesJSON struct {
	First  string `json:"first"`
	Second string `json:"second,omitempty"`
}

// WebAuthnPRFInputsJSON is the W3C WebAuthn Level 3 JSON representation (`AuthenticationExtensionsPRFInputs`)
// carried under `extensions.prf` in creation and request options.
type WebAuthnPRFInputsJSON struct {
	Eval             *WebAuthnPRFValuesJSON           `json:"eval,omitempty"`
	EvalByCredential map[string]WebAuthnPRFValuesJSON `json:"evalByCredential,omitempty"`
}

// AuthenticationExtensionsClientInputsJSON represents W3C WebAuthn Level 3 `extensions` client inputs.
type AuthenticationExtensionsClientInputsJSON struct {
	PRF *WebAuthnPRFInputsJSON `json:"prf,omitempty"`
}

// WebAuthnPRFResult holds the parsed and validated `clientExtensionResults.prf` output from a
// WebAuthn registration or authentication ceremony.
type WebAuthnPRFResult struct {
	Enabled bool   `json:"enabled"`
	First   []byte `json:"first,omitempty"`
	Second  []byte `json:"second,omitempty"`
}

// String redacts secret PRF output bytes when formatting WebAuthnPRFResult.
func (r WebAuthnPRFResult) String() string {
	return fmt.Sprintf("WebAuthnPRFResult{Enabled:%t, First:\"[REDACTED]\", Second:\"[REDACTED]\"}", r.Enabled)
}

// GoString redacts secret PRF output bytes when formatting with %#v.
func (r WebAuthnPRFResult) GoString() string {
	return r.String()
}

// Clone returns a deep copy of WebAuthnPRFResult.
func (r *WebAuthnPRFResult) Clone() *WebAuthnPRFResult {
	if r == nil {
		return nil
	}
	return &WebAuthnPRFResult{
		Enabled: r.Enabled,
		First:   bytes.Clone(r.First),
		Second:  bytes.Clone(r.Second),
	}
}

// PasskeyRegistrationResult bundles the persisted PasskeyRecord together with any WebAuthn extension outputs.
type PasskeyRegistrationResult struct {
	Passkey *PasskeyRecord     `json:"passkey"`
	PRF     *WebAuthnPRFResult `json:"prf,omitempty"`
}

// PasskeyLoginResult bundles the authenticated LoginResult together with any WebAuthn extension outputs.
type PasskeyLoginResult struct {
	Login *LoginResult       `json:"login"`
	PRF   *WebAuthnPRFResult `json:"prf,omitempty"`
}

// ConditionalPasskeyLoginOptionsJSON wraps discoverable passkey request options with `mediation: "conditional"`
// for autofill-assisted Passkey Conditional UI (`<input autocomplete="username webauthn">`).
type ConditionalPasskeyLoginOptionsJSON struct {
	Mediation string                                 `json:"mediation"`
	PublicKey *PublicKeyCredentialRequestOptionsJSON `json:"publicKey"`
}

// ComputeWebAuthnPRFSalt computes `SHA-256("WebAuthn PRF\x00" || domainInput)` per WebAuthn Level 3 §10.1.4.
func ComputeWebAuthnPRFSalt(domainInput []byte) [32]byte {
	var out [32]byte
	h := sha256.New()
	_, _ = h.Write(webAuthnPRFSaltDomainPrefix)
	_, _ = h.Write(domainInput)
	h.Sum(out[:0])
	return out
}

// DeriveWebAuthnPRFKey derives `length` bytes of symmetric key material from a 32-byte WebAuthn PRF output
// using RFC 5869 HKDF-SHA-256 (`crypto/hkdf`) and application-specific `info` context binding.
func DeriveWebAuthnPRFKey(prfOutput []byte, info string, length int) ([]byte, error) {
	if len(prfOutput) < 32 {
		return nil, fmt.Errorf("%w: prfOutput must be at least 32 bytes", ErrWebAuthnPRFInvalid)
	}
	if length <= 0 || length > 255*sha256.Size {
		return nil, fmt.Errorf("%w: invalid HKDF key length %d", ErrWebAuthnPRFInvalid, length)
	}
	key, err := hkdf.Key(sha256.New, prfOutput, nil, info, length)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrWebAuthnPRFInvalid, err)
	}
	return key, nil
}

func buildRegistrationExtensionsJSON(opts PasskeyRegistrationOptions) (*AuthenticationExtensionsClientInputsJSON, error) {
	if len(opts.PRFEvalSecond) > 0 && len(opts.PRFEvalFirst) == 0 {
		return nil, fmt.Errorf("%w: PRFEvalSecond requires PRFEvalFirst", ErrWebAuthnPRFInvalid)
	}
	if !opts.EnablePRF && len(opts.PRFEvalFirst) == 0 {
		return nil, nil
	}
	prfIn := &WebAuthnPRFInputsJSON{}
	if len(opts.PRFEvalFirst) > 0 {
		ev := &WebAuthnPRFValuesJSON{
			First: base64.RawURLEncoding.EncodeToString(opts.PRFEvalFirst),
		}
		if len(opts.PRFEvalSecond) > 0 {
			ev.Second = base64.RawURLEncoding.EncodeToString(opts.PRFEvalSecond)
		}
		prfIn.Eval = ev
	}
	return &AuthenticationExtensionsClientInputsJSON{PRF: prfIn}, nil
}

func buildLoginExtensionsJSON(opts PasskeyLoginOptions, hasAllowCredentials bool) (*AuthenticationExtensionsClientInputsJSON, error) {
	if len(opts.PRFEvalSecond) > 0 && len(opts.PRFEvalFirst) == 0 {
		return nil, fmt.Errorf("%w: PRFEvalSecond requires PRFEvalFirst", ErrWebAuthnPRFInvalid)
	}
	if len(opts.PRFEvalByCredential) > 0 && (opts.ConditionalMediation || !hasAllowCredentials) {
		return nil, fmt.Errorf("%w: PRFEvalByCredential requires non-empty allowCredentials and cannot be combined with ConditionalMediation", ErrWebAuthnPRFInvalid)
	}
	if !opts.EnablePRF && len(opts.PRFEvalFirst) == 0 && len(opts.PRFEvalByCredential) == 0 {
		return nil, nil
	}

	prfIn := &WebAuthnPRFInputsJSON{}
	if len(opts.PRFEvalFirst) > 0 {
		ev := &WebAuthnPRFValuesJSON{
			First: base64.RawURLEncoding.EncodeToString(opts.PRFEvalFirst),
		}
		if len(opts.PRFEvalSecond) > 0 {
			ev.Second = base64.RawURLEncoding.EncodeToString(opts.PRFEvalSecond)
		}
		prfIn.Eval = ev
	}
	if len(opts.PRFEvalByCredential) > 0 {
		byCred := make(map[string]WebAuthnPRFValuesJSON, len(opts.PRFEvalByCredential))
		for rawCredID, vals := range opts.PRFEvalByCredential {
			credID := normalizeBase64URLID(rawCredID)
			if credID == "" || len(vals.First) == 0 {
				return nil, ErrWebAuthnPRFInvalid
			}
			entry := WebAuthnPRFValuesJSON{
				First: base64.RawURLEncoding.EncodeToString(vals.First),
			}
			if len(vals.Second) > 0 {
				entry.Second = base64.RawURLEncoding.EncodeToString(vals.Second)
			}
			byCred[credID] = entry
		}
		prfIn.EvalByCredential = byCred
	}
	return &AuthenticationExtensionsClientInputsJSON{PRF: prfIn}, nil
}

type rawClientExtensionResultsEnvelope struct {
	ClientExtensionResults *struct {
		PRF *struct {
			Enabled *bool `json:"enabled,omitempty"`
			Results *struct {
				First  string `json:"first,omitempty"`
				Second string `json:"second,omitempty"`
			} `json:"results,omitempty"`
			First  string `json:"first,omitempty"`
			Second string `json:"second,omitempty"`
		} `json:"prf,omitempty"`
	} `json:"clientExtensionResults,omitempty"`
}

func parseWebAuthnClientPRFOutput(credentialJSON []byte) (*WebAuthnPRFResult, error) {
	var env rawClientExtensionResultsEnvelope
	if err := json.Unmarshal(credentialJSON, &env); err != nil {
		return nil, ErrPasskeyInvalidAttestation
	}
	if env.ClientExtensionResults == nil || env.ClientExtensionResults.PRF == nil {
		return nil, nil
	}
	rawPRF := env.ClientExtensionResults.PRF
	rawFirst := strings.TrimSpace(rawPRF.First)
	rawSecond := strings.TrimSpace(rawPRF.Second)
	if rawPRF.Results != nil {
		rawFirst = strings.TrimSpace(rawPRF.Results.First)
		rawSecond = strings.TrimSpace(rawPRF.Results.Second)
	}

	if rawSecond != "" && rawFirst == "" {
		return nil, ErrWebAuthnPRFInvalid
	}

	var firstBytes, secondBytes []byte
	if rawFirst != "" {
		var err error
		firstBytes, err = decodePRFOutputBytes(rawFirst)
		if err != nil {
			return nil, err
		}
	}
	if rawSecond != "" {
		var err error
		secondBytes, err = decodePRFOutputBytes(rawSecond)
		if err != nil {
			return nil, err
		}
	}

	enabled := len(firstBytes) == 32
	if rawPRF.Enabled != nil {
		enabled = *rawPRF.Enabled
	}

	return &WebAuthnPRFResult{
		Enabled: enabled,
		First:   firstBytes,
		Second:  secondBytes,
	}, nil
}

func decodePRFOutputBytes(raw string) ([]byte, error) {
	clean := normalizeBase64URLID(raw)
	if clean == "" {
		return nil, ErrWebAuthnPRFInvalid
	}
	decoded, err := base64.RawURLEncoding.DecodeString(clean)
	if err != nil || len(decoded) != 32 {
		return nil, ErrWebAuthnPRFInvalid
	}
	return decoded, nil
}

// BeginConditionalPasskeyLogin generates discoverable-credential WebAuthn request options with
// `allowCredentials` omitted and wraps them with `mediation: "conditional"` for Passkey Conditional UI.
func (a *Authenticator) BeginConditionalPasskeyLogin(ctx context.Context, opts PasskeyLoginOptions) (*ConditionalPasskeyLoginOptionsJSON, error) {
	opts.ConditionalMediation = true
	opts.AccountID = ""
	pkOpts, err := a.BeginPasskeyLogin(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &ConditionalPasskeyLoginOptionsJSON{
		Mediation: "conditional",
		PublicKey: pkOpts,
	}, nil
}

// FinishPasskeyRegistrationWithExtensions verifies a WebAuthn registration ceremony and returns both
// the stored PasskeyRecord and any validated `clientExtensionResults.prf` output.
func (a *Authenticator) FinishPasskeyRegistrationWithExtensions(
	ctx context.Context,
	accountID string,
	credentialJSON []byte,
	optionalLabel string,
) (*PasskeyRegistrationResult, error) {
	rec, prfOut, err := a.finishPasskeyRegistrationCore(ctx, accountID, credentialJSON, optionalLabel)
	if err != nil {
		return nil, err
	}
	return &PasskeyRegistrationResult{
		Passkey: rec,
		PRF:     prfOut,
	}, nil
}

// FinishPasskeyLoginWithExtensions verifies a WebAuthn authentication assertion and returns both
// the authenticated LoginResult and any validated `clientExtensionResults.prf` output.
func (a *Authenticator) FinishPasskeyLoginWithExtensions(
	ctx context.Context,
	credentialJSON []byte,
	clientIP, userAgent string,
	rememberMe bool,
) (*PasskeyLoginResult, error) {
	res, err := a.FinishPasskeyLogin(ctx, credentialJSON, clientIP, userAgent, rememberMe)
	if err != nil {
		return nil, err
	}
	return &PasskeyLoginResult{
		Login: res,
		PRF:   res.PasskeyPRF.Clone(),
	}, nil
}
