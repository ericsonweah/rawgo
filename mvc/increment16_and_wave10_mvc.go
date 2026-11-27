package mvc

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	mathrand "math/rand"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	protocolpack "github.com/ericsonweah/rawgo/mvc/packs/protocol"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/cache"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/jwt"
)

type devWave10Keys struct {
	issuerEdKey   ed25519.PrivateKey
	holderEdKey   ed25519.PrivateKey
	attackerEdKey ed25519.PrivateKey
	jarmEdKey     ed25519.PrivateKey
	coseEdKey     *jwt.COSEKey
	coseEncKey    *jwt.COSEKey
}

var cachedDevWave10Keys = sync.OnceValues(func() (*devWave10Keys, error) {
	deriveEd := func(label string) ed25519.PrivateKey {
		sum := sha256.Sum256([]byte(label))
		return ed25519.NewKeyFromSeed(sum[:])
	}
	coseSignKey, err := jwt.GenerateCOSEKey([]byte("mvc-wave10-cose-ed25519"), jwt.COSEAlgEdDSA)
	if err != nil {
		return nil, err
	}
	coseEncKey, err := jwt.GenerateCOSEKey([]byte("mvc-wave10-cose-a256gcm"), jwt.COSEAlgA256GCM)
	if err != nil {
		return nil, err
	}
	return &devWave10Keys{
		issuerEdKey:   deriveEd("rawgo-mvc-wave10-cwt-issuer-ed25519"),
		holderEdKey:   deriveEd("rawgo-mvc-wave10-cwt-holder-ed25519"),
		attackerEdKey: deriveEd("rawgo-mvc-wave10-cwt-attacker-ed25519"),
		jarmEdKey:     deriveEd("rawgo-mvc-wave10-jarm-issuer-ed25519"),
		coseEdKey:     coseSignKey,
		coseEncKey:    coseEncKey,
	}, nil
})

func buildWave10AuthenticatorData(rpID string, flags byte, signCount uint32) []byte {
	rpHash := sha256.Sum256([]byte(rpID))
	var out [37]byte
	copy(out[:32], rpHash[:])
	out[32] = flags
	binary.BigEndian.PutUint32(out[33:37], signCount)
	return out[:]
}

// NewWTinyLFUCache constructs a scan-resistant 3-segment Window-TinyLFU generic cache (cache v0.3.0)
// without spawning background goroutines.
func NewWTinyLFUCache[K comparable, V any](capacity int, opts ...cache.SWRWTinyLFUOptions[K, V]) *cache.SWRWTinyLFUCache[K, V] {
	return cache.NewSWRSWRWTinyLFUCache[K, V](capacity, opts...)
}

// NewSingleflightGroup constructs a context-decoupled, panic-safe generic SingleflightGroup (cache v0.3.0).
func NewSingleflightGroup[K comparable, V any]() *cache.SingleflightGroup[K, V] {
	return cache.NewSingleflightGroup[K, V]()
}

