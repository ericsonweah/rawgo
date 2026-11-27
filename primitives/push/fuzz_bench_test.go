package push_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/push"
)

func FuzzParseSubscriptionJSON(f *testing.F) {
	f.Add([]byte(`{"endpoint":"https://fcm.googleapis.com/fcm/send/abc","expirationTime":null,"keys":{"p256dh":"BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4","auth":"BTBZMqHH6r4Tts7J_aSIgg"}}`))
	f.Add([]byte(`{"endpoint":"http://127.0.0.1/bad","keys":{"p256dh":"bad","auth":"bad"}}`))
	f.Add([]byte(`{}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		sub, err := push.ParseSubscriptionJSON(data)
		if err == nil {
			_ = sub.String()
			_ = sub.RedactedEndpoint()
			_ = sub.Fingerprint()
		}
	})
}

func FuzzDecryptRFC8188AndWebPush(f *testing.F) {
	f.Add([]byte("short"), []byte("0123456789abcdef0123456789abcdef"), []byte("0123456789abcdef"))
	f.Fuzz(func(t *testing.T, body, uaPriv, authSec []byte) {
		_, _ = push.DecryptWebPush(body, uaPriv, authSec)
		_, _, _ = push.DecryptRFC8188(body, authSec)
	})
}

func FuzzParseVAPIDAuthorizationHeader(f *testing.F) {
	f.Add("vapid t=a.b.c, k=BA1Hxzyi1RUM1b5wjxsn7nGxAszw2u61m164i3MrAIxHF6YK5h4SDYic-dRuU_RCPCfA5aq9ojSwk5Y2EmClBPs")
	f.Add("Bearer token")
	f.Add("")
	f.Fuzz(func(t *testing.T, hdr string) {
		tok, pub, err := push.ParseVAPIDAuthorizationHeader(hdr)
		if err == nil {
			_, _ = push.VerifyVAPIDToken(tok, pub, "https://push.example.net", time.Now())
		}
	})
}

func FuzzValidateTopicAndClickURL(f *testing.F) {
	f.Add("incident-42", "/incidents/42")
	f.Add("bad topic!", "javascript:alert(1)")
	f.Add("", "//evil.example/path")
	f.Fuzz(func(t *testing.T, topic, clickURL string) {
		_ = push.ValidateTopic(topic)
		_, _ = push.ValidateSafeClickURL(clickURL, false)
	})
}

func BenchmarkEncryptWebPush_256B(b *testing.B) {
	uaPriv, _ := ecdh.P256().GenerateKey(rand.Reader)
	var auth [16]byte
	_, _ = rand.Read(auth[:])
	sub := push.Subscription{
		Endpoint: "https://fcm.googleapis.com/fcm/send/bench",
		Keys: push.SubscriptionKeys{
			P256DH: base64.RawURLEncoding.EncodeToString(uaPriv.PublicKey().Bytes()),
			Auth:   base64.RawURLEncoding.EncodeToString(auth[:]),
		},
	}
	payload := bytes.Repeat([]byte("x"), 256)
	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := push.EncryptWebPush(payload, sub, 0); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEncryptWebPush_Max3993B(b *testing.B) {
	uaPriv, _ := ecdh.P256().GenerateKey(rand.Reader)
	var auth [16]byte
	_, _ = rand.Read(auth[:])
	sub := push.Subscription{
		Endpoint: "https://fcm.googleapis.com/fcm/send/bench",
		Keys: push.SubscriptionKeys{
			P256DH: base64.RawURLEncoding.EncodeToString(uaPriv.PublicKey().Bytes()),
			Auth:   base64.RawURLEncoding.EncodeToString(auth[:]),
		},
	}
	payload := bytes.Repeat([]byte("x"), push.MaxPlaintextBytes)
	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := push.EncryptWebPush(payload, sub, 0); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDecryptWebPush_256B(b *testing.B) {
	uaPriv, _ := ecdh.P256().GenerateKey(rand.Reader)
	var auth [16]byte
	_, _ = rand.Read(auth[:])
	sub := push.Subscription{
		Endpoint: "https://fcm.googleapis.com/fcm/send/bench",
		Keys: push.SubscriptionKeys{
			P256DH: base64.RawURLEncoding.EncodeToString(uaPriv.PublicKey().Bytes()),
			Auth:   base64.RawURLEncoding.EncodeToString(auth[:]),
		},
	}
	payload := bytes.Repeat([]byte("x"), 256)
	enc, err := push.EncryptWebPush(payload, sub, 0)
	if err != nil {
		b.Fatal(err)
	}
	uaPrivBytes := uaPriv.Bytes()
	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := push.DecryptWebPush(enc.Body, uaPrivBytes, auth[:]); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSignVAPIDToken_Uncached(b *testing.B) {
	vk, _ := push.GenerateVAPIDKey()
	now := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	exp := now.Add(12 * time.Hour)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := push.SignVAPIDToken(vk, "https://fcm.googleapis.com", "mailto:ops@example.com", now, exp, false); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkGetOrSignVAPIDToken_Cached(b *testing.B) {
	vk, _ := push.GenerateVAPIDKey()
	cache := push.NewVAPIDTokenCache(256, 12*time.Hour)
	now := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	_, _, _, _ = cache.GetOrSign(vk, "https://fcm.googleapis.com", "mailto:ops@example.com", now, false)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, _, err := cache.GetOrSign(vk, "https://fcm.googleapis.com", "mailto:ops@example.com", now, false); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSenderSend_LocalTLS_Single(b *testing.B) {
	vk, _ := push.GenerateVAPIDKey()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	policy := push.NewLoopbackTestDestinationPolicy(false, srv.Client().Transport.(*http.Transport).TLSClientConfig)
	sender, err := push.NewSender(push.SenderConfig{
		VAPIDKey:           vk,
		VAPIDSubject:       "mailto:ops@example.com",
		DestinationPolicy:  policy,
		MaxConcurrentSends: 32,
	})
	if err != nil {
		b.Fatal(err)
	}
	defer sender.Close()

	uaPriv, _ := ecdh.P256().GenerateKey(rand.Reader)
	var auth [16]byte
	_, _ = rand.Read(auth[:])
	sub := push.Subscription{
		Endpoint:   srv.URL + "/push/bench",
		VAPIDKeyID: vk.KeyID(),
		Keys: push.SubscriptionKeys{
			P256DH: base64.RawURLEncoding.EncodeToString(uaPriv.PublicKey().Bytes()),
			Auth:   base64.RawURLEncoding.EncodeToString(auth[:]),
		},
	}
	msg := push.NewMessage(bytes.Repeat([]byte("p"), 256))
	ctx := context.Background()
	_ = sender.Send(ctx, sub, msg) // warm up TLS keep-alive connection

	b.ReportAllocs()
	b.SetBytes(256)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := sender.Send(ctx, sub, msg)
		if res.Outcome != push.OutcomeAccepted {
			b.Fatalf("unexpected outcome: %+v", res)
		}
	}
	b.StopTimer()
}

func BenchmarkSenderSendBulk_LocalTLS_32Targets(b *testing.B) {
	vk, _ := push.GenerateVAPIDKey()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	policy := push.NewLoopbackTestDestinationPolicy(false, srv.Client().Transport.(*http.Transport).TLSClientConfig)
	sender, err := push.NewSender(push.SenderConfig{
		VAPIDKey:           vk,
		VAPIDSubject:       "mailto:ops@example.com",
		DestinationPolicy:  policy,
		MaxConcurrentSends: 16,
	})
	if err != nil {
		b.Fatal(err)
	}
	defer sender.Close()

	subs := make([]push.Subscription, 32)
	for i := 0; i < 32; i++ {
		uaPriv, _ := ecdh.P256().GenerateKey(rand.Reader)
		var auth [16]byte
		_, _ = rand.Read(auth[:])
		subs[i] = push.Subscription{
			Endpoint:   srv.URL + "/push/bench",
			VAPIDKeyID: vk.KeyID(),
			Keys: push.SubscriptionKeys{
				P256DH: base64.RawURLEncoding.EncodeToString(uaPriv.PublicKey().Bytes()),
				Auth:   base64.RawURLEncoding.EncodeToString(auth[:]),
			},
		}
	}
	msg := push.NewMessage(bytes.Repeat([]byte("p"), 256))
	ctx := context.Background()
	_ = sender.SendBulk(ctx, subs, msg) // warm up TLS keep-alive pool

	b.ReportAllocs()
	b.SetBytes(32 * 256)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := sender.SendBulk(ctx, subs, msg)
		if res.AcceptedCount != 32 {
			b.Fatalf("expected 32 accepted, got %d", res.AcceptedCount)
		}
	}
	b.StopTimer()
}

