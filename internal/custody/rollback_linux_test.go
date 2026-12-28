package custody

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestProtectedRollbackRejectsEmbeddedSigner(t *testing.T) {
	dir, err := os.MkdirTemp("", "rb-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if err = os.MkdirAll(filepath.Dir(DefaultAppEndpoint(dir)), 0700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(dir, "core.sock"), DefaultAppEndpoint(dir), DefaultOwnerEndpoint(dir)} {
		l, err := net.Listen("unix", p)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
	}
	if VerifyLocalSignerProcess(t.Context(), dir) == nil {
		t.Fatal("accepted both signer endpoints owned by Core")
	}
}