func evaluateWave10AuthCOSEAndCacheSuite(keys *devWave10Keys, subject string) (map[string]any, error) {
	sub := strings.TrimSpace(subject)
	if sub == "" {
		sub = "usr_wave10_sovereign_operator"
	}
	now := time.Now().UTC()

	// 1. auth v0.16.0: RFC 8747 Proof-of-Possession CWT (CWT-PoP) issuance, presentation, replay & wrong-holder rejection
	issuedPoP, err := auth.IssuePoPCWT(auth.PoPCWTIssueOptions{
		Issuer:           "https://id.rawgo.local",
		Subject:          sub,
		Audience:         "https://api.rawgo.local",
		Scope:            "treasury:settle ledger:write",
		IssuedAt:         now,
		TTL:              10 * time.Minute,
		IssuerSigner:     keys.issuerEdKey,
		IssuerKeyID:      "wave10-cwt-issuer-1",
		HolderPublicKey:  keys.holderEdKey.Public(),
		ConfirmationMode: auth.CWTConfirmationCOSEKey,
		WrapCBORTags:     true,
	})
	if err != nil {
		return nil, fmt.Errorf("mvc/wave10: IssuePoPCWT: %w", err)
	}
	presPoP, err := auth.CreateCWTPoPPresentation(auth.CWTPoPPresentationOptions{
		CWT:          issuedPoP.Raw,
		HolderSigner: keys.holderEdKey,
		Audience:     "https://api.rawgo.local",
		Nonce:        "wave10-srv-nonce-001",
		HTTPMethod:   "POST",
		TargetURI:    "https://API.rawgo.local/v1/treasury/settle?trace=1#top",
		IssuedAt:     now.Add(2 * time.Second),
		TTL:          2 * time.Minute,
	})
	if err != nil {
		return nil, fmt.Errorf("mvc/wave10: CreateCWTPoPPresentation: %w", err)
	}
	popReplayCache := auth.NewCWTPoPReplayCache(64)
	popVerifyOpts := auth.CWTPoPVerifyOptions{
		TrustedIssuerKeys:   []crypto.PublicKey{keys.issuerEdKey.Public()},
		ExpectedIssuer:      "https://id.rawgo.local",
		ExpectedCWTAudience: "https://api.rawgo.local",
		ExpectedAudience:    "https://api.rawgo.local",
		ExpectedNonce:       "wave10-srv-nonce-001",
		ExpectedHTTPMethod:  "POST",
		ExpectedTargetURI:   "https://api.rawgo.local/v1/treasury/settle",
		ReplayCache:         popReplayCache,
		Now:                 func() time.Time { return now.Add(3 * time.Second) },
	}
	verifiedPoP, err := auth.VerifyCWTPoPPresentation(presPoP.Raw, popVerifyOpts)
	if err != nil || verifiedPoP.Subject != sub {
		return nil, fmt.Errorf("mvc/wave10: VerifyCWTPoPPresentation failed: %v", err)
	}
	_, popReplayErr := auth.VerifyCWTPoPPresentation(presPoP.Raw, popVerifyOpts)
	cwtPoPReplayBlocked := errors.Is(popReplayErr, auth.ErrCWTPoPReplay)

	stolenPoP, err := auth.CreateCWTPoPPresentation(auth.CWTPoPPresentationOptions{
		CWT:                  issuedPoP.Raw,
		HolderSigner:         keys.attackerEdKey,
		Audience:             "https://api.rawgo.local",
		Nonce:                "wave10-srv-nonce-002",
		HTTPMethod:           "POST",
		TargetURI:            "https://api.rawgo.local/v1/treasury/settle",
		IssuedAt:             now.Add(2 * time.Second),
		IncludeHolderCOSEKey: true,
	})
	if err != nil {
		return nil, err
	}
	stolenOpts := popVerifyOpts
	stolenOpts.ExpectedNonce = "wave10-srv-nonce-002"
	_, stolenErr := auth.VerifyCWTPoPPresentation(stolenPoP.Raw, stolenOpts)
	cwtPoPWrongHolderBlocked := errors.Is(stolenErr, auth.ErrInvalidCWTPoP)

	// 2. auth v0.16.0: OAuth 2.0 / FAPI 2.0 JARM (`query.jwt` + `form_post.jwt` + single-use `jti` replay guard)
	jarmIssued, err := auth.IssueJARMAuthorizationResponse(auth.JARMIssueOptions{
		Issuer:       "https://auth.rawgo.local",
		ClientID:     "fapi2-treasury-rp",
		RedirectURI:  "https://rp.rawgo.local/oidc/callback",
		ResponseMode: auth.JARMResponseModeQueryJWT,
		ResponseType: "code",
		State:        "csrf-state-wave10",
		Code:         "ac_wave10_fapi2_9911",
		Scope:        "openid payments",
		IssuedAt:     now,
		TTL:          5 * time.Minute,
		Signer:       keys.jarmEdKey,
		KeyID:        "jarm-ed-k1",
	})
	if err != nil {
		return nil, fmt.Errorf("mvc/wave10: IssueJARMAuthorizationResponse: %w", err)
	}
	extractedJARM, gotMode, err := auth.ExtractJARMResponseToken(jarmIssued.RedirectURL, auth.JARMResponseModeQueryJWT)
	if err != nil || gotMode != auth.JARMResponseModeQueryJWT {
		return nil, fmt.Errorf("mvc/wave10: ExtractJARMResponseToken: %w", err)
	}
	jarmReplay := auth.NewJARMReplayCache(64)
	jarmVerifyOpts := auth.JARMVerifyOptions{
		TrustedIssuerKeys: []crypto.PublicKey{keys.jarmEdKey.Public()},
		ExpectedIssuer:    "https://auth.rawgo.local",
		ExpectedClientID:  "fapi2-treasury-rp",
		ExpectedState:     "csrf-state-wave10",
		ReplayCache:       jarmReplay,
		Now:               func() time.Time { return now.Add(5 * time.Second) },
	}
	jarmVerified, err := auth.VerifyJARMAuthorizationResponse(extractedJARM, jarmVerifyOpts)
	if err != nil {
		return nil, fmt.Errorf("mvc/wave10: VerifyJARMAuthorizationResponse: %w", err)
	}
	jarmCode, err := jarmVerified.RequireCode()
	if err != nil || jarmCode != "ac_wave10_fapi2_9911" {
		return nil, fmt.Errorf("mvc/wave10: JARM RequireCode failed: %v", err)
	}
	_, jarmReplayErr := auth.VerifyJARMAuthorizationResponse(extractedJARM, jarmVerifyOpts)
	jarmReplayBlocked := errors.Is(jarmReplayErr, auth.ErrJARMReplay)

	// 3. auth v0.16.0: WebAuthn Synced vs Hardware-Bound Passkey Policy Engine (AAGUID + BE/BS + clone counter)
	const yubikeyAAGUID = "2fc0579f-8113-47ea-b116-bb5a8db9202a"
	const icloudAAGUID = "fbfc3007-154e-4ecc-8c0b-6e020557d7bd"

	syncedAuthData := buildWave10AuthenticatorData("console.rawgo.local", auth.AuthDataFlagUP|auth.AuthDataFlagUV|auth.AuthDataFlagBE|auth.AuthDataFlagBS, 0)
	_, syncedHWRejectErr := auth.EvaluatePasskeyAuthenticatorPolicy(
		auth.PasskeyPolicyEvaluationInput{
			AuthenticatorData: syncedAuthData,
			StoredCredential: &auth.PasskeyRecord{
				CredentialID:   "cred_icloud_sync",
				AAGUID:         icloudAAGUID,
				SignCount:      0,
				BackupEligible: true,
				BackupState:    true,
			},
		},
		auth.PasskeyAuthenticatorPolicy{
			Tier:         auth.TierHighAssuranceHardwareBound,
			ExpectedRPID: "console.rawgo.local",
		},
	)
	syncedBlockedInHWTier := errors.Is(syncedHWRejectErr, auth.ErrPasskeySyncedCredentialDisallowed)

	hwAuthData := buildWave10AuthenticatorData("console.rawgo.local", auth.AuthDataFlagUP|auth.AuthDataFlagUV, 19)
	hwDec, err := auth.EvaluatePasskeyAuthenticatorPolicy(
		auth.PasskeyPolicyEvaluationInput{
			AuthenticatorData: hwAuthData,
			StoredCredential: &auth.PasskeyRecord{
				CredentialID:   "cred_yubi_fips",
				AAGUID:         yubikeyAAGUID,
				SignCount:      18,
				BackupEligible: false,
				BackupState:    false,
			},
		},
		auth.PasskeyAuthenticatorPolicy{
			Tier:           auth.TierHighAssuranceHardwareBound,
			AllowedAAGUIDs: []string{yubikeyAAGUID},
			ExpectedRPID:   "console.rawgo.local",
		},
	)
	if err != nil || !hwDec.Allowed || !hwDec.IsHardwareBound {
		return nil, fmt.Errorf("mvc/wave10: EvaluatePasskeyAuthenticatorPolicy(HW) failed: %v", err)
	}
	clonedHWData := buildWave10AuthenticatorData("console.rawgo.local", auth.AuthDataFlagUP|auth.AuthDataFlagUV, 18)
	_, cloneErr := auth.EvaluatePasskeyAuthenticatorPolicy(
		auth.PasskeyPolicyEvaluationInput{
			AuthenticatorData: clonedHWData,
			StoredCredential: &auth.PasskeyRecord{
				CredentialID: "cred_yubi_fips",
				AAGUID:       yubikeyAAGUID,
				SignCount:    18,
			},
		},
		auth.PasskeyAuthenticatorPolicy{Tier: auth.TierConsumerPasskey, ExpectedRPID: "console.rawgo.local"},
	)
	passkeyCloneBlocked := errors.Is(cloneErr, auth.ErrPasskeyClonedOrReplayed)

	// 4. jwt v0.2.0: RFC 8949 Deterministic CBOR + RFC 9052 COSE_Sign1 & COSE_Encrypt0 + RFC 8392 CWT + RFC 9679 Thumbprint
	cosePub, err := keys.coseEdKey.Public()
	if err != nil {
		return nil, err
	}
	coseTP, err := jwt.COSEKeyThumbprint(cosePub)
	if err != nil || len(coseTP) != 32 {
		return nil, fmt.Errorf("mvc/wave10: COSEKeyThumbprint: %w", err)
	}
	coseAAD := []byte("mvc:wave10:cose-aad")
	coseSigned, err := jwt.SignCOSESign1([]byte("sovereign-cose-telemetry"), keys.coseEdKey, coseAAD)
	if err != nil {
		return nil, err
	}
	if err := jwt.ValidateDeterministicCBOR(coseSigned); err != nil {
		return nil, fmt.Errorf("mvc/wave10: ValidateDeterministicCBOR(COSE_Sign1): %w", err)
	}
	coseVerified, err := jwt.VerifyCOSESign1(coseSigned, cosePub, coseAAD)
	if err != nil || string(coseVerified.Payload) != "sovereign-cose-telemetry" {
		return nil, fmt.Errorf("mvc/wave10: VerifyCOSESign1: %w", err)
	}
	coseCipher, err := jwt.EncryptCOSEEncrypt0(coseVerified.Payload, keys.coseEncKey, coseAAD)
	if err != nil {
		return nil, err
	}
	cosePlain, err := jwt.DecryptCOSEEncrypt0(coseCipher, keys.coseEncKey, coseAAD)
	if err != nil || !bytes.Equal(cosePlain, coseVerified.Payload) {
		return nil, fmt.Errorf("mvc/wave10: DecryptCOSEEncrypt0: %w", err)
	}

	expTime := now.Add(15 * time.Minute)
	nbfTime := now.Add(-1 * time.Minute)
	cwtRaw, err := jwt.IssueCWT(jwt.CWTClaims{
		Issuer:       "https://id.rawgo.local",
		Subject:      sub,
		Audience:     []string{"https://mesh.rawgo.local"},
		ExpiresAt:    &expTime,
		NotBefore:    &nbfTime,
		IssuedAt:     &now,
		CTI:          []byte("cwt-wave10-01"),
		Confirmation: &jwt.CWTConfirmation{COSEKey: cosePub},
	}, keys.coseEdKey)
	if err != nil {
		return nil, fmt.Errorf("mvc/wave10: jwt.IssueCWT: %w", err)
	}
	validatedCWT, err := jwt.VerifyAndValidateCWT(cwtRaw, cosePub, jwt.CWTValidationPolicy{
		AllowedAlgorithms:     []jwt.COSEAlgorithm{jwt.COSEAlgEdDSA},
		Issuer:                "https://id.rawgo.local",
		Audience:              "https://mesh.rawgo.local",
		Subject:               sub,
		RequireExpiresAt:      true,
		ExpectedPoPThumbprint: coseTP,
		Now:                   func() time.Time { return now },
	})
	if err != nil || validatedCWT.Claims.Subject != sub {
		return nil, fmt.Errorf("mvc/wave10: VerifyAndValidateCWT: %w", err)
	}

	// 5. cache v0.3.0: W-TinyLFU Scan-Resistance + Generic SingleflightGroup Stampede Coalescing
	wt := cache.NewSWRSWRWTinyLFUCache[int, int](100, cache.SWRWTinyLFUOptions[int, int]{SampleWindow: 1000})
	rng := mathrand.New(mathrand.NewSource(20261116))
	zipf := mathrand.NewZipf(rng, 1.22, 1.0, 1200)
	for i := 0; i < 1500; i++ {
		k := int(zipf.Uint64())
		if _, ok := wt.Get(k); !ok {
			wt.Set(k, k*10)
		}
	}
	// Inject 200-key cold scan burst (2x cache capacity) and verify hot Zipf keys survive!
	for s := 0; s < 200; s++ {
		sk := 500_000 + s
		if _, ok := wt.Get(sk); !ok {
			wt.Set(sk, sk)
		}
	}
	hotRetained := 0
	for hk := 0; hk < 20; hk++ {
		if _, ok := wt.Peek(hk); ok {
			hotRetained++
		}
	}
	wtStats := wt.Stats()

	sf := cache.NewSingleflightGroup[string, int]()
	var backendCalls atomic.Int32
	startBarrier := make(chan struct{})
	releaseGate := make(chan struct{})
	var sfWG sync.WaitGroup
	var sharedCount atomic.Int32
	for g := 0; g < 12; g++ {
		sfWG.Add(1)
		go func() {
			defer sfWG.Done()
			<-startBarrier
			val, shared, doErr := sf.Do(context.Background(), "hot-profile", func(_ context.Context) (int, error) {
				backendCalls.Add(1)
				<-releaseGate
				return 4242, nil
			})
			if doErr == nil && val == 4242 && shared {
				sharedCount.Add(1)
			}
		}()
	}
	close(startBarrier)
	// Yield briefly so callers coalesce onto the in-flight key before releasing the gate,
	// while still guaranteeing deterministic completion with zero leaked goroutines.
	for i := 0; i < 50 && backendCalls.Load() == 0; i++ {
		time.Sleep(100 * time.Microsecond)
	}
	close(releaseGate)
	sfWG.Wait()

	cacheOK := hotRetained >= 15 && wtStats.RejectedAdmissions > 0 && backendCalls.Load() >= 1 && backendCalls.Load() <= 3
	allOK := cwtPoPReplayBlocked &&
		cwtPoPWrongHolderBlocked &&
		jarmReplayBlocked &&
		syncedBlockedInHWTier &&
		hwDec.IsHardwareBound &&
		passkeyCloneBlocked &&
		validatedCWT.Claims.Subject == sub &&
		cacheOK

	return map[string]any{
		"ok":                             true,
		"auth_version":                   "v0.16.0",
		"jwt_version":                    "v0.2.0",
		"cache_version":                  "v" + cache.Version,
		"subject":                        sub,
		"cwt_pop_replay_blocked":         cwtPoPReplayBlocked,
		"cwt_pop_wrong_holder_blocked":   cwtPoPWrongHolderBlocked,
		"jarm_effective_mode":            gotMode,
		"jarm_replay_blocked":            jarmReplayBlocked,
		"passkey_synced_hw_tier_blocked": syncedBlockedInHWTier,
		"passkey_hw_assurance_acr":       hwDec.AssuranceACR,
		"passkey_clone_blocked":          passkeyCloneBlocked,
		"cose_sign1_deterministic_cbor":  true,
		"cose_encrypt0_verified":         true,
		"cwt_validated_subject":          validatedCWT.Claims.Subject,
		"wtinylfu_hot_keys_retained":     hotRetained,
		"wtinylfu_rejected_admissions":   wtStats.RejectedAdmissions,
		"singleflight_backend_calls":     backendCalls.Load(),
		"singleflight_shared_callers":    sharedCount.Load(),
		"all_certified":                  allOK,
	}, nil
}

