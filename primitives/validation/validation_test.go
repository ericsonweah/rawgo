package validation_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/validation"
)

func TestValidatorRulesAndUnicodeSupport(t *testing.T) {
	v := validation.New()
	v.Required("title", "   ", "Incident Title").
		MinLen("summary", "ab", 5, "Summary").
		MaxLen("code", "123456", 4, "Code").
		Email("email", "not-an-email", "Email").
		In("severity", "extreme", []string{"low", "medium", "high", "critical"}, "Severity").
		IntRange("priority", "99", 1, 5, "Priority").
		HTTPURL("webhook", "javascript:alert(1)", "Webhook URL").
		NoControlChars("notes", "bad\x00null", "Notes").
		Pattern("slug", "Bad Slug!", regexp.MustCompile(`^[a-z0-9-]+$`), "Slug must be lowercase alphanumeric.")

	if v.Valid() {
		t.Fatal("expected validator to fail")
	}
	errs := v.Errors()
	for _, field := range []string{"title", "summary", "code", "email", "severity", "priority", "webhook", "notes", "slug"} {
		if !errs.HasField(field) {
			t.Errorf("expected validation error on field %q", field)
		}
	}
	if !strings.Contains(errs.Error(), "Incident Title is required.") {
		t.Errorf("unexpected error string: %s", errs.Error())
	}

	// Verify valid inputs including international Unicode names
	v2 := validation.New()
	v2.Required("name", "Élodie Sørensen-山田", "Full Name").
		MinLen("name", "Élodie Sørensen-山田", 5, "Full Name").
		MaxLen("name", "Élodie Sørensen-山田", 30, "Full Name").
		Email("email", "elodie@example.org", "Email").
		In("severity", "critical", []string{"low", "medium", "high", "critical"}, "Severity").
		IntRange("priority", "1", 1, 5, "Priority").
		HTTPURL("webhook", "https://hooks.example.org/incident", "Webhook URL").
		NoControlChars("notes", "Line 1\nLine 2", "Notes")

	if !v2.Valid() {
		t.Fatalf("expected valid input to pass, got errors: %v", v2.Errors())
	}
}

func TestSanitizeOldInputStripsSensitiveFields(t *testing.T) {
	form := url.Values{
		"email":            {"alice@example.com"},
		"title":            {"Database latency spike"},
		"password":         {"SecretPass123!"},
		"current_password": {"OldPass123!"},
		"_csrf":            {"csrf-token-value"},
		"api_key_custom":   {"custom-secret"},
	}
	old := validation.SanitizeOldInput(form, "api_key_custom")
	if old["email"] != "alice@example.com" || old["title"] != "Database latency spike" {
		t.Errorf("safe fields not preserved: %+v", old)
	}
	for _, forbidden := range []string{"password", "current_password", "_csrf", "api_key_custom"} {
		if _, exists := old[forbidden]; exists {
			t.Errorf("sensitive field %q leaked into OldInput: %+v", forbidden, old)
		}
	}
}

