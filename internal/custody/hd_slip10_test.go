package custody

import (
	"encoding/hex"
	"testing"
)

// Official SLIP-0010 Ed25519 Test Vectors (https://github.com/satoshilabs/slips/blob/master/slip-0010.md).
func TestDeriveSLIP10Ed25519OfficialVectors(t *testing.T) {
	t.Parallel()

	type step struct {
		path     []uint32
		chainHex string
		privHex  string
		pubHex   string // raw 32-byte Ed25519 pubkey (without 0x00 SLIP-0010 prefix)
	}

	vectors := []struct {
		name    string
		seedHex string
		steps   []step
	}{
		{
			name:    "SLIP-0010 Test Vector 1",
			seedHex: "000102030405060708090a0b0c0d0e0f",
			steps: []step{
				{
					path:     nil,
					chainHex: "90046a93de5380a72b5e45010748567d5ea02bbf6522f979e05c0d8d8ca9fffb",
					privHex:  "2b4be7f19ee27bbf30c667b642d5f4aa69fd169872f8fc3059c08ebae2eb19e7",
					pubHex:   "a4b2856bfec510abab89753fac1ac0e1112364e7d250545963f135f2a33188ed",
				},
				{
					path:     []uint32{0 | HardenedOffset},
					chainHex: "8b59aa11380b624e81507a27fedda59fea6d0b779a778918a2fd3590e16e9c69",
					privHex:  "68e0fe46dfb67e368c75379acec591dad19df3cde26e63b93a8e704f1dade7a3",
					pubHex:   "8c8a13df77a28f3445213a0f432fde644acaa215fc72dcdf300d5efaa85d350c",
				},
				{
					path:     []uint32{0 | HardenedOffset, 1 | HardenedOffset},
					chainHex: "a320425f77d1b5c2505a6b1b27382b37368ee640e3557c315416801243552f14",
					privHex:  "b1d0bad404bf35da785a64ca1ac54b2617211d2777696fbffaf208f746ae84f2",
					pubHex:   "1932a5270f335bed617d5b935c80aedb1a35bd9fc1e31acafd5372c30f5c1187",
				},
				{
					path:     []uint32{0 | HardenedOffset, 1 | HardenedOffset, 2 | HardenedOffset},
					chainHex: "2e69929e00b5ab250f49c3fb1c12f252de4fed2c1db88387094a0f8c4c9ccd6c",
					privHex:  "92a5b23c0b8a99e37d07df3fb9966917f5d06e02ddbd909c7e184371463e9fc9",
					pubHex:   "ae98736566d30ed0e9d2f4486a64bc95740d89c7db33f52121f8ea8f76ff0fc1",
				},
				{
					path:     []uint32{0 | HardenedOffset, 1 | HardenedOffset, 2 | HardenedOffset, 2 | HardenedOffset, 1000000000 | HardenedOffset},
					chainHex: "68789923a0cac2cd5a29172a475fe9e0fb14cd6adb5ad98a3fa70333e7afa230",
					privHex:  "8f94d394a8e8fd6b1bc2f3f49f5c47e385281d5c17e65324b0f62483e37e8793",
					pubHex:   "3c24da049451555d51a7014a37337aa4e12d41e485abccfa46b47dfb2af54b7a",
				},
			},
		},
		{
			name:    "SLIP-0010 Test Vector 2",
			seedHex: "fffcf9f6f3f0edeae7e4e1dedbd8d5d2cfccc9c6c3c0bdbab7b4b1aeaba8a5a29f9c999693908d8a8784817e7b7875726f6c696663605d5a5754514e4b484542",
			steps: []step{
				{
					path:     nil,
					chainHex: "ef70a74db9c3a5af931b5fe73ed8e1a53464133654fd55e7a66f8570b8e33c3b",
					privHex:  "171cb88b1b3c1db25add599712e36245d75bc65a1a5c9e18d76f9f2b1eab4012",
					pubHex:   "8fe9693f8fa62a4305a140b9764c5ee01e455963744fe18204b4fb948249308a",
				},
				{
					path:     []uint32{0 | HardenedOffset},
					chainHex: "0b78a3226f915c082bf118f83618a618ab6dec793752624cbeb622acb562862d",
					privHex:  "1559eb2bbec5790b0c65d8693e4d0875b1747f4970ae8b650486ed7470845635",
					pubHex:   "86fab68dcb57aa196c77c5f264f215a112c22a912c10d123b0d03c3c28ef1037",
				},
			},
		},
	}

	for _, vec := range vectors {
		seed, err := hex.DecodeString(vec.seedHex)
		if err != nil {
			t.Fatalf("%s decode seed: %v", vec.name, err)
		}
		for i, st := range vec.steps {
			derived, err := DeriveSLIP10Ed25519(seed, st.path)
			if err != nil {
				t.Fatalf("%s step %d: %v", vec.name, i, err)
			}
			if got := hex.EncodeToString(derived.Key[:]); got != st.privHex {
				t.Fatalf("%s step %d privkey mismatch: got %s want %s", vec.name, i, got, st.privHex)
			}
			if got := hex.EncodeToString(derived.ChainCode[:]); got != st.chainHex {
				t.Fatalf("%s step %d chaincode mismatch: got %s want %s", vec.name, i, got, st.chainHex)
			}
			pub, priv := derived.Ed25519KeyPair()
			clear(priv)
			if st.pubHex != "" {
				if got := hex.EncodeToString(pub); got != st.pubHex {
					t.Fatalf("%s step %d pubkey mismatch: got %s want %s", vec.name, i, got, st.pubHex)
				}
			}
		}
	}

	// Non-hardened indices MUST be rejected.
	seed, _ := hex.DecodeString("000102030405060708090a0b0c0d0e0f")
	if _, err := DeriveSLIP10Ed25519(seed, []uint32{44}); err == nil {
		t.Fatal("expected error for non-hardened SLIP-0010 Ed25519 child index")
	}

	// Solana path m/44'/501'/i'/0' must produce distinct deterministic keys for distinct i.
	k0, err := DeriveSLIP10Ed25519(seed, SolanaDerivationPath(0))
	if err != nil {
		t.Fatal(err)
	}
	k0Again, err := DeriveSLIP10Ed25519(seed, SolanaDerivationPath(0))
	if err != nil {
		t.Fatal(err)
	}
	k1, err := DeriveSLIP10Ed25519(seed, SolanaDerivationPath(1))
	if err != nil {
		t.Fatal(err)
	}
	if k0.Key != k0Again.Key {
		t.Fatal("SLIP-0010 derivation not deterministic")
	}
	if k0.Key == k1.Key {
		t.Fatal("distinct Solana account indices derived identical keys")
	}
	if FormatSolanaDerivationPath(3) != "m/44'/501'/3'/0'" {
		t.Fatalf("unexpected formatted path: %s", FormatSolanaDerivationPath(3))
	}
}
