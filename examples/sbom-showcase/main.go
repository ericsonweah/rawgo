package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/sbom"
)

func buildSBOMShowcaseMux() (http.Handler, ed25519.PublicKey, ed25519.PrivateKey) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	comp1, _ := sbom.ParseGoModComponent([]byte("module github.com/ericsonweah/rawgo/primitives/sbom\n\ngo 1.27\n"), "v0.1.0", "Apache-2.0", "1111aaaa", "rawgo.local/")
	comp2, _ := sbom.ParsePackageJSONComponent([]byte(`{"name":"@rawgo/frontend","version":"1.2.0","license":"Apache-2.0"}`), "2222bbbb")
	inv := sbom.Inventory{
		DocumentName: "RawGo-Sovereign-Build",
		Components:   []sbom.Component{comp1, comp2},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/sbom/spdx", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/spdx+json")
		_ = json.NewEncoder(w).Encode(sbom.GenerateSPDX23(inv))
	})
	mux.HandleFunc("/api/sbom/cyclonedx", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.cyclonedx+json")
		_ = json.NewEncoder(w).Encode(sbom.GenerateCycloneDX15(inv))
	})
	mux.HandleFunc("/api/sbom/admit", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			DSSE              sbom.DSSEEnvelope `json:"dsse"`
			ExpectedArtifacts map[string]string `json:"expected_artifacts"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		verdict, err := sbom.VerifyReleaseAdmission(sbom.AdmissionPolicy{
			TrustedPublicKey:          pub,
			AllowedBuilders:           []string{"https://rawgo.local/builders/sovereign-01"},
			RequireZeroThirdPartyDeps: true,
		}, req.DSSE, inv, req.ExpectedArtifacts)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(verdict)
	})
	return mux, pub, priv
}

func main() {
	mux, _, _ := buildSBOMShowcaseMux()
	if os.Getenv("SBOM_SHOWCASE_DRY_RUN") == "1" {
		fmt.Println(`{"status":"ok"}`)
		return
	}
	_ = http.ListenAndServe("127.0.0.1:0", mux)
}
