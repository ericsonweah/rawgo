package push_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/push"
)

func newTestBrowserSubscription(t *testing.T, endpointURL, vapidKeyID string) (push.Subscription, []byte, []byte) {
	t.Helper()
	uaPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ua P-256 key: %v", err)
	}
	uaPub := uaPriv.PublicKey().Bytes()
	var authSecret [16]byte
	if _, err := rand.Read(authSecret[:]); err != nil {
		t.Fatalf("generate auth secret: %v", err)
	}
	sub := push.Subscription{
		ID:         "sub_test_1",
		UserID:     "usr_42",
		TenantID:   "tnt_acme",
		DeviceID:   "dev_laptop",
		Endpoint:   endpointURL,
		VAPIDKeyID: vapidKeyID,
		Keys: push.SubscriptionKeys{
			P256DH: base64.RawURLEncoding.EncodeToString(uaPub),
			Auth:   base64.RawURLEncoding.EncodeToString(authSecret[:]),
		},
	}
	return sub, uaPriv.Bytes(), authSecret[:]
}

func TestMalformedKeysAndSubscriptions(t *testing.T) {
	now := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	validSub, _, _ := newTestBrowserSubscription(t, "https://fcm.googleapis.com/fcm/send/token-abc-123", "vapid_1")
	if err := validSub.Validate(now); err != nil {
		t.Fatalf("expected valid subscription to pass Validate, got %v", err)
	}

	// 1. Off-curve P-256 point (0x04 || X=1 || Y=1 is not on NIST P-256)
	var offCurve [65]byte
	offCurve[0] = 0x04
	offCurve[32] = 1
	offCurve[64] = 1
	badCurveSub := validSub.Clone()
	badCurveSub.Keys.P256DH = base64.RawURLEncoding.EncodeToString(offCurve[:])
	if err := badCurveSub.Validate(now); !errors.Is(err, push.ErrInvalidP256DH) {
		t.Fatalf("expected ErrInvalidP256DH for off-curve point, got %v", err)
	}

	// 2. Compressed point (33 bytes starting with 0x02) rejected
	var compressed [33]byte
	compressed[0] = 0x02
	compSub := validSub.Clone()
	compSub.Keys.P256DH = base64.RawURLEncoding.EncodeToString(compressed[:])
	if err := compSub.Validate(now); !errors.Is(err, push.ErrInvalidP256DH) {
		t.Fatalf("expected ErrInvalidP256DH for compressed point, got %v", err)
	}

	// 3. Invalid auth secret length (12 bytes instead of 16 bytes)
	shortAuthSub := validSub.Clone()
	shortAuthSub.Keys.Auth = base64.RawURLEncoding.EncodeToString(make([]byte, 12))
	if err := shortAuthSub.Validate(now); !errors.Is(err, push.ErrInvalidAuthSecret) {
		t.Fatalf("expected ErrInvalidAuthSecret for 12-byte auth secret, got %v", err)
	}

	// 4. Expired subscription
	pastMs := now.Add(-time.Minute).UnixMilli()
	expSub := validSub.Clone()
	expSub.ExpirationTime = &pastMs
	if err := expSub.Validate(now); !errors.Is(err, push.ErrExpiredSubscription) {
		t.Fatalf("expected ErrExpiredSubscription, got %v", err)
	}

	// 5. Endpoint without path, with fragment, with userinfo, or with http://
	for _, badEndpoint := range []string{
		"",
		"http://fcm.googleapis.com/fcm/send/abc",
		"https://fcm.googleapis.com",
		"https://fcm.googleapis.com/",
		"https://user:pass@fcm.googleapis.com/fcm/send/abc",
		"https://fcm.googleapis.com/fcm/send/abc#frag",
	} {
		s := validSub.Clone()
		s.Endpoint = badEndpoint
		if err := s.Validate(now); !errors.Is(err, push.ErrInvalidEndpoint) {
			t.Fatalf("endpoint %q: expected ErrInvalidEndpoint, got %v", badEndpoint, err)
		}
	}

	// 6. Strict JSON parsing rejects unknown fields and trailing data
	if _, err := push.ParseSubscriptionJSON([]byte(`{"endpoint":"https://fcm.googleapis.com/a","unknown":1}`)); !errors.Is(err, push.ErrInvalidSubscription) {
		t.Fatalf("expected ErrInvalidSubscription on unknown JSON field, got %v", err)
	}
}

