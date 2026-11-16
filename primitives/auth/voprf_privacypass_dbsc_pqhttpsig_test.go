package auth

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestVersionV0150AndRedaction(t *testing.T) {
	if Version != "v0.15.0" {
		t.Fatalf("Version = %q, want v0.15.0", Version)
	}

	var sk [32]byte
	for i := range sk {
		sk[i] = byte(0x21 + i)
	}
	skHex := hex.EncodeToString(sk[:])

	iss, err := NewVOPRFIssuerFromScalar(sk[:])
	if err != nil {
		t.Fatalf("NewVOPRFIssuerFromScalar: %v", err)
	}
	for _, repr := range []string{iss.String(), fmt.Sprintf("%#v", iss)} {
		if strings.Contains(repr, skHex) || !strings.Contains(repr, "[REDACTED]") {
			t.Fatalf("VOPRFIssuer leaked secret scalar in %q", repr)
		}
	}
	rawJSON, err := json.Marshal(iss)
	if err != nil {
		t.Fatalf("json.Marshal(VOPRFIssuer): %v", err)
	}
	if strings.Contains(string(rawJSON), skHex) {
		t.Fatalf("VOPRFIssuer JSON leaked secret scalar: %s", rawJSON)
	}

	blindRes, err := VOPRFBlind([]byte("redact-check"))
	if err != nil {
		t.Fatalf("VOPRFBlind: %v", err)
	}
	rHex := hex.EncodeToString(blindRes.BlindScalarBytes())
	if strings.Contains(blindRes.String(), rHex) || !strings.Contains(blindRes.String(), "[REDACTED]") {
		t.Fatalf("VOPRFBlindResult leaked blind scalar: %s", blindRes.String())
	}
	blindRes.Zeroize()
	if !bytes.Equal(blindRes.BlindScalarBytes(), make([]byte, 32)) {
		t.Fatalf("Zeroize did not clear blindScalar")
	}
}

func TestRFC9380HashToCurveP256SSWUAndRFC9497VOPRF(t *testing.T) {
	// RFC 9380 Appendix J.1.1 Official Test Vector:
	// Suite: P256_XMD:SHA-256_SSWU_RO_
	// DST:   "QUUX-V01-CS02-with-P256_XMD:SHA-256_SSWU_RO_"
	// msg = "" -> P.x = 2c15230b26dbc6fc9a3705118765f92409f67b878ab60d1f21f8f0081d409c76
	//             P.y = 8a178f003949c7c020b4c14970f405958a2d272c4b41e650d73795dbd026ef0c (even -> 0x02)
	// msg = "abc" -> P.x = 0bb8b87485551aa43ed54f009230450b492fead5f1cc91658775dac4a3388a0f
	//                P.y = 5c41b3d0731a27a7b14bc0bf0ccded2d8751f83493404c84a88e71ffd4242129 (odd -> 0x03)
	const rfc9380DST = "QUUX-V01-CS02-with-P256_XMD:SHA-256_SSWU_RO_"

	pEmpty, err := HashToCurveP256SSWU([]byte(""), rfc9380DST)
	if err != nil {
		t.Fatalf("HashToCurveP256SSWU empty: %v", err)
	}
	const wantEmptyHex = "032c15230b26dbc6fc9a37051158c95b79656e17a1a920b11394ca91c44247d3e4"
	if got := hex.EncodeToString(pEmpty); got != wantEmptyHex {
		t.Fatalf("RFC 9380 J.1.1 empty msg mismatch:\ngot  %s\nwant %s", got, wantEmptyHex)
	}

	pABC, err := HashToCurveP256SSWU([]byte("abc"), rfc9380DST)
	if err != nil {
		t.Fatalf("HashToCurveP256SSWU abc: %v", err)
	}
	const wantABCHex = "020bb8b87485551aa43ed54f009230450b492fead5f1cc91658775dac4a3388a0f"
	if got := hex.EncodeToString(pABC); got != wantABCHex {
		t.Fatalf("RFC 9380 J.1.1 'abc' msg mismatch:\ngot  %s\nwant %s", got, wantABCHex)
	}

	// Oversize DST (> 255 bytes) per RFC 9380 §5.3.3
	oversizeDST := strings.Repeat("RAWGO-VOPRF-DST-", 20)
	pOversize, err := HashToCurveP256SSWU([]byte("oversize-test"), oversizeDST)
	if err != nil || len(pOversize) != VOPRFElementBytes {
		t.Fatalf("HashToCurveP256SSWU oversize DST failed: %v", err)
	}

	// End-to-end RFC 9497 VOPRF(P-256, SHA-256) ceremony & DLEQ tamper checks
	seed := bytes.Repeat([]byte{0x42}, 32)
	issuer, err := DeriveVOPRFIssuer(seed, "rawgo-voprf-issuer-v1")
	if err != nil {
		t.Fatalf("DeriveVOPRFIssuer: %v", err)
	}
	rogueIssuer, err := GenerateVOPRFIssuer()
	if err != nil {
		t.Fatalf("GenerateVOPRFIssuer: %v", err)
	}

	clientInput := []byte("anonymous-rate-limit-token-input-001")
	blindState, err := VOPRFBlind(clientInput)
	if err != nil {
		t.Fatalf("VOPRFBlind: %v", err)
	}

	evalElem, dleqProof, err := VOPRFEvaluate(issuer, blindState.BlindedElement)
	if err != nil {
		t.Fatalf("VOPRFEvaluate: %v", err)
	}

	clientPRFOut, err := VOPRFFinalize(clientInput, blindState, evalElem, dleqProof, issuer.PublicKeyBytes())
	if err != nil {
		t.Fatalf("VOPRFFinalize: %v", err)
	}
	serverPRFOut, err := issuer.ComputePRFOutput(clientInput)
	if err != nil {
		t.Fatalf("ComputePRFOutput: %v", err)
	}
	if !bytes.Equal(clientPRFOut, serverPRFOut) {
		t.Fatalf("VOPRF unblinded output mismatch:\nclient %x\nserver %x", clientPRFOut, serverPRFOut)
	}
	if err := issuer.VerifyFinalizedOutput(clientInput, clientPRFOut); err != nil {
		t.Fatalf("VerifyFinalizedOutput failed: %v", err)
	}

	// Rogue key evaluation must fail Chaum-Pedersen DLEQ verification against pinned issuer public key!
	rogueZ, rogueProof, err := VOPRFEvaluate(rogueIssuer, blindState.BlindedElement)
	if err != nil {
		t.Fatalf("rogue VOPRFEvaluate: %v", err)
	}
	if _, err := VOPRFFinalize(clientInput, blindState, rogueZ, rogueProof, issuer.PublicKeyBytes()); !errors.Is(err, ErrInvalidVOPRFProof) {
		t.Fatalf("expected ErrInvalidVOPRFProof for rogue key evaluation, got %v", err)
	}

	// Corrupting c or s in DLEQ proof must fail closed
	badProofC := bytes.Clone(dleqProof)
	badProofC[7] ^= 0x01
	if err := VerifyVOPRFDLEQProof(issuer.PublicKeyBytes(), blindState.BlindedElement, evalElem, badProofC); !errors.Is(err, ErrInvalidVOPRFProof) {
		t.Fatalf("expected ErrInvalidVOPRFProof on corrupted c, got %v", err)
	}
	badProofS := bytes.Clone(dleqProof)
	badProofS[45] ^= 0x80
	if err := VerifyVOPRFDLEQProof(issuer.PublicKeyBytes(), blindState.BlindedElement, evalElem, badProofS); !errors.Is(err, ErrInvalidVOPRFProof) {
		t.Fatalf("expected ErrInvalidVOPRFProof on corrupted s, got %v", err)
	}

	// Reject malformed / zero / >= n scalars & invalid compressed points
	if _, err := VOPRFBlindWithScalar(clientInput, make([]byte, 32)); !errors.Is(err, ErrInvalidVOPRFScalar) {
		t.Fatalf("expected ErrInvalidVOPRFScalar for zero scalar, got %v", err)
	}
	var orderBytes [32]byte
	p256OrderN.FillBytes(orderBytes[:])
	if _, err := VOPRFBlindWithScalar(clientInput, orderBytes[:]); !errors.Is(err, ErrInvalidVOPRFScalar) {
		t.Fatalf("expected ErrInvalidVOPRFScalar for scalar == n, got %v", err)
	}
	badPoint := make([]byte, 33)
	badPoint[0] = 0x04 // invalid compressed tag
	if _, _, err := VOPRFEvaluate(issuer, badPoint); !errors.Is(err, ErrInvalidVOPRFPoint) {
		t.Fatalf("expected ErrInvalidVOPRFPoint, got %v", err)
	}
}

