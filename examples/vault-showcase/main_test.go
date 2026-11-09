package main

import "testing"

func TestVaultShowcase(t *testing.T) {
	env, pt, lease, valid, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if env.KeyVersion != 2 || string(pt) != "acct:998123" || lease.LeaseID == "" || !valid {
		t.Fatalf("unexpected showcase result: env=%+v pt=%q lease=%+v valid=%v", env, string(pt), lease, valid)
	}
}