func TestVAPIDKeyFormatsRotationCacheAndSeparation(t *testing.T) {
	now := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)

	k1, err := push.GenerateVAPIDKey()
	if err != nil {
		t.Fatalf("GenerateVAPIDKey k1: %v", err)
	}
	k2, err := push.GenerateVAPIDKey()
	if err != nil {
		t.Fatalf("GenerateVAPIDKey k2: %v", err)
	}

	// 1. Mismatched public key rejected on ParseVAPIDKeys
	if _, err := push.ParseVAPIDKeys(k1.PrivateKeyBase64URL(), k2.PublicKeyBase64URL(), "bad"); !errors.Is(err, push.ErrVAPIDKeyMismatch) {
		t.Fatalf("expected ErrVAPIDKeyMismatch when public key does not match private scalar, got %v", err)
	}

	// 2. PEM export/import round-trip
	pemBytes, err := k1.ExportPrivateKeyPEM()
	if err != nil {
		t.Fatalf("ExportPrivateKeyPEM: %v", err)
	}
	fromPEM, err := push.ParseVAPIDPEM(pemBytes, k1.KeyID())
	if err != nil || fromPEM.PublicKeyBase64URL() != k1.PublicKeyBase64URL() {
		t.Fatalf("ParseVAPIDPEM mismatch: err=%v", err)
	}

	// 3. JWK import and coordinate mismatch rejection
	pubJWK := k1.PublicJWK()
	validJWKBytes, _ := json.Marshal(map[string]string{
		"kty": "EC",
		"crv": "P-256",
		"kid": k1.KeyID(),
		"x":   pubJWK["x"],
		"y":   pubJWK["y"],
		"d":   k1.PrivateKeyBase64URL(),
	})
	if _, err := push.ParseVAPIDJWK(validJWKBytes); err != nil {
		t.Fatalf("ParseVAPIDJWK valid failed: %v", err)
	}
	badJWKBytes, _ := json.Marshal(map[string]string{
		"kty": "EC",
		"crv": "P-256",
		"x":   k2.PublicJWK()["x"],
		"y":   k2.PublicJWK()["y"],
		"d":   k1.PrivateKeyBase64URL(),
	})
	if _, err := push.ParseVAPIDJWK(badJWKBytes); !errors.Is(err, push.ErrVAPIDKeyMismatch) {
		t.Fatalf("expected ErrVAPIDKeyMismatch on tampered JWK coordinates, got %v", err)
	}

	// 4. Token expiration > 24h rejected per RFC 8292 §2
	if _, _, err := push.SignVAPIDToken(k1, "https://fcm.googleapis.com", "mailto:ops@example.com", now, now.Add(25*time.Hour), false); !errors.Is(err, push.ErrInvalidVAPIDExpiration) {
		t.Fatalf("expected ErrInvalidVAPIDExpiration for >24h token, got %v", err)
	}

	// 5. Invalid subject URI rejected
	for _, badSub := range []string{"", "http://insecure.example.com", "mailto:not-an-email", "ftp://files.example.com"} {
		if err := push.ValidateVAPIDSubject(badSub); !errors.Is(err, push.ErrInvalidVAPIDSubject) {
			t.Fatalf("subject %q: expected ErrInvalidVAPIDSubject, got %v", badSub, err)
		}
	}

	// 6. Bounded VAPIDTokenCache prevents cross-origin and cross-identity reuse
	cache := push.NewVAPIDTokenCache(2, 12*time.Hour)
	tokFCM, _, hit1, err := cache.GetOrSign(k1, "https://fcm.googleapis.com", "mailto:ops@example.com", now, false)
	if err != nil || hit1 {
		t.Fatalf("first GetOrSign failed: hit=%t err=%v", hit1, err)
	}
	tokFCM2, _, hit2, err := cache.GetOrSign(k1, "https://fcm.googleapis.com", "mailto:ops@example.com", now.Add(time.Minute), false)
	if err != nil || !hit2 || tokFCM2 != tokFCM {
		t.Fatalf("expected cache hit for identical (key, audience, subject): hit=%t", hit2)
	}
	tokApple, _, hitApple, err := cache.GetOrSign(k1, "https://web.push.apple.com", "mailto:ops@example.com", now, false)
	if err != nil || hitApple || tokApple == tokFCM {
		t.Fatal("expected distinct token for different audience origin")
	}
	// Adding a 3rd entry with k2 must evict cleanly keeping cache.Len() <= 2
	_, _, _, err = cache.GetOrSign(k2, "https://fcm.googleapis.com", "mailto:ops@example.com", now, false)
	if err != nil || cache.Len() > 2 {
		t.Fatalf("expected bounded cache length <= 2, got %d (err=%v)", cache.Len(), err)
	}

	// 7. VAPIDKeyRing rotation and resubscription detection
	ring, err := push.NewVAPIDKeyRing(k2, k1) // k2 is new primary, k1 is historical
	if err != nil {
		t.Fatalf("NewVAPIDKeyRing: %v", err)
	}
	subOld, _, _ := newTestBrowserSubscription(t, "https://fcm.googleapis.com/fcm/send/old", k1.KeyID())
	resolvedOld, err := ring.ResolveKey(subOld, "")
	if err != nil || resolvedOld.KeyID() != k1.KeyID() {
		t.Fatalf("expected historical key k1 for old subscription, got %v (err=%v)", resolvedOld, err)
	}
	// Remove retired k1 -> old subscription now fails with ErrVAPIDKeyMismatch
	if err := ring.RemoveKey(k1.KeyID()); err != nil {
		t.Fatalf("RemoveKey k1: %v", err)
	}
	if _, err := ring.ResolveKey(subOld, ""); !errors.Is(err, push.ErrVAPIDKeyMismatch) {
		t.Fatalf("expected ErrVAPIDKeyMismatch after historical key removal, got %v", err)
	}

	// 8. Separation of signing and encryption keys: subscription p256dh == VAPID public key rejected
	sender, err := push.NewSender(push.SenderConfig{
		VAPIDKey:     k2,
		VAPIDSubject: "mailto:security@example.com",
	})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	defer sender.Close()

	badSepSub := subOld.Clone()
	badSepSub.VAPIDKeyID = k2.KeyID()
	badSepSub.Keys.P256DH = k2.PublicKeyBase64URL()
	res := sender.Send(context.Background(), badSepSub, push.NewMessage([]byte("hello")))
	if res.Outcome != push.OutcomeValidationFailed || !errors.Is(res.Err, push.ErrKeySeparationViolation) {
		t.Fatalf("expected ErrKeySeparationViolation when p256dh equals VAPID public key, got %+v", res)
	}
}

