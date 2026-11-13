package mvc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/validation"
)

type MVCAccountSignup struct {
	Username        string `json:"username" label:"Username" validate:"required,slug,min=3,max=32"`
	Email           string `json:"email" label:"Email" validate:"required,email,unique_store=accounts.email"`
	Password        string `json:"password" label:"Password" validate:"required,password_strength"`
	PasswordConfirm string `json:"password_confirm" label:"Password Confirm" validate:"required,eqfield=Password"`
}

func TestMVCValidatorIntegrationAndStoreUniqueness(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "ValidatorMVCTest",
		"APP_ENV":    "testing",
		"APP_SECRET": "test-secret-for-validator-mvc-integration-99",
		"DATA_DIR":   t.TempDir(),
	}))

	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	err = app.RegisterMigrations(store.Migration{
		Version: 1,
		Name:    "create_accounts",
		Up: func(tx *store.Tx) error {
			return tx.CreateTable(store.TableSchema{
				Name: "accounts",
				Columns: []store.ColumnDef{
					{Name: "email", Required: true, Unique: true},
				},
			})
		},
	})
	if err != nil {
		t.Fatalf("RegisterMigrations: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// Seed an existing account email in app.DB
	if err := app.DB.WithTx(ctx, func(tx *store.Tx) error {
		_, err := tx.Insert("accounts", store.Record{"id": "u-1", "email": "taken@rawgo.dev"})
		return err
	}); err != nil {
		t.Fatalf("DB.WithTx Insert: %v", err)
	}

	// 1. ValidateStruct catches duplicate email via context-aware unique_store=accounts.email rule
	dupRes, err := app.ValidateStruct(ctx, MVCAccountSignup{
		Username:        "ada-lovelace",
		Email:           "taken@rawgo.dev",
		Password:        "Strong!Pass99",
		PasswordConfirm: "Strong!Pass99",
	})
	if err != nil {
		t.Fatalf("app.ValidateStruct: %v", err)
	}
	if dupRes.Valid() || !dupRes.HasField("email") {
		t.Fatalf("expected unique_store failure on 'email', got: %v", dupRes)
	}

	// 2. Partial validation checks only specified field
	partRes, err := app.ValidatePartial(ctx, MVCAccountSignup{Username: "clean-handle"}, "username")
	if err != nil || !partRes.Valid() {
		t.Fatalf("expected ValidatePartial on username to pass, err=%v res=%v", err, partRes)
	}

	// 3. BindAndValidateJSON in an MVC route
	app.Router.Post("/api/signup", func(w http.ResponseWriter, r *http.Request) {
		payload, _, ok := mvc.BindAndValidateJSON[MVCAccountSignup](app, w, r)
		if !ok {
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(payload.Username))
	})

	// Fetch CSRF cookie first
	getReq := httptest.NewRequest(http.MethodGet, "/livez", nil)
	getRec := httptest.NewRecorder()
	app.Router.ServeHTTP(getRec, getReq)
	var csrfCookie *http.Cookie
	for _, ck := range getRec.Result().Cookies() {
		if ck.Name == "rawgo_csrf" {
			csrfCookie = ck
			break
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/api/signup", strings.NewReader(`{
		"username": "grace-hopper",
		"email": "grace@rawgo.dev",
		"password": "Strong!Pass99",
		"password_confirm": "Strong!Pass99"
	}`))
	if csrfCookie != nil {
		req.AddCookie(csrfCookie)
		req.Header.Set("X-CSRF-Token", csrfCookie.Value)
	}
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated || rec.Body.String() != "grace-hopper" {
		t.Fatalf("POST /api/signup status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 4. Reusable operation ("validation.validate_map")
	opOut, err := app.ExecuteOperation(ctx, "validation.validate_map", map[string]any{
		"rules": map[string]string{
			"webhook_url": "required,https_url",
		},
		"data": map[string]any{
			"webhook_url": "http://insecure.local",
		},
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(validation.validate_map): %v", err)
	}
	opRes, ok := opOut.(*validation.Result)
	if !ok || opRes.Valid() || !opRes.HasField("webhook_url") {
		t.Fatalf("expected webhook_url failure from validation.validate_map operation, got: %v", opOut)
	}

	// 5. Isomorphic validation schema export and MVC template helpers
	isoSchema, err := app.ExportStructValidationSchema(MVCAccountSignup{})
	if err != nil {
		t.Fatalf("ExportStructValidationSchema: %v", err)
	}
	// Context-aware server rule (unique_store) must be omitted from synchronous client rules while deterministic rules remain
	if strings.Join(isoSchema.Rules["email"], "|") != "string|required|email" {
		t.Fatalf("unexpected exported email rules: %v", isoSchema.Rules["email"])
	}
	if strings.Join(isoSchema.Rules["password_confirm"], "|") != "string|required|eqfield:password" {
		t.Fatalf("unexpected exported password_confirm rules: %v", isoSchema.Rules["password_confirm"])
	}

	opSchemaOut, err := app.ExecuteOperation(ctx, "validation.export_schema", map[string]any{
		"struct":        MVCAccountSignup{},
		"name":          "signupForm",
		"submit_action": "registerAccount",
		"initial": map[string]any{
			"username": "ada-lovelace",
			"password": "should-be-stripped-by-sensitive-filter",
		},
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(validation.export_schema): %v", err)
	}
	exportedOpSchema, ok := opSchemaOut.(*validation.IsomorphicSchema)
	if !ok || exportedOpSchema.Name != "signupForm" || exportedOpSchema.SubmitAction != "registerAccount" {
		t.Fatalf("unexpected exported operation schema: %+v", opSchemaOut)
	}
	if _, leaked := exportedOpSchema.Initial["password"]; leaked {
		t.Fatal("expected sensitive password field to be omitted from Initial map")
	}

	if err := app.Views.RegisterPage("signup_isomorphic", `<form data-rawgo-forms="{{validationLiveFormsAttr "signupForm" .Schema}}">
<input {{validationInputAttrs .Schema "username"}}>
<script type="application/json" id="signup-schema">{{validationSchemaJSON .Schema}}</script>
</form>`); err != nil {
		t.Fatalf("Views.RegisterPage: %v", err)
	}
	renderRec := httptest.NewRecorder()
	if err := app.Views.Render(renderRec, nil, http.StatusOK, "signup_isomorphic", map[string]any{
		"Schema": exportedOpSchema,
	}); err != nil {
		t.Fatalf("Views.Render(signup_isomorphic): %v", err)
	}
	renderedForm := renderRec.Body.String()
	for _, want := range []string{
		`data-rawgo-forms="{&#34;signupForm&#34;:`,
		`data-rawgo-field="username"`,
		`minlength="3"`,
		`maxlength="32"`,
		`"submitAction":"registerAccount"`,
	} {
		if !strings.Contains(renderedForm, want) {
			t.Fatalf("expected rendered isomorphic form to contain %s, got:\n%s", want, renderedForm)
		}
	}
}
