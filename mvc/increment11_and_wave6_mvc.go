package mvc

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"

	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/auth"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/iam"
	"github.com/ericsonweah/rawgo/primitives/ledger"
)

var cachedDevSSFEd25519Key = sync.OnceValues(func() (ed25519.PrivateKey, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	return priv, err
})

func (app *App) configureIncrement11AndWave6Integration(_ []byte) error {
	// 1. OpenID SSF 1.0 & RISC 1.0 Stream Server (zero background goroutines).
	var (
		ssfPriv ed25519.PrivateKey
		err     error
	)
	if app.Config != nil && app.Config.String("APP_ENV", "") == "production" {
		_, ssfPriv, err = ed25519.GenerateKey(rand.Reader)
	} else {
		ssfPriv, err = cachedDevSSFEd25519Key()
	}
	if err != nil {
		return err
	}

	ssfIssuer := "https://ssf.rawgo.local"
	if app.Config != nil {
		if iss := strings.TrimSpace(app.Config.String("SSF_ISSUER", "")); iss != "" {
			ssfIssuer = iss
		} else if iss := strings.TrimSpace(app.Config.String("OAUTH_ISSUER", "")); iss != "" {
			ssfIssuer = iss
		}
	}

	ssfSrv, err := auth.NewSSFStreamServer(auth.SSFStreamServerConfig{
		Issuer: ssfIssuer,
		Signer: ssfPriv,
		KID:    "mvc-ssf-ed25519-1",
		Alg:    "EdDSA",
	})
	if err != nil {
		return err
	}
	app.SSF = ssfSrv

	// 2. RFC 7643 / RFC 7644 SCIM 2.0 Enterprise Provisioning Server wired to app.SSF
	// (zero background goroutines; automatically emits RISC account-disabled / CAEP session-revoked SETs).
	app.SCIM = auth.NewSCIMServer(auth.SCIMServerConfig{
		BasePath:  "/scim/v2",
		SSFServer: app.SSF,
	})

	// Shared SciComp domain-pack instance (zero background goroutines; bounded CPUExecutionBudget).
	sciPack := scicomppack.New()

	// Mount RFC 7644 `/scim/v2/*` (`Users`, `Groups`, `Bulk`, `ServiceProviderConfig`, `Schemas`, `ResourceTypes`).
	app.Router.Mount("/scim/v2", app.scimV2HTTPHandler())

	// Mount OpenID SSF 1.0 discovery (`/.well-known/ssf-configuration` & `/.well-known/sse-configuration`)
	// and `/ssf/*` (`jwks.json`, `streams`, `events` push, `poll`).
	ssfDiscoveryHandler := func(w http.ResponseWriter, r *http.Request) {
		r2 := r.Clone(r.Context())
		if r.URL != nil {
			u2 := *r.URL
			u2.Path = "/.well-known/sse-configuration"
			u2.RawPath = ""
			r2.URL = &u2
		}
		app.SSF.ServeHTTP(w, r2)
	}
	app.Router.Get("/.well-known/ssf-configuration", ssfDiscoveryHandler).Name("auth.ssf.discovery")
	app.Router.Get("/.well-known/sse-configuration", ssfDiscoveryHandler).Name("auth.sse.discovery")
	app.Router.Mount("/ssf", app.SSF)

	// Mount Basel III FRTB Pillar-1 (`SBM + DRC + RRAO`) & ISO 20022 `camt.054.001.08` Intraday Liquidity (`ledger v0.10.0`).
	app.Router.Post("/api/treasury/frtb-pillar1", func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		port := commercepack.DefaultWave6FRTBPillar1Portfolio()
		if len(bytes.TrimSpace(rawBody)) > 0 {
			var wrapper struct {
				Portfolio *ledger.FRTBPillar1Portfolio `json:"portfolio,omitempty"`
			}
			if err := json.Unmarshal(rawBody, &wrapper); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			if wrapper.Portfolio != nil {
				port = *wrapper.Portfolio
			} else {
				var direct ledger.FRTBPillar1Portfolio
				if err := json.Unmarshal(rawBody, &direct); err != nil {
					_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
					return
				}
				if len(direct.Sensitivities) > 0 || len(direct.DRCPositions) > 0 || len(direct.RRAOPositions) > 0 || strings.TrimSpace(direct.PortfolioID) != "" {
					port = direct
				}
			}
		}
		rep, err := ledger.ComputeFRTBPillar1Capital(port)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"version": ledger.Version,
			"report":  rep,
		})
	}).Name("treasury.frtb_pillar1")

	app.Router.Post("/api/treasury/camt054-intraday", func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		trimmed := bytes.TrimSpace(rawBody)
		openingMinor := int64(1_000_000_00)
		var doc *ledger.BankToCustomerDebitCreditNotificationV08
		var xmlBytes []byte

		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if strings.Contains(ct, "xml") || (len(trimmed) > 0 && trimmed[0] == '<') {
			parsed, err := ledger.ParseCamt054V08XML(trimmed)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			doc = parsed
			xmlBytes = trimmed
		} else if len(trimmed) > 0 {
			var req struct {
				OpeningBalanceMinor *int64                                              `json:"opening_balance_minor,omitempty"`
				Camt054XML          string                                              `json:"camt054_xml,omitempty"`
				Document            *ledger.BankToCustomerDebitCreditNotificationV08 `json:"document,omitempty"`
			}
			if err := json.Unmarshal(trimmed, &req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			if req.OpeningBalanceMinor != nil {
				openingMinor = *req.OpeningBalanceMinor
			}
			if strings.TrimSpace(req.Camt054XML) != "" {
				parsed, err := ledger.ParseCamt054V08XML([]byte(req.Camt054XML))
				if err != nil {
					_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
					return
				}
				doc = parsed
				xmlBytes = []byte(req.Camt054XML)
			} else if req.Document != nil {
				doc = req.Document
			}
		}
		if doc == nil {
			doc = commercepack.DefaultWave6Camt054Document()
		}
		if len(xmlBytes) == 0 {
			marshaled, err := ledger.MarshalCamt054V08XML(doc)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
			xmlBytes = marshaled
			doc, err = ledger.ParseCamt054V08XML(xmlBytes)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
		}
		ladder, err := ledger.ComputeBCBS248IntradayLadder(openingMinor, doc.FlattenIntradayEntries())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"version":         ledger.Version,
			"camt054_xml":     string(xmlBytes),
			"document":        doc,
			"intraday_ladder": ladder,
		})
	}).Name("treasury.camt054_intraday")

	// Mount Wave 6 Domain-Pack Root Endpoints:
	// 1. AI Pack (`gentzen v0.7.0`, `absinterp v0.2.0`, `buchi v0.2.0`, `mcp v0.2.0`, `vector v0.2.0`).
	app.Router.Post("/api/ai/directed-octagon-buchi", func(w http.ResponseWriter, r *http.Request) {
		rep, err := aipack.VerifyDirectedHoTTOctagonBuchiAndRAG(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("ai.directed_octagon_buchi")

	// 2. Commerce Pack (`ledger v0.10.0`, `dkg v0.2.0`, `mpc v0.2.0`, `fhe v0.2.0`, `ipa v0.2.0`).
	app.Router.Post("/api/quant/pillar1-frost-fhe", func(w http.ResponseWriter, r *http.Request) {
		rep, err := commercepack.EvaluateFRTBPillar1FROSTSPDZAndBFVRisk(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("quant.pillar1_frost_fhe")

	// 3. SciComp Pack (`dg v0.2.0`, `parareal v0.2.0`).
	app.Router.Post("/api/scicomp/nodal-dg-mgrit", func(w http.ResponseWriter, r *http.Request) {
		rep, err := sciPack.RunNodalDGAndMGRITPipeline(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("scicomp.nodal_dg_mgrit")

	// 4. Data Pack (`sqlite v0.13.0`, `cdc v0.2.0`, `crdt v0.3.0`).
	app.Router.Post("/api/data/sqlite-v013-cdc-crdt", func(w http.ResponseWriter, r *http.Request) {
		rep, err := datapack.ProbeSQLiteV013VectorizedCDCAndPeritext(r.Context(), nil)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("data.sqlite_v013_cdc_crdt")

	return nil
}

func (app *App) scimV2HTTPHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !app.requireSystemAdminIfConfigured(w, r, "iam.scim.manage") {
			return
		}

		rel := strings.TrimPrefix(r.URL.Path, "/scim/v2")
		rel = "/" + strings.Trim(rel, "/")
		isUsersRoot := rel == "/Users"
		isUsersItem := strings.HasPrefix(rel, "/Users/")
		var userID string
		if isUsersItem {
			userID = strings.Trim(strings.TrimPrefix(rel, "/Users/"), "/")
			if unescaped, err := url.PathUnescape(userID); err == nil {
				userID = unescaped
			}
		}

		var rawBody []byte
		var legacyGroups []string
		var legacyRoles []string
		rForward := r

		if (r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch) && r.Body != nil {
			b, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
			if err == nil {
				rawBody = b
				forwardBytes := b
				if (isUsersRoot && r.Method == http.MethodPost) || (isUsersItem && r.Method == http.MethodPut) {
					forwardBytes, legacyGroups, legacyRoles = normalizeSCIMUserRequestBody(b)
				}
				rForward = r.Clone(r.Context())
				rForward.Body = io.NopCloser(bytes.NewReader(forwardBytes))
				rForward.ContentLength = int64(len(forwardBytes))
			}
		}

		rec := httptest.NewRecorder()
		app.SCIM.ServeHTTP(rec, rForward)

		// Synchronize successful SCIM 2.0 user lifecycle mutations into app.IAM.Directory & app.Auth JIT store.
		if app.IAM != nil && app.IAM.Directory != nil {
			app.syncSCIMMutationToIAM(r.Method, isUsersRoot, isUsersItem, userID, rawBody, legacyGroups, legacyRoles, rec)
		}

		for k, vals := range rec.Header() {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	})
}

func normalizeSCIMUserRequestBody(raw []byte) ([]byte, []string, []string) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return raw, nil, nil
	}
	mutated := false
	var legacyGroups []string
	var legacyRoles []string

	for k, v := range m {
		switch strings.ToLower(k) {
		case "groups":
			if arr, ok := v.([]any); ok && len(arr) > 0 {
				allStrings := true
				for _, elem := range arr {
					s, isStr := elem.(string)
					if !isStr {
						allStrings = false
						break
					}
					if strings.TrimSpace(s) != "" {
						legacyGroups = append(legacyGroups, strings.TrimSpace(s))
					}
				}
				if allStrings {
					delete(m, k)
					mutated = true
				}
			}
		case "roles":
			if arr, ok := v.([]any); ok && len(arr) > 0 {
				allStrings := true
				converted := make([]map[string]any, 0, len(arr))
				for _, elem := range arr {
					s, isStr := elem.(string)
					if !isStr {
						allStrings = false
						break
					}
					if trimmed := strings.TrimSpace(s); trimmed != "" {
						legacyRoles = append(legacyRoles, trimmed)
						converted = append(converted, map[string]any{"value": trimmed})
					}
				}
				if allStrings {
					m[k] = converted
					mutated = true
				}
			}
		}
	}
	if !mutated {
		return raw, nil, nil
	}
	encoded, err := json.Marshal(m)
	if err != nil {
		return raw, legacyGroups, legacyRoles
	}
	return encoded, legacyGroups, legacyRoles
}

func (app *App) syncSCIMMutationToIAM(
	method string,
	isUsersRoot, isUsersItem bool,
	userID string,
	rawReqBody []byte,
	legacyGroups, legacyRoles []string,
	rec *httptest.ResponseRecorder,
) {
	dir := app.IAM.Directory
	switch {
	case isUsersRoot && method == http.MethodPost && rec.Code == http.StatusCreated:
		var created auth.SCIMUser
		if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
			return
		}
		_, _ = dir.CreateUser(authSCIMUserToIAM(created, legacyGroups, legacyRoles))

	case isUsersItem && method == http.MethodPut && rec.Code == http.StatusOK:
		var updated auth.SCIMUser
		if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
			return
		}
		_ = dir.DeleteUser(userID, "*")
		_, _ = dir.CreateUser(authSCIMUserToIAM(updated, legacyGroups, legacyRoles))

	case isUsersItem && method == http.MethodPatch && rec.Code == http.StatusOK:
		var updated auth.SCIMUser
		if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
			return
		}
		var iamPatch iam.SCIMPatchRequest
		if err := json.Unmarshal(rawReqBody, &iamPatch); err == nil && len(iamPatch.Operations) > 0 {
			if _, perr := dir.PatchUser(userID, iamPatch, "*"); perr == nil {
				return
			}
		}
		// Fallback when RFC 7644 complex filter/value paths were evaluated by auth.SCIMServer:
		if _, gerr := dir.GetUser(userID); gerr == nil {
			_ = dir.DeleteUser(userID, "*")
		}
		_, _ = dir.CreateUser(authSCIMUserToIAM(updated, legacyGroups, legacyRoles))

	case isUsersItem && method == http.MethodDelete && rec.Code == http.StatusNoContent:
		_ = dir.DeleteUser(userID, "*")
	}
}

func authSCIMUserToIAM(u auth.SCIMUser, extraGroups, extraRoles []string) iam.SCIMUser {
	emails := make([]iam.SCIMEmail, 0, len(u.Emails))
	for _, em := range u.Emails {
		emails = append(emails, iam.SCIMEmail{
			Value:   em.Value,
			Type:    em.Type,
			Primary: em.Primary,
		})
	}
	roles := make([]string, 0, len(u.Roles)+len(extraRoles))
	for _, r := range u.Roles {
		if v := strings.TrimSpace(r.Value); v != "" {
			roles = append(roles, v)
		}
	}
	for _, r := range extraRoles {
		if v := strings.TrimSpace(r); v != "" {
			roles = append(roles, v)
		}
	}
	groups := make([]string, 0, len(u.Groups)+len(extraGroups))
	for _, g := range u.Groups {
		if d := strings.TrimSpace(g.Display); d != "" {
			groups = append(groups, d)
		} else if v := strings.TrimSpace(g.Value); v != "" {
			groups = append(groups, v)
		}
	}
	groups = append(groups, extraGroups...)

	var ent *iam.SCIMEnterpriseUser
	if u.EnterpriseUser != nil {
		ent = &iam.SCIMEnterpriseUser{
			EmployeeNumber: u.EnterpriseUser.EmployeeNumber,
			CostCenter:     u.EnterpriseUser.CostCenter,
			Organization:   u.EnterpriseUser.Organization,
			Division:       u.EnterpriseUser.Division,
			Department:     u.EnterpriseUser.Department,
		}
	}

	return iam.SCIMUser{
		ID:          u.ID,
		ExternalID:  u.ExternalID,
		UserName:    u.UserName,
		Name: iam.SCIMName{
			Formatted:  u.Name.Formatted,
			FamilyName: u.Name.FamilyName,
			GivenName:  u.Name.GivenName,
		},
		DisplayName: u.DisplayName,
		Title:       u.Title,
		Active:      u.Active,
		Emails:      emails,
		Roles:       roles,
		Groups:      groups,
		Enterprise:  ent,
	}
}