func TestPayloadBoundariesTTLTopicUrgencyAndEncoding(t *testing.T) {
	now := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	vk, _ := push.GenerateVAPIDKey()
	sender, err := push.NewSender(push.SenderConfig{
		VAPIDKey:     vk,
		VAPIDSubject: "https://push.example.com/contact",
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	defer sender.Close()

	sub, _, _ := newTestBrowserSubscription(t, "https://fcm.googleapis.com/fcm/send/sub-1", vk.KeyID())

	// 1. Exact 3993-byte plaintext fits in 4096-byte encrypted body (3993 + 103 = 4096)
	maxPlain := bytes.Repeat([]byte("A"), push.MaxPlaintextBytes)
	prep, err := sender.PrepareRequest(context.Background(), sub, push.NewMessage(maxPlain))
	if err != nil {
		t.Fatalf("PrepareRequest 3993B failed: %v", err)
	}
	if prep.CiphertextBytes != push.MaxEncryptedBodyBytes {
		t.Fatalf("expected 4096B encrypted body for 3993B plaintext, got %d", prep.CiphertextBytes)
	}

	// 2. 3994-byte plaintext fails pre-transmission with ErrPayloadTooLarge
	overPlain := bytes.Repeat([]byte("A"), push.MaxPlaintextBytes+1)
	if _, err := sender.PrepareRequest(context.Background(), sub, push.NewMessage(overPlain)); !errors.Is(err, push.ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge for 3994B plaintext, got %v", err)
	}

	// 3. Padding accounting: 3990B + 3B padding = 4096B encrypted succeeds; 3990B + 4B padding fails
	msgPadOK := push.NewMessage(bytes.Repeat([]byte("B"), 3990))
	msgPadOK.PaddingBytes = 3
	if _, err := sender.PrepareRequest(context.Background(), sub, msgPadOK); err != nil {
		t.Fatalf("expected 3990B+3B padding to succeed, got %v", err)
	}
	msgPadOver := push.NewMessage(bytes.Repeat([]byte("B"), 3990))
	msgPadOver.PaddingBytes = 4
	if _, err := sender.PrepareRequest(context.Background(), sub, msgPadOver); !errors.Is(err, push.ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge for 3990B+4B padding, got %v", err)
	}

	// 4. Unsupported ContentEncoding ("aesgcm") rejected
	msgBadEnc := push.NewMessage([]byte("hi"))
	msgBadEnc.ContentEncoding = "aesgcm"
	if _, err := sender.PrepareRequest(context.Background(), sub, msgBadEnc); !errors.Is(err, push.ErrUnsupportedEncoding) {
		t.Fatalf("expected ErrUnsupportedEncoding, got %v", err)
	}

	// 5. TTL: 0 explicitly preserved; negative or >MaxTTL rejected; ClampTTLToExpiry works
	msgZeroTTL := push.NewMessageWithTTL([]byte("urgent"), 0)
	prepZero, err := sender.PrepareRequest(context.Background(), sub, msgZeroTTL)
	if err != nil || prepZero.EffectiveTTL != 0 || prepZero.Headers.Get("TTL") != "0" {
		t.Fatalf("expected EffectiveTTL=0 and header TTL=0, got %+v (err=%v)", prepZero, err)
	}

	msgNegTTL := push.NewMessageWithTTL([]byte("bad"), -1)
	if _, err := sender.PrepareRequest(context.Background(), sub, msgNegTTL); !errors.Is(err, push.ErrInvalidTTL) {
		t.Fatalf("expected ErrInvalidTTL for -1, got %v", err)
	}

	msgClamp := push.NewMessageWithTTL([]byte("expiring"), 3600)
	msgClamp.ExpiresAt = now.Add(45 * time.Second)
	msgClamp.ClampTTLToExpiry = true
	prepClamp, err := sender.PrepareRequest(context.Background(), sub, msgClamp)
	if err != nil || prepClamp.EffectiveTTL != 45 {
		t.Fatalf("expected EffectiveTTL clamped to 45s, got %d (err=%v)", prepClamp.EffectiveTTL, err)
	}

	// Already-expired message rejected before transmission
	msgExpired := push.NewMessage([]byte("stale"))
	msgExpired.ExpiresAt = now.Add(-time.Second)
	if _, err := sender.PrepareRequest(context.Background(), sub, msgExpired); !errors.Is(err, push.ErrMessageExpired) {
		t.Fatalf("expected ErrMessageExpired, got %v", err)
	}

	// 6. Topic & Urgency validation
	for _, badTopic := range []string{"spaces not allowed", "invalid/slash", "invalid+plus", strings.Repeat("a", 33)} {
		m := push.NewMessage([]byte("x"))
		m.Topic = badTopic
		if _, err := sender.PrepareRequest(context.Background(), sub, m); !errors.Is(err, push.ErrInvalidTopic) {
			t.Fatalf("topic %q: expected ErrInvalidTopic, got %v", badTopic, err)
		}
	}
	validTopicMsg := push.NewMessage([]byte("x"))
	validTopicMsg.Topic = "incident_alert-42"
	validTopicMsg.Urgency = push.UrgencyHigh
	prepTopic, err := sender.PrepareRequest(context.Background(), sub, validTopicMsg)
	if err != nil || prepTopic.Headers.Get("Topic") != "incident_alert-42" || prepTopic.Headers.Get("Urgency") != "high" {
		t.Fatalf("expected Topic and Urgency headers set, got %+v (err=%v)", prepTopic, err)
	}
}

func TestProviderStatusClassificationRetriesAndAmbiguousOutcome(t *testing.T) {
	now := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	vk, _ := push.GenerateVAPIDKey()

	var uaPrivBytes []byte
	var authSecretBytes []byte
	var receivedPlaintext string
	var transientCalls atomic.Int32

	var tlsSrv *httptest.Server
	tlsSrv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/push/ok":
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			// Verify VAPID Authorization header at the simulated provider
			tok, pubB64, err := push.ParseVAPIDAuthorizationHeader(r.Header.Get("Authorization"))
			if err != nil {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if _, err := push.VerifyVAPIDToken(tok, pubB64, tlsSrv.URL, now); err != nil {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			body, _ := io.ReadAll(r.Body)
			dec, err := push.DecryptWebPush(body, uaPrivBytes, authSecretBytes)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			receivedPlaintext = string(dec)
			w.Header().Set("Location", tlsSrv.URL+"/receipt/1")
			w.WriteHeader(http.StatusCreated)

		case "/push/gone-410":
			w.WriteHeader(http.StatusGone)
			_, _ = w.Write([]byte("subscription unsubscribed at https://secret.example/cap/token123"))

		case "/push/notfound-404":
			w.WriteHeader(http.StatusNotFound)

		case "/push/unauthorized-401":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("VAPID signature mismatch"))

		case "/push/toolarge-413":
			w.WriteHeader(http.StatusRequestEntityTooLarge)

		case "/push/throttle-429":
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)

		case "/push/flaky-503":
			c := transientCalls.Add(1)
			if c == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusCreated)

		case "/push/drop-after-body":
			_, _ = io.ReadAll(r.Body)
			// Close underlying connection after reading request body to trigger post-transmission ambiguity
			if hj, ok := w.(http.Hijacker); ok {
				conn, _, err := hj.Hijack()
				if err == nil {
					_ = conn.Close()
					return
				}
			}
		}
	}))
	defer tlsSrv.Close()

	testPolicy := push.NewLoopbackTestDestinationPolicy(false, tlsSrv.Client().Transport.(*http.Transport).TLSClientConfig)

	var staleCount atomic.Int32
	sender, err := push.NewSender(push.SenderConfig{
		VAPIDKey:          vk,
		VAPIDSubject:      "mailto:alerts@example.com",
		DestinationPolicy: testPolicy,
		Now:               func() time.Time { return now },
		RetryPolicy: push.RetryPolicy{
			MaxAttempts:    2,
			InitialBackoff: 5 * time.Millisecond,
			MaxBackoff:     20 * time.Millisecond,
			MaxElapsedTime: 500 * time.Millisecond,
		},
		SubscriptionHook: push.SubscriptionLifecycleHook{
			OnStaleSubscription: func(ctx context.Context, sub push.Subscription, result push.DeliveryResult) {
				staleCount.Add(1)
			},
		},
	})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	defer sender.Close()

	// 1. 201 Created -> OutcomeAccepted & end-to-end payload decryption verified
	subOK, uaPriv, authSec := newTestBrowserSubscription(t, tlsSrv.URL+"/push/ok", vk.KeyID())
	uaPrivBytes = uaPriv
	authSecretBytes = authSec

	resOK := sender.Send(context.Background(), subOK, push.NewMessage([]byte(`{"title":"Deployment Complete"}`)))
	if resOK.Outcome != push.OutcomeAccepted || resOK.StatusCode != http.StatusCreated || !resOK.LocationPresent {
		t.Fatalf("expected OutcomeAccepted 201, got %+v", resOK)
	}
	if receivedPlaintext != `{"title":"Deployment Complete"}` {
		t.Fatalf("provider decrypted %q, want %q", receivedPlaintext, `{"title":"Deployment Complete"}`)
	}

	// 2. 410 Gone & 404 Not Found -> OutcomeRejectedPermanent, ShouldDeleteSubscription=true
	subGone := subOK.Clone()
	subGone.Endpoint = tlsSrv.URL + "/push/gone-410"
	resGone := sender.Send(context.Background(), subGone, push.NewMessage([]byte("ping")))
	if resGone.Outcome != push.OutcomeRejectedPermanent || !resGone.ShouldDeleteSubscription || !errors.Is(resGone.Err, push.ErrPermanentRejection) {
		t.Fatalf("expected OutcomeRejectedPermanent with ShouldDeleteSubscription=true, got %+v", resGone)
	}
	if strings.Contains(resGone.ProviderErrorBody, "https://secret.example") {
		t.Fatalf("expected URL in ProviderErrorBody to be redacted, got %q", resGone.ProviderErrorBody)
	}
	if staleCount.Load() != 1 {
		t.Fatalf("expected OnStaleSubscription hook called once, got %d", staleCount.Load())
	}

	// 3. 401 Unauthorized -> OutcomeRejectedAuthOrConfig, ShouldDeleteSubscription=false (MUST NOT delete sub!)
	subAuthErr := subOK.Clone()
	subAuthErr.Endpoint = tlsSrv.URL + "/push/unauthorized-401"
	resAuth := sender.Send(context.Background(), subAuthErr, push.NewMessage([]byte("ping")))
	if resAuth.Outcome != push.OutcomeRejectedAuthOrConfig || resAuth.ShouldDeleteSubscription || !errors.Is(resAuth.Err, push.ErrAuthOrConfigRejection) {
		t.Fatalf("expected OutcomeRejectedAuthOrConfig with ShouldDeleteSubscription=false, got %+v", resAuth)
	}
	if staleCount.Load() != 1 {
		t.Fatal("OnStaleSubscription must NOT be called on 401 Unauthorized")
	}

	// 4. 429 Too Many Requests with Retry-After=120s (> MaxElapsedTime 500ms, so it does not wait 120s!)
	subThrottle := subOK.Clone()
	subThrottle.Endpoint = tlsSrv.URL + "/push/throttle-429"
	resThrottle := sender.Send(context.Background(), subThrottle, push.NewMessage([]byte("ping")))
	if resThrottle.Outcome != push.OutcomeThrottled || resThrottle.RetryAfter != 120*time.Second || resThrottle.Attempts != 1 {
		t.Fatalf("expected OutcomeThrottled without sleeping 120s, got %+v", resThrottle)
	}

	// 5. 503 Service Unavailable -> retried once and succeeds on attempt 2
	subFlaky := subOK.Clone()
	subFlaky.Endpoint = tlsSrv.URL + "/push/flaky-503"
	resFlaky := sender.Send(context.Background(), subFlaky, push.NewMessage([]byte("ping")))
	if resFlaky.Outcome != push.OutcomeAccepted || resFlaky.Attempts != 2 {
		t.Fatalf("expected 503 retry recovery on attempt 2, got %+v", resFlaky)
	}

	// 6. Post-transmission disconnect -> OutcomeUncertain, UncertainDelivery=true, not retried by default
	subDrop := subOK.Clone()
	subDrop.Endpoint = tlsSrv.URL + "/push/drop-after-body"
	resDrop := sender.Send(context.Background(), subDrop, push.NewMessage([]byte("critical-alert")))
	if resDrop.Outcome != push.OutcomeUncertain || !resDrop.UncertainDelivery || !errors.Is(resDrop.Err, push.ErrUncertainOutcome) {
		t.Fatalf("expected OutcomeUncertain on post-transmission drop, got %+v", resDrop)
	}
	if resDrop.Attempts != 1 {
		t.Fatalf("expected OutcomeUncertain NOT to be retried by default, got Attempts=%d", resDrop.Attempts)
	}
}

