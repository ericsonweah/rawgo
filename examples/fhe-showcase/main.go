package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/fhe"
)

func runDemo() (map[string]any, error) {
	kp, err := fhe.GenerateKeyPair(512)
	if err != nil {
		return nil, err
	}
	salaries := []int64{140000, 165000, 195000}
	weights := []int64{1, 1, 1}
	cts := make([]*fhe.Ciphertext, len(salaries))
	for i, s := range salaries {
		ct, err := fhe.Encrypt(kp.Public, s)
		if err != nil {
			return nil, err
		}
		cts[i] = ct
	}
	bonusPool := int64(25000)
	encryptedTotal, err := fhe.LinearCombination(kp.Public, cts, weights, bonusPool)
	if err != nil {
		return nil, err
	}
	decryptedTotal, err := fhe.Decrypt(kp.Private, encryptedTotal)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"modulus_bits":    kp.Public.BitLen,
		"decrypted_total": decryptedTotal,
		"expected_total":  int64(525000),
		"exact_match":     decryptedTotal == 525000,
	}, nil
}

func main() {
	res, err := runDemo()
	if err != nil {
		fmt.Fprintf(os.Stderr, "fhe-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