func TestFoundationalFormatsAndRuleSemantics(t *testing.T) {
	if !validation.IsUUID("550e8400-e29b-41d4-a716-446655440000") || validation.IsUUID("not-a-uuid") {
		t.Fatal("IsUUID failed")
	}
	if !validation.IsULID("01ARZ3NDEKTSV4RRFFQ69G5FAV") || validation.IsULID("91ARZ3NDEKTSV4RRFFQ69G5FAV") {
		t.Fatal("IsULID failed")
	}
	if !validation.IsIPv4("192.168.1.10") || validation.IsIPv4("2001:db8::1") {
		t.Fatal("IsIPv4 failed")
	}
	if !validation.IsIPv6("2001:db8::1") || !validation.IsCIDR("10.0.0.0/8") {
		t.Fatal("IsIPv6 / IsCIDR failed")
	}
	if !validation.IsHostname("api-v2.internal.example.com") || validation.IsHostname("-bad.host") {
		t.Fatal("IsHostname failed")
	}
	if !validation.IsSlug("clean-url-slug-2026") || validation.IsSlug("Bad--Slug") || validation.IsSlug("-leading") {
		t.Fatal("IsSlug failed")
	}
	if !validation.IsSemVer("v1.2.3-beta.1+build.42") || validation.IsSemVer("v01.2.3") {
		t.Fatal("IsSemVer failed")
	}
	if !validation.IsJSON(`{"active":true}`) || validation.IsJSON(`{bad json}`) {
		t.Fatal("IsJSON failed")
	}
	if !validation.IsLuhn("79927398713") || validation.IsLuhn("79927398714") {
		t.Fatal("IsLuhn failed")
	}
	if !validation.IsE164("+14155552671") || validation.IsE164("4155552671") {
		t.Fatal("IsE164 failed")
	}
	if !validation.IsISO3166Alpha2("US") || validation.IsISO3166Alpha2("XX") {
		t.Fatal("IsISO3166Alpha2 failed")
	}
	if !validation.IsISO4217Currency("USD") || validation.IsISO4217Currency("ZZZ") {
		t.Fatal("IsISO4217Currency failed")
	}
	if !validation.CheckPasswordStrength("Str0ng!Pass#2026", validation.DefaultPasswordPolicy()) ||
		validation.CheckPasswordStrength("weakpass", validation.DefaultPasswordPolicy()) {
		t.Fatal("CheckPasswordStrength failed")
	}
}

type OrderLineItem struct {
	SKU      string  `json:"sku" label:"SKU" validate:"required,slug,min=3,max=32"`
	Quantity int     `json:"quantity" label:"Quantity" validate:"required,between=1..100"`
	Price    float64 `json:"price" label:"Unit Price" validate:"required,gt=0"`
}

type RegistrationOrderRequest struct {
	FullName        string            `json:"full_name" label:"Full Name" validate:"required,min=3,max=80,no_control_chars"`
	Email           string            `json:"email" label:"Email Address" validate:"required,email"`
	Password        string            `json:"password" label:"Password" validate:"required,password_strength"`
	PasswordConfirm string            `json:"password_confirm" label:"Password Confirmation" validate:"required,eqfield=Password"`
	Role            string            `json:"role" label:"Role" validate:"required,oneof=member admin billing"`
	AdminCode       string            `json:"admin_code" label:"Admin Invite Code" validate:"required_if=Role admin,alphanum"`
	Phone           string            `json:"phone" label:"Phone" validate:"e164"`
	PromoCode       string            `json:"promo_code" label:"Promo Code" validate:"excluded_with=EnterpriseGrant"`
	EnterpriseGrant string            `json:"enterprise_grant" label:"Enterprise Grant" validate:"optional"`
	MinBudget       int               `json:"min_budget" validate:"gte=0"`
	MaxBudget       int               `json:"max_budget" validate:"gtefield=MinBudget"`
	Tags            []string          `json:"tags" validate:"required,min=1,max=5,unique_items,dive,required,slug"`
	Attributes      map[string]string `json:"attributes" validate:"dive,keys,slug,endkeys,required,max=32"`
	Items           []OrderLineItem   `json:"items" validate:"required,min=1,dive"`
}