func TestOutboundSecurityBoundarySSRFRedirectsAndRedaction(t *testing.T) {
	vk, _ := push.GenerateVAPIDKey()

	// 1. Default production DestinationPolicy blocks loopback, private, metadata, IPv4-mapped IPv6, and non-443 ports
	prodPolicy := push.DefaultDestinationPolicy()
	blockedEndpoints := []string{
		"http://fcm.googleapis.com/fcm/send/1",
		"https://127.0.0.1/fcm/send/1",
		"https://[::1]/fcm/send/1",
		"https://localhost/fcm/send/1",
		"https://internal.localhost/fcm/send/1",
		"https://10.0.0.42/fcm/send/1",
		"https://172.16.5.4/fcm/send/1",
		"https://192.168.1.10/fcm/send/1",
		"https://169.254.169.254/latest/meta-data/",
		"https://[fe80::1]/fcm/send/1",
		"https://[::ffff:127.0.0.1]/fcm/send/1",
		"https://[::ffff:169.254.169.254]/fcm/send/1",
		"https://fcm.googleapis.com:8443/fcm/send/1",
	}
	for _, ep := range blockedEndpoints {
		if _, err := prodPolicy.ValidateEndpointURL(ep); err == nil {
			t.Fatalf("expected DefaultDestinationPolicy to block %q", ep)
		}
	}

	// 2. DNS Rebinding defense: hostname passes URL parsing, but resolves to 169.254.169.254 at dial time
	rebindingPolicy, err := push.NewDestinationPolicy(push.DestinationPolicyOptions{
		LookupIP: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewDestinationPolicy rebinding: %v", err)
	}
	rebindSender, err := push.NewSender(push.SenderConfig{
		VAPIDKey:          vk,
		VAPIDSubject:      "mailto:sec@example.com",
		DestinationPolicy: rebindingPolicy,
	})
	if err != nil {
		t.Fatalf("NewSender rebinding: %v", err)
	}
	defer rebindSender.Close()

	rebindSub, _, _ := newTestBrowserSubscription(t, "https://rebinding-attacker.example.com/push/cap123", vk.KeyID())
	rebindRes := rebindSender.Send(context.Background(), rebindSub, push.NewMessage([]byte("test")))
	if rebindRes.Outcome != push.OutcomeTransportFailure || !errors.Is(rebindRes.Err, push.ErrSSRFBlocked) {
		t.Fatalf("expected DNS rebinding to 169.254.169.254 to be blocked with ErrSSRFBlocked, got %+v", rebindRes)
	}
	if rebindSender.Metrics().SSRFBlockedTotal == 0 {
		t.Fatal("expected SSRFBlockedTotal > 0 after DNS rebinding block")
	}

	// 3. HTTP Redirect blocking by default (preventing capability URL or VAPID token leakage)
	redirSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://169.254.169.254/latest/meta-data/", http.StatusMovedPermanently)
	}))
	defer redirSrv.Close()

	redirSender, err := push.NewSender(push.SenderConfig{
		VAPIDKey:          vk,
		VAPIDSubject:      "mailto:sec@example.com",
		DestinationPolicy: push.NewLoopbackTestDestinationPolicy(false, redirSrv.Client().Transport.(*http.Transport).TLSClientConfig),
	})
	if err != nil {
		t.Fatalf("NewSender redirect: %v", err)
	}
	defer redirSender.Close()

	redirSub, _, _ := newTestBrowserSubscription(t, redirSrv.URL+"/push/redir", vk.KeyID())
	redirRes := redirSender.Send(context.Background(), redirSub, push.NewMessage([]byte("test")))
	if redirRes.Outcome != push.OutcomeTransportFailure || !errors.Is(redirRes.Err, push.ErrRedirectBlocked) {
		t.Fatalf("expected HTTP 301 redirect to fail with ErrRedirectBlocked, got %+v", redirRes)
	}

	// 4. Secret redaction verification across String(), GoString(), and slog
	secretSub, _, _ := newTestBrowserSubscription(t, "https://fcm.googleapis.com/fcm/send/super-secret-capability-token-999", vk.KeyID())
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	logger.Info("push audit",
		slog.Any("sub", secretSub),
		slog.Any("keys", secretSub.Keys),
		slog.Any("vapid", vk),
		slog.Any("result", redirRes),
	)
	combined := fmt.Sprintf("%s | %#v | %s | %s", secretSub.String(), secretSub, vk.String(), logBuf.String())
	for _, forbidden := range []string{
		"super-secret-capability-token-999",
		secretSub.Keys.P256DH,
		secretSub.Keys.Auth,
		vk.PrivateKeyBase64URL(),
	} {
		if strings.Contains(combined, forbidden) {
			t.Fatalf("SECURITY LEAK: secret material %q appeared in formatted/logged output: %s", forbidden, combined)
		}
	}
}