func (app *App) configureIncrement16AndWave10Integration(_ []byte) error {
	if app.operations == nil {
		app.operations = make(map[string]OperationFunc)
	}

	var keys *devWave10Keys
	if app.Config != nil && app.Config.String("APP_ENV", "") == "production" {
		var seed [4 * ed25519.SeedSize]byte
		if _, err := rand.Read(seed[:]); err != nil {
			return err
		}
		coseSignKey, err := jwt.GenerateCOSEKey([]byte("mvc-wave10-prod-cose-ed25519"), jwt.COSEAlgEdDSA)
		if err != nil {
			return err
		}
		coseEncKey, err := jwt.GenerateCOSEKey([]byte("mvc-wave10-prod-cose-a256gcm"), jwt.COSEAlgA256GCM)
		if err != nil {
			return err
		}
		keys = &devWave10Keys{
			issuerEdKey:   ed25519.NewKeyFromSeed(seed[0:32]),
			holderEdKey:   ed25519.NewKeyFromSeed(seed[32:64]),
			attackerEdKey: ed25519.NewKeyFromSeed(seed[64:96]),
			jarmEdKey:     ed25519.NewKeyFromSeed(seed[96:128]),
			coseEdKey:     coseSignKey,
			coseEncKey:    coseEncKey,
		}
	} else {
		devKeys, err := cachedDevWave10Keys()
		if err != nil {
			return err
		}
		keys = devKeys
	}
	_ = big.NewInt // keep deterministic crypto imports clean

	sciPack := scicomppack.New()

	// 1. Auth v0.16.0 (CWT-PoP + JARM + Passkey Policy) + JWT v0.2.0 (COSE_Sign1/Encrypt0/CWT) + Cache v0.3.0 (W-TinyLFU + Singleflight).
	app.RegisterOperation("mvc.wave10.auth.cwt_pop_jarm_passkey", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		sub, _ := input["subject"].(string)
		return evaluateWave10AuthCOSEAndCacheSuite(keys, sub)
	})
	app.Router.Post("/api/auth/cwt-pop-jarm-passkey", func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		var req struct {
			Subject string `json:"subject,omitempty"`
		}
		if len(bytes.TrimSpace(rawBody)) > 0 {
			if err := json.Unmarshal(rawBody, &req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		out, err := evaluateWave10AuthCOSEAndCacheSuite(keys, req.Subject)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, out)
	}).Name("auth.cwt_pop_jarm_passkey")

	// 2. Data Pack Wave 10: SQLite v0.17.0 (QUALIFY + LATERAL + CompressedZoneMapColumn) + Ukkonen + Aho + Bitap + Re-Pair + rANS + SchemaReg + EventSource.
	app.RegisterOperation("data.wave10.qualify_lateral_zonemap_text_cqrs", func(ctx context.Context, _ *App, _ map[string]any) (any, error) {
		return datapack.ProbeSQLiteV017TextCompressionAndCQRSSuite(ctx, nil)
	})
	app.Router.Post("/api/data/wave10-suite", func(w http.ResponseWriter, r *http.Request) {
		rep, err := datapack.ProbeSQLiteV017TextCompressionAndCQRSSuite(r.Context(), nil)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("data.wave10.qualify_lateral_zonemap_text_cqrs")

	// 3. Commerce & Quant Treasury Wave 10: Basel III Securitization (SEC-IRBA/SA/STC) + 72.5% Output Floor + Network Simplex + colr.016/semt.002.
	app.RegisterOperation("commerce.wave10.securitization_floor_simplex_custody", func(ctx context.Context, _ *App, input map[string]any) (any, error) {
		var req commercepack.SecuritizationFloorSimplexCustodyRequest
		if len(input) > 0 {
			raw, _ := json.Marshal(input)
			_ = json.Unmarshal(raw, &req)
		}
		return commercepack.EvaluateSecuritizationFloorSimplexAndCustodySuite(ctx, req)
	})
	treasuryWave10Handler := func(w http.ResponseWriter, r *http.Request) {
		var req commercepack.SecuritizationFloorSimplexCustodyRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		rep, err := commercepack.EvaluateSecuritizationFloorSimplexAndCustodySuite(r.Context(), req)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}
	app.Router.Post("/api/treasury/securitization-floor-simplex-custody", treasuryWave10Handler).Name("treasury.securitization_floor_simplex_custody")
	app.Router.Post("/api/quant/securitization-floor-simplex-custody", treasuryWave10Handler).Name("commerce.wave10.securitization_floor_simplex_custody")

	// 4. Ops Pack Wave 10: RFC 9420 MLS TreeKEM & Double Ratchet + K8s Reconcile Finalizers/GC/WorkQueue + VASS Coverability & Rackoff Boundedness.
	app.RegisterOperation("ops.wave10.mls_reconcile_vass", func(ctx context.Context, _ *App, _ map[string]any) (any, error) {
		return opspack.VerifyMLSTreeKEMReconcileAndVASS(ctx)
	})
	app.Router.Post("/api/ops/mls-reconcile-vass", func(w http.ResponseWriter, r *http.Request) {
		rep, err := opspack.VerifyMLSTreeKEMReconcileAndVASS(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("ops.wave10.mls_reconcile_vass")

	// 5. Protocol Pack Wave 10: QC-LDPC Layered Min-Sum + CA-SCL Polar + GraphQL Security/APQ/@defer.
	app.RegisterOperation("protocol.wave10.ldpc_polar_graphql", func(ctx context.Context, _ *App, _ map[string]any) (any, error) {
		return protocolpack.ProbeQCLDPCCASCLPolarAndGraphQLSuite(ctx)
	})
	app.Router.Post("/api/protocol/ldpc-polar-graphql", func(w http.ResponseWriter, r *http.Request) {
		rep, err := protocolpack.ProbeQCLDPCCASCLPolarAndGraphQLSuite(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("protocol.wave10.ldpc_polar_graphql")

	// 6. AI Pack Wave 10: Gentzen v0.11.0 Poincaré Duality / Postnikov / Whitehead + Angluin v0.2.0 Discrimination-Tree & Mealy Learning.
	app.RegisterOperation("ai.wave10.poincare_postnikov_angluin", func(ctx context.Context, _ *App, _ map[string]any) (any, error) {
		return aipack.VerifyPoincareDualityPostnikovWhiteheadAndAngluin(ctx)
	})
	app.Router.Post("/api/ai/poincare-postnikov-angluin", func(w http.ResponseWriter, r *http.Request) {
		rep, err := aipack.VerifyPoincareDualityPostnikovWhiteheadAndAngluin(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("ai.wave10.poincare_postnikov_angluin")

	// 7. SciComp Pack Wave 10: Anderson-Accelerated ADMM + Filter Line-Search SQP (SOC) + D2Q9 MRT Lattice Boltzmann Navier-Stokes.
	app.RegisterOperation("scicomp.wave10.admm_sqp_lbm", func(ctx context.Context, _ *App, _ map[string]any) (any, error) {
		return sciPack.RunADMMSQPAndLBMPipeline(ctx)
	})
	app.Router.Post("/api/scicomp/admm-sqp-lbm", func(w http.ResponseWriter, r *http.Request) {
		rep, err := sciPack.RunADMMSQPAndLBMPipeline(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("scicomp.wave10.admm_sqp_lbm")

	return nil
}