func TestStructTagEngineNestedCollectionsCrossFieldAndRedaction(t *testing.T) {
	eng := validation.NewEngine()

	badReq := RegistrationOrderRequest{
		FullName:        "Al",
		Email:           "invalid-email",
		Password:        "SecretPass!99",
		PasswordConfirm: "DifferentPass!99",
		Role:            "admin",
		AdminCode:       "", // missing when Role == admin
		Phone:           "not-e164",
		PromoCode:       "SAVE20",
		EnterpriseGrant: "GRANT-100", // mutually excluded with PromoCode
		MinBudget:       500,
		MaxBudget:       100, // less than MinBudget
		Tags:            []string{"ops", "ops", "BAD TAG"},
		Attributes:      map[string]string{"BAD KEY": ""},
		Items: []OrderLineItem{
			{SKU: "INVALID SKU", Quantity: 0, Price: -5},
		},
	}

	res, err := eng.ValidateStruct(&badReq)
	if err != nil {
		t.Fatalf("ValidateStruct returned ConfigError: %v", err)
	}
	if res.Valid() {
		t.Fatal("expected badReq to fail validation")
	}

	expectedFields := []string{
		"full_name",
		"email",
		"password_confirm",
		"admin_code",
		"phone",
		"promo_code",
		"max_budget",
		"tags",
		"tags[2]",
		"attributes(key:BAD KEY)",
		"attributes[BAD KEY]",
		"items[0].sku",
		"items[0].quantity",
		"items[0].price",
	}
	for _, f := range expectedFields {
		if !res.HasField(f) {
			t.Errorf("expected structured error on field path %q; got fields: %v", f, res.ToErrors().Fields())
		}
	}

	// Verify sensitive value redaction: password_confirm must NEVER expose raw value in JSON output
	rawJSON, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("MarshalJSON: %v", err)
	}
	if strings.Contains(string(rawJSON), "DifferentPass!99") || strings.Contains(string(rawJSON), "SecretPass!99") {
		t.Fatalf("sensitive password value leaked into serialized Result JSON: %s", string(rawJSON))
	}

	// Now verify a valid payload passes completely
	goodReq := RegistrationOrderRequest{
		FullName:        "Ada Lovelace",
		Email:           "ada@analytical.org",
		Password:        "AdaLovelace!1843",
		PasswordConfirm: "AdaLovelace!1843",
		Role:            "admin",
		AdminCode:       "ADM2026",
		Phone:           "+442079460991",
		PromoCode:       "LAUNCH10",
		MinBudget:       100,
		MaxBudget:       500,
		Tags:            []string{"analytics", "engine"},
		Attributes:      map[string]string{"cost-center": "research"},
		Items: []OrderLineItem{
			{SKU: "compute-node-xl", Quantity: 2, Price: 199.50},
		},
	}
	resGood, err := eng.ValidateStruct(&goodReq)
	if err != nil || !resGood.Valid() {
		t.Fatalf("expected goodReq to pass, err=%v, res=%v", err, resGood)
	}
}

type RecursiveNode struct {
	Name string         `json:"name" validate:"required"`
	Next *RecursiveNode `json:"next"`
}

func TestCycleDetectionAndMaxDepthProtection(t *testing.T) {
	eng := validation.NewEngine(validation.EngineOptions{
		UseJSONFieldPath: true,
		MaxDepth:         5,
	})

	// 1. Cyclic pointer graph
	root := &RecursiveNode{Name: "root"}
	child := &RecursiveNode{Name: "child", Next: root}
	root.Next = child

	res, err := eng.ValidateStruct(root)
	if err != nil {
		t.Fatalf("ValidateStruct on cyclic graph: %v", err)
	}
	if !res.HasField("next.next") {
		t.Fatalf("expected cycle_detected error at 'next.next', got: %v", res.Items())
	}

	// 2. Deep non-cyclic chain exceeding MaxDepth (5)
	head := &RecursiveNode{Name: "n0"}
	cur := head
	for i := 1; i <= 8; i++ {
		next := &RecursiveNode{Name: "n"}
		cur.Next = next
		cur = next
	}
	resDepth, err := eng.ValidateStruct(head)
	if err != nil {
		t.Fatalf("ValidateStruct on deep chain: %v", err)
	}
	if resDepth.Valid() {
		t.Fatal("expected max_depth validation failure on chain deeper than 5")
	}
}

