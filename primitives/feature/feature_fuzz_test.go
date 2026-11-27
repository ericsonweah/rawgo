package feature

import "testing"

func FuzzEvaluateAndBucketing(f *testing.F) {
	f.Add("new-billing", "salt-1", "user-123", "2.1.0", "10.0.0.1", 5000)
	f.Add("search-v2", "", "tenant-abc", "1.0.0-beta", "192.168.1.5", 2500)

	f.Fuzz(func(t *testing.T, flagKey, salt, subject, ver, ip string, bps int) {
		if bps < 0 || bps > 10000 {
			bps = 5000
		}
		b1 := ComputeBucket(flagKey, salt, subject)
		b2 := ComputeBucket(flagKey, salt, subject)
		if b1 != b2 || b1 < 0 || b1 >= 10000 {
			t.Fatalf("non-deterministic or out-of-range bucket: b1=%d b2=%d", b1, b2)
		}
		eng := NewMemory()
		err := eng.Upsert(Flag{
			Key:                flagKey,
			Enabled:            true,
			Salt:               salt,
			RolloutBasisPoints: bps,
			Rules: []TargetingRule{
				{
					ID:           "r1",
					ServeEnabled: true,
					Conditions: []Condition{
						{Attribute: "ver", Operator: OpSemVerGTE, Values: []string{"1.5.0"}},
						{Attribute: "ip", Operator: OpCIDR, Values: []string{"10.0.0.0/8"}},
					},
				},
			},
		})
		if err == nil {
			res := eng.Evaluate(flagKey, EvalContext{
				SubjectKey: subject,
				Attributes: map[string]string{"ver": ver, "ip": ip},
			})
			if res.Bucket != b1 {
				t.Fatalf("expected bucket %d, got %d", b1, res.Bucket)
			}
		}
	})
}
