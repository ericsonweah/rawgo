package providers

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestHetznerAndVultrAdaptersAndLiveSafetyGate(t *testing.T) {
	ctx := context.Background()

	// 1. Live remote calls without AllowLiveRemote must be blocked by default
	if _, err := NewHetznerClient(HetznerOptions{APIToken: "htz_tok"}); !errors.Is(err, ErrLiveCloudBlocked) {
		t.Fatalf("expected ErrLiveCloudBlocked for Hetzner default live URL, got %v", err)
	}
	if _, err := NewVultrClient(VultrOptions{APIToken: "vltr_tok"}); !errors.Is(err, ErrLiveCloudBlocked) {
		t.Fatalf("expected ErrLiveCloudBlocked for Vultr default live URL, got %v", err)
	}

	// 2. Hetzner local fixture verification (x86 & arm64 cax11)
	htzSrv := NewTestHetznerServer("htz_secret_2026")
	defer htzSrv.Close()

	htzCli, err := NewHetznerClient(HetznerOptions{
		BaseURL:  htzSrv.Server.URL,
		APIToken: "htz_secret_2026",
	})
	if err != nil {
		t.Fatalf("NewHetznerClient: %v", err)
	}
	if status, err := htzCli.VerifyAccount(ctx); err != nil || !strings.Contains(status, "locations") {
		t.Fatalf("Hetzner VerifyAccount: status=%q err=%v", status, err)
	}
	createdHtz, err := htzCli.CreateServer(ctx, HetznerCreateServerReq{
		Name:       "arm-edge-01",
		ServerType: "cax11",
		Image:      "ubuntu-24-04-x64",
		Location:   "nbg1",
		UserData:   "#!/usr/bin/env bash\necho rawxforge",
	})
	if err != nil {
		t.Fatalf("Hetzner CreateServer: %v", err)
	}
	if createdHtz.Arch != "arm64" || createdHtz.Location != "nbg1" || createdHtz.PublicIPv4 == "" {
		t.Fatalf("unexpected Hetzner server: %+v", createdHtz)
	}
	if err := htzCli.DeleteServer(ctx, createdHtz.ID); err != nil {
		t.Fatalf("Hetzner DeleteServer: %v", err)
	}

	// 3. Vultr local fixture verification (including base64 cloud-init decoding)
	vltrSrv := NewTestVultrServer("vltr_secret_2026")
	defer vltrSrv.Close()

	vltrCli, err := NewVultrClient(VultrOptions{
		BaseURL:  vltrSrv.Server.URL,
		APIToken: "vltr_secret_2026",
	})
	if err != nil {
		t.Fatalf("NewVultrClient: %v", err)
	}
	acct, err := vltrCli.VerifyAccount(ctx)
	if err != nil || acct.Email != "cloud-ops@firstprinciplelab.test" {
		t.Fatalf("Vultr VerifyAccount: acct=%+v err=%v", acct, err)
	}
	cloudInit := "#!/usr/bin/env bash\necho vultr-bootstrap"
	inst, err := vltrCli.CreateInstance(ctx, VultrCreateInstanceReq{
		Label:    "vultr-edge-01",
		Region:   "ewr",
		Plan:     "vc2-2c-4gb",
		Image:    "ubuntu-24-04-x64",
		UserData: cloudInit,
	})
	if err != nil {
		t.Fatalf("Vultr CreateInstance: %v", err)
	}
	if vltrSrv.DecodedUserDataMap[inst.ID] != cloudInit {
		t.Fatalf("expected Vultr base64 user_data round-trip, got %q", vltrSrv.DecodedUserDataMap[inst.ID])
	}
	if err := vltrCli.DeleteInstance(ctx, inst.ID); err != nil {
		t.Fatalf("Vultr DeleteInstance: %v", err)
	}
}
