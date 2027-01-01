package custody

import "testing"

func TestWalletPagesFullRecovery(t *testing.T) {
	if testing.Short() {
		t.Skip("full signer 10000-path integration")
	}
	exerciseWalletPages(t, 10000)
}
