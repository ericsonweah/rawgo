package main

import (
	"encoding/hex"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/pqc"
)

func runDemo() (string, bool, error) {
	pub, sec, err := pqc.GenerateKeyPair([]byte("rawgo-pqc-demo-seed-0123456789ab"))
	if err != nil {
		return "", false, err
	}
	ct, ssEnc, err := pqc.Encapsulate(pub, []byte("rawgo-pqc-demo-entr-0123456789ab"))
	if err != nil {
		return "", false, err
	}
	ssDec := pqc.Decapsulate(sec, ct)
	sig := pqc.Sign(sec, []byte("quantum-safe-message"))
	err = pqc.Verify(pub, []byte("quantum-safe-message"), sig)
	return hex.EncodeToString(ssDec[:8]), ssEnc == ssDec && err == nil, nil
}

func main() {
	prefix, ok, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("pqc-showcase secret_prefix=%s verified=%v\n", prefix, ok)
}