func TestBoundedBulkConcurrencyBackpressureAndShutdown(t *testing.T) {
	vk, _ := push.GenerateVAPIDKey()

	blockCh := make(chan struct{})
	var started atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/push/slow" {
			started.Add(1)
			<-blockCh
			w.WriteHeader(http.StatusCreated)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/stale") {
			w.WriteHeader(http.StatusGone)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	policy := push.NewLoopbackTestDestinationPolicy(false, srv.Client().Transport.(*http.Transport).TLSClientConfig)

	// 1. Test AdmissionFailFast saturation bound
	fastSender, err := push.NewSender(push.SenderConfig{
		VAPIDKey:           vk,
		VAPIDSubject:       "mailto:ops@example.com",
		DestinationPolicy:  policy,
		MaxConcurrentSends: 1,
		AdmissionPolicy:    push.AdmissionFailFast,
	})
	if err != nil {
		t.Fatalf("NewSender fastSender: %v", err)
	}

	subSlow, _, _ := newTestBrowserSubscription(t, srv.URL+"/push/slow", vk.KeyID())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = fastSender.Send(context.Background(), subSlow, push.NewMessage([]byte("1")))
	}()

	// Wait until the first request is in-flight
	deadline := time.Now().Add(2 * time.Second)
	for started.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}

	// Second concurrent send must fail immediately with OutcomeNotAttempted (ErrQueueFull)
	resSat := fastSender.Send(context.Background(), subSlow, push.NewMessage([]byte("2")))
	if resSat.Outcome != push.OutcomeNotAttempted || !errors.Is(resSat.Err, push.ErrQueueFull) {
		t.Fatalf("expected OutcomeNotAttempted (ErrQueueFull) under saturation, got %+v", resSat)
	}
	close(blockCh)
	wg.Wait()
	_ = fastSender.Close()

	// 2. Test SendBulk with mixed outcomes, MaxBulkTargets cap, and Shutdown
	bulkSender, err := push.NewSender(push.SenderConfig{
		VAPIDKey:           vk,
		VAPIDSubject:       "mailto:ops@example.com",
		DestinationPolicy:  policy,
		MaxConcurrentSends: 4,
		MaxBulkTargets:     3,
	})
	if err != nil {
		t.Fatalf("NewSender bulkSender: %v", err)
	}

	s1, _, _ := newTestBrowserSubscription(t, srv.URL+"/push/1", vk.KeyID())
	s2, _, _ := newTestBrowserSubscription(t, srv.URL+"/push/stale", vk.KeyID())
	s3 := s1.Clone()
	s3.Endpoint = "https://invalid-endpoint-no-path"
	s4, _, _ := newTestBrowserSubscription(t, srv.URL+"/push/overflow", vk.KeyID())

	bulkRes := bulkSender.SendBulk(context.Background(), []push.Subscription{s1, s2, s3, s4}, push.NewMessage([]byte("batch")))
	if bulkRes.TotalTargets != 4 || bulkRes.AcceptedCount != 1 || bulkRes.RejectedPermanentCount != 1 || bulkRes.ValidationFailedCount != 1 || bulkRes.NotAttemptedCount != 1 {
		t.Fatalf("unexpected BulkResult summary: %+v", bulkRes)
	}
	if len(bulkRes.StaleSubscriptionIndices) != 1 || bulkRes.StaleSubscriptionIndices[0] != 1 {
		t.Fatalf("expected StaleSubscriptionIndices=[1], got %v", bulkRes.StaleSubscriptionIndices)
	}

	// After Shutdown, new sends return OutcomeNotAttempted (ErrSenderClosed)
	if err := bulkSender.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	resClosed := bulkSender.Send(context.Background(), s1, push.NewMessage([]byte("after-close")))
	if resClosed.Outcome != push.OutcomeNotAttempted || !errors.Is(resClosed.Err, push.ErrSenderClosed) {
		t.Fatalf("expected OutcomeNotAttempted (ErrSenderClosed) after Shutdown, got %+v", resClosed)
	}
}

