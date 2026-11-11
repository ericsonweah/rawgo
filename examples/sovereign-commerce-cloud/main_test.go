package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSovereignCommerceCloudGraphQLPaymentFeatureI18nImagePWAAndPush(t *testing.T) {
	cc, err := NewCommerceCloudPlatform()
	if err != nil {
		t.Fatalf("NewCommerceCloudPlatform failed: %v", err)
	}

	srv := httptest.NewServer(cc.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/commerce/status")
	if err != nil {
		t.Fatalf("GET /api/commerce/status failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}

	var rep CommerceCloudReport
	if err := json.NewDecoder(resp.Body).Decode(&rep); err != nil {
		t.Fatalf("decode report: %v", err)
	}

	if rep.GraphQLProductsCount != 3 || rep.DataLoaderBatchCalls != 1 {
		t.Fatalf("expected 3 GraphQL products with 1 coalesced DataLoader batch call, got %+v", rep)
	}
	if len(rep.PennyExactSplitCents) != 3 || rep.PennyExactSplitCents[0] != 34 || rep.PennyExactSplitCents[1] != 33 || rep.HalfEvenFeeCents != 102 {
		t.Fatalf("unexpected Payment allocation / rounding metrics: %+v", rep)
	}
	if rep.FeatureRuleVariant != "instant-settle-v2" {
		t.Fatalf("expected FeatureRuleVariant='instant-settle-v2', got %q", rep.FeatureRuleVariant)
	}
	if rep.NegotiatedLocale != "fr-CA" || rep.ArabicPluralCategory != "two" || rep.FormattedCartMessage != "Vous avez 3 articles" {
		t.Fatalf("unexpected i18n metrics: %+v", rep)
	}
	if rep.LanczosResizedWidth != 50 || rep.LanczosResizedHeight != 33 {
		t.Fatalf("expected 50x33 Lanczos3 fit, got %dx%d", rep.LanczosResizedWidth, rep.LanczosResizedHeight)
	}
	if !rep.PWAManifestInstallable || rep.VAPIDPublicKeyThumbprint == "" {
		t.Fatalf("unexpected PWA / Push VAPID metrics: %+v", rep)
	}
	if !strings.HasPrefix(rep.ImportMapCSPHash, "'sha256-") {
		t.Fatalf("expected valid ImportMapCSPHash, got %q", rep.ImportMapCSPHash)
	}

	// Verify Radix-Trie Router & Isomorphic View ImportMap SSR
	ssrResp, err := http.Get(srv.URL + "/stores/FLAGSHIP/graphql-catalog")
	if err != nil {
		t.Fatalf("GET /stores/FLAGSHIP/graphql-catalog failed: %v", err)
	}
	defer ssrResp.Body.Close()
	if ssrResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on SSR route, got %d", ssrResp.StatusCode)
	}
	bodyBytes, _ := io.ReadAll(ssrResp.Body)
	if !strings.Contains(string(bodyBytes), `<script type="importmap">`) || !strings.Contains(string(bodyBytes), `data-store="FLAGSHIP"`) {
		t.Fatalf("expected importmap and store parameter in SSR HTML, got %s", string(bodyBytes))
	}
}
