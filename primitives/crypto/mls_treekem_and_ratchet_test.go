package crypto

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"errors"
	"fmt"
	"testing"
)

func cloneMLSGroupForAttackTest(src *MLSGroup) *MLSGroup {
	src.mu.Lock()
	defer src.mu.Unlock()
	privCopy := make(map[int]*ecdh.PrivateKey, len(src.privNodes))
	for k, v := range src.privNodes {
		privCopy[k] = v
	}
	return &MLSGroup{
		groupID:     append([]byte(nil), src.groupID...),
		suite:       src.suite,
		epoch:       src.epoch,
		selfLeaf:    src.selfLeaf,
		identity:    src.identity,
		signingPriv: append([]byte(nil), src.signingPriv...),
		signingPub:  append([]byte(nil), src.signingPub...),
		tree:        src.tree.Clone(),
		privNodes:   privCopy,
		secrets:     src.secrets,
		usedRecvGen: make(map[uint64]bool),
	}
}

func TestMLSTreeKEM8MembersLogNSyncForwardSecrecyPCSAndRemoval(t *testing.T) {
	for _, suite := range []MLSCipherSuite{MLSSuiteX25519AES256GCM, MLSSuiteP256AES256GCM} {
		t.Run(fmt.Sprintf("suite_%d", suite), func(t *testing.T) {
			const numMembers = 8
			bundles := make([]*MLSKeyPackageBundle, numMembers)
			for i := 0; i < numMembers; i++ {
				b, err := GenerateMLSKeyPackage(fmt.Sprintf("member-%d@rawgo.dev", i), suite)
				if err != nil {
					t.Fatalf("GenerateMLSKeyPackage(%d) failed: %v", i, err)
				}
				bundles[i] = b
			}

			groupID := []byte("mls-group-wave10-alpha")
			members := make([]*MLSGroup, numMembers)

			creator, err := CreateMLSGroup(groupID, bundles[0])
			if err != nil {
				t.Fatalf("CreateMLSGroup failed: %v", err)
			}
			members[0] = creator

			// Add members 1..7 so group reaches N = 8 active leaves.
			for m := 1; m < numMembers; m++ {
				commit, welcome, err := members[0].AddMember(&bundles[m].Public)
				if err != nil {
					t.Fatalf("AddMember(%d) failed: %v", m, err)
				}
				for existing := 1; existing < m; existing++ {
					if err := members[existing].ProcessCommit(commit); err != nil {
						t.Fatalf("member %d ProcessCommit(Add %d) failed: %v", existing, m, err)
					}
				}
				joined, err := JoinMLSGroupFromWelcome(welcome, bundles[m])
				if err != nil {
					t.Fatalf("JoinMLSGroupFromWelcome(%d) failed: %v", m, err)
				}
				members[m] = joined
			}

			// Verify all 8 members agree on TreeHash, EpochAuthenticator, and ExporterSecret.
			assertAllSynchronized := func(activeIndices []int) {
				t.Helper()
				ref := members[activeIndices[0]]
				refAuth := ref.EpochAuthenticator()
				refExp := ref.ExporterSecret()
				refHash := ref.ComputeTreeHash()
				refDerived, err := ref.ExportSecret("channel-binding", []byte("v1"), 32)
				if err != nil {
					t.Fatalf("ExportSecret failed: %v", err)
				}
				for _, idx := range activeIndices[1:] {
					if members[idx].Epoch() != ref.Epoch() {
						t.Fatalf("epoch mismatch for member %d", idx)
					}
					if members[idx].EpochAuthenticator() != refAuth {
						t.Fatalf("epoch_authenticator mismatch for member %d", idx)
					}
					if members[idx].ExporterSecret() != refExp {
						t.Fatalf("exporter_secret mismatch for member %d", idx)
					}
					if members[idx].ComputeTreeHash() != refHash {
						t.Fatalf("ComputeTreeHash mismatch for member %d", idx)
					}
					d, err := members[idx].ExportSecret("channel-binding", []byte("v1"), 32)
					if err != nil || !bytes.Equal(d, refDerived) {
						t.Fatalf("ExportSecret mismatch for member %d", idx)
					}
				}
			}

			allEight := []int{0, 1, 2, 3, 4, 5, 6, 7}
			assertAllSynchronized(allEight)

			// Capture compromised pre-update state of member 3 BEFORE member 3 runs CommitUpdatePath (PCS test).
			staleCompromisedMember3 := cloneMLSGroupForAttackTest(members[3])

			// Have every member 0..7 execute CommitUpdatePath so the entire binary tree is populated
			// and verify O(log2(8)) == 3 ciphertexts once internal nodes are populated!
			for sender := 0; sender < numMembers; sender++ {
				commit, err := members[sender].CommitUpdatePath()
				if err != nil {
					t.Fatalf("member %d CommitUpdatePath failed: %v", sender, err)
				}
				for recv := 0; recv < numMembers; recv++ {
					if recv == sender {
						continue
					}
					if err := members[recv].ProcessCommit(commit); err != nil {
						t.Fatalf("member %d failed ProcessCommit from %d: %v", recv, sender, err)
					}
				}
				assertAllSynchronized(allEight)
			}

			// Now all internal nodes of the N=8 tree are non-blank: an UpdatePath MUST emit exactly log2(8) = 3 ciphertexts!
			logCommit, err := members[3].CommitUpdatePath()
			if err != nil {
				t.Fatalf("CommitUpdatePath logN check failed: %v", err)
			}
			if gotCT := logCommit.CiphertextCount(); gotCT != 3 {
				t.Fatalf("expected O(log2(8)) = 3 ciphertexts in populated 8-member tree, got %d", gotCT)
			}
			for recv := 0; recv < numMembers; recv++ {
				if recv != 3 {
					if err := members[recv].ProcessCommit(logCommit); err != nil {
						t.Fatalf("ProcessCommit logCommit failed for %d: %v", recv, err)
					}
				}
			}
			assertAllSynchronized(allEight)

			// Prove PCS: staleCompromisedMember3 (with old leaf 3 key) cannot decrypt application messages or process new commits!
			appMsg, err := members[6].EncryptApplicationMessage([]byte("post-compromise-secret-msg"), []byte("aad-epoch"))
			if err != nil {
				t.Fatalf("EncryptApplicationMessage failed: %v", err)
			}
			decPlain, err := members[3].DecryptApplicationMessage(appMsg, []byte("aad-epoch"))
			if err != nil || string(decPlain) != "post-compromise-secret-msg" {
				t.Fatalf("active member 3 failed to decrypt appMsg: %v", err)
			}
			if _, err := staleCompromisedMember3.DecryptApplicationMessage(appMsg, []byte("aad-epoch")); err == nil {
				t.Fatalf("PCS violation: compromised pre-update member 3 decrypted post-update epoch message!")
			}
			if err := staleCompromisedMember3.ProcessCommit(logCommit); err == nil {
				t.Fatalf("PCS violation: stale member 3 processed later-epoch commit!")
			}

			// Remove member 5 and prove member 5 has ZERO access to future epochs!
			staleBeforeRemoveMember5 := cloneMLSGroupForAttackTest(members[5])
			remCommit, err := members[1].RemoveMember(5)
			if err != nil {
				t.Fatalf("RemoveMember(5) failed: %v", err)
			}
			// Removed member 5 receives ErrMLSMemberRemoved on ProcessCommit.
			if err := members[5].ProcessCommit(remCommit); !errors.Is(err, ErrMLSMemberRemoved) {
				t.Fatalf("expected ErrMLSMemberRemoved for member 5, got %v", err)
			}
			// Even if member 5 kept its pre-ProcessCommit private keys and tried to decrypt remCommit's path secrets manually
			// by pretending to be another leaf or decrypting future messages, it must fail completely.
			if err := staleBeforeRemoveMember5.ProcessCommit(remCommit); !errors.Is(err, ErrMLSMemberRemoved) {
				t.Fatalf("expected ErrMLSMemberRemoved on stale member 5, got %v", err)
			}

			remaining := []int{0, 1, 2, 3, 4, 6, 7}
			for _, idx := range remaining {
				if idx != 1 {
					if err := members[idx].ProcessCommit(remCommit); err != nil {
						t.Fatalf("remaining member %d failed ProcessCommit(Remove 5): %v", idx, err)
					}
				}
			}
			assertAllSynchronized(remaining)

			postRemoveMsg, err := members[0].EncryptApplicationMessage([]byte("eyes-only-after-eviction"), nil)
			if err != nil {
				t.Fatalf("EncryptApplicationMessage post-remove failed: %v", err)
			}
			if plain, err := members[7].DecryptApplicationMessage(postRemoveMsg, nil); err != nil || string(plain) != "eyes-only-after-eviction" {
				t.Fatalf("active member 7 failed to decrypt post-remove message: %v", err)
			}
			if _, err := members[5].DecryptApplicationMessage(postRemoveMsg, nil); err == nil {
				t.Fatalf("Forward/Post-Removal Secrecy violation: removed member 5 decrypted post-removal message!")
			}
			if _, err := staleBeforeRemoveMember5.DecryptApplicationMessage(postRemoveMsg, nil); err == nil {
				t.Fatalf("Post-Removal Secrecy violation: stale member 5 decrypted post-removal message!")
			}
		})
	}
}

