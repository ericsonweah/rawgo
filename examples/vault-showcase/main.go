package main

import (
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/vault"
)

func runDemo() (vault.EnvelopeCiphertext, []byte, vault.SecretLease, bool, error) {
	v := vault.New()
	shares, err := v.Initialize(2, 3)
	if err != nil {
		return vault.EnvelopeCiphertext{}, nil, vault.SecretLease{}, false, err
	}
	v.Seal()
	_, _, _ = v.SubmitUnsealShare(shares[0])
	_, _, _ = v.SubmitUnsealShare(shares[2])

	if _, err := v.CreateKey("payments-kek"); err != nil {
		return vault.EnvelopeCiphertext{}, nil, vault.SecretLease{}, false, err
	}
	env, err := v.EncryptEnvelope("payments-kek", []byte("acct:998123"), []byte("org:rawgo"))
	if err != nil {
		return vault.EnvelopeCiphertext{}, nil, vault.SecretLease{}, false, err
	}
	_, _ = v.RotateKey("payments-kek")
	envV2, err := v.RewrapEnvelope(env)
	if err != nil {
		return vault.EnvelopeCiphertext{}, nil, vault.SecretLease{}, false, err
	}
	pt, err := v.DecryptEnvelope(envV2, []byte("org:rawgo"))
	if err != nil {
		return vault.EnvelopeCiphertext{}, nil, vault.SecretLease{}, false, err
	}

	_ = v.PutSecret("redis/cache", map[string]string{"token": "r_prod_01"})
	lease, err := v.IssueSecretLease("redis/cache", "api-worker", 5*time.Minute, 2)
	if err != nil {
		return vault.EnvelopeCiphertext{}, nil, vault.SecretLease{}, false, err
	}
	eq := vault.ProveCommitmentEquality(1024, []byte("b1"), []byte("b2"))
	return envV2, pt, lease, vault.VerifyCommitmentEquality(eq) && v.VerifyAuditChain(), nil
}

func main() {
	env, pt, lease, valid, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("vault-showcase: key=%s@v%d pt=%s lease=%s valid=%v\n", env.KeyName, env.KeyVersion, string(pt), lease.LeaseID, valid)
}
