package main

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/crypto"
)

func newShowcaseHandler() (http.Handler, error) {
	kr, err := crypto.NewKeyRing("k1-2025", []byte("showcase-initial-master-key-2025"), crypto.AlgAES256GCM)
	if err != nil {
		return nil, err
	}
	if err := kr.RotateKey("k2-2026", []byte("showcase-rotated-master-key-2026"), crypto.AlgChaCha20Poly1305); err != nil {
		return nil, err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/seal", func(w http.ResponseWriter, r *http.Request) {
		val := r.URL.Query().Get("value")
		if val == "" {
			val = "alice@example.com"
		}
		alg := crypto.Algorithm(r.URL.Query().Get("alg"))
		env, err := kr.EncryptStringWithAlgorithm(alg, val, "users.email")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		bidx := kr.ComputeBlindIndex("users.email_bidx", val)
		plain, usedKey, err := kr.DecryptString(env, "users.email")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"envelope":        env,
			"blind_index":     bidx,
			"candidates":      kr.ComputeBlindIndexCandidates("users.email_bidx", val),
			"decrypted":       plain,
			"used_key_id":     usedKey,
			"primary_key_id":  kr.PrimaryKeyID(),
			"primary_alg":     kr.PrimaryAlgorithm(),
		})
	})
	return mux, nil
}

func main() {
	h, err := newShowcaseHandler()
	if err != nil {
		panic(err)
	}
	fmt.Println("rawgo-crypto showcase listening on http://127.0.0.1:8096/seal")
	_ = http.ListenAndServe("127.0.0.1:8096", h)
}
