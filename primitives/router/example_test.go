package router_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"

	"github.com/ericsonweah/rawgo/primitives/router"
)

func ExampleNew() {
	rt := router.New()

	rt.Get("/users/{id:[0-9]+}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := router.ParamInt(r, "id")
		_, _ = fmt.Fprintf(w, "user=%d pathValue=%s", id, r.PathValue("id"))
	}).Name("users.show")

	rt.MustCompile()

	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/users/42", nil))

	rev, _ := rt.URLQuery("users.show", map[string]string{"id": "42"}, url.Values{"tab": {"security"}})
	fmt.Println(rec.Code, rec.Body.String(), rev)
	// Output:
	// 200 user=42 pathValue=42 /users/42?tab=security
}

func ExampleRouter_MountStrip() {
	legacyMux := http.NewServeMux()
	legacyMux.HandleFunc("GET /reports", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "prefix=%s path=%s", router.MountPrefixFromContext(r.Context()), r.URL.Path)
	})

	rt := router.New()
	rt.MountStrip("/legacy", legacyMux)
	rt.MustCompile()

	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/legacy/reports", nil))
	fmt.Println(rec.Code, rec.Body.String())
	// Output:
	// 200 prefix=/legacy path=/reports
}

func ExampleNewDispatcher() {
	type ChatMsg struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}

	disp := router.NewDispatcher[ChatMsg](router.DispatchOptions[ChatMsg]{
		KeyMode: router.KeyModeHierarchical,
	})

	disp.Group("room.:room").Handle("send", func(ctx context.Context, msg ChatMsg) error {
		fmt.Printf("room=%s text=%s\n", router.DispatchParam(ctx, "room"), msg.Text)
		return nil
	}).Name("chat.send")

	disp.MustCompile()

	err := router.DecodeAndDispatch(context.Background(), disp, []byte(`{"type":"room.general.send","text":"hello"}`), func(raw []byte) (string, ChatMsg, error) {
		var m ChatMsg
		if uerr := json.Unmarshal(raw, &m); uerr != nil {
			return "", ChatMsg{}, uerr
		}
		return m.Type, m, nil
	})
	badErr := router.DecodeAndDispatch(context.Background(), disp, []byte(`{bad`), func(raw []byte) (string, ChatMsg, error) {
		var m ChatMsg
		return m.Type, m, json.Unmarshal(raw, &m)
	})
	fmt.Println(err == nil, errors.Is(badErr, router.ErrMalformedMessage))
	// Output:
	// room=general text=hello
	// true true
}