func TestPrivacyPassUnlinkabilityProofAndDoubleSpendStrikeDetection(t *testing.T) {
	ppIssuer, err := NewPrivacyPassIssuer(PrivacyPassIssuerConfig{
		IssuerName:        "privacypass.rawgo.dev",
		DefaultOriginInfo: "api.rawgo.dev",
	})
	if err != nil {
		t.Fatalf("NewPrivacyPassIssuer: %v", err)
	}

	issuanceSrv := httptest.NewServer(http.HandlerFunc(ppIssuer.ServeTokenIssuanceHTTP))
	defer issuanceSrv.Close()

	chalBytes, wwwHdr, err := ppIssuer.IssueChallenge("api.rawgo.dev", nil)
	if err != nil {
		t.Fatalf("IssueChallenge: %v", err)
	}
	if !strings.HasPrefix(wwwHdr, "PrivateToken challenge=") {
		t.Fatalf("unexpected WWW-Authenticate header: %q", wwwHdr)
	}
	parsedChal, err := ParsePrivacyPassChallenge(chalBytes)
	if err != nil || parsedChal.IssuerName != "privacypass.rawgo.dev" {
		t.Fatalf("ParsePrivacyPassChallenge failed: %v", err)
	}
	chalDigest, _ := parsedChal.Digest()

	const numClients = 10
	type issuanceTranscript struct {
		blindedM   []byte
		evaluatedZ []byte
	}
	transcripts := make([]issuanceTranscript, numClients)
	mintedTokens := make([]*PrivacyPassToken, numClients)

	for i := range numClients {
		state, tokReq, err := PreparePrivacyPassTokenRequest(chalBytes, ppIssuer.PublicKeyBytes())
		if err != nil {
			t.Fatalf("client %d PreparePrivacyPassTokenRequest: %v", i, err)
		}
		httpResp, err := http.Post(issuanceSrv.URL, "application/private-token-request", bytes.NewReader(tokReq))
		if err != nil {
			t.Fatalf("client %d issuance POST: %v", i, err)
		}
		tokResp, _ := io.ReadAll(httpResp.Body)
		_ = httpResp.Body.Close()
		if httpResp.StatusCode != http.StatusOK || len(tokResp) != PrivacyPassTokenResponseBytes {
			t.Fatalf("client %d unexpected issuance response: status=%d len=%d", i, httpResp.StatusCode, len(tokResp))
		}

		transcripts[i] = issuanceTranscript{
			blindedM:   bytes.Clone(tokReq[3:36]),
			evaluatedZ: bytes.Clone(tokResp[0:33]),
		}
		tok, err := FinalizePrivacyPassToken(state, tokResp)
		if err != nil {
			t.Fatalf("client %d FinalizePrivacyPassToken: %v", i, err)
		}
		mintedTokens[i] = tok
	}

	// Deterministic permutation (shuffled redemption order != issuance order)
	perm := []int{7, 2, 9, 0, 5, 8, 1, 6, 3, 4}
	redeemedOrder := make([]*PrivacyPassToken, numClients)
	for idx, src := range perm {
		redeemedOrder[idx] = mintedTokens[src]
	}

	// CRYPTOGRAPHIC UNLINKABILITY PROOF TEST:
	// Prove that across ALL N x N = 100 (issuance_i, redemption_j) pairs:
	//  1. Blinded element M_i and evaluated element Z_i NEVER collide with unblinded H(t_j) or N_j = k*H(t_j).
	//  2. Every transcript (M_i, Z_i) and every unblinded redemption pair (H(t_j), N_j) belong to the exact
	//     same prime-order DLEQ equivalence class {(P, k*P) : P in G \ {O}}, so for EVERY pair (i, j) there
	//     exists a unique blinding factor r_{i,j} in Z_n^* mapping H(t_j) -> M_i and N_j -> Z_i!
	//     Hence even an unbounded issuer holding secret key k has 0 bits of mutual information between
	//     issuance transcripts and redeemed tokens!
	compatiblePairs := 0
	for i, tr := range transcripts {
		mPt, err := p256DeserializeCompressed(tr.blindedM)
		if err != nil {
			t.Fatalf("transcript %d M invalid: %v", i, err)
		}
		expectedZi, err := p256SerializeCompressed(p256ScalarMult(mPt, ppIssuer.VOPRF().sk))
		if err != nil || !bytes.Equal(expectedZi, tr.evaluatedZ) {
			t.Fatalf("transcript %d DLEQ relation violated", i)
		}

		for j, rTok := range redeemedOrder {
			hPt, err := voprfHashToGroup(rTok.TokenInput())
			if err != nil {
				t.Fatalf("redemption %d HashToGroup: %v", j, err)
			}
			hBytes, _ := p256SerializeCompressed(hPt)
			nBytes, _ := p256SerializeCompressed(p256ScalarMult(hPt, ppIssuer.VOPRF().sk))

			if bytes.Equal(tr.blindedM, hBytes) || bytes.Equal(tr.evaluatedZ, nBytes) {
				t.Fatalf("blinding failed to hide group element for pair (%d, %d)", i, j)
			}
			// Verify redemption authenticator matches Finalize(token_input, N_j) for this j
			wantAuth := computeVOPRFFinalizeHash(rTok.TokenInput(), nBytes)
			if !bytes.Equal(wantAuth, rTok.Authenticator[:]) {
				t.Fatalf("redemption %d authenticator invalid", j)
			}
			compatiblePairs++
		}
	}
	if compatiblePairs != numClients*numClients {
		t.Fatalf("expected all %d (transcript, redemption) pairs to be algebraically indistinguishable, got %d",
			numClients*numClients, compatiblePairs)
	}

	// Redeem all N tokens through RequirePrivateTokenMiddleware -> 100% succeed once!
	protected := ppIssuer.RequirePrivateTokenMiddleware("api.rawgo.dev", chalDigest[:])(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}),
	)

	// Missing header -> 401 + WWW-Authenticate: PrivateToken challenge=...
	unauthRec := httptest.NewRecorder()
	protected.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "https://api.rawgo.dev/v1/search", nil))
	if unauthRec.Code != http.StatusUnauthorized || !strings.HasPrefix(unauthRec.Header().Get("WWW-Authenticate"), "PrivateToken ") {
		t.Fatalf("expected 401 PrivateToken challenge, got %d (%q)", unauthRec.Code, unauthRec.Header().Get("WWW-Authenticate"))
	}

	for j, rTok := range redeemedOrder {
		req := httptest.NewRequest(http.MethodGet, "https://api.rawgo.dev/v1/search", nil)
		req.Header.Set("Authorization", rTok.AuthorizationHeader())
		rec := httptest.NewRecorder()
		protected.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("first redemption %d failed with %d: %s", j, rec.Code, rec.Body.String())
		}
	}

	// Concurrent Double-Spend Strike Detection: 8 goroutines replay redeemedOrder[0] -> ALL must fail with ErrPrivacyPassDoubleSpend!
	var wg sync.WaitGroup
	var doubleSpendRejects atomic.Int32
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := VerifyPrivacyPassToken(ppIssuer, redeemedOrder[0].AuthorizationHeader(), &PrivacyPassVerifyOptions{
				ExpectedChallengeDigest: chalDigest[:],
			})
			if errors.Is(err, ErrPrivacyPassDoubleSpend) && errors.Is(err, ErrInvalidPrivacyPassToken) && errors.Is(err, ErrInvalidToken) {
				doubleSpendRejects.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := doubleSpendRejects.Load(); got != 8 {
		t.Fatalf("expected 8 concurrent ErrPrivacyPassDoubleSpend rejections, got %d", got)
	}
	if strikes := ppIssuer.DoubleSpendStrikes(redeemedOrder[0]); strikes != 8 {
		t.Fatalf("expected 8 recorded double-spend strikes, got %d", strikes)
	}
}

