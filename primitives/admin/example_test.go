package admin_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func ExampleNew() {
	panel, err := admin.New(admin.Config{
		BrandTitle: "Acme Back-Office",
		Prefix:     "/admin",
		Authenticator: admin.AuthenticatorFunc(func(r *http.Request) (*admin.Principal, error) {
			if r.Header.Get("X-Operator") == "alice" {
				return &admin.Principal{
					ID:          "usr_alice",
					Name:        "Alice Chen",
					TenantID:    "t_acme",
					Permissions: []string{"customers.manage"},
				}, nil
			}
			return nil, nil
		}),
	})
	if err != nil {
		panic(err)
	}

	_ = panel.RegisterResource(admin.ResourceSpec{
		Slug:               "customers",
		Title:              "Customers",
		RequiredPermission: "customers.manage",
		TenantScoped:       true,
		Fields: []admin.FieldSpec{
			{Name: "name", Label: "Customer Name", Type: admin.FieldText, Required: true, Searchable: true, Sortable: true},
			{Name: "email", Label: "Email", Type: admin.FieldEmail, Required: true, Searchable: true},
		},
	})

	alice := &admin.Principal{ID: "usr_alice", TenantID: "t_acme", Permissions: []string{"customers.manage"}}
	rec, err := panel.CreateRecord(context.Background(), alice, "customers", map[string]any{
		"name":  "Globex Corp",
		"email": "billing@globex.example",
	})
	if err != nil {
		panic(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/admin/api/resources/customers", nil)
	req.Header.Set("X-Operator", "alice")
	w := httptest.NewRecorder()
	panel.ServeHTTP(w, req)

	fmt.Println(w.Code, rec["name"])
	// Output: 200 Globex Corp
}
