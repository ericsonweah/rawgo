package providers_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/providers"
)

func TestHostTargetMatrixAndDigitalOceanSafetyBoundaries(t *testing.T) {
	for _, valid := range [][2]string{
		{"ubuntu", "amd64"},
		{"ubuntu", "arm64"},
		{"debian", "amd64"},
		{"darwin", "amd64"},
	} {
		if err := providers.ValidateHostTarget(valid[0], valid[1]); err != nil {
			t.Fatalf("expected %v to be valid, got %v", valid, err)
		}
	}
	for _, invalid := range [][2]string{
		{"", "amd64"},
		{"windows", "amd64"},
		{"ubuntu", "386"},
	} {
		if err := providers.ValidateHostTarget(invalid[0], invalid[1]); !errors.Is(err, providers.ErrUnsupportedHostTarget) {
			t.Fatalf("expected ErrUnsupportedHostTarget for %v, got %v", invalid, err)
		}
	}

	if _, err := providers.NewDigitalOceanClient(providers.DigitalOceanOptions{APIToken: ""}); !errors.Is(err, providers.ErrProviderAuthFailed) {
		t.Fatalf("expected ErrProviderAuthFailed for empty token, got %v", err)
	}
	if _, err := providers.NewDigitalOceanClient(providers.DigitalOceanOptions{APIToken: "dop_v1_test"}); !errors.Is(err, providers.ErrLiveCloudBlocked) {
		t.Fatalf("expected ErrLiveCloudBlocked for live remote URL, got %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"id":"unauthorized"}`, http.StatusUnauthorized)
	}))
	defer srv.Close()

	cli, err := providers.NewDigitalOceanClient(providers.DigitalOceanOptions{
		BaseURL:  srv.URL,
		APIToken: "dop_v1_bad",
	})
	if err != nil {
		t.Fatalf("NewDigitalOceanClient(local): %v", err)
	}
	if _, err := cli.VerifyAccount(context.Background()); !errors.Is(err, providers.ErrProviderAuthFailed) {
		t.Fatalf("expected ErrProviderAuthFailed on 401, got %v", err)
	}

	cred, err := providers.MintScopedAgentCredential("srv_edge_01")
	if err != nil || !strings.HasPrefix(cred.RawToken, "rfa_") || len(cred.TokenSHA256) != 64 {
		t.Fatalf("unexpected credential: %+v err=%v", cred, err)
	}
	script := providers.GenerateLinuxBootstrapCloudInit("srv_edge_01", cred.TokenSHA256, strings.Repeat("aa", 32))
	if !strings.Contains(script, `if [[ "$(uname -s)" != "Linux" ]]`) || !strings.Contains(script, "NoNewPrivileges=true") {
		t.Fatalf("expected Linux guard and NoNewPrivileges in cloud-init script")
	}
}