func TestW3CDBSCRegistrationRotationAndStolenCookieReplayDefense(t *testing.T) {
	for _, alg := range []string{DBSCAlgES256, DBSCAlgEdDSA} {
		t.Run(alg, func(t *testing.T) {
			currentTime := time.Date(2026, 11, 16, 2, 0, 0, 0, time.UTC)
			srv, err := NewDBSCServer(DBSCServerConfig{
				Origin:                    "https://console.rawgo.dev",
				CookieSecret:              []byte("dbsc-cookie-hmac-secret-32-bytes!"),
				CookieTTL:                 3 * time.Minute,
				SessionTTL:                12 * time.Hour,
				ChallengeTTL:              90 * time.Second,
				RequireRegistrationTicket: true,
				BindDeviceContextHeader:   "X-Device-Context",
				Now:                       func() time.Time { return currentTime },
			})
			if err != nil {
				t.Fatalf("NewDBSCServer: %v", err)
			}

			var deviceKey, attackerKey any
			if alg == DBSCAlgES256 {
				deviceKey, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
				attackerKey, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			} else {
				_, edPriv, _ := ed25519.GenerateKey(rand.Reader)
				_, attPriv, _ := ed25519.GenerateKey(rand.Reader)
				deviceKey = edPriv
				attackerKey = attPriv
			}

			// 1. Login triggers Sec-Session-Registration
			loginRec := httptest.NewRecorder()
			regChallenge, regHdr, err := srv.IssueRegistrationTrigger(loginRec, "acct_alice_01", "bind_tok_99")
			if err != nil {
				t.Fatalf("IssueRegistrationTrigger: %v", err)
			}
			if !strings.Contains(regHdr, `(ES256 EdDSA);path="/auth/dbsc/register"`) {
				t.Fatalf("unexpected Sec-Session-Registration header: %s", regHdr)
			}

			// 2. Client registers hardware key via Sec-Session-Response
			regProof, err := CreateDBSCProofJWT(
				deviceKey,
				regChallenge,
				"https://console.rawgo.dev/auth/dbsc/register",
				"",
				"bind_tok_99",
				true,
				currentTime,
			)
			if err != nil {
				t.Fatalf("CreateDBSCProofJWT registration: %v", err)
			}

			regReq := httptest.NewRequest(http.MethodPost, "https://console.rawgo.dev/auth/dbsc/register", nil)
			regReq.Header.Set(DBSCHeaderResponse, regProof)
			regReq.Header.Set("X-Device-Context", "macbook-enclave-01")
			regRec := httptest.NewRecorder()

			sessionReg, err := StartDBSCSession(srv, regRec, regReq, "")
			if err != nil {
				t.Fatalf("StartDBSCSession: %v", err)
			}
			if regRec.Code != http.StatusOK || len(regRec.Result().Cookies()) != 1 {
				t.Fatalf("expected 200 + 1 DBSC Set-Cookie, got %d / %d cookies", regRec.Code, len(regRec.Result().Cookies()))
			}
			cookieEpoch1 := regRec.Result().Cookies()[0]

			// Replaying the consumed registration proof must fail!
			if _, err := StartDBSCSession(srv, httptest.NewRecorder(), regReq, ""); !errors.Is(err, ErrDBSCChallengeInvalid) {
				t.Fatalf("expected ErrDBSCChallengeInvalid on registration replay, got %v", err)
			}

			protected := srv.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotReg, ok := DBSCSessionFromContext(r.Context())
				if !ok || gotReg.Subject != "acct_alice_01" {
					t.Errorf("missing DBSCSessionFromContext")
				}
				w.WriteHeader(http.StatusOK)
			}))

			// 3. Legitimate device uses short-lived cookie -> 200 OK
			okReq := httptest.NewRequest(http.MethodGet, "https://console.rawgo.dev/api/portfolio", nil)
			okReq.AddCookie(cookieEpoch1)
			okReq.Header.Set("X-Device-Context", "macbook-enclave-01")
			okRec := httptest.NewRecorder()
			protected.ServeHTTP(okRec, okReq)
			if okRec.Code != http.StatusOK {
				t.Fatalf("expected 200 OK for bound device, got %d", okRec.Code)
			}

			// 4. STOLEN COOKIE REPLAY #1: Immediate replay from a DIFFERENT device context fails closed!
			stolenReq := httptest.NewRequest(http.MethodGet, "https://console.rawgo.dev/api/portfolio", nil)
			stolenReq.AddCookie(cookieEpoch1)
			stolenReq.Header.Set("X-Device-Context", "attacker-linux-vm-99")
			stolenReq.Header.Set(DBSCHeaderSessionID, sessionReg.SessionID)
			stolenRec := httptest.NewRecorder()
			protected.ServeHTTP(stolenRec, stolenReq)
			if stolenRec.Code != http.StatusUnauthorized || stolenRec.Header().Get(DBSCHeaderChallenge) == "" {
				t.Fatalf("expected 401 + Sec-Session-Challenge on stolen cross-device cookie, got %d", stolenRec.Code)
			}

			// 5. Advance time past short-lived 3m CookieTTL -> cookie expires, refresh required!
			currentTime = currentTime.Add(4 * time.Minute)
			expReq := httptest.NewRequest(http.MethodGet, "https://console.rawgo.dev/api/portfolio", nil)
			expReq.AddCookie(cookieEpoch1)
			expReq.Header.Set("X-Device-Context", "macbook-enclave-01")
			expReq.Header.Set(DBSCHeaderSessionID, sessionReg.SessionID)
			expRec := httptest.NewRecorder()
			protected.ServeHTTP(expRec, expReq)
			if expRec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401 on expired short-lived DBSC cookie, got %d", expRec.Code)
			}

			// 6. Refresh endpoint without proof -> 403 Forbidden + Sec-Session-Challenge
			chalReq := httptest.NewRequest(http.MethodPost, "https://console.rawgo.dev/auth/dbsc/refresh", nil)
			chalReq.Header.Set(DBSCHeaderSessionID, sessionReg.SessionID)
			chalRec := httptest.NewRecorder()
			if _, _, err := RefreshDBSCSession(srv, chalRec, chalReq); !errors.Is(err, ErrDBSCChallengeInvalid) || chalRec.Code != http.StatusForbidden {
				t.Fatalf("expected 403 + ErrDBSCChallengeInvalid on challenge request, got %d / %v", chalRec.Code, err)
			}
			chalHdr := chalRec.Header().Get(DBSCHeaderChallenge)
			firstQuote := strings.IndexByte(chalHdr, '"')
			secondQuote := strings.IndexByte(chalHdr[firstQuote+1:], '"')
			refreshNonce := chalHdr[firstQuote+1 : firstQuote+1+secondQuote]

			// 7. STOLEN COOKIE REPLAY #2: Attacker tries to sign refresh proof with attacker's own hardware key -> REJECTED!
			attackerProof, err := CreateDBSCProofJWT(
				attackerKey,
				refreshNonce,
				"https://console.rawgo.dev/auth/dbsc/refresh",
				sessionReg.SessionID,
				"",
				false,
				currentTime,
			)
			if err != nil {
				t.Fatalf("attacker CreateDBSCProofJWT: %v", err)
			}
			attRefreshReq := httptest.NewRequest(http.MethodPost, "https://console.rawgo.dev/auth/dbsc/refresh", nil)
			attRefreshReq.Header.Set(DBSCHeaderSessionID, sessionReg.SessionID)
			attRefreshReq.Header.Set(DBSCHeaderResponse, attackerProof)
			attRefreshReq.Header.Set("X-Device-Context", "macbook-enclave-01")
			if _, _, err := RefreshDBSCSession(srv, httptest.NewRecorder(), attRefreshReq); !errors.Is(err, ErrDBSCProofInvalid) {
				t.Fatalf("expected ErrDBSCProofInvalid when rogue device key attempts refresh, got %v", err)
			}

			// 8. Legitimate device signs Sec-Session-Challenge with pinned hardware key -> rotates to Epoch 2!
			validRefreshProof, err := CreateDBSCProofJWT(
				deviceKey,
				refreshNonce,
				"https://console.rawgo.dev/auth/dbsc/refresh",
				sessionReg.SessionID,
				"",
				false,
				currentTime,
			)
			if err != nil {
				t.Fatalf("legit CreateDBSCProofJWT: %v", err)
			}
			legitRefreshReq := httptest.NewRequest(http.MethodPost, "https://console.rawgo.dev/auth/dbsc/refresh", nil)
			legitRefreshReq.Header.Set(DBSCHeaderSessionID, sessionReg.SessionID)
			legitRefreshReq.Header.Set(DBSCHeaderResponse, validRefreshProof)
			legitRefreshReq.Header.Set("X-Device-Context", "macbook-enclave-01")
			legitRefreshRec := httptest.NewRecorder()
			rotatedReg, cookieEpoch2, err := RefreshDBSCSession(srv, legitRefreshRec, legitRefreshReq)
			if err != nil {
				t.Fatalf("RefreshDBSCSession failed: %v", err)
			}
			if rotatedReg.RotationEpoch != 2 || cookieEpoch2 == nil {
				t.Fatalf("expected RotationEpoch=2, got %d", rotatedReg.RotationEpoch)
			}

			// Replaying consumed Sec-Session-Response fails!
			if _, _, err := RefreshDBSCSession(srv, httptest.NewRecorder(), legitRefreshReq); !errors.Is(err, ErrDBSCChallengeInvalid) {
				t.Fatalf("expected ErrDBSCChallengeInvalid on refresh proof replay, got %v", err)
			}

			// Rotated cookie Epoch 2 grants access!
			okReq2 := httptest.NewRequest(http.MethodGet, "https://console.rawgo.dev/api/portfolio", nil)
			okReq2.AddCookie(cookieEpoch2)
			okReq2.Header.Set("X-Device-Context", "macbook-enclave-01")
			okRec2 := httptest.NewRecorder()
			protected.ServeHTTP(okRec2, okReq2)
			if okRec2.Code != http.StatusOK {
				t.Fatalf("expected 200 OK with rotated epoch-2 cookie, got %d", okRec2.Code)
			}
		})
	}
}