func TestDoubleRatchetOutOfOrderReplayAndBreakInHealing(t *testing.T) {
	var sharedRoot [32]byte
	if _, err := rand.Read(sharedRoot[:]); err != nil {
		t.Fatalf("rand.Read failed: %v", err)
	}
	bobInitPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey failed: %v", err)
	}

	alice, err := NewDoubleRatchetInitiator(sharedRoot, bobInitPriv.PublicKey(), 8)
	if err != nil {
		t.Fatalf("NewDoubleRatchetInitiator failed: %v", err)
	}
	bob, err := NewDoubleRatchetResponder(sharedRoot, bobInitPriv, 8)
	if err != nil {
		t.Fatalf("NewDoubleRatchetResponder failed: %v", err)
	}

	// Responder cannot send before receiving first DH message.
	if _, err := bob.EncryptMessage([]byte("early"), nil); !errors.Is(err, ErrDoubleRatchetNotReady) {
		t.Fatalf("expected ErrDoubleRatchetNotReady before initial message, got %v", err)
	}

	// 1. Alice sends 4 messages [m0, m1, m2, m3]; Bob receives them out of order: m3, m1, m0, m2!
	aad := []byte("session:alice-bob")
	var aliceBatch []*DoubleRatchetMessage
	for i := 0; i < 4; i++ {
		m, err := alice.EncryptMessage([]byte(fmt.Sprintf("alice-msg-%d", i)), aad)
		if err != nil {
			t.Fatalf("alice.EncryptMessage(%d) failed: %v", i, err)
		}
		aliceBatch = append(aliceBatch, m)
	}

	for _, idx := range []int{3, 1, 0, 2} {
		plain, err := bob.DecryptMessage(aliceBatch[idx], aad)
		if err != nil {
			t.Fatalf("bob out-of-order DecryptMessage(%d) failed: %v", idx, err)
		}
		if want := fmt.Sprintf("alice-msg-%d", idx); string(plain) != want {
			t.Fatalf("got %q, want %q", plain, want)
		}
	}

	// 2. Replay of any already-decrypted message (both skipped-key and head-of-chain) MUST be rejected!
	for _, idx := range []int{0, 1, 2, 3} {
		if _, err := bob.DecryptMessage(aliceBatch[idx], aad); !errors.Is(err, ErrDoubleRatchetReplayOrAuth) {
			t.Fatalf("expected ErrDoubleRatchetReplayOrAuth on replay of msg %d, got %v", idx, err)
		}
	}

	// 3. Forged/tampered ciphertext MUST be rejected WITHOUT corrupting Bob's ratchet state!
	forged := *aliceBatch[3]
	forged.Header.MsgNum = 4
	forged.Ciphertext = append([]byte(nil), forged.Ciphertext...)
	forged.Ciphertext[0] ^= 0xff
	if _, err := bob.DecryptMessage(&forged, aad); !errors.Is(err, ErrDoubleRatchetReplayOrAuth) {
		t.Fatalf("expected ErrDoubleRatchetReplayOrAuth on forged message, got %v", err)
	}
	// Verify Alice's real msg #4 still decrypts cleanly on Bob!
	realM4, _ := alice.EncryptMessage([]byte("alice-msg-4"), aad)
	if plain, err := bob.DecryptMessage(realM4, aad); err != nil || string(plain) != "alice-msg-4" {
		t.Fatalf("forged packet corrupted Bob's ratchet state: %v", err)
	}

	// 4. MaxSkip enforcement: skipping 10 messages when maxSkip=8 MUST return ErrDoubleRatchetMaxSkipExceeded.
	var lastSkipped *DoubleRatchetMessage
	for i := 0; i < 10; i++ {
		lastSkipped, _ = bob.EncryptMessage([]byte(fmt.Sprintf("bob-burst-%d", i)), aad)
	}
	if _, err := alice.DecryptMessage(lastSkipped, aad); !errors.Is(err, ErrDoubleRatchetMaxSkipExceeded) {
		t.Fatalf("expected ErrDoubleRatchetMaxSkipExceeded when jumping 9 skipped messages > maxSkip=8, got %v", err)
	}

	// Fresh pair to prove immediate Break-In Healing after 1 round-trip!
	bobPriv2, _ := ecdh.X25519().GenerateKey(rand.Reader)
	alice2, _ := NewDoubleRatchetInitiator(sharedRoot, bobPriv2.PublicKey(), 16)
	bob2, _ := NewDoubleRatchetResponder(sharedRoot, bobPriv2, 16)

	initMsg, _ := alice2.EncryptMessage([]byte("hello-bob"), aad)
	_, _ = bob2.DecryptMessage(initMsg, aad)

	// Attacker steals Alice's ENTIRE in-memory state (RK, CKs, CKr, dhSelfPriv) at t0!
	stolenAlice := alice2.CloneSnapshot()

	// Round-trip healing:
	// Step A: Bob sends 1 reply (carrying Bob's new DH ratchet public key).
	bobReply, _ := bob2.EncryptMessage([]byte("bob-turn-1"), aad)
	if _, err := alice2.DecryptMessage(bobReply, aad); err != nil {
		t.Fatalf("alice2 decrypt bobReply failed: %v", err)
	}
	// Even if attacker intercepts bobReply on the wire and processes it on stolenAlice,
	// stolenAlice generates a DIFFERENT random X25519 dhSelfPriv than honest alice2!
	_, _ = stolenAlice.DecryptMessage(bobReply, aad)

	// Step B: Honest Alice sends 1 reply (introducing honest Alice's fresh X25519 DH public key to Bob!).
	aliceHealMsg, _ := alice2.EncryptMessage([]byte("alice-fresh-dh-turn"), aad)
	if _, err := bob2.DecryptMessage(aliceHealMsg, aad); err != nil {
		t.Fatalf("bob2 decrypt aliceHealMsg failed: %v", err)
	}

	// Step C: Bob sends a post-healing confidential message. Honest Alice decrypts it; stolenAlice FAILS!
	postHealSecret, _ := bob2.EncryptMessage([]byte("top-secret-after-1-rtt-healing"), aad)
	gotHeal, err := alice2.DecryptMessage(postHealSecret, aad)
	if err != nil || string(gotHeal) != "top-secret-after-1-rtt-healing" {
		t.Fatalf("honest alice2 failed post-healing decrypt: %v", err)
	}
	if _, err := stolenAlice.DecryptMessage(postHealSecret, aad); err == nil {
		t.Fatalf("Break-in healing failed: stolenAlice decrypted message after 1 DH ratchet round-trip!")
	}
}

