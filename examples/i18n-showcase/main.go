package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/i18n"
)

func NewShowcaseHandler() http.Handler {
	cat := i18n.NewCatalog("en-US")
	_ = cat.SetMessages("en-US", map[string]string{
		"welcome": "{role, select, admin {Welcome, Administrator {name}!} other {Welcome, {name}!}}",
		"alerts":  "{count, plural, =0 {No open alerts} one {# open alert} other {# open alerts}}",
	})
	_ = cat.SetMessages("fr-CA", map[string]string{
		"welcome": "{role, select, admin {Bienvenue, Administrateur {name} !} other {Bienvenue, {name} !}}",
		"alerts":  "{count, plural, =0 {Aucune alerte ouverte} one {# alerte ouverte} other {# alertes ouvertes}}",
	})
	_ = cat.SetMessages("ar-EG", map[string]string{
		"welcome": "{role, select, admin {مرحبا بالمسؤول {name}} other {مرحبا {name}}}",
		"alerts":  "{count, plural, zero {لا توجد تنبيهات} one {تنبيه واحد} two {تنبيهان} few {# تنبيهات} many {# تنبيها} other {# تنبيه}}",
	})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /translate", func(w http.ResponseWriter, r *http.Request) {
		loc := strings.TrimSpace(r.URL.Query().Get("lang"))
		if loc == "" {
			loc = cat.Negotiate(r.Header.Get("Accept-Language"))
		}
		name := r.URL.Query().Get("name")
		if name == "" {
			name = "Ada"
		}
		role := r.URL.Query().Get("role")
		if role == "" {
			role = "member"
		}
		count, _ := strconv.Atoi(r.URL.Query().Get("count"))

		welcome, _ := cat.FormatHTML(loc, "welcome", map[string]any{"name": name, "role": role})
		alerts, _ := cat.FormatHTML(loc, "alerts", map[string]any{"count": count})
		tag, _ := i18n.ParseTag(loc)

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"locale":    tag.Canonical,
			"direction": tag.Direction(),
			"welcome":   welcome,
			"alerts":    alerts,
			"price":     i18n.FormatCurrency(tag.Canonical, 1499.50, "USD"),
		})
	})

	mux.HandleFunc("GET /bundle", func(w http.ResponseWriter, r *http.Request) {
		loc := cat.Negotiate(r.Header.Get("Accept-Language"))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(cat.ExportBrowserBundle(loc))
	})

	return mux
}

func main() {
	addr := "127.0.0.1:8096"
	if v := os.Getenv("ADDR"); v != "" {
		addr = v
	}
	fmt.Printf("i18n-showcase listening on http://%s\n", addr)
	_ = http.ListenAndServe(addr, NewShowcaseHandler())
}
