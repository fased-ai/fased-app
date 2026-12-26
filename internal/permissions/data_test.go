package permissions

import "testing"

func TestDataDestinations(t *testing.T) {
	for _, to := range []Recipient{Local, Private, External} {
		r := Classify(to, false)
		if r.Secrets != Off || r.Files != Ask || r.Strategies != Ask || r.Journal != Ask || r.Public != Full {
			t.Fatal(to, r)
		}
		if to == Local && r.Context != Full || to != Local && (r.Context != Masked || r.Identity != Masked || r.Financial != Masked || r.Orders != Masked) {
			t.Fatal(to, r)
		}
	}
	if Classify(Private, true).Financial != Masked || Classify(External, true).Financial != Full || Classify(External, true).Identity != Masked || Classify(0, true).Public != Off {
		t.Fatal("destination scope")
	}
}