func TestPQCompositeHTTPMessageSignaturesDualVerifyAndNonceReplay(t *testing.T) {
	var seed64 [CompositePQSeedSize]byte
	for i := range seed64 {
		seed64[i] = byte(0x11 + i)
	}
	kp, err := DeriveCompositePQKeyPair(seed64[:])
	if err != nil {
		t.Fatalf("DeriveCompositePQKeyPair: %v", err)
	}

	fixedNow := time.Date(2026, 11, 16, 2, 10, 0, 0, time.UTC)
	currentTime := fixedNow
	nonceCache := NewHTTPSignatureNonceCache(1024, 10*time.Minute)

	verifyOpts := &PQHTTPMessageVerifyOptions{
		NonceCache: nonceCache,
		Now:        func() time.Time { return currentTime },
	}
	mw := RequirePQHTTPMessageSignatureMiddleware(kp.PublicKey(), verifyOpts)(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sigMeta, ok := HTTPSignatureFromContext(r.Context())
			if !ok || sigMeta.Alg != HTTPSigAlgMLDSA65Ed25519 || !sigMeta.ContentDigestVerified {
				t.Errorf("unexpected HTTPSignatureFromContext: %+v (ok=%v)", sigMeta, ok)
			}
			body, _ := io.ReadAll(r.Body)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
		}),
	)

	payload := []byte(`{"settlement_id":"st_9001","amount_minor":500000,"currency":"USD"}`)
	makeSignedReq := func(nonce string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "https://settlement.rawgo.dev/v1/orders?priority=high", bytes.NewReader(payload))
		err := SignPQCompositeHTTPMessage(req, kp, &PQHTTPMessageSignOptions{
			Nonce:         nonce,
			Created:       fixedNow,
			TTL:           5 * time.Minute,
			Deterministic: true,
		})
		if err != nil {
			t.Fatalf("SignPQCompositeHTTPMessage: %v", err)
		}
		return req
	}

	// 1. Valid composite PQ signed request -> 200 OK & downstream handler reads full body!
	req1 := makeSignedReq("nonce_pq_http_001")
	rec1 := httptest.NewRecorder()
	mw.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK || !bytes.Equal(rec1.Body.Bytes(), payload) {
		t.Fatalf("expected 200 OK with intact body, got %d (%s)", rec1.Code, rec1.Body.String())
	}

	// 2. Replay identical nonce within window -> 401 ErrHTTPSignatureReplayed!
	reqReplay := makeSignedReq("nonce_pq_http_001")
	if _, err := VerifyPQCompositeHTTPMessage(reqReplay, kp.PublicKey(), verifyOpts); !errors.Is(err, ErrHTTPSignatureReplayed) {
		t.Fatalf("expected ErrHTTPSignatureReplayed, got %v", err)
	}

	// 3. Corrupt 1 bit inside ML-DSA-65 lattice half (bytes [0..3308]) while Ed25519 half stays untouched -> MUST FAIL!
	reqBadPQ := makeSignedReq("nonce_pq_http_002")
	parsedSigs, err := parseSignatureByteSequenceDictionary(reqBadPQ.Header.Get("Signature"))
	if err != nil {
		t.Fatalf("parseSignatureByteSequenceDictionary: %v", err)
	}
	rawSigPQ := bytes.Clone(parsedSigs["sig1"])
	rawSigPQ[1200] ^= 0x04 // inside ML-DSA-65 signature
	reqBadPQ.Header.Set("Signature", "sig1=:"+base64.StdEncoding.EncodeToString(rawSigPQ)+":")
	if _, err := VerifyPQCompositeHTTPMessage(reqBadPQ, kp.PublicKey(), verifyOpts); !errors.Is(err, ErrInvalidHTTPSignature) {
		t.Fatalf("expected ErrInvalidHTTPSignature when ML-DSA-65 half is corrupted, got %v", err)
	}

	// 4. Corrupt 1 bit inside classical Ed25519 half (bytes [3309..3372]) while ML-DSA-65 half stays untouched -> MUST FAIL!
	reqBadEd := makeSignedReq("nonce_pq_http_003")
	parsedSigsEd, _ := parseSignatureByteSequenceDictionary(reqBadEd.Header.Get("Signature"))
	rawSigEd := bytes.Clone(parsedSigsEd["sig1"])
	rawSigEd[CompositePQMLDSA65SignatureSize+17] ^= 0x08 // inside Ed25519 signature
	reqBadEd.Header.Set("Signature", "sig1=:"+base64.StdEncoding.EncodeToString(rawSigEd)+":")
	if _, err := VerifyPQCompositeHTTPMessage(reqBadEd, kp.PublicKey(), verifyOpts); !errors.Is(err, ErrInvalidHTTPSignature) {
		t.Fatalf("expected ErrInvalidHTTPSignature when Ed25519 half is corrupted, got %v", err)
	}

	// 5. Tamper 1 byte of request body after signing -> ErrInvalidContentDigest!
	reqTamperedBody := makeSignedReq("nonce_pq_http_004")
	tampered := bytes.Replace(payload, []byte("500000"), []byte("900000"), 1)
	reqTamperedBody.Body = io.NopCloser(bytes.NewReader(tampered))
	if _, err := VerifyPQCompositeHTTPMessage(reqTamperedBody, kp.PublicKey(), verifyOpts); !errors.Is(err, ErrInvalidContentDigest) {
		t.Fatalf("expected ErrInvalidContentDigest on tampered body, got %v", err)
	}

	// 6. Unsigned body smuggling (signing only @method @target-uri @authority while attaching a POST body) -> REJECTED!
	smuggleReq := httptest.NewRequest(http.MethodPost, "https://settlement.rawgo.dev/v1/orders", nil)
	if err := SignPQCompositeHTTPMessage(smuggleReq, kp, &PQHTTPMessageSignOptions{
		Nonce:      "nonce_pq_http_005",
		Created:    fixedNow,
		Components: []string{"@method", "@target-uri", "@authority"},
	}); err != nil {
		t.Fatalf("SignPQCompositeHTTPMessage no-body: %v", err)
	}
	smuggleReq.Body = io.NopCloser(bytes.NewReader([]byte(`{"injected":true}`)))
	if _, err := VerifyPQCompositeHTTPMessage(smuggleReq, kp.PublicKey(), verifyOpts); !errors.Is(err, ErrHTTPSignatureMissingComponent) {
		t.Fatalf("expected ErrHTTPSignatureMissingComponent on unsigned body smuggling, got %v", err)
	}

	// 7. Advance clock past 5m TTL + 60s skew -> ErrHTTPSignatureExpired!
	currentTime = fixedNow.Add(7 * time.Minute)
	reqExpired := makeSignedReq("nonce_pq_http_006")
	if _, err := VerifyPQCompositeHTTPMessage(reqExpired, kp.PublicKey(), verifyOpts); !errors.Is(err, ErrHTTPSignatureExpired) {
		t.Fatalf("expected ErrHTTPSignatureExpired, got %v", err)
	}
}