func BenchmarkMLSTreeKEMAndDoubleRatchet(b *testing.B) {
	b.Run("MLS_8Members_CommitAndProcess", func(b *testing.B) {
		const n = 8
		bundles := make([]*MLSKeyPackageBundle, n)
		for i := 0; i < n; i++ {
			bundles[i], _ = GenerateMLSKeyPackage(fmt.Sprintf("m-%d", i), MLSSuiteX25519AES256GCM)
		}
		members := make([]*MLSGroup, n)
		members[0], _ = CreateMLSGroup([]byte("bench-mls"), bundles[0])
		for m := 1; m < n; m++ {
			c, w, _ := members[0].AddMember(&bundles[m].Public)
			for e := 1; e < m; e++ {
				_ = members[e].ProcessCommit(c)
			}
			members[m], _ = JoinMLSGroupFromWelcome(w, bundles[m])
		}
		// Warm up internal nodes.
		for s := 0; s < n; s++ {
			c, _ := members[s].CommitUpdatePath()
			for r := 0; r < n; r++ {
				if r != s {
					_ = members[r].ProcessCommit(c)
				}
			}
		}

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			sender := i % n
			c, err := members[sender].CommitUpdatePath()
			if err != nil {
				b.Fatal(err)
			}
			for r := 0; r < n; r++ {
				if r != sender {
					if err := members[r].ProcessCommit(c); err != nil {
						b.Fatal(err)
					}
				}
			}
		}
	})

	b.Run("DoubleRatchet_SymmetricAndDHTurn", func(b *testing.B) {
		var root [32]byte
		bobPriv, _ := ecdh.X25519().GenerateKey(rand.Reader)
		alice, _ := NewDoubleRatchetInitiator(root, bobPriv.PublicKey(), 32)
		bob, _ := NewDoubleRatchetResponder(root, bobPriv, 32)
		payload := []byte("benchmark-double-ratchet-payload-64b")
		aad := []byte("bench-aad")

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			m1, err := alice.EncryptMessage(payload, aad)
			if err != nil {
				b.Fatal(err)
			}
			if _, err := bob.DecryptMessage(m1, aad); err != nil {
				b.Fatal(err)
			}
			m2, err := bob.EncryptMessage(payload, aad)
			if err != nil {
				b.Fatal(err)
			}
			if _, err := alice.DecryptMessage(m2, aad); err != nil {
				b.Fatal(err)
			}
		}
	})
}
