package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/validation"
)

// RegisterUserRequest demonstrates user registration with cross-field password confirmation,
// conditional admin invite code, and context-aware unique email verification.
type RegisterUserRequest struct {
	Username        string `json:"username" label:"Username" validate:"required,slug,min=3,max=32"`
	Email           string `json:"email" label:"Email Address" validate:"required,email,unique_email"`
	Password        string `json:"password" label:"Password" validate:"required,password_strength"`
	PasswordConfirm string `json:"password_confirm" label:"Password Confirmation" validate:"required,eqfield=Password"`
	Role            string `json:"role" label:"Role" validate:"required,oneof=member admin auditor"`
	AdminInviteCode string `json:"admin_invite_code" label:"Admin Invite Code" validate:"required_if=Role admin,alphanum"`
}

// ShippingAddress demonstrates nested struct validation.
type ShippingAddress struct {
	Street  string `json:"street" label:"Street" validate:"required,min=4,max=120"`
	City    string `json:"city" label:"City" validate:"required,min=2,max=64"`
	Country string `json:"country" label:"Country" validate:"required,iso3166_alpha2"`
}

// LineItem demonstrates collection element validation with custom domain SKU rule.
type LineItem struct {
	SKU      string  `json:"sku" label:"SKU" validate:"required,sku_format"`
	Quantity int     `json:"quantity" label:"Quantity" validate:"required,between=1..50"`
	UnitCost float64 `json:"unit_cost" label:"Unit Cost" validate:"required,gt=0"`
}

// CreateOrderRequest demonstrates nested structs, indexed slice/map dive validation,
// and mutually exclusive promo/grant fields.
type CreateOrderRequest struct {
	CustomerID      string            `json:"customer_id" label:"Customer ID" validate:"required,uuid"`
	Currency        string            `json:"currency" label:"Currency" validate:"required,iso4217"`
	PromoCode       string            `json:"promo_code" label:"Promo Code" validate:"excluded_with=EnterpriseGrant"`
	EnterpriseGrant string            `json:"enterprise_grant" label:"Enterprise Grant" validate:"optional"`
	Shipping        ShippingAddress   `json:"shipping" label:"Shipping Address" validate:"required"`
	Items           []LineItem        `json:"items" label:"Order Items" validate:"required,min=1,dive"`
	Tags            []string          `json:"tags" label:"Tags" validate:"max=5,unique_items,dive,required,slug"`
	Metadata        map[string]string `json:"metadata" label:"Metadata" validate:"dive,keys,slug,endkeys,required,max=64"`
}

// ShowcaseServer holds pre-compiled validation schemas and an in-memory user directory
// for standalone HTTP handler demonstrations.
type ShowcaseServer struct {
	Engine         *validation.Engine
	RegisterSchema *validation.StructSchema[RegisterUserRequest]
	OrderSchema    *validation.StructSchema[CreateOrderRequest]
	ProfileSchema  *validation.MapSchema

	mu          sync.RWMutex
	takenEmails map[string]bool
}

// NewShowcaseServer constructs a standalone validation showcase server with zero MVC dependencies.
func NewShowcaseServer() (*ShowcaseServer, error) {
	eng := validation.NewEngine()

	// Custom deterministic domain rule: SKU must start with "RGO-" followed by 4+ uppercase/digits
	if err := eng.RegisterRule("sku_format", func(val any, _ string) bool {
		s, ok := val.(string)
		if !ok || !strings.HasPrefix(s, "RGO-") || len(s) < 8 {
			return false
		}
		return validation.IsAlphaNum(s[4:])
	}); err != nil {
		return nil, err
	}

	srv := &ShowcaseServer{
		Engine: eng,
		takenEmails: map[string]bool{
			"existing@rawgo.dev": true,
		},
	}

	// Custom context-aware rule: checks whether email is already registered (only runs if email format is valid)
	if err := eng.RegisterContextRule("unique_email", func(ctx context.Context, val any, _ string) (bool, error) {
		email, _ := val.(string)
		srv.mu.RLock()
		taken := srv.takenEmails[strings.ToLower(strings.TrimSpace(email))]
		srv.mu.RUnlock()
		return !taken, nil
	}); err != nil {
		return nil, err
	}

	regSchema, err := validation.CompileStructSchema[RegisterUserRequest](eng)
	if err != nil {
		return nil, err
	}
	ordSchema, err := validation.CompileStructSchema[CreateOrderRequest](eng)
	if err != nil {
		return nil, err
	}

	profSchema := validation.NewMapSchema(eng).
		MustField("display_name", "Display Name", "min=2,max=64,no_control_chars").
		MustField("bio", "Bio", "max=280,no_control_chars").
		MustField("website", "Website", "https_url").
		MustField("phone", "Phone", "e164")

	srv.RegisterSchema = regSchema
	srv.OrderSchema = ordSchema
	srv.ProfileSchema = profSchema
	return srv, nil
}

// Handler returns a standard net/http Handler exposing standalone validation endpoints.
func (s *ShowcaseServer) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("POST /api/register", func(w http.ResponseWriter, r *http.Request) {
		payload, res, err := validation.DecodeAndValidateJSON[RegisterUserRequest](r, s.Engine, 64*1024)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !res.Valid() {
			validation.WriteValidationErrorJSON(w, http.StatusUnprocessableEntity, res)
			return
		}
		s.mu.Lock()
		s.takenEmails[strings.ToLower(payload.Email)] = true
		s.mu.Unlock()

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"valid":    true,
			"username": payload.Username,
			"email":    payload.Email,
			"role":     payload.Role,
		})
	})

	mux.HandleFunc("POST /api/orders", func(w http.ResponseWriter, r *http.Request) {
		payload, res, err := validation.DecodeAndValidateJSON[CreateOrderRequest](r, s.Engine, 128*1024)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !res.Valid() {
			validation.WriteValidationErrorJSON(w, http.StatusUnprocessableEntity, res)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"valid":       true,
			"customer_id": payload.CustomerID,
			"item_count":  len(payload.Items),
		})
	})

	mux.HandleFunc("PATCH /api/profile", func(w http.ResponseWriter, r *http.Request) {
		var patch map[string]any
		if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		res, err := s.ProfileSchema.ValidatePartialMap(r.Context(), patch)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !res.Valid() {
			validation.WriteValidationErrorJSON(w, http.StatusUnprocessableEntity, res)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"valid":   true,
			"updated": len(patch),
		})
	})

	return mux
}

func main() {
	srv, err := NewShowcaseServer()
	if err != nil {
		panic(err)
	}
	res, _ := srv.RegisterSchema.Validate(context.Background(), RegisterUserRequest{
		Username:        "grace-hopper",
		Email:           "grace@navy.mil",
		Password:        "Compiler!1952",
		PasswordConfirm: "Compiler!1952",
		Role:            "admin",
		AdminInviteCode: "COBOL60",
	})
	fmt.Printf("rawgo-validator (%s) standalone check valid=%v\n", validation.Version, res.Valid())
}