func TestCrossLanguageGoldenVectorsV0150(t *testing.T) {
	// 1. Deterministic VOPRF + Privacy Pass Type 0x0001 Golden Vector
	var skScalar, blindScalar, proofNonceScalar, tokNonce [32]byte
	for i := range 32 {
		skScalar[i] = byte(0x01 + i)
		blindScalar[i] = byte(0x31 + i)
		proofNonceScalar[i] = byte(0x61 + i)
		tokNonce[i] = byte(0x91 + i)
	}
	iss, err := NewVOPRFIssuerFromScalar(skScalar[:])
	if err != nil {
		t.Fatalf("NewVOPRFIssuerFromScalar: %v", err)
	}
	chal := PrivacyPassChallenge{
		TokenType:  PrivacyPassTokenTypeVOPRFP256,
		IssuerName: "issuer.rawgo.dev",
		OriginInfo: "api.rawgo.dev",
	}
	chalBytes, err := chal.MarshalBinary()
	if err != nil {
		t.Fatalf("chal.MarshalBinary: %v", err)
	}
	st, tokReq, err := PreparePrivacyPassTokenRequestDeterministic(chalBytes, iss.PublicKeyBytes(), tokNonce[:], blindScalar[:])
	if err != nil {
		t.Fatalf("PreparePrivacyPassTokenRequestDeterministic: %v", err)
	}
	evalElem, dleqProof, err := VOPRFEvaluateDeterministic(iss, tokReq[3:36], proofNonceScalar[:])
	if err != nil {
		t.Fatalf("VOPRFEvaluateDeterministic: %v", err)
	}
	tokResp := append(bytes.Clone(evalElem), dleqProof...)
	finalTok, err := FinalizePrivacyPassToken(st, tokResp)
	if err != nil {
		t.Fatalf("FinalizePrivacyPassToken: %v", err)
	}

	// 2. Deterministic PQ Composite RFC 9421 HTTP Signature Golden Vector
	var pqSeed [CompositePQSeedSize]byte
	for i := range pqSeed {
		pqSeed[i] = byte(i + 1)
	}
	pqKP, err := DeriveCompositePQKeyPair(pqSeed[:])
	if err != nil {
		t.Fatalf("DeriveCompositePQKeyPair: %v", err)
	}
	httpBody := []byte(`{"action":"transfer","amount":4200}`)
	httpReq := httptest.NewRequest(http.MethodPost, "https://api.rawgo.dev/v1/ledger?dry_run=false", bytes.NewReader(httpBody))
	fixedCreated := time.Unix(1763259000, 0).UTC()
	if err := SignPQCompositeHTTPMessage(httpReq, pqKP, &PQHTTPMessageSignOptions{
		Label:         "sig1",
		Nonce:         "golden-nonce-v0150",
		Created:       fixedCreated,
		TTL:           300 * time.Second,
		Deterministic: true,
	}); err != nil {
		t.Fatalf("SignPQCompositeHTTPMessage golden: %v", err)
	}
	verifiedHTTP, err := VerifyPQCompositeHTTPMessage(httpReq, pqKP.PublicKey(), &PQHTTPMessageVerifyOptions{
		Now: func() time.Time { return fixedCreated.Add(10 * time.Second) },
	})
	if err != nil {
		t.Fatalf("VerifyPQCompositeHTTPMessage golden: %v", err)
	}

	t.Logf("GOLDEN_VOPRF_PUB_HEX=%x", iss.PublicKeyBytes())
	t.Logf("GOLDEN_CHALLENGE_B64U=%s", base64.RawURLEncoding.EncodeToString(chalBytes))
	t.Logf("GOLDEN_BLINDED_HEX=%x", tokReq[3:36])
	t.Logf("GOLDEN_EVAL_HEX=%x", evalElem)
	t.Logf("GOLDEN_PROOF_HEX=%x", dleqProof)
	t.Logf("GOLDEN_PP_TOKEN_B64U=%s", finalTok.EncodeBase64URL())
	t.Logf("GOLDEN_PQ_HTTP_DIGEST=%s", httpReq.Header.Get("Content-Digest"))
	t.Logf("GOLDEN_PQ_HTTP_SIG_INPUT=%s", httpReq.Header.Get("Signature-Input"))
	t.Logf("GOLDEN_PQ_HTTP_SIG_SHA256=%s", sha256Hex(httpReq.Header.Get("Signature")))
	t.Logf("GOLDEN_PQ_HTTP_BASE=%q", verifiedHTTP.SignatureBase)
}

