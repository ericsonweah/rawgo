package vault

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
)

// Origin: RawGo Vault Beaver-Triple Dealer (synchronized with primitives/mpc).
// Maintains standalone independence of primitives/vault while enabling threshold
// custodians to evaluate secret-shared multiplications over F_{2^31-1}.

const mpcPrime uint64 = 2147483647

// CustodialBeaverTriple holds N-party additive shares of (a, b, c) where a*b == c (mod 2^31-1).
type CustodialBeaverTriple struct {
	AShares []uint64 `json:"a_shares"`
	BShares []uint64 `json:"b_shares"`
	CShares []uint64 `json:"c_shares"`
}

func sampleModPrime() (uint64, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(b[:]) % mpcPrime, nil
}

// DealCustodialBeaverTriple generates correlated N-party additive shares ([a], [b], [c])
// over F_{2^31-1} such that sum(a_i) * sum(b_i) == sum(c_i) (mod 2^31-1).
func DealCustodialBeaverTriple(parties int) (*CustodialBeaverTriple, error) {
	if parties < 2 {
		return nil, errors.New("vault/mpc: require at least 2 custodial parties")
	}
	a, err := sampleModPrime()
	if err != nil {
		return nil, err
	}
	b, err := sampleModPrime()
	if err != nil {
		return nil, err
	}
	c := (a * b) % mpcPrime

	split := func(target uint64) ([]uint64, error) {
		out := make([]uint64, parties)
		var sum uint64
		for i := 0; i < parties-1; i++ {
			r, err := sampleModPrime()
			if err != nil {
				return nil, err
			}
			out[i] = r
			sum = (sum + r) % mpcPrime
		}
		out[parties-1] = (target + mpcPrime - sum) % mpcPrime
		return out, nil
	}

	as, err := split(a)
	if err != nil {
		return nil, err
	}
	bs, err := split(b)
	if err != nil {
		return nil, err
	}
	cs, err := split(c)
	if err != nil {
		return nil, err
	}
	return &CustodialBeaverTriple{
		AShares: as,
		BShares: bs,
		CShares: cs,
	}, nil
}

// VerifyCustodialBeaverTriple verifies that sum(AShares) * sum(BShares) == sum(CShares) (mod 2^31-1).
func VerifyCustodialBeaverTriple(t *CustodialBeaverTriple) bool {
	if t == nil || len(t.AShares) < 2 || len(t.AShares) != len(t.BShares) || len(t.AShares) != len(t.CShares) {
		return false
	}
	var sa, sb, sc uint64
	for i := range t.AShares {
		sa = (sa + t.AShares[i]) % mpcPrime
		sb = (sb + t.BShares[i]) % mpcPrime
		sc = (sc + t.CShares[i]) % mpcPrime
	}
	return (sa*sb)%mpcPrime == sc
}
