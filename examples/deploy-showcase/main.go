package main

import (
	"fmt"
	"os"
	"time"

	"github.com/ericsonweah/rawgo/primitives/deploy"
)

func RunShowcase() (string, error) {
	tmp, err := os.MkdirTemp("", "rawgo-deploy-showcase-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	store, err := deploy.NewLayerStore(tmp)
	if err != nil {
		return "", err
	}
	layer, err := store.BuildLayerFromFiles(map[string][]byte{
		"bin/service": []byte("binary-v2"),
	}, nil)
	if err != nil {
		return "", err
	}
	manifestDesc, _, err := store.BuildManifest("rawgo/service:v2", deploy.OCIImageConfig{
		Architecture: "amd64",
		OS:           "linux",
	}, []deploy.OCIDescriptor{layer}, nil)
	if err != nil {
		return "", err
	}

	rc := deploy.NewRolloutController(nil)
	_, err = rc.StartRollout(deploy.RolloutSpec{
		ServiceName: "billing",
		StableImage: "rawgo/service:v1",
		CanaryImage: manifestDesc.Digest,
		CanarySteps: []int{25, 100},
		SLO:         deploy.SLOThresholds{MaxErrorRate: 0.01, MaxP99Latency: 150 * time.Millisecond},
	})
	if err != nil {
		return "", err
	}
	st, err := rc.AdvanceCanary("billing")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("phase=%s canary_weight=%d layer_ok=%v", st.Phase, st.CanaryWeight, layer.Digest != ""), nil
}

func main() {
	out, err := RunShowcase()
	if err != nil {
		panic(err)
	}
	fmt.Println(out)
}