func TestBrowserPayloadContractAndSafeNavigationURLs(t *testing.T) {
	// Reject unsafe navigation targets
	for _, unsafeURL := range []string{
		"javascript:alert(1)",
		"JAVASCRIPT:alert(1)",
		"data:text/html,<script>alert(1)</script>",
		"vbscript:msgbox(1)",
		"//evil.example.com/phish",
		`/\evil.example.com/phish`,
		"/path\r\nHeader-Injection: true",
		"https://external.example.com/page",
	} {
		if _, err := push.ValidateSafeClickURL(unsafeURL, false); !errors.Is(err, push.ErrInvalidClickURL) {
			t.Fatalf("expected ValidateSafeClickURL(%q) to fail with ErrInvalidClickURL, got %v", unsafeURL, err)
		}
	}

	// Accept safe same-origin relative path
	clean, err := push.ValidateSafeClickURL("/incidents/42?tab=timeline#top", false)
	if err != nil || clean != "/incidents/42?tab=timeline#top" {
		t.Fatalf("expected valid same-origin path, got %q (err=%v)", clean, err)
	}

	payload := &push.WebPushNotificationPayload{
		Title:     "  Alert\x00: Database Failover  ",
		Body:      "Primary replica promoted.",
		Tag:       "db-failover",
		ActionURL: "/incidents/42",
	}
	raw, err := payload.NormalizeAndValidate(false)
	if err != nil {
		t.Fatalf("NormalizeAndValidate failed: %v", err)
	}
	parsed, err := push.ParseNotificationPayload(raw, false)
	if err != nil || parsed.Title != "Alert: Database Failover" || parsed.Version != push.PayloadSchemaVersion {
		t.Fatalf("ParseNotificationPayload mismatch: %+v (err=%v)", parsed, err)
	}
}