func TestContextRulesShortCircuitAndCancellation(t *testing.T) {
	eng := validation.NewEngine()
	var dbLookups atomic.Int32

	_ = eng.RegisterContextRule("unique_username", func(ctx context.Context, val any, param string) (bool, error) {
		dbLookups.Add(1)
		s, _ := val.(string)
		return s != "taken-admin", nil
	})

	type Signup struct {
		Username string `json:"username" validate:"required,slug,min=4,unique_username"`
	}

	// 1. Local rule ("slug") fails -> external context rule ("unique_username") must NOT execute!
	res1, err := eng.ValidateContext(context.Background(), Signup{Username: "BAD USER!"})
	if err != nil {
		t.Fatalf("ValidateContext: %v", err)
	}
	if res1.Valid() || dbLookups.Load() != 0 {
		t.Fatalf("expected local failure to short-circuit context rule; dbLookups=%d", dbLookups.Load())
	}

	// 2. Local rules pass -> external context rule executes and catches duplicate
	res2, err := eng.ValidateContext(context.Background(), Signup{Username: "taken-admin"})
	if err != nil {
		t.Fatalf("ValidateContext: %v", err)
	}
	if res2.Valid() || dbLookups.Load() != 1 || !res2.HasField("username") {
		t.Fatalf("expected unique_username failure; dbLookups=%d, res=%v", dbLookups.Load(), res2)
	}

	// 3. Cancelled context returns context.Canceled immediately
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := eng.ValidateContext(cancelCtx, Signup{Username: "valid-user"}); err == nil {
		t.Fatal("expected error on cancelled context")
	}
}

func TestCompiledStructSchemaAndMapSchemaAndPartialPatch(t *testing.T) {
	ctx := context.Background()

	// 1. MapSchema with RequireAtLeastOne, MutuallyExclusive, When, and Partial validation
	ms := validation.NewMapSchema().
		MustField("email", "Email", "email").
		MustField("phone", "Phone", "e164").
		MustField("coupon", "Coupon", "alphanum").
		MustField("gift_card", "Gift Card", "alphanum").
		RequireAtLeastOne("email", "phone").
		MutuallyExclusive("coupon", "gift_card")

	_ = ms.When(func(data map[string]any) bool {
		return data["country"] == "US"
	}, "zip_code", "US ZIP Code", "required,numeric,len=5")

	resFail, err := ms.ValidateMap(ctx, map[string]any{
		"coupon":    "SAVE10",
		"gift_card": "GIFT50",
		"country":   "US",
	})
	if err != nil {
		t.Fatalf("ValidateMap: %v", err)
	}
	if !resFail.HasField("email") || !resFail.HasField("coupon") || !resFail.HasField("zip_code") {
		t.Fatalf("expected at_least_one, mutually_exclusive, and conditional zip_code errors, got: %v", resFail.Items())
	}

	// 2. Partial PATCH map validation only checks provided fields
	resPatch, err := ms.ValidatePartialMap(ctx, map[string]any{
		"phone": "+14155552671",
	})
	if err != nil || !resPatch.Valid() {
		t.Fatalf("expected partial map update to pass, got err=%v, res=%v", err, resPatch)
	}

	// 3. Localization check ("es" and "fr")
	esEng := validation.NewEngine(validation.EngineOptions{
		UseJSONFieldPath: true,
		Locale:           "es",
	})
	type SimpleUser struct {
		Email string `json:"email" label:"Correo" validate:"required,email"`
	}
	esSchema, err := validation.CompileStructSchema[SimpleUser](esEng)
	if err != nil {
		t.Fatalf("CompileStructSchema: %v", err)
	}
	esRes, _ := esSchema.Validate(ctx, SimpleUser{})
	fe, ok := esRes.First("email")
	if !ok || !strings.Contains(fe.Message, "obligatorio") {
		t.Fatalf("expected Spanish localized message, got: %+v", fe)
	}
}

