package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/ericsonweah/rawgo/primitives/iam"
)

func buildIAMShowcaseMux() (http.Handler, *iam.SCIMDirectory, *iam.SAMLServiceProvider, ed25519.PrivateKey) {
	edPub, edPriv, _ := ed25519.GenerateKey(rand.Reader)
	dir := iam.NewSCIMDirectory("/scim/v2")
	dir.AddRoleMappingRule(iam.RoleMappingRule{
		ID:         "rule-platform-sec",
		MatchGroup: "Platform-Security",
		GrantRoles: []string{"security.admin", "audit.viewer"},
	})

	sp := iam.NewSAMLServiceProvider(
		"https://sp.rawgo.local/saml/metadata",
		"https://sp.rawgo.local/saml/acs",
		[]string{"https://idp.enterprise.local"},
		nil,
		edPub,
	)
	sp.RoleRules = []iam.RoleMappingRule{
		{
			ID:         "saml-platform-sec",
			MatchGroup: "Platform-Security",
			GrantRoles: []string{"security.admin", "audit.viewer"},
		},
	}

	mux := http.NewServeMux()
	mux.Handle("/scim/v2/", dir.Handler())
	mux.HandleFunc("/saml/acs", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			XML string `json:"xml"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		principal, err := sp.ValidateSAMLResponse([]byte(req.XML), time.Now().UTC())
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(principal)
	})
	return mux, dir, sp, edPriv
}

func main() {
	mux, dir, _, _ := buildIAMShowcaseMux()
	_, _ = dir.CreateUser(iam.SCIMUser{
		UserName:    "admin@enterprise.local",
		DisplayName: "Enterprise Admin",
		Active:      true,
		Groups:      []string{"Platform-Security"},
	})
	if os.Getenv("IAM_SHOWCASE_DRY_RUN") == "1" {
		res, _ := dir.QueryUsers(`userName eq "admin@enterprise.local"`, 1, 10)
		out, _ := json.Marshal(res)
		fmt.Println(string(out))
		return
	}
	_ = http.ListenAndServe("127.0.0.1:0", mux)
}