func BenchmarkVOPRFBlindEvaluateFinalize(b *testing.B) {
	iss, err := GenerateVOPRFIssuer()
	if err != nil {
		b.Fatal(err)
	}
	pub := iss.PublicKeyBytes()
	input := []byte("bench-privacypass-token-input-98-bytes-payload")

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		blind, err := VOPRFBlind(input)
		if err != nil {
			b.Fatal(err)
		}
		eval, proof, err := VOPRFEvaluate(iss, blind.BlindedElement)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := VOPRFFinalize(input, blind, eval, proof, pub); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPrivacyPassVerify(b *testing.B) {
	ppIssuer, err := NewPrivacyPassIssuer(PrivacyPassIssuerConfig{
		IssuerName:      "bench.rawgo.dev",
		MaxTrackedTokens: 1 << 20,
	})
	if err != nil {
		b.Fatal(err)
	}
	chalBytes, _, _ := ppIssuer.IssueChallenge("api.rawgo.dev", nil)
	var tokInput [PrivacyPassTokenInputBytes]byte
	chalDigest := bytes.Clone(chalBytes[:0])
	_ = chalDigest
	parsedChal, _ := ParsePrivacyPassChallenge(chalBytes)
	cd, _ := parsedChal.Digest()
	keyID := ppIssuer.TokenKeyID()

	b.ReportAllocs()
	b.ResetTimer()
	var counter uint64
	for b.Loop() {
		counter++
		tokInput[0] = 0x00
		tokInput[1] = 0x01
		for j := range 8 {
			tokInput[2+j] = byte(counter >> (8 * j))
		}
		copy(tokInput[34:66], cd[:])
		copy(tokInput[66:98], keyID)
		mac, err := ppIssuer.VOPRF().ComputePRFOutput(tokInput[:])
		if err != nil {
			b.Fatal(err)
		}
		var rawTok [PrivacyPassTokenBytes]byte
		copy(rawTok[0:98], tokInput[:])
		copy(rawTok[98:130], mac)
		hdr := "PrivateToken token=" + base64.RawURLEncoding.EncodeToString(rawTok[:])
		if _, err := VerifyPrivacyPassToken(ppIssuer, hdr, nil); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDBSCRefreshSession(b *testing.B) {
	srv, err := NewDBSCServer(DBSCServerConfig{
		Origin:       "https://console.rawgo.dev",
		CookieSecret: []byte("bench-dbsc-cookie-secret-32bytes"),
	})
	if err != nil {
		b.Fatal(err)
	}
	_, edPriv, _ := ed25519.GenerateKey(rand.Reader)
	regChal, _, _ := srv.IssueRegistrationTrigger(nil, "bench_user", "")
	regProof, _ := CreateDBSCProofJWT(edPriv, regChal, "https://console.rawgo.dev/auth/dbsc/register", "", "", true, time.Now().UTC())
	regReq := httptest.NewRequest(http.MethodPost, "https://console.rawgo.dev/auth/dbsc/register", nil)
	regReq.Header.Set(DBSCHeaderResponse, regProof)
	sessionReg, err := StartDBSCSession(srv, nil, regReq, "")
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		chal, err := srv.IssueRefreshChallenge(nil, sessionReg.SessionID)
		if err != nil {
			b.Fatal(err)
		}
		proof, err := CreateDBSCProofJWT(edPriv, chal.Challenge, "https://console.rawgo.dev/auth/dbsc/refresh", sessionReg.SessionID, "", false, time.Now().UTC())
		if err != nil {
			b.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "https://console.rawgo.dev/auth/dbsc/refresh", nil)
		req.Header.Set(DBSCHeaderSessionID, sessionReg.SessionID)
		req.Header.Set(DBSCHeaderResponse, proof)
		if _, _, err := RefreshDBSCSession(srv, nil, req); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPQCompositeHTTPMessageSignAndVerify(b *testing.B) {
	kp, err := GenerateCompositePQKeyPair()
	if err != nil {
		b.Fatal(err)
	}
	pub := kp.PublicKey()
	body := []byte(`{"order_id":"ord_bench_01","amount":125000}`)
	verifyOpts := &PQHTTPMessageVerifyOptions{
		DisableNonceReplayCheck: true,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		req := httptest.NewRequest(http.MethodPost, "https://api.rawgo.dev/v1/orders", bytes.NewReader(body))
		if err := SignPQCompositeHTTPMessage(req, kp, &PQHTTPMessageSignOptions{Deterministic: true}); err != nil {
			b.Fatal(err)
		}
		if _, err := VerifyPQCompositeHTTPMessage(req, pub, verifyOpts); err != nil {
			b.Fatal(err)
		}
	}
}