func TestHTTPJSONDecodeAndConcurrency(t *testing.T) {
	type CreateWebhookReq struct {
		TargetURL string `json:"target_url" label:"Target URL" validate:"required,https_url"`
		Event     string `json:"event" label:"Event" validate:"required,slug"`
	}

	eng := validation.NewEngine()
	schema, err := validation.CompileStructSchema[CreateWebhookReq](eng)
	if err != nil {
		t.Fatalf("CompileStructSchema: %v", err)
	}

	// Concurrent execution across 32 goroutines
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				res, err := schema.Validate(context.Background(), CreateWebhookReq{
					TargetURL: "https://hooks.example.com/receive",
					Event:     "order-created",
				})
				if err != nil || !res.Valid() {
					t.Errorf("concurrent Validate failed: err=%v res=%v", err, res)
				}
			}
		}(i)
	}
	wg.Wait()

	// HTTP JSON decode + 422 response helper
	req := httptest.NewRequest(http.MethodPost, "/webhooks", strings.NewReader(`{"target_url":"http://insecure.example.com","event":"BAD EVENT"}`))
	rec := httptest.NewRecorder()
	_, res, err := validation.DecodeAndValidateJSON[CreateWebhookReq](req, eng, 4096)
	if err != nil {
		t.Fatalf("DecodeAndValidateJSON: %v", err)
	}
	if res.Valid() {
		t.Fatal("expected invalid webhook payload to fail")
	}
	validation.WriteValidationErrorJSON(rec, http.StatusUnprocessableEntity, res)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"target_url"`) {
		t.Fatalf("unexpected HTTP 422 response: status=%d body=%s", rec.Code, rec.Body.String())
	}
	_ = time.Second
}

func TestIsomorphicSchemaExportAndBrowserParity(t *testing.T) {
	type CheckoutOrder struct {
		Username        string `json:"username" label:"Username" validate:"required,slug,min=3,max=24"`
		Email           string `json:"email" label:"Email" validate:"required,email"`
		Password        string `json:"password" label:"Password" validate:"required,password_strength"`
		PasswordConfirm string `json:"password_confirm" label:"Password Confirm" validate:"required,eqfield=Password"`
		Quantity        int    `json:"quantity" label:"Quantity" validate:"required,between=1..10"`
		Channel         string `json:"channel" label:"Channel" validate:"required,oneof=sms|webhook"`
		Phone           string `json:"phone" label:"Phone" validate:"required_if=Channel:sms,omitempty,e164"`
		WebhookURL      string `json:"webhook_url" label:"Webhook URL" validate:"required_if=Channel:webhook,omitempty,https_url"`
		Country         string `json:"country" label:"Country" validate:"required,iso3166_alpha2"`
		Currency        string `json:"currency" label:"Currency" validate:"required,iso4217"`
		Release         string `json:"release" label:"Release" validate:"required,semver"`
	}

	eng := validation.NewEngine()
	compiled, err := validation.CompileStructSchema[CheckoutOrder](eng)
	if err != nil {
		t.Fatalf("CompileStructSchema: %v", err)
	}

	isoSchema := compiled.ExportIsomorphicSchema()
	if isoSchema.Locale != "en" {
		t.Fatalf("unexpected schema header: %+v", isoSchema)
	}
	if strings.Join(isoSchema.Rules["username"], "|") != "string|required|slug|min:3|max:24" {
		t.Fatalf("unexpected username rules: %v", isoSchema.Rules["username"])
	}
	if strings.Join(isoSchema.Rules["password_confirm"], "|") != "string|required|eqfield:password" {
		t.Fatalf("unexpected password_confirm rules: %v", isoSchema.Rules["password_confirm"])
	}
	if strings.Join(isoSchema.Rules["phone"], "|") != "string|required_if:channel,sms|e164" {
		t.Fatalf("unexpected phone rules: %v", isoSchema.Rules["phone"])
	}

	// Verify HTML5 native constraint attributes
	userAttrs := isoSchema.HTMLAttributesString("username")
	for _, want := range []string{`data-rawgo-field="username"`, `minlength="3"`, `maxlength="24"`, `required`, `pattern="^[a-z0-9]+(?:-[a-z0-9]+)*$"`} {
		if !strings.Contains(userAttrs, want) {
			t.Fatalf("expected username HTMLAttributesString to contain %s, got: %s", want, userAttrs)
		}
	}
	qtyAttrs := isoSchema.HTMLAttributesString("quantity")
	for _, want := range []string{`type="number"`, `min="1"`, `max="10"`, `required`} {
		if !strings.Contains(qtyAttrs, want) {
			t.Fatalf("expected quantity HTMLAttributesString to contain %s, got: %s", want, qtyAttrs)
		}
	}

	liveAttr, err := isoSchema.LiveFormsAttributeJSON("checkoutForm")
	if err != nil || !strings.Contains(liveAttr, `"checkoutForm"`) {
		t.Fatalf("LiveFormsAttributeJSON failed: err=%v out=%s", err, liveAttr)
	}

	// Prepare invalid and valid structs and compare Go validation Result with browser SchemaValidator.js
	invalidOrder := CheckoutOrder{
		Username:        "Bad Slug!",
		Email:           "not-an-email",
		Password:        "weak",
		PasswordConfirm: "mismatch",
		Quantity:        25,
		Channel:         "sms",
		Phone:           "12345",
		WebhookURL:      "",
		Country:         "USA",
		Currency:        "us",
		Release:         "1.0",
	}
	goInvalidRes, err := compiled.Validate(context.Background(), invalidOrder)
	if err != nil {
		t.Fatalf("compiled.Validate(invalidOrder): %v", err)
	}
	if goInvalidRes.Valid() {
		t.Fatal("expected invalidOrder to fail validation in Go")
	}

	validOrder := CheckoutOrder{
		Username:        "ada-lovelace",
		Email:           "ada@rawgo.dev",
		Password:        "Sup3r$ecret!",
		PasswordConfirm: "Sup3r$ecret!",
		Quantity:        3,
		Channel:         "sms",
		Phone:           "+14155552671",
		WebhookURL:      "",
		Country:         "US",
		Currency:        "USD",
		Release:         "1.2.3",
	}
	goValidRes, err := compiled.Validate(context.Background(), validOrder)
	if err != nil || !goValidRes.Valid() {
		t.Fatalf("expected validOrder to pass in Go, err=%v res=%v", err, goValidRes)
	}

	// Also export a MapSchema with group constraints
	ms := validation.NewMapSchema(eng)
	_ = ms.Field("email", "Email Address", "omitempty,email")
	_ = ms.Field("phone", "Phone Number", "omitempty,e164")
	_ = ms.Field("token", "Auth Token", "omitempty,min=8")
	ms.RequireAtLeastOne("email", "phone")
	ms.MutuallyExclusive("password", "token")
	mapIso := ms.ExportIsomorphicSchema()
	if len(mapIso.Groups) != 2 {
		t.Fatalf("expected 2 exported map groups, got %d", len(mapIso.Groups))
	}

	mapInvalidPayload := map[string]any{
		"email":    "",
		"phone":    "",
		"password": "secret",
		"token":    "tok-12345678",
	}
	goMapRes, err := ms.ValidateMap(context.Background(), mapInvalidPayload)
	if err != nil || goMapRes.Valid() {
		t.Fatalf("expected mapInvalidPayload to fail in Go, err=%v res=%v", err, goMapRes)
	}

	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not found in PATH; skipping JS SchemaValidator execution parity check")
	}

	validatorJSPath, err := filepath.Abs("../../frontend/reactive/core/SchemaValidator.js")
	if err != nil {
		t.Fatalf("filepath.Abs: %v", err)
	}
	if _, err := os.Stat(validatorJSPath); err != nil {
		t.Skip("sibling ../../frontend not present in standalone isolated checkout; pure-Go schema export verified")
	}

	schemaJSON, err := isoSchema.JSON()
	if err != nil {
		t.Fatalf("isoSchema.JSON: %v", err)
	}
	invalidJSON, _ := json.Marshal(invalidOrder)
	validJSON, _ := json.Marshal(validOrder)
	mapSchemaJSON, _ := mapIso.JSON()
	mapInvalidJSON, _ := json.Marshal(mapInvalidPayload)

	script := `
