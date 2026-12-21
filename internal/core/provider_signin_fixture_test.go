//go:build !fased_release

package core

import (
	"testing"

	"github.com/fased-ai/fased-app/internal/providers"
)

func TestProviderSignInIdentityAndPlanPermissionRefusals(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"nonce", "subject", "plan"} {
		t.Run(kind, func(t *testing.T) {
			s := fixtureStore(t)
			v, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openai", Remote: true})
			if err != nil {
				t.Fatal(err)
			}
			f := s.AI.State.SignIn.Wire.(*providers.ProviderSignInFixture)
			if kind == "nonce" {
				f.Nonce = "wrong"
			} else if kind == "subject" {
				f.Subject = "invalid subject"
			} else {
				f.Scope = "openid profile email offline_access"
			}
			v, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-complete", SignInID: v.SignIn.ID, Callback: v.SignIn.URL, Passphrase: testVaultPassword})
			if kind != "plan" {
				if err == nil {
					t.Fatal("unverified identity accepted")
				}
				return
			}
			if err != nil || v.PlanUse {
				t.Fatal("identity-only sign-in", err)
			}
			for _, m := range v.Catalog.Models {
				if m.Selectable {
					t.Fatal("identity alone enabled inference")
				}
			}
		})
	}
}
