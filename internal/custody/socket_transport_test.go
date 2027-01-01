package custody

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSocketRejectsOversizeSuffix(t *testing.T) {
	r := httptest.NewRequest("POST", "/v1/vault/idle-lock", strings.NewReader("{}"+strings.Repeat(" ", 2<<20)+"extra"))
	if err := decodeSockBody(r, &struct{}{}); err == nil {
		t.Fatal("accepted a truncated signer request")
	}
}
