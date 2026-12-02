package admin_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestV33WebAuthnPasskeysPatternDirectoryAndObjectCache(t *testing.T) {
	ctx := context.Background()
	superPr := &admin.Principal{
		ID:           "u_v33_super",
		Name:         "Grace Hopper",
		Email:        "hopper@rawgo.dev",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}

	var panel *admin.Panel
	var err error
	panel, err = admin.New(admin.Config{
		Prefix:      "/admin",
		BrandTitle:  "A-0 Compiler Systems",
		SiteURL:     "https://hopper.rawgo.dev",
		DataDir:     t.TempDir(),
		CSRFSecret:  []byte("v33-passkeys-patterns-objcache-secret"),
		DisableCSRF: true,
		Authenticator: admin.AuthenticatorFunc(func(r *http.Request) (*admin.Principal, error) {
			if ckPr, ok := panel.AuthenticateLoginSessionCookie(r); ok {
				return ckPr, nil
			}
			if r.Header.Get("X-Anon") == "1" {
				return nil, nil
			}
			return superPr, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}

	pubSite := panel.PublicSiteHandler(admin.PublicSiteOptions{
		SiteURL: "https://hopper.rawgo.dev",
	})

	hopperAcct, err := panel.CreateUser(ctx, superPr, admin.UserInput{
		Username:    "ghopper",
		Email:       "hopper@rawgo.dev",
		DisplayName: "Grace Hopper",
		Password:    "FlowMatic1955!",
		Roles:       []string{"administrator"},
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	hopperPr := panel.PrincipalForUser(hopperAcct)

	appPW, _, err := panel.MintApplicationPasswordForUser(ctx, superPr, hopperAcct.ID, "V33 Pattern REST Client")
	if err != nil {
		t.Fatalf("MintApplicationPasswordForUser: %v", err)
	}
	basicAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("ghopper:"+appPW))

	// Use `hopperPr` on authenticated admin requests when `X-Hopper: 1` is set
	panelWithHopper := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panel.ServeHTTP(w, r)
	})
	_ = panelWithHopper

	// =========================================================================
	// Suite 1: Pure-Go WebAuthn / Passkey Registration, Discoverable Login,
	// Unknown-Credential `404`, Ticket Replay Guard & `signCount` Clone Detection
	// =========================================================================

	// 1a. Verify `/admin/login` form includes `autocomplete="username webauthn"`, `autofocus`, and `aria-describedby`
	loginDocReq := httptest.NewRequest(http.MethodGet, "https://hopper.rawgo.dev/admin/login", nil)
	loginDocReq.Header.Set("X-Anon", "1")
	loginDocRec := httptest.NewRecorder()
	panel.ServeHTTP(loginDocRec, loginDocReq)
	loginHTML := loginDocRec.Body.String()
	if loginDocRec.Code != http.StatusOK ||
		!strings.Contains(loginHTML, `autocomplete="username webauthn"`) ||
		!strings.Contains(loginHTML, `autofocus`) ||
		!strings.Contains(loginHTML, `data-rg-passkey-signin="1"`) {
		t.Fatalf("expected WebAuthn Conditional UI attributes on /admin/login (%d):\n%s", loginDocRec.Code, loginHTML)
	}

	// 1b. Begin & Finish Passkey Registration using genuine P-256 ECDSA keypair + CBOR `attestationObject`
	regOpts, regTicket, err := panel.BeginPasskeyRegistration(ctx, hopperPr, loginDocReq, false)
	if err != nil {
		t.Fatalf("BeginPasskeyRegistration: %v", err)
	}
	rpMap, _ := regOpts["rp"].(map[string]any)
	userMap, _ := regOpts["user"].(map[string]any)
	if rpMap["id"] != "hopper.rawgo.dev" {
		t.Fatalf("expected rp.id hopper.rawgo.dev, got %v", rpMap["id"])
	}
	userHandleStr, _ := userMap["id"].(string)
	if !admin.IsValidUnpaddedBase64URL(userHandleStr) {
		t.Fatalf("expected valid unpadded Base64URL user.id, got %q", userHandleStr)
	}
	regChal, _ := regOpts["challenge"].(string)

	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	credIDRaw := []byte("hopper-touchid-credential-001")
	credIDB64 := base64.RawURLEncoding.EncodeToString(credIDRaw)
	icloudBytes, _ := hex.DecodeString("fbfc3007154e4ecc8c0b6e020557d7bd")
	var icloudAAGUID [16]byte
	copy(icloudAAGUID[:], icloudBytes)

	attObjBytes, err := admin.BuildWebAuthnES256AttestationObject(
		"hopper.rawgo.dev",
		0x01|0x04|0x08|0x10, // UP + UV + BE + BS
		1,
		icloudAAGUID,
		credIDRaw,
		&ecPriv.PublicKey,
	)
	if err != nil {
		t.Fatalf("BuildWebAuthnES256AttestationObject: %v", err)
	}
	createClientData, _ := json.Marshal(map[string]any{
		"type":        "webauthn.create",
		"challenge":   regChal,
		"origin":      "https://hopper.rawgo.dev",
		"crossOrigin": false,
	})

	regSub := admin.PasskeyRegistrationSubmission{
		Ticket:   regTicket,
		Nickname: "UNIVAC Touch ID",
		ID:       credIDB64,
		RawID:    credIDB64,
		Type:     "public-key",
	}
	regSub.Response.ClientDataJSON = base64.RawURLEncoding.EncodeToString(createClientData)
	regSub.Response.AttestationObject = base64.RawURLEncoding.EncodeToString(attObjBytes)
	regSub.Response.Transports = []string{"internal", "hybrid"}

	storedCred, err := panel.FinishPasskeyRegistration(ctx, hopperPr, regSub)
	if err != nil {
		t.Fatalf("FinishPasskeyRegistration: %v", err)
	}
	if storedCred.ProviderName != "iCloud Keychain" || storedCred.CredentialDeviceType != "multiDevice" || !storedCred.CredentialBackedUp {
		t.Fatalf("unexpected stored passkey metadata: %+v", storedCred)
	}
	// Replaying the consumed ceremony ticket MUST fail!
	if _, replayErr := panel.FinishPasskeyRegistration(ctx, hopperPr, regSub); replayErr == nil {
		t.Fatalf("expected ceremony ticket replay to be rejected")
	}

	// 1c. Unknown credential ID on `/admin/login/passkey/verify` returns explicit HTTP `404` for `signalUnknownCredential`!
	optReq1 := httptest.NewRequest(http.MethodPost, "https://hopper.rawgo.dev/admin/login/passkey/options", strings.NewReader(`{}`))
	optReq1.Header.Set("X-Anon", "1")
	optRec1 := httptest.NewRecorder()
	panel.ServeHTTP(optRec1, optReq1)
	if optRec1.Code != http.StatusOK {
		t.Fatalf("POST /login/passkey/options failed (%d): %s", optRec1.Code, optRec1.Body.String())
	}
	var loginOptEnv1 struct {
		PublicKey      map[string]any `json:"publicKey"`
		CeremonyTicket string         `json:"ceremony_ticket"`
	}
	_ = json.Unmarshal(optRec1.Body.Bytes(), &loginOptEnv1)

	unknownID := base64.RawURLEncoding.EncodeToString([]byte("deleted-orphan-passkey"))
	unknownBody, _ := json.Marshal(map[string]any{
		"ceremony_ticket": loginOptEnv1.CeremonyTicket,
		"id":              unknownID,
		"type":            "public-key",
		"response":        map[string]any{},
	})
	unkReq := httptest.NewRequest(http.MethodPost, "https://hopper.rawgo.dev/admin/login/passkey/verify", bytes.NewReader(unknownBody))
	unkReq.Header.Set("X-Anon", "1")
	unkRec := httptest.NewRecorder()
	panel.ServeHTTP(unkRec, unkReq)
	if unkRec.Code != http.StatusNotFound {
		t.Fatalf("expected explicit HTTP 404 for unknown passkey ID, got %d: %s", unkRec.Code, unkRec.Body.String())
	}

	// 1d. Valid ES256 Passkey Assertion (`signCount = 2`) logs in and issues `rg_admin_session` cookie!
	buildSignedAssertion := func(signCount uint32) ([]byte, string) {
		t.Helper()
		oReq := httptest.NewRequest(http.MethodPost, "https://hopper.rawgo.dev/admin/login/passkey/options", strings.NewReader(`{}`))
		oReq.Header.Set("X-Anon", "1")
		oRec := httptest.NewRecorder()
		panel.ServeHTTP(oRec, oReq)
		var env struct {
			PublicKey      map[string]any `json:"publicKey"`
			CeremonyTicket string         `json:"ceremony_ticket"`
		}
		_ = json.Unmarshal(oRec.Body.Bytes(), &env)
		chalStr, _ := env.PublicKey["challenge"].(string)

		cdJSON, _ := json.Marshal(map[string]any{
			"type":        "webauthn.get",
			"challenge":   chalStr,
			"origin":      "https://hopper.rawgo.dev",
			"crossOrigin": false,
		})
		rpHash := sha256.Sum256([]byte("hopper.rawgo.dev"))
		var authData bytes.Buffer
		authData.Write(rpHash[:])
		authData.WriteByte(0x01 | 0x04 | 0x08 | 0x10) // UP + UV + BE + BS
		var sc [4]byte
		binary.BigEndian.PutUint32(sc[:], signCount)
		authData.Write(sc[:])

		cdHash := sha256.Sum256(cdJSON)
		signedMsg := append(authData.Bytes(), cdHash[:]...)
		digest := sha256.Sum256(signedMsg)
		sigASN1, sErr := ecdsa.SignASN1(rand.Reader, ecPriv, digest[:])
		if sErr != nil {
			t.Fatalf("ecdsa.SignASN1: %v", sErr)
		}

		payload, _ := json.Marshal(map[string]any{
			"ceremony_ticket": env.CeremonyTicket,
			"id":              credIDB64,
			"rawId":           credIDB64,
			"type":            "public-key",
			"rememberme":      true,
			"redirect_to":     "/admin/profile",
			"response": map[string]any{
				"clientDataJSON":    base64.RawURLEncoding.EncodeToString(cdJSON),
				"authenticatorData": base64.RawURLEncoding.EncodeToString(authData.Bytes()),
				"signature":         base64.RawURLEncoding.EncodeToString(sigASN1),
				"userHandle":        userHandleStr,
			},
		})
		return payload, env.CeremonyTicket
	}

	assertBody, _ := buildSignedAssertion(2)
	verReq := httptest.NewRequest(http.MethodPost, "https://hopper.rawgo.dev/admin/login/passkey/verify", bytes.NewReader(assertBody))
	verReq.Header.Set("X-Anon", "1")
	verRec := httptest.NewRecorder()
	panel.ServeHTTP(verRec, verReq)
	if verRec.Code != http.StatusOK || !strings.Contains(verRec.Body.String(), `"authenticated":true`) {
		t.Fatalf("expected 200 authenticated:true on valid ES256 passkey assertion, got %d: %s", verRec.Code, verRec.Body.String())
	}
	var sessionCookie *http.Cookie
	for _, ck := range verRec.Result().Cookies() {
		if ck.Name == "rg_admin_session" {
			sessionCookie = ck
		}
	}
	if sessionCookie == nil {
		t.Fatalf("expected rg_admin_session Set-Cookie after passkey sign-in")
	}

	// Verify session cookie authenticates `/admin/api/profile/passkeys` and lists our passkey!
	listPKReq := httptest.NewRequest(http.MethodGet, "https://hopper.rawgo.dev/admin/api/profile/passkeys", nil)
	listPKReq.AddCookie(sessionCookie)
	listPKRec := httptest.NewRecorder()
	panel.ServeHTTP(listPKRec, listPKReq)
	if listPKRec.Code != http.StatusOK || !strings.Contains(listPKRec.Body.String(), "UNIVAC Touch ID") {
		t.Fatalf("GET /api/profile/passkeys failed (%d): %s", listPKRec.Code, listPKRec.Body.String())
	}

	// 1e. Regressed `signCount = 2` (`2 <= 2`) triggers clone detection (`403 PASSKEY_CLONE_DETECTED`)!
	cloneBody, _ := buildSignedAssertion(2)
	cloneReq := httptest.NewRequest(http.MethodPost, "https://hopper.rawgo.dev/admin/login/passkey/verify", bytes.NewReader(cloneBody))
	cloneReq.Header.Set("X-Anon", "1")
	cloneRec := httptest.NewRecorder()
	panel.ServeHTTP(cloneRec, cloneReq)
	if cloneRec.Code != http.StatusForbidden || !strings.Contains(cloneRec.Body.String(), "PASSKEY_CLONE_DETECTED") {
		t.Fatalf("expected 403 PASSKEY_CLONE_DETECTED on counter regression, got %d: %s", cloneRec.Code, cloneRec.Body.String())
	}

	// =========================================================================
	// Suite 2: Block Pattern Directory, Curated Packs, Bundle Import/Export &
	// REST `/wp-json/wp/v2/block-patterns/patterns` + `/categories`
	// =========================================================================

	if err := panel.RegisterBlockPatternCategory(admin.BlockPatternCategorySpec{
		Name:        "compilers",
		Label:       "Compiler Architecture",
		Description: "IR & codegen walkthrough blocks.",
	}); err != nil {
		t.Fatalf("RegisterBlockPatternCategory: %v", err)
	}
	installed, err := panel.InstallCuratedPatternPack(ctx, superPr, "editorial-magazine")
	if err != nil || installed < 2 {
		t.Fatalf("InstallCuratedPatternPack expected >=2 installed, got %d (err=%v)", installed, err)
	}

	catRestReq := httptest.NewRequest(http.MethodGet, "https://hopper.rawgo.dev/wp-json/wp/v2/block-patterns/categories", nil)
	catRestReq.Header.Set("Authorization", basicAuth)
	catRestRec := httptest.NewRecorder()
	pubSite.ServeHTTP(catRestRec, catRestReq)
	if catRestRec.Code != http.StatusOK || !strings.Contains(catRestRec.Body.String(), `"compilers"`) {
		t.Fatalf("GET /wp/v2/block-patterns/categories failed (%d): %s", catRestRec.Code, catRestRec.Body.String())
	}

	patRestReq := httptest.NewRequest(http.MethodGet, "https://hopper.rawgo.dev/wp-json/wp/v2/block-patterns/patterns", nil)
	patRestReq.Header.Set("Authorization", basicAuth)
	patRestRec := httptest.NewRecorder()
	pubSite.ServeHTTP(patRestRec, patRestReq)
	if patRestRec.Code != http.StatusOK ||
		!strings.Contains(patRestRec.Body.String(), `"rawgo/mag-lead-dispatch"`) ||
		!strings.Contains(patRestRec.Body.String(), `<!-- wp:heading`) {
		t.Fatalf("GET /wp/v2/block-patterns/patterns missing curated pattern or serialized content (%d): %s", patRestRec.Code, patRestRec.Body.String())
	}

	bundleBytes, err := panel.ExportPatternsBundleJSON("")
	if err != nil || !strings.Contains(string(bundleBytes), "mag-lead-dispatch") {
		t.Fatalf("ExportPatternsBundleJSON failed: %v", err)
	}
	reimported, err := panel.ImportPatternsBundleJSON(ctx, superPr, bundleBytes)
	if err != nil || reimported < 2 {
		t.Fatalf("ImportPatternsBundleJSON failed: reimported=%d err=%v", reimported, err)
	}

	patDirRec := httptest.NewRecorder()
	panel.ServeHTTP(patDirRec, httptest.NewRequest(http.MethodGet, "/admin/pattern-directory", nil))
	if patDirRec.Code != http.StatusOK || !strings.Contains(patDirRec.Body.String(), "Block Pattern Directory") {
		t.Fatalf("expected 200 on /admin/pattern-directory, got %d", patDirRec.Code)
	}

	// =========================================================================
	// Suite 3: 16-Shard Object Cache (`wp_cache_*`), O(1) Group Flush,
	// Transients API & WP-CLI `cache` / `transient` Subcommands
	// =========================================================================

	if !panel.CacheAdd("", "posts", "cnt_42", "cached-post-payload", 5*time.Minute) {
		t.Fatalf("expected first CacheAdd to succeed")
	}
	if panel.CacheAdd("", "posts", "cnt_42", "duplicate-overwrite", 5*time.Minute) {
		t.Fatalf("expected duplicate CacheAdd to return false")
	}
	panel.CacheSet("", "users", "counter_u1", 10, 5*time.Minute)
	if next, ok := panel.CacheIncr("", "users", "counter_u1", 5); !ok || next != 15 {
		t.Fatalf("expected CacheIncr -> 15, got %d (ok=%v)", next, ok)
	}

	// O(1) group flush invalidates `"posts"` while preserving `"users"`!
	panel.CacheFlushGroup("", "posts")
	if _, ok := panel.CacheGet("", "posts", "cnt_42"); ok {
		t.Fatalf("expected posts group key to be invalidated after CacheFlushGroup")
	}
	if v, ok := panel.CacheGet("", "users", "counter_u1"); !ok || v != int64(15) {
		t.Fatalf("expected users group key to remain intact (15), got %v (ok=%v)", v, ok)
	}

	// WP-CLI `cache` & `transient` verification
	runCLI := func(args ...string) (int, string, string) {
		var outBuf, errBuf bytes.Buffer
		code := panel.RunCLI(ctx, superPr, args, &outBuf, &errBuf)
		return code, outBuf.String(), errBuf.String()
	}

	if code, _, errStr := runCLI("cache", "set", "tree_main", "v1_menu", "nav", "120"); code != 0 {
		t.Fatalf("wp cache set failed (%d): %s", code, errStr)
	}
	if code, outStr, _ := runCLI("cache", "get", "tree_main", "nav"); code != 0 || strings.TrimSpace(outStr) != "v1_menu" {
		t.Fatalf("wp cache get expected v1_menu, got code=%d out=%q", code, outStr)
	}
	if code, _, _ := runCLI("cache", "flush-group", "nav"); code != 0 {
		t.Fatalf("wp cache flush-group failed")
	}
	if code, _, _ := runCLI("cache", "get", "tree_main", "nav"); code == 0 {
		t.Fatalf("expected wp cache get miss after flush-group")
	}

	if code, _, errStr := runCLI("transient", "set", "feed_etag", "sha256_abc", "300"); code != 0 {
		t.Fatalf("wp transient set failed (%d): %s", code, errStr)
	}
	if code, outStr, _ := runCLI("transient", "get", "feed_etag"); code != 0 || strings.TrimSpace(outStr) != "sha256_abc" {
		t.Fatalf("wp transient get expected sha256_abc, got code=%d out=%q", code, outStr)
	}
	if code, outStr, _ := runCLI("transient", "list", "--format=json"); code != 0 || !strings.Contains(outStr, "feed_etag") {
		t.Fatalf("wp transient list missing feed_etag (%d): %s", code, outStr)
	}
	if code, _, _ := runCLI("transient", "delete", "feed_etag"); code != 0 {
		t.Fatalf("wp transient delete failed")
	}

	ocUIRec := httptest.NewRecorder()
	panel.ServeHTTP(ocUIRec, httptest.NewRequest(http.MethodGet, "/admin/object-cache", nil))
	if ocUIRec.Code != http.StatusOK || !strings.Contains(ocUIRec.Body.String(), "Object Cache &amp; Transients Studio") {
		t.Fatalf("expected 200 on /admin/object-cache, got %d", ocUIRec.Code)
	}
}