import { createSchemaValidator } from "` + validatorJSPath + `";

const structSchema = ` + string(schemaJSON) + `;
const invalidPayload = ` + string(invalidJSON) + `;
const validPayload = ` + string(validJSON) + `;
const mapSchema = ` + string(mapSchemaJSON) + `;
const mapInvalidPayload = ` + string(mapInvalidJSON) + `;

const vStruct = createSchemaValidator(structSchema);
const rInvalid = vStruct.validate(invalidPayload);
const rValid = vStruct.validate(validPayload);

const vMap = createSchemaValidator(mapSchema);
const rMapInvalid = vMap.validate(mapInvalidPayload);

console.log(JSON.stringify({
	invalid: rInvalid,
	valid: rValid,
	mapInvalid: rMapInvalid
}));
`
	cmd := exec.Command("node", "--input-type=module", "-e", script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node SchemaValidator parity check failed: %v\noutput: %s", err, string(out))
	}

	var jsOut struct {
		Invalid struct {
			Valid  bool                `json:"valid"`
			Errors map[string][]string `json:"errors"`
		} `json:"invalid"`
		Valid struct {
			Valid  bool                `json:"valid"`
			Errors map[string][]string `json:"errors"`
		} `json:"valid"`
		MapInvalid struct {
			Valid  bool                `json:"valid"`
			Errors map[string][]string `json:"errors"`
		} `json:"mapInvalid"`
	}
	if err := json.Unmarshal(out, &jsOut); err != nil {
		t.Fatalf("json.Unmarshal node output: %v\nraw: %s", err, string(out))
	}

	if !jsOut.Valid.Valid || len(jsOut.Valid.Errors) != 0 {
		t.Fatalf("expected JS SchemaValidator to accept validOrder, got: %+v", jsOut.Valid)
	}
	if jsOut.Invalid.Valid {
		t.Fatalf("expected JS SchemaValidator to reject invalidOrder")
	}

	// Verify 100% field and error message parity between Go Engine and JS SchemaValidator
	goInvalidErrs := goInvalidRes.ToErrors()
	for field, goMsgs := range goInvalidErrs {
		jsMsgs, ok := jsOut.Invalid.Errors[field]
		if !ok || len(jsMsgs) == 0 {
			t.Errorf("field %q failed in Go (%v) but passed in JS (%v)", field, goMsgs, jsOut.Invalid.Errors)
			continue
		}
		if jsMsgs[0] != goMsgs[0] {
			t.Errorf("field %q message mismatch:\n  Go: %q\n  JS: %q", field, goMsgs[0], jsMsgs[0])
		}
	}
	for field, jsMsgs := range jsOut.Invalid.Errors {
		if _, ok := goInvalidErrs[field]; !ok {
			t.Errorf("field %q failed in JS (%v) but passed in Go", field, jsMsgs)
		}
	}

	// Verify MapSchema group constraint parity between Go and JS
	goMapErrs := goMapRes.ToErrors()
	for groupField, goMsgs := range goMapErrs {
		jsMsgs, ok := jsOut.MapInvalid.Errors[groupField]
		if !ok || len(jsMsgs) == 0 || jsMsgs[0] != goMsgs[0] {
			t.Errorf("group constraint %q mismatch:\n  Go: %v\n  JS: %v", groupField, goMsgs, jsMsgs)
		}
	}
}
