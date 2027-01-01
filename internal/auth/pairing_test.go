package auth

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestF1GrantLimitsAndDuplicateConsumption(t *testing.T) {
	now := time.Unix(1760000000, 0)
	var st PairingState
	for i := range 9 {
		key := strconv.Itoa(i)
		grant := st.Issue(key, "plaintext", key, " \t"+strings.Repeat("界", 90), now, time.Hour)
		if grant.ExpiresAt != now.Add(30*time.Minute) || grant.Label != strings.Repeat("界", 80) {
			t.Fatal("expiry or label limit")
		}
	}
	if _, ok := st.Consume("0", now.Unix()); ok || len(st.Codes) != 8 {
		t.Fatal("oldest pending code survived")
	}
	st.Codes[0] = st.Codes[1]
	if _, ok := st.Consume("2", now.Unix()); !ok {
		t.Fatal("grant lost")
	}
	if _, ok := st.Consume("2", now.Unix()); ok {
		t.Fatal("duplicate grant replayed")
	}
	if _, ok := st.Consume("8", now.Add(30*time.Minute).Unix()); ok || len(st.Codes) != 0 {
		t.Fatal("expiry boundary")
	}
}

func TestDefaultPairingExpiry(t *testing.T) {
	now := time.Unix(1760000000, 0)
	var st PairingState
	grant := st.Issue("default", "plaintext", "hash", "phone", now, 0)
	if !grant.ExpiresAt.Equal(now.Add(3 * time.Minute)) {
		t.Fatal("unexpected device pairing lifetime")
	}
	if _, ok := st.Consume("hash", now.Add(3*time.Minute).Unix()); ok {
		t.Fatal("expired code accepted")
	}
}
